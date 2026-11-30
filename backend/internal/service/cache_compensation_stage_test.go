package service

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestK1CompensationKeepsSimulationAndPlusCapsInTheirStage(t *testing.T) {
	for _, kind := range []string{CacheStrategyKindPrefix, CacheStrategyKindToolPlus} {
		t.Run(kind, func(t *testing.T) {
			cfg := DefaultCacheStrategyConfig(kind)
			cfg.MaxSimulatedInputTokens = 10000
			cfg.ReportedInputMaxTokens = 10000
			cfg.Usage = isolatedUsagePolicy()
			cfg.Usage.FinalCacheReadMaxTokens = 0
			cfg.Usage.FinalCacheCreationMaxTokens = 0
			cfg.ToolPlus.Shaping.CacheRead.MaxTokens = 10000
			cfg.ToolPlus.Shaping.CacheCreation.MaxTokens = 10000
			cfg.Compensation = &CacheCompensationPolicy{Enabled: true, CacheReadMultiplier: 1.5, CacheCreationMultiplier: 1.5, OutputMultiplier: 1}
			p := &cacheEmulationPlan{profile: &cacheProfile{model: "claude-sonnet-5-5", policy: cfg}, usagePolicy: cfg.Usage}
			raw := ClaudeUsage{InputTokens: 100, OutputTokens: 100, CacheReadInputTokens: 10000, CacheCreationInputTokens: 10000, CacheCreation5mTokens: 10000}
			u := raw
			p.applyCompensation(&u, raw)
			p.enforceUsageLimits(&u, raw)
			require.Equal(t, 15000, u.CacheReadInputTokens)
			require.Equal(t, 15000, u.CacheCreationInputTokens)
			p.profile.policy.Limits.MaxInputTokens = 20000
			p.enforceUsageLimits(&u, raw)
			require.LessOrEqual(t, u.InputTokens+u.CacheReadInputTokens+u.CacheCreationInputTokens, 20000)
		})
	}
}

func TestK1FrequencyGateDoesNotEraseOrdinaryFloorRepair(t *testing.T) {
	for _, kind := range []string{CacheStrategyKindPrefix, CacheStrategyKindBounded} {
		cfg := DefaultCacheStrategyConfig(kind)
		cfg.Usage = isolatedUsagePolicy()
		cfg.CreationControl.Enabled = true
		p := &cacheEmulationPlan{profile: &cacheProfile{model: "claude-sonnet-5-5", policy: cfg}, usagePolicy: cfg.Usage, creationControlDecision: cacheCreationControlDecision{enabled: true, allowed: 0}}
		u := ClaudeUsage{InputTokens: 100, OutputTokens: 100, CacheReadInputTokens: 10000, CacheCreationInputTokens: 50000, CacheCreation5mTokens: 50000}
		p.enforceUsageLimits(&u, u)
		if kind == CacheStrategyKindBounded {
			require.Zero(t, u.CacheCreationInputTokens)
		} else {
			require.Equal(t, 50000, u.CacheCreationInputTokens)
		}
	}
}

func TestFinalGuardUsesEffectiveJitteredCeiling(t *testing.T) {
	for seed := uint64(0); seed < 64; seed++ {
		ceiling := applyFinalCapWithJitter(1001, 1000, 100, 200, seed)
		require.Equal(t, ceiling, applyFinalCapWithJitter(999, 1000, 100, 200, seed))
		require.Equal(t, 700, applyFinalCapWithJitter(700, 1000, 100, 200, seed))
	}
}
