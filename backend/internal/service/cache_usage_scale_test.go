package service

import (
	"context"
	"math"
	"testing"

	"github.com/stretchr/testify/require"
)

func scaleTestPlan(t *testing.T, protocol string) *cacheEmulationPlan {
	t.Helper()
	cfg, err := ParseCacheStrategyConfig(map[string]any{"kind": CacheStrategyKindUsageScale, "protocol": protocol})
	require.NoError(t, err)
	return usageMultiplierPlan(cfg, []byte(`{"stream":true}`), "model-alias", protocol)
}

func TestCacheUsageScaleConditionsAndCaps(t *testing.T) {
	cases := []struct {
		condition string
		value     int
		expected  int
	}{
		{"always", 100, 150}, {"gt", 100, 100}, {"gt", 101, 152}, {"gte", 100, 150}, {"lt", 99, 149}, {"lt", 100, 100}, {"lte", 100, 150}, {"eq", 100, 150}, {"eq", 99, 99}, {"neq", 100, 100}, {"neq", 101, 152}, {"between", 100, 150}, {"between", 200, 300}, {"between", 201, 201},
	}
	for _, tc := range cases {
		t.Run(tc.condition, func(t *testing.T) {
			require.Equal(t, tc.expected, scaleRawUsageField(tc.value, CacheUsageScaleRule{Condition: tc.condition, ThresholdTokens: 100, UpperTokens: 200, Multiplier: 1.5, MaxTokens: 1000}))
		})
	}
	require.Equal(t, 80, scaleRawUsageField(100, CacheUsageScaleRule{Condition: "gt", ThresholdTokens: 100, Multiplier: 10, MaxTokens: 80}))
	require.Zero(t, scaleRawUsageField(100, CacheUsageScaleRule{Condition: "always", Multiplier: 0, MaxTokens: 1000}))
	require.Zero(t, scaleRawUsageField(100, CacheUsageScaleRule{Condition: "always", Multiplier: 1, MaxTokens: 0}))
}

func TestCacheUsageScaleStrictRawZeroAndIndependentFields(t *testing.T) {
	for _, protocol := range []string{PlatformAnthropic, PlatformGemini} {
		p := scaleTestPlan(t, protocol)
		p.profile.runtimeInputTokens = 99999
		p.outputEvidence = &usageOutputEvidence{content: true, final: true, snapshot: "a real response that must never be estimated"}
		p.profile.policy.Compensation = &CacheCompensationPolicy{Enabled: true, CacheReadMultiplier: 3, CacheCreationMultiplier: 3, OutputMultiplier: 3, CostFloorEnabled: true}
		p.profile.policy.Limits = CacheStrategyLimits{MaxInputTokens: 1, MaxOutputTokens: 1}
		p.profile.policy.UsageScale.Input = CacheUsageScaleRule{Condition: "always", Multiplier: .5, MaxTokens: 1000}
		p.profile.policy.UsageScale.Output = CacheUsageScaleRule{Condition: "always", Multiplier: 0, MaxTokens: 1000}
		p.profile.policy.UsageScale.CacheRead = CacheUsageScaleRule{Condition: "gt", ThresholdTokens: 100, Multiplier: 2, MaxTokens: 250}
		p.profile.policy.UsageScale.CacheCreation = CacheUsageScaleRule{Condition: "lt", ThresholdTokens: 500, Multiplier: .5, MaxTokens: 1000}
		u := ClaudeUsage{InputTokens: 1000, OutputTokens: 100, CacheReadInputTokens: 200, CacheCreationInputTokens: 100, CacheCreation5mTokens: 60, CacheCreation1hTokens: 40}
		if protocol == PlatformGemini {
			u.CacheCreationInputTokens, u.CacheCreation5mTokens, u.CacheCreation1hTokens = 0, 0, 0
		}
		if protocol == PlatformGemini {
			u = projectGeminiCacheUsage(p, u)
		} else {
			p.projectClaude(&u)
		}
		require.Equal(t, 500, u.InputTokens)
		require.Zero(t, u.OutputTokens)
		require.Equal(t, 250, u.CacheReadInputTokens)
		if protocol == PlatformAnthropic {
			require.Equal(t, 50, u.CacheCreationInputTokens)
			require.Equal(t, 30, u.CacheCreation5mTokens)
			require.Equal(t, 20, u.CacheCreation1hTokens)
		}
		before := u
		if protocol == PlatformGemini {
			u = projectGeminiCacheUsage(p, u)
		} else {
			p.projectClaude(&u)
		}
		require.Equal(t, before, u, "reprojection must use upstream snapshot")
		zero := ClaudeUsage{}
		if protocol == PlatformGemini {
			zero = projectGeminiCacheUsage(p, zero)
		} else {
			p.projectClaude(&zero)
		}
		require.Zero(t, zero.InputTokens)
		require.Zero(t, zero.OutputTokens)
		require.Zero(t, zero.CacheReadInputTokens)
		require.Zero(t, zero.CacheCreationInputTokens)
	}
}

