package service

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestImportedZeroUsageFallbackKeepsEmptyRepliesFree(t *testing.T) {
	for _, mode := range []string{"keep", "range", "ratio"} {
		cfg := DefaultCacheStrategyConfig(CacheStrategyKindUsageMultiplier)
		side := CacheZeroUsageSidePolicy{Enabled: true, Fallback: mode, MinTokens: 10, MaxTokens: 50, RatioPercent: 0.5}
		cfg.ZeroUsageRepair = &CacheZeroUsageRepairPolicy{Input: side, Output: side}
		require.NoError(t, validateCacheZeroUsageRepair(cfg.ZeroUsageRepair))
		plan := usageMultiplierPlan(cfg, []byte(`{}`), "claude-sonnet-4-6", "anthropic_messages")
		plan.outputEvidence = &usageOutputEvidence{final: true}
		plan.nonStream = true
		u := ClaudeUsage{}
		plan.repairClaudeUsage(&u)
		require.Positive(t, u.InputTokens)
		require.Zero(t, u.OutputTokens)
		require.True(t, u.rawUsage.EmptyResponse)
		require.Zero(t, u.rawUsage.UpstreamTokens.InputTokens)
		plan = usageMultiplierPlan(cfg, []byte(`{}`), "claude-sonnet-4-6", "anthropic_messages")
		plan.outputEvidence = &usageOutputEvidence{final: true}
		plan.outputEvidence.append("Actual reply content")
		u = ClaudeUsage{InputTokens: 100}
		plan.repairClaudeUsage(&u)
		require.Positive(t, u.OutputTokens)
		require.False(t, u.rawUsage.EmptyResponse)
		require.Zero(t, u.rawUsage.UpstreamTokens.OutputTokens)
	}
	for seed := uint64(0); seed < 100; seed++ {
		side := CacheZeroUsageSidePolicy{Enabled: true, Fallback: "range", MinTokens: 10, MaxTokens: 20}
		require.GreaterOrEqual(t, cacheZeroUsageFallback(side, 10000, seed), 10)
		require.LessOrEqual(t, cacheZeroUsageFallback(side, 10000, seed), 20)
		side.Fallback, side.RatioPercent = "ratio", 0.5
		require.Equal(t, 20, cacheZeroUsageFallback(side, 10000, seed))
		require.Equal(t, 10, cacheZeroUsageFallback(side, 1, seed))
	}
}

func TestImportedCacheEntryLifetimeCap(t *testing.T) {
	require.Equal(t, time.Minute, cacheStateTTL(CacheStrategyConfig{EntryTTLSeconds: 60, StateTTLSeconds: 300}, time.Hour))
	require.Equal(t, 5*time.Minute, cacheStateTTL(CacheStrategyConfig{EntryTTLSeconds: 86400, StateTTLSeconds: 300}, time.Hour))
	require.Equal(t, time.Hour, cacheStateTTL(CacheStrategyConfig{}, time.Hour))
}
