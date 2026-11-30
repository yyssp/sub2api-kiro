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

func TestK1UncachedRequestProjectionDoesNotRestoreUpstreamCache(t *testing.T) {
	cfg := DefaultCacheStrategyConfig(CacheStrategyKindPrefix)
	cfg.CacheSystem, cfg.CacheTools, cfg.CacheHistory, cfg.CacheToolResults, cfg.CacheCurrentUserStablePrefix = false, false, false, false, false
	cfg.HitShaping.Enabled = false
	cfg.Usage = isolatedUsagePolicy()
	cfg.Usage.PreserveUpstreamCacheUsage = false
	cfg.PreserveUpstreamCacheUsage = false
	cfg.Usage.CacheRead.Mode = CacheUsageFieldRaw
	cfg.Usage.CacheCreation.Mode = CacheUsageFieldRaw
	cfg.Compensation = &CacheCompensationPolicy{Enabled: true, CacheReadMultiplier: 1.5, CacheCreationMultiplier: 1.5, OutputMultiplier: 1, CostFloorEnabled: true, CostFloorMarginPercent: 20}
	_, err := NormalizeCacheStrategyConfig(cfg)
	require.NoError(t, err, "uncached request projection must also be accepted by the admin API")
	p := &cacheEmulationPlan{profile: &cacheProfile{model: "claude-sonnet-5-5", policy: cfg, runtimeInputTokens: 12000}, usagePolicy: cfg.Usage, compensationPricing: &ModelPricing{InputPricePerToken: 2e-6, OutputPricePerToken: 10e-6, CacheReadPricePerToken: .1e-6, CacheCreationPricePerToken: 2.5e-6}}
	raw := ClaudeUsage{InputTokens: 1, OutputTokens: 100, CacheReadInputTokens: 20000, CacheCreationInputTokens: 5000, CacheCreation5mTokens: 5000}
	u := raw
	p.projectClaude(&u)
	require.Equal(t, 12000, u.InputTokens)
	require.Equal(t, 100, u.OutputTokens)
	require.Zero(t, u.CacheReadInputTokens)
	require.Zero(t, u.CacheCreationInputTokens)
	require.Equal(t, 20000, u.rawUsage.UpstreamTokens.CacheReadTokens)
	require.Equal(t, 5000, u.rawUsage.UpstreamTokens.CacheCreationTokens)
	raw = ClaudeUsage{InputTokens: 1, OutputTokens: 100}
	u = raw
	p.projectClaude(&u)
	require.GreaterOrEqual(t, p.compensationCost(u)+1e-10, (12000*2e-6+100*10e-6)*1.2)
	require.Zero(t, u.CacheReadInputTokens)
	require.Zero(t, u.CacheCreationInputTokens)
}

func TestK1PlusStagesKeepTTLRatioAndRequestCostBasis(t *testing.T) {
	cfg := DefaultCacheStrategyConfig(CacheStrategyKindToolPlus)
	cfg.CreationControl.Enabled = false
	cfg.ToolPlus.Shaping = CacheShapingProfile{
		Input: CacheFieldShaping{Multiplier: 1}, Output: CacheFieldShaping{Multiplier: 1},
		CacheRead: CacheFieldShaping{Multiplier: 1}, CacheCreation: CacheFieldShaping{Multiplier: 4},
	}
	p := &cacheEmulationPlan{profile: &cacheProfile{model: "claude-sonnet-5-5", policy: cfg, runtimeInputTokens: 10000}, usagePolicy: cfg.Usage,
		usage: &cacheEmulationUsage{InputTokens: 100, CacheReadInputTokens: 200, CacheCreationInputTokens: 1000, CacheCreation5mInputTokens: 600, CacheCreation1hInputTokens: 400}}
	p.preparePlus()
	require.Equal(t, 4000, p.usage.CacheCreationInputTokens)
	require.Equal(t, 2400, p.usage.CacheCreation5mInputTokens)
	require.Equal(t, 1600, p.usage.CacheCreation1hInputTokens)
	p.profile.policy.ToolPlus.Shaping.CacheCreation.MaxTokens = 500
	p.profile.policy.ToolPlus.Shaping.MinCostRatio = 1.2
	p.compensationPricing = &ModelPricing{InputPricePerToken: 2e-6, OutputPricePerToken: 10e-6, CacheReadPricePerToken: .1e-6, CacheCreationPricePerToken: 2.5e-6, CacheCreation5mPrice: 2.5e-6, CacheCreation1hPrice: 4e-6, SupportsCacheBreakdown: true}
	raw := ClaudeUsage{InputTokens: 1, OutputTokens: 100, CacheReadInputTokens: 20000, CacheCreationInputTokens: 5000, CacheCreation1hTokens: 5000}
	u := ClaudeUsage{InputTokens: p.usage.InputTokens, OutputTokens: 100, CacheReadInputTokens: p.usage.CacheReadInputTokens, CacheCreationInputTokens: p.usage.CacheCreationInputTokens, CacheCreation5mTokens: p.usage.CacheCreation5mInputTokens, CacheCreation1hTokens: p.usage.CacheCreation1hInputTokens}
	p.shapePlus(&u, raw)
	require.Equal(t, 500, u.CacheCreationInputTokens)
	require.Equal(t, 300, u.CacheCreation5mTokens)
	require.Equal(t, 200, u.CacheCreation1hTokens)
	basis := ClaudeUsage{InputTokens: 10000, OutputTokens: 100}
	require.GreaterOrEqual(t, cacheTokenCost(u, p.compensationPricing)+1e-10, cacheTokenCost(basis, p.compensationPricing)*1.2)
	require.Less(t, cacheTokenCost(u, p.compensationPricing), cacheTokenCost(raw, p.compensationPricing)*1.2)
}
