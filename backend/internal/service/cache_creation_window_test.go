//go:build unit

package service

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestCreationWindowExpiresOnlyOldEvents(t *testing.T) {
	now := time.Now()
	state := cacheControlState{windowSeconds: 300, windowStart: now.Add(-310 * time.Second), windowEvents: []cacheCreationWindowEvent{{at: now.Add(-301 * time.Second), tokens: 4000}, {at: now.Add(-290 * time.Second), tokens: 6000}}}
	pruneCreationWindow(&state, now)
	require.Equal(t, 6000, state.windowTokens)
	require.Len(t, state.windowEvents, 1)
	pruneCreationWindow(&state, now.Add(11*time.Second))
	require.Zero(t, state.windowTokens)
	require.Empty(t, state.windowEvents)
}

func TestCreationWindowPlusUsesStableBudgetAndAvoidsFragments(t *testing.T) {
	resetCacheTracker()
	defer resetCacheTracker()
	now := time.Now()
	control := CacheCreationControl{Enabled: true, CreationBudgetWindowSeconds: 300, MaxCreationTokensPerWindow: 10000}
	globalCacheTracker.setControlState(7, cacheControlState{windowSeconds: 300, windowTokens: 9500, windowStart: now, windowEvents: []cacheCreationWindowEvent{{at: now, tokens: 9500}}})
	usage := &cacheEmulationUsage{CacheCreationInputTokens: 5000, CacheCreation5mInputTokens: 5000}
	decision := applyCacheCreationControl(7, control, usage, true)
	require.Zero(t, decision.allowed)
	require.Zero(t, usage.CacheCreationInputTokens)
	require.Zero(t, usage.CacheCreation5mInputTokens)
	globalCacheTracker.setControlState(8, cacheControlState{windowSeconds: 300, windowTokens: 6000, windowStart: now, windowEvents: []cacheCreationWindowEvent{{at: now, tokens: 6000}}})
	usage = &cacheEmulationUsage{CacheCreationInputTokens: 5000}
	decision = applyCacheCreationControl(8, control, usage, true)
	require.GreaterOrEqual(t, decision.allowed, 2800)
	require.LessOrEqual(t, decision.allowed, 3700)
	globalCacheTracker.recordSuccess(8, decision.attempted, decision.allowed)
	state := globalCacheTracker.controlState(8)
	require.Equal(t, 6000+decision.allowed, state.windowTokens)
}

func TestCreationWindowStorageBoundNeverExpiresRecentBudgetEarly(t *testing.T) {
	now := time.Now()
	state := cacheControlState{windowSeconds: 1000}
	for i := 0; i < 1000; i++ {
		appendCreationWindow(&state, now.Add(time.Duration(i)*time.Second), 1)
	}
	require.Len(t, state.windowEvents, 128)
	require.Equal(t, 1000, state.windowTokens)
	pruneCreationWindow(&state, now.Add(1001*time.Second))
	require.GreaterOrEqual(t, state.windowTokens, 998)
	require.LessOrEqual(t, state.windowTokens, 1000)
}

func TestCreationEventCapAppliesWhenValueIsBelowNominalCap(t *testing.T) {
	resetCacheTracker()
	defer resetCacheTracker()
	for key := uint64(1); key <= 20; key++ {
		usage := &cacheEmulationUsage{CacheCreationInputTokens: 9999}
		d := applyCacheCreationControl(key, CacheCreationControl{Enabled: true, MaxCreationTokensPerEvent: 10000}, usage)
		require.Less(t, d.allowed, 9999)
		require.GreaterOrEqual(t, d.allowed, 8800)
	}
}

func TestCreationWindowConcurrentPreviewsPreserveRecordedBudget(t *testing.T) {
	resetCacheTracker()
	defer resetCacheTracker()
	control := CacheCreationControl{Enabled: true, CreationBudgetWindowSeconds: 300, MaxCreationTokensPerWindow: 100000}
	globalCacheTracker.creationWindowState(42, control, time.Now())
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for n := 0; n < 100; n++ {
				globalCacheTracker.creationWindowState(42, control, time.Now())
				globalCacheTracker.recordSuccess(42, 1, 1)
			}
		}()
	}
	wg.Wait()
	state := globalCacheTracker.creationWindowState(42, control, time.Now())
	require.Equal(t, 800, state.windowTokens)
	require.LessOrEqual(t, len(state.windowEvents), 128)
}

func BenchmarkCreationWindowPreviewAndRecord(b *testing.B) {
	for _, events := range []int{128} {
		b.Run(fmt.Sprint(events), func(b *testing.B) {
			resetCacheTracker()
			defer resetCacheTracker()
			control := CacheCreationControl{Enabled: true, CreationBudgetWindowSeconds: 300, MaxCreationTokensPerWindow: 1000000}
			now := time.Now()
			state := cacheControlState{windowSeconds: 300, lastUsedAt: now}
			for i := 0; i < events; i++ {
				appendCreationWindow(&state, now.Add(-time.Duration(events-i)*time.Second), 1)
			}
			globalCacheTracker.setControlState(7, state)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				globalCacheTracker.creationWindowState(7, control, time.Now())
				globalCacheTracker.recordSuccess(7, 1, 1)
			}
		})
	}
}

func (t *cacheTracker) setControlState(cacheKey uint64, state cacheControlState) {
	if t == nil || cacheKey == 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.controls == nil {
		t.controls = make(map[uint64]cacheControlState)
	}
	t.controls[cacheKey] = state
}
