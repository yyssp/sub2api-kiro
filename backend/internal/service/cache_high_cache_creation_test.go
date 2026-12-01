//go:build unit

package service

import (
	"context"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

func prepareInterleavedHighCachePlans(t *testing.T, kind string, control CacheCreationControl) (*cacheEmulationPlan, *cacheEmulationPlan) {
	t.Helper()
	resetCacheTracker()
	t.Cleanup(resetCacheTracker)
	id := int64(900431)
	cfg := smallPayloadCacheConfig(kind)
	cfg.TokenScale = 1
	cfg.MinCacheableTokens = 1
	cfg.AllowDerivedSession = true
	cfg.Usage = CacheUsagePolicy{Enabled: true, Input: CacheUsageFieldPolicy{Mode: CacheUsageFieldPreserve}, Output: CacheUsageFieldPolicy{Mode: CacheUsageFieldPreserve}, CacheRead: CacheUsageFieldPolicy{Mode: CacheUsageFieldPreserve}, CacheCreation: CacheUsageFieldPolicy{Mode: CacheUsageFieldPreserve}, FinalOutputGuardEnabled: boolPtr(false)}
	cfg.CreationControl = control
	cfg.HitShaping = CacheHitShapingPolicy{}
	cfg.ColdRequestGuard = false
	cfg.Compensation = nil
	GlobalCacheStrategyRegistry().Put(&CacheStrategy{ID: id, Enabled: true, Revision: 1, Config: cfg})
	t.Cleanup(func() { GlobalCacheStrategyRegistry().Delete(id) })
	group := &Group{ID: id, Platform: PlatformAnthropic, CacheStrategyID: &id}
	account := &Account{ID: id + 1, Platform: PlatformAnthropic}
	svc := &GatewayService{}
	body := cacheRequestBody("projection-time-creation", false)
	first := svc.prepareCacheEmulationUsage(context.Background(), account, group, body, "claude-sonnet-4-6", 10000)
	second := svc.prepareCacheEmulationUsage(context.Background(), account, group, body, "claude-sonnet-4-6", 10000)
	require.NotNil(t, first)
	require.NotNil(t, second)
	require.NotNil(t, first.highCacheComputed)
	require.NotNil(t, second.highCacheComputed)
	require.Equal(t, first.cacheKey, second.cacheKey)
	require.Positive(t, first.creationControlDecision.allowed)
	require.Positive(t, second.creationControlDecision.allowed)
	return first, second
}

// Both requests start before either completes. k1 previews at projection, not prepare.
func TestHighCacheCreationPreviewUsesCompletionState(t *testing.T) {
	for _, kind := range []string{CacheStrategyKindPrefix, CacheStrategyKindBounded} {
		t.Run(kind, func(t *testing.T) {
			first, slow := prepareInterleavedHighCachePlans(t, kind, CacheCreationControl{Enabled: true, MinCreationIntervalSeconds: 300})
			u := ClaudeUsage{InputTokens: 10000, OutputTokens: 20}
			first.projectClaude(&u)
			require.Positive(t, first.creationControlDecision.allowed)
			first.commit()
			before := globalCacheTracker.controlState(first.controlKey())

			for frame := 0; frame < 3; frame++ {
				u = ClaudeUsage{InputTokens: 10000, OutputTokens: 20}
				slow.projectClaude(&u)
				require.Zero(t, slow.creationControlDecision.allowed)
				require.Zero(t, slow.result().CacheCreationInputTokens)
				require.Equal(t, slow.highCacheComputedTotal, slow.result().InputTokens+slow.result().CacheReadInputTokens)
				require.Equal(t, before.successfulRequests, globalCacheTracker.controlState(first.controlKey()).successfulRequests, "SSE previews must not consume requests or window budget")
			}
			slow.commit()
			slow.commit()
			after := globalCacheTracker.controlState(first.controlKey())
			require.Equal(t, before.successfulRequests+1, after.successfulRequests)
			require.Equal(t, 1, after.successfulSinceCreation)
		})
	}
}

func TestHighCacheCommitReevaluatesPreparedCandidateAtomically(t *testing.T) {
	first, second := prepareInterleavedHighCachePlans(t, CacheStrategyKindPrefix, CacheCreationControl{Enabled: true, MinCreationIntervalSeconds: 300, CreationBudgetWindowSeconds: 300, MaxCreationTokensPerWindow: 100000})
	var wg sync.WaitGroup
	for _, plan := range []*cacheEmulationPlan{first, second} {
		wg.Add(1)
		go func(p *cacheEmulationPlan) { defer wg.Done(); p.commit() }(plan)
	}
	wg.Wait()
	state := globalCacheTracker.controlState(first.controlKey())
	require.Equal(t, 2, state.successfulRequests)
	require.Len(t, state.windowEvents, 1, "completion must re-preview and record under one lock")
	require.Equal(t, first.highCacheComputed.CacheCreationInputTokens, state.windowTokens)
	require.Equal(t, 1, state.successfulSinceCreation)
}

func TestHighCacheWindowPreviewAndOpenAIUseLatestCompletion(t *testing.T) {
	first, slow := prepareInterleavedHighCachePlans(t, CacheStrategyKindPrefix, CacheCreationControl{Enabled: true, CreationBudgetWindowSeconds: 300, MaxCreationTokensPerWindow: 10000})
	initial := slow.creationControlDecision.allowed
	first.commit()
	used := globalCacheTracker.controlState(first.controlKey()).windowTokens
	require.Positive(t, used)
	for frame := 0; frame < 2; frame++ {
		u := OpenAIUsage{InputTokens: 10000, OutputTokens: 20}
		slow.projectOpenAI(&u)
		require.Less(t, slow.creationControlDecision.allowed, initial)
		require.LessOrEqual(t, slow.creationControlDecision.allowed, 10000-used)
		require.Equal(t, used, globalCacheTracker.controlState(first.controlKey()).windowTokens)
		require.Equal(t, slow.highCacheComputedTotal, slow.result().InputTokens+slow.result().CacheReadInputTokens+slow.result().CacheCreationInputTokens)
	}
	slow.commit()
	require.LessOrEqual(t, globalCacheTracker.controlState(first.controlKey()).windowTokens, 10000)
}

func TestHighCachePrepareAndUncommittedPreviewsDoNotAllocateControllerState(t *testing.T) {
	for _, kind := range []string{CacheStrategyKindPrefix, CacheStrategyKindBounded} {
		t.Run(kind, func(t *testing.T) {
			first, slow := prepareInterleavedHighCachePlans(t, kind, CacheCreationControl{Enabled: true, MinCreationIntervalSeconds: 300, ExpireAfterIdleSeconds: 3600})
			require.Empty(t, globalCacheTracker.controls, "prepare cannot allocate successful controller state")
			for frame := 0; frame < 5; frame++ {
				usage := ClaudeUsage{InputTokens: 10000, OutputTokens: 20}
				first.projectClaude(&usage)
				slow.refreshHighCacheCreationPreview()
				require.Empty(t, globalCacheTracker.controls, "failed or abandoned attempts leave no controller state")
			}
		})
	}
}
