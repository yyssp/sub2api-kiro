//go:build unit

package service

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestNativePrefixFinalCostFloorMayExceedSampledInputCap(t *testing.T) {
	p := prepareNativeLocalBasisPlan(t, CacheStrategyKindPrefix, PlatformKiro, 10000, func(cfg *CacheStrategyConfig) {
		cfg.Usage.Input = CacheUsageFieldPolicy{Mode: CacheUsageFieldSampleMax, MaxTokens: 100, MoveDeltaToCacheRead: true}
		cfg.CreationControl = CacheCreationControl{Enabled: true, MaxCreationTokensPerEvent: 1000}
		cfg.HitShaping = CacheHitShapingPolicy{Enabled: true, MinCostRatio: 2, CostFloorTopUpInput: true}
	})
	p.pricing = &ModelPricing{InputPricePerToken: 1, CacheReadPricePerToken: .1, CacheCreationPricePerToken: 1.25}
	raw := ClaudeUsage{InputTokens: 10000, OutputTokens: 20, CacheReadInputTokens: 4000}
	u := raw
	p.projectClaude(&u)
	require.False(t, p.nativeLocalCacheSource, "metadata usage bypasses the local simulation")
	require.False(t, p.creationAllowed(), "metadata with no controlled write does not allow new writes")
	require.Greater(t, u.InputTokens, 100, "source cost-floor top-up runs after input sampling and can exceed its cap")
	require.GreaterOrEqual(t, cacheTokenCost(u, p.pricing), 2*cacheTokenCost(raw, p.pricing))
	require.Zero(t, u.CacheCreationInputTokens)
}

func TestNativePrefixFinalWriteExceedsControlledWriteAndConsumesFinalBudget(t *testing.T) {
	p := prepareNativeLocalBasisPlan(t, CacheStrategyKindPrefix, PlatformKiro, 10000, func(cfg *CacheStrategyConfig) {
		cfg.CreationControl = CacheCreationControl{Enabled: true, MaxCreationTokensPerEvent: 5000,
			CreationBudgetWindowSeconds: 300, MaxCreationTokensPerWindow: 1000000}
		cfg.HitShaping = CacheHitShapingPolicy{Enabled: true, MinCreationRatio: .5}
	})
	u := ClaudeUsage{InputTokens: 15000, OutputTokens: 20}
	p.projectClaude(&u)
	require.Positive(t, p.creationControlDecision.allowed)
	require.Equal(t, 7500, u.CacheCreationInputTokens, "ordinary prefix raises final creation to raw input times its minimum ratio")
	require.Greater(t, u.CacheCreationInputTokens, p.creationControlDecision.allowed)
	require.Equal(t, u.CacheCreationInputTokens, p.nativeFinalWrite, "final write is captured after final limits and TTL projection")
	require.Empty(t, globalCacheTracker.controls, "preview must not spend creation budget")
	p.commit()
	state := globalCacheTracker.controlState(p.controlKey())
	require.Equal(t, u.CacheCreationInputTokens, state.windowTokens, "source records the extra final creation in the successful event's budget")
	require.Len(t, state.windowEvents, 1, "source adjusts the existing successful event instead of recording a second creation event")
	require.Equal(t, u.CacheCreationInputTokens, state.windowEvents[0].tokens)
	require.Equal(t, 1, state.successfulRequests)
	p.commit()
	require.Equal(t, state.windowTokens, globalCacheTracker.controlState(p.controlKey()).windowTokens)
}

func TestNativeBoundedFinalWriteStaysWithinControlledWrite(t *testing.T) {
	p := prepareNativeLocalBasisPlan(t, CacheStrategyKindBounded, PlatformKiro, 10000, func(cfg *CacheStrategyConfig) {
		cfg.CreationControl = CacheCreationControl{Enabled: true, MaxCreationTokensPerEvent: 5000}
		cfg.HitShaping = CacheHitShapingPolicy{Enabled: true, MinCreationRatio: .5}
	})
	u := ClaudeUsage{InputTokens: 15000, OutputTokens: 20}
	p.projectClaude(&u)
	require.Positive(t, p.creationControlDecision.allowed)
	require.Positive(t, u.CacheCreationInputTokens)
	require.LessOrEqual(t, u.CacheCreationInputTokens, p.creationControlDecision.allowed, "bounded final enforcement retains the controller's event limit")
}

