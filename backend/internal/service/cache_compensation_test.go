package service

import (
	"encoding/json"
	"github.com/stretchr/testify/require"
	"math"
	"os"
	"testing"
)

func compensationTestPlan(protocol string) *cacheEmulationPlan {
	cfg := DefaultCacheStrategyConfigForProtocol(CacheStrategyKindUsageMultiplier, protocol)
	cfg.Compensation = &CacheCompensationPolicy{Enabled: true, CacheReadMultiplier: 1.5, CacheCreationMultiplier: 1.5, OutputThresholdTokens: 2000, OutputMultiplier: 1.7}
	p := usageMultiplierPlan(cfg, []byte(`{"stream":true}`), "claude-sonnet-4-6", "anthropic_messages")
	p.pricing = &ModelPricing{InputPricePerToken: 3e-6, OutputPricePerToken: 15e-6, CacheReadPricePerToken: .3e-6, CacheCreationPricePerToken: 3.75e-6}
	return p
}

func TestK1CompensationThresholdsTTLAndScopes(t *testing.T) {
	for _, protocol := range []string{PlatformAnthropic, PlatformGemini} {
		for _, out := range []int{0, 1, 1999, 2000, 2001} {
			p := compensationTestPlan(protocol)
			u := ClaudeUsage{InputTokens: 10000, OutputTokens: out, CacheReadInputTokens: 10001, CacheCreationInputTokens: 2001, CacheCreation5mTokens: 1000, CacheCreation1hTokens: 1001}
			p.repairClaudeUsage(&u)
			raw := u
			p.applyCompensation(&u, raw)
			if out == 0 {
				require.Equal(t, raw.billingUsageTokens(), u.billingUsageTokens())
				continue
			}
			require.Equal(t, 15002, u.CacheReadInputTokens)
			if protocol == PlatformAnthropic {
				require.Equal(t, 3002, u.CacheCreationInputTokens)
				require.Equal(t, u.CacheCreationInputTokens, u.CacheCreation5mTokens+u.CacheCreation1hTokens)
			}
			expected := out
			if out >= 2000 {
				expected = int(math.Ceil(float64(out) * 1.7))
			}
			require.Equal(t, expected, u.OutputTokens)
			require.Equal(t, raw.billingUsageTokens(), u.rawUsage.Tokens)
		}
	}
	p := compensationTestPlan(PlatformAnthropic)
	p.profile.policy.Compensation.ApplyTo = "non_stream"
	u := ClaudeUsage{InputTokens: 100, OutputTokens: 2000, CacheReadInputTokens: 100}
	raw := u
	p.applyCompensation(&u, raw)
	require.Equal(t, raw, u)
	p.nonStream = true
	p.applyCompensation(&u, raw)
	require.Equal(t, 3400, u.OutputTokens)
}

func TestK1CompensationFloorAndLimits(t *testing.T) {
	p := compensationTestPlan(PlatformAnthropic)
	p.profile.policy.Compensation.CostFloorEnabled = true
	p.profile.policy.Compensation.CostFloorMarginPercent = 20
	raw := ClaudeUsage{InputTokens: 10000, OutputTokens: 100}
	raw.captureRawUsage()
	u := raw
	u.InputTokens = 1000
	p.applyCompensation(&u, raw)
	require.GreaterOrEqual(t, p.compensationCost(u)+1e-10, p.compensationCost(raw)*1.2)
	p.profile.policy.Limits.MaxInputTokens = 2000
	u = raw
	u.InputTokens = 1000
	p.applyCompensation(&u, raw)
	require.LessOrEqual(t, u.InputTokens, 2000)
	require.Less(t, cacheTokenCost(u, p.pricing), cacheTokenCost(raw, p.pricing)*1.2, "final caps win over a floor")
	raw.OutputTokens = 0
	raw.rawUsage.EmptyResponse = true
	u = raw
	u.InputTokens = 1
	p.applyCompensation(&u, raw)
	require.Equal(t, 1, u.InputTokens)
	require.Zero(t, u.OutputTokens)
}

func TestK1CompensationValidation(t *testing.T) {
	for _, v := range []float64{-1, math.NaN(), math.Inf(1), 3.01} {
		p := compensationTestPlan(PlatformAnthropic).profile.policy.Compensation
		p.OutputMultiplier = v
		require.Error(t, validateCacheCompensation(p))
	}
	require.NoError(t, validateCacheCompensation(nil))
}

func TestK1CompensationMissingFieldsPreserveIdentity(t *testing.T) {
	var cfg CacheStrategyConfig
	require.NoError(t, json.Unmarshal([]byte(`{"compensation":{"enabled":true}}`), &cfg))
	require.Equal(t, 1.0, cfg.Compensation.CacheReadMultiplier)
	require.Equal(t, 1.0, cfg.Compensation.CacheCreationMultiplier)
	require.Equal(t, 1.0, cfg.Compensation.OutputMultiplier)
	require.NoError(t, json.Unmarshal([]byte(`{"compensation":{"enabled":true,"output_multiplier":0}}`), &cfg))
	require.Zero(t, cfg.Compensation.OutputMultiplier)
}

func TestK1CompensationMatchesOriginalRustGolden(t *testing.T) {
	data, err := os.ReadFile("testdata/k1-compensation-golden.json")
	require.NoError(t, err)
	var cases []struct{ Percent, N, Read, Write, Five, Hour, Output int }
	require.NoError(t, json.Unmarshal(data, &cases))
	require.Len(t, cases, 120)
	for _, tc := range cases {
		factor := 1 + float64(tc.Percent)/100
		require.Equal(t, tc.Read, compensationScale(tc.N, factor), "percent=%d n=%d", tc.Percent, tc.N)
		five, hour := scaleCacheCreationTTLToTotal(tc.N/2, tc.N-tc.N/2, tc.Write)
		require.Equal(t, tc.Five, five)
		require.Equal(t, tc.Hour, hour)
		out := tc.N
		if out >= 2000 {
			out = compensationScale(out, factor)
		}
		require.Equal(t, tc.Output, out)
	}
}

func TestK1CompensationPreservesExplicitGeminiCache(t *testing.T) {
	p := compensationTestPlan(PlatformGemini)
	p.profile.rawBody = []byte(`{"cachedContent":"cachedContents/owned"}`)
	p.usagePolicy.FinalCacheReadMaxTokens = 100
	raw := ClaudeUsage{InputTokens: 1000, OutputTokens: 2000, CacheReadInputTokens: 2000}
	raw.captureRawUsage()
	u := raw
	p.applyCompensation(&u, raw)
	require.Equal(t, 2000, u.CacheReadInputTokens)
	require.Equal(t, 3400, u.OutputTokens)
	require.Zero(t, u.CacheCreationInputTokens)
}