func TestCacheUsageScaleOpenAIRepeatedProjectionAndTTL(t *testing.T) {
	p := scaleTestPlan(t, PlatformAnthropic)
	p.profile.policy.UsageScale.Input.Multiplier = .5
	p.profile.policy.UsageScale.CacheRead.Multiplier = 2
	p.profile.policy.UsageScale.CacheCreation.Multiplier = .5
	u := OpenAIUsage{InputTokens: 10000, CacheReadInputTokens: 4000, CacheCreationInputTokens: 2000, CacheCreation5mTokens: 1200, CacheCreation1hTokens: 800, OutputTokens: 10}
	p.projectOpenAI(&u)
	require.Equal(t, 11000, u.InputTokens)
	require.Equal(t, 8000, u.CacheReadInputTokens)
	require.Equal(t, 1000, u.CacheCreationInputTokens)
	require.Equal(t, 600, u.CacheCreation5mTokens)
	require.Equal(t, 400, u.CacheCreation1hTokens)
	require.Zero(t, u.CacheCreation30mInputTokens)
	require.Zero(t, u.CacheCreation12hInputTokens)
	before := u
	p.projectOpenAI(&u)
	require.Equal(t, before, u)
}

func TestCacheUsageScaleNoTrackerAndProtocolIsolation(t *testing.T) {
	resetCacheTracker()
	t.Cleanup(resetCacheTracker)
	for _, protocol := range []string{PlatformAnthropic, PlatformGemini} {
		id := int64(915002)
		cfg := DefaultCacheStrategyConfigForProtocol(CacheStrategyKindUsageScale, protocol)
		cfg.CacheSystem, cfg.CacheHistory, cfg.CacheTools = false, false, false
		cfg.AllowDerivedSession = false
		cfg.Usage.StrictCacheEligibilityStream = true
		GlobalCacheStrategyRegistry().Put(&CacheStrategy{ID: id, Enabled: true, Config: cfg})
		group := &Group{ID: id, Platform: protocol, CacheStrategyID: &id}
		wire := "anthropic_messages"
		if protocol == PlatformGemini {
			wire = "gemini_generate_content"
		}
		p := cachePlanForProtocol(context.Background(), nil, group, []byte(`{}`), "alias", wire, 9999)
		require.NotNil(t, p)
		require.Zero(t, p.cacheKey)
		require.Nil(t, p.result())
		p.commit()
		require.Empty(t, globalCacheTracker.entries)
		require.Empty(t, globalCacheTracker.controls)
		GlobalCacheStrategyRegistry().Delete(id)
	}
}

func TestCacheUsageScaleValidation(t *testing.T) {
	for _, rule := range []CacheUsageScaleRule{{Condition: "bad", Multiplier: 1, MaxTokens: 100}, {Condition: "always", Multiplier: math.NaN(), MaxTokens: 100}, {Condition: "always", Multiplier: 1, MaxTokens: -1}, {Condition: "between", ThresholdTokens: 100, UpperTokens: 99, Multiplier: 1, MaxTokens: 100}} {
		cfg := DefaultCacheStrategyConfig(CacheStrategyKindUsageScale)
		cfg.UsageScale.Output = rule
		_, err := NormalizeCacheStrategyConfig(cfg)
		require.Error(t, err)
	}
}

func TestCacheUsageScaleRegistryIsolation(t *testing.T) {
	r := NewCacheStrategyRegistry()
	cfg := DefaultCacheStrategyConfig(CacheStrategyKindUsageScale)
	r.Put(&CacheStrategy{ID: 1, Config: cfg})
	cfg.UsageScale.Input.Multiplier = 9
	first := r.Get(1)
	require.Equal(t, float64(1), first.Config.UsageScale.Input.Multiplier)
	first.Config.UsageScale.Input.Multiplier = 7
	require.Equal(t, float64(1), r.Get(1).Config.UsageScale.Input.Multiplier)
}

func TestCacheUsageScaleOpenAIImageSubBuckets(t *testing.T) {
	p := scaleTestPlan(t, PlatformAnthropic)
	u := OpenAIUsage{InputTokens: 1000, CacheReadInputTokens: 400, ImageInputTokens: 100, ImageCacheReadTokens: 40, OutputTokens: 100, ImageOutputTokens: 20}
	p.projectOpenAI(&u)
	require.Equal(t, 100, u.ImageInputTokens)
	require.Equal(t, 40, u.ImageCacheReadTokens)
	p.profile.policy.UsageScale.Input.Multiplier = .5
	p.profile.policy.UsageScale.CacheRead.Multiplier = 2
	p.profile.policy.UsageScale.Output.Multiplier = .5
	p.projectOpenAI(&u)
	require.Equal(t, 110, u.ImageInputTokens)
	require.Equal(t, 80, u.ImageCacheReadTokens)
	require.Equal(t, 10, u.ImageOutputTokens)
}