func TestNativeMetadataControlledWriteSetsCreationPermissionAndBoundedCap(t *testing.T) {
	for _, kind := range []string{CacheStrategyKindPrefix, CacheStrategyKindBounded} {
		for _, write := range []int{0, 1000} {
			t.Run(kind+map[bool]string{false: "/read_only", true: "/with_write"}[write > 0], func(t *testing.T) {
				p := prepareNativeLocalBasisPlan(t, kind, PlatformKiro, 10000, func(cfg *CacheStrategyConfig) {
					cfg.CreationControl = CacheCreationControl{Enabled: true, MaxCreationTokensPerEvent: 10000}
					cfg.HitShaping = CacheHitShapingPolicy{Enabled: true, MinCreationRatio: .8}
				})
				u := ClaudeUsage{InputTokens: 6000, OutputTokens: 20, CacheReadInputTokens: 8000,
					CacheCreationInputTokens: write, CacheCreation5mTokens: write}
				p.projectClaude(&u)
				require.False(t, p.nativeLocalCacheSource)
				require.Equal(t, write, p.nativeControlledWrite)
				require.Equal(t, write > 0, p.creationAllowed(), "source permission uses controlled metadata write even when no local controller decision ran")
				if write == 0 {
					require.Zero(t, u.CacheCreationInputTokens)
				} else if kind == CacheStrategyKindBounded {
					require.LessOrEqual(t, u.CacheCreationInputTokens, write, "metadata still supplies bounded max_creation_event_tokens")
				} else {
					require.Greater(t, u.CacheCreationInputTokens, write)
				}
				p.commit()
				require.Empty(t, globalCacheTracker.controls, "upstream metadata does not commit local creation control")
			})
		}
	}
}

func TestNativeFinalCreationAdjustmentRequiresPositiveControlledWrite(t *testing.T) {
	p := prepareNativeLocalBasisPlan(t, CacheStrategyKindPrefix, PlatformKiro, 10000, func(cfg *CacheStrategyConfig) {
		cfg.CreationControl = CacheCreationControl{Enabled: true, MinCreationIntervalSeconds: 300,
			CreationBudgetWindowSeconds: 300, MaxCreationTokensPerWindow: 1000000}
		cfg.HitShaping = CacheHitShapingPolicy{Enabled: true}
	})
	now := time.Now()
	before := cacheControlState{lastCreationAt: now, lastUsedAt: now, successfulRequests: 1,
		windowSeconds: 300, windowTokens: 2000, windowEvents: []cacheCreationWindowEvent{{at: now, tokens: 2000}}}
	globalCacheTracker.controls[p.controlKey()] = before
	p.nativeFinalWrite = 5000
	p.commitHighCacheCreation()
	after := globalCacheTracker.controlState(p.controlKey())
	require.Equal(t, 2000, after.windowTokens, "source record_final_creation_adjustment returns when controlled_creation is zero")
	require.Equal(t, before.lastCreationAt, after.lastCreationAt)
	require.Equal(t, 1, after.successfulSinceCreation)
}

func TestNativeStableFinalOutputCapUsesTotalAfterCacheCaps(t *testing.T) {
	cfg := smallPayloadCacheConfig(CacheStrategyKindStableSegment)
	policy := CacheUsagePolicy{Enabled: true, FinalCacheReadMaxTokens: 1000, FinalCacheCreationMaxTokens: 1000,
		FinalOutputGuardEnabled: boolPtr(true), FinalOutputMaxTokens: 1000,
		FinalOutputJitterMinTokens: 100, FinalOutputJitterMaxTokens: 200}
	p := &cacheEmulationPlan{nativeLocalSplitCache: true, profile: &cacheProfile{policy: cfg}, usagePolicy: policy}
	u := ClaudeUsage{InputTokens: 500, OutputTokens: 2000, CacheReadInputTokens: 5000,
		CacheCreationInputTokens: 6000, CacheCreation5mTokens: 6000}
	clipped := u
	applySourceCacheGuards(&clipped, policy, 11500, p.usageSeed())
	total := clipped.InputTokens + clipped.CacheReadInputTokens + clipped.CacheCreationInputTokens
	want := sourceFinalCap(u.OutputTokens, policy.FinalOutputMaxTokens, policy.FinalOutputJitterMinTokens,
		policy.FinalOutputJitterMaxTokens, policy, clipped, total, p.usageSeed(), 0xb31a126953f09d41)
	stale := sourceFinalCap(u.OutputTokens, policy.FinalOutputMaxTokens, policy.FinalOutputJitterMinTokens,
		policy.FinalOutputJitterMaxTokens, policy, clipped, 11500, p.usageSeed(), 0xb31a126953f09d41)
	require.NotEqual(t, stale, want, "the fixture must distinguish source's post-cache total from the stale input total")
	p.enforceNativeLocalUsageLimits(&u, ClaudeUsage{OutputTokens: 20})
	require.Equal(t, want, u.OutputTokens)
	require.Equal(t, 1000, u.CacheReadInputTokens)
	require.Equal(t, 1000, u.CacheCreationInputTokens)
}
