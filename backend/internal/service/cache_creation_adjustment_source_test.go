//go:build unit

package service

import (
	"encoding/binary"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestCacheScopeEvictionUsesSourceFingerprintOrderForTiedTimestamps(t *testing.T) {
	now := time.Now()
	entries := make(map[[32]byte]cacheEntry, 201)
	fingerprint := func(n int) [32]byte {
		var fp [32]byte
		binary.BigEndian.PutUint64(fp[24:], uint64(n))
		return fp
	}
	for i := 200; i >= 0; i-- {
		entries[fingerprint(i)] = cacheEntry{tokens: i + 1, lastUsedAt: now, expiresAt: now.Add(time.Hour)}
	}
	// prompt_cache.rs:1008 orders equal last_used_at/expires_at by scope and fingerprint.
	tracker := &cacheTracker{entries: map[uint64]map[[32]byte]cacheEntry{1: entries}}
	tracker.enforceBoundsLocked(1, CacheStrategyConfig{MaxEntriesPerScope: 200})
	require.Len(t, entries, 200)
	require.NotContains(t, entries, fingerprint(0))
	for i := 1; i <= 200; i++ {
		require.Contains(t, entries, fingerprint(i))
	}
}

func TestCacheScopeEvictionOrdersExpiryBeforeFingerprint(t *testing.T) {
	now := time.Now()
	var low, high [32]byte
	high[31] = 255
	entries := map[[32]byte]cacheEntry{
		low:  {lastUsedAt: now, expiresAt: now.Add(time.Hour)},
		high: {lastUsedAt: now, expiresAt: now.Add(time.Minute)},
	}
	tracker := &cacheTracker{entries: map[uint64]map[[32]byte]cacheEntry{1: entries}}
	tracker.enforceBoundsLocked(1, CacheStrategyConfig{MaxEntriesPerScope: 1})
	require.Len(t, entries, 1)
	require.Contains(t, entries, low, "source evicts the earlier expiry before comparing equal-time fingerprints")
	require.NotContains(t, entries, high)
}

func TestFinalCreationAdjustmentReturnsUnusedBudgetToSameEvent(t *testing.T) {
	for _, final := range []int{43644, 0, -500} {
		t.Run(time.Duration(final).String(), func(t *testing.T) {
			now := time.Now()
			const key uint64 = 448098
			before := cacheControlState{
				lastCreationAt: now, lastUsedAt: now, windowStart: now.Add(-time.Minute),
				successfulRequests: 8, successfulSinceCreation: 2, pendingCreationTokens: 12345,
				windowSeconds: 300, windowTokens: 101932,
				windowEvents: []cacheCreationWindowEvent{{at: now.Add(-time.Minute), tokens: 5000}, {at: now, tokens: 96932}},
			}
			tracker := &cacheTracker{controls: map[uint64]cacheControlState{key: before}}
			tracker.adjustFinalCreationLocked(key, 96932, final)
			after := tracker.controls[key]
			// kiro.rs 5b5bfaf4 prompt_cache_creation_control.rs:228-240 uses signed i32 subtraction.
			require.Len(t, after.windowEvents, 2)
			require.Equal(t, 5000, after.windowEvents[0].tokens)
			require.Equal(t, max(final, 0), after.windowEvents[1].tokens)
			require.Equal(t, 5000+max(final, 0), after.windowTokens)
			require.Equal(t, before.windowEvents[1].at, after.windowEvents[1].at)
			require.Equal(t, before.lastCreationAt, after.lastCreationAt)
			require.Equal(t, before.lastUsedAt, after.lastUsedAt)
			require.Equal(t, before.windowStart, after.windowStart)
			require.Equal(t, before.successfulRequests, after.successfulRequests)
			require.Equal(t, before.successfulSinceCreation, after.successfulSinceCreation)
			require.Equal(t, before.pendingCreationTokens, after.pendingCreationTokens)
			require.Equal(t, 96932, before.windowEvents[1].tokens, "adjustment must not mutate a previously returned snapshot")
		})
	}
}

func TestNativeHighCacheHitShapingSelectsStableCreationWindow(t *testing.T) {
	for _, tc := range []struct {
		name   string
		native bool
		hit    bool
		stable bool
	}{
		{name: "native_hit", native: true, hit: true, stable: true},
		{name: "native_without_hit", native: true},
		{name: "external_with_hit", hit: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resetCacheTracker()
			t.Cleanup(resetCacheTracker)
			now := time.Now()
			const key uint64 = 448099
			before := cacheControlState{
				lastCreationAt: now.Add(-time.Minute), lastUsedAt: now, windowSeconds: 300,
				windowTokens: 119500, windowEvents: []cacheCreationWindowEvent{{at: now, tokens: 119500}},
			}
			globalCacheTracker.controls[key] = before
			cfg := CacheStrategyConfig{
				Kind: CacheStrategyKindPrefix, RatioMode: CacheRatioModeUniform, UsageRatio: 1,
				CreationControl: CacheCreationControl{Enabled: true, CreationBudgetWindowSeconds: 300, MaxCreationTokensPerWindow: 120000},
				HitShaping:      CacheHitShapingPolicy{Enabled: tc.hit},
			}
			p := &cacheEmulationPlan{
				cacheKey: key, profile: &cacheProfile{policy: cfg}, usagePolicy: CacheUsagePolicy{Enabled: true},
				nativeLocalHighCache: tc.native, highCacheComputedTotal: 20000,
				highCacheComputed: &cacheEmulationUsage{InputTokens: 10000, CacheCreationInputTokens: 10000, CacheCreation5mInputTokens: 10000},
			}
			// handlers.rs:5039/5067 selects stable_window whenever the local hit policy exists.
			p.refreshHighCacheCreationPreview()
			allowed := p.creationControlDecision.allowed
			if tc.stable {
				require.Zero(t, allowed, "stable total-window jitter leaves no budget when used exceeds every jittered total cap")
			} else {
				require.GreaterOrEqual(t, allowed, 440)
				require.LessOrEqual(t, allowed, 485, "ordinary window mode jitters the remaining 500 tokens")
			}
			require.Equal(t, before.windowTokens, globalCacheTracker.controls[key].windowTokens, "preview is read-only")
			p.nativeFinalWrite = allowed
			p.commitHighCacheCreation()
			after := globalCacheTracker.controls[key]
			require.Equal(t, before.windowTokens+allowed, after.windowTokens)
			if tc.stable {
				require.Len(t, after.windowEvents, 1)
			} else {
				require.Len(t, after.windowEvents, 2)
				require.Equal(t, allowed, after.windowEvents[1].tokens, "commit must choose the same window mode as preview")
			}
		})
	}
}
