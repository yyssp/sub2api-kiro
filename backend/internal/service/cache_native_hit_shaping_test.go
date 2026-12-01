//go:build unit

package service

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

type nativeHitGoldenUsage struct {
	Input, Output, Read, Write, Five, Hour int
}

func (u nativeHitGoldenUsage) claude() ClaudeUsage {
	return ClaudeUsage{InputTokens: u.Input, OutputTokens: u.Output, CacheReadInputTokens: u.Read, CacheCreationInputTokens: u.Write, CacheCreation5mTokens: u.Five, CacheCreation1hTokens: u.Hour}
}

func nativeHitGoldenValue(u ClaudeUsage) nativeHitGoldenUsage {
	return nativeHitGoldenUsage{u.InputTokens, u.OutputTokens, u.CacheReadInputTokens, u.CacheCreationInputTokens, u.CacheCreation5mTokens, u.CacheCreation1hTokens}
}

func TestNativeHitShapingMatchesFixedSource(t *testing.T) {
	data, err := os.ReadFile("testdata/k1-native-hit-shaping-golden.json")
	require.NoError(t, err)
	var cases []struct {
		N                    int
		Usage, Raw, Expected nativeHitGoldenUsage
		Seed                 uint64
		Reusable, Allowed    bool
		HasPricing           bool `json:"has_pricing"`
		InputMax             int  `json:"input_max"`
		ReadCap              int  `json:"read_cap"`
		WriteCap             int  `json:"write_cap"`
		Policy               CacheHitShapingPolicy
	}
	require.NoError(t, json.Unmarshal(data, &cases))
	require.Len(t, cases, 384)
	for _, tc := range cases {
		var pricing *ModelPricing
		if tc.HasPricing {
			pricing = &ModelPricing{InputPricePerToken: 3e-6, OutputPricePerToken: 15e-6, CacheCreationPricePerToken: 3.75e-6, CacheCreation1hPrice: 6e-6, CacheReadPricePerToken: .3e-6}
		}
		got := sourceNativeHitUsage(tc.Usage.claude(), nativeHitShapingInput{policy: tc.Policy, reusable: tc.Reusable, creationAllowed: tc.Allowed, raw: tc.Raw.claude(), pricing: pricing, inputMax: tc.InputMax, readCap: tc.ReadCap, creationCap: tc.WriteCap, seed: tc.Seed})
		require.Equal(t, tc.Expected, nativeHitGoldenValue(got), "source case %d", tc.N)
	}
}

func TestNativeHitBlockedCreationMovesOverflowIntoRead(t *testing.T) {
	policy := DefaultCacheHitShapingPolicy()
	policy.Enabled, policy.RatioJitter, policy.MinCostRatio, policy.CostFloorTopUpInput = true, 0, 0, false
	usage := ClaudeUsage{InputTokens: 1261, CacheReadInputTokens: 525976}
	got := sourceNativeHitUsage(usage, nativeHitShapingInput{policy: policy, reusable: true, creationAllowed: false, raw: ClaudeUsage{InputTokens: 301472}, inputMax: 40000, readCap: 650000})
	require.Equal(t, nativeHitGoldenUsage{Input: 40000, Read: 487237}, nativeHitGoldenValue(got))
	got = sourceNativeHitUsage(usage, nativeHitShapingInput{policy: policy, reusable: true, creationAllowed: false, inputMax: 40000, readCap: 450000})
	require.Equal(t, nativeHitGoldenUsage{Input: 77237, Read: 450000}, nativeHitGoldenValue(got))
}

func TestNativeHitShapingUsesEffectiveJitterCaps(t *testing.T) {
	cfg := DefaultCacheStrategyConfig(CacheStrategyKindPrefix)
	cfg.HitShaping = DefaultCacheHitShapingPolicy()
	cfg.HitShaping.Enabled, cfg.HitShaping.MinCostRatio, cfg.HitShaping.RatioJitter = true, 0, 0
	cfg.Usage.Enabled = true
	cfg.Usage.Input = CacheUsageFieldPolicy{Mode: CacheUsageFieldSampleMax, MaxTokens: 40000}
	cfg.Usage.FinalCacheReadMaxTokens = 500000
	cfg.Usage.FinalCacheReadJitterMinTokens, cfg.Usage.FinalCacheReadJitterMaxTokens = 20000, 50000
	cfg.CreationControl.Enabled = true
	profile := &cacheProfile{policy: cfg, rawBody: []byte(`{"messages":[{"role":"assistant","content":"history"}]}`)}
	plan := &cacheEmulationPlan{profile: profile, usagePolicy: cfg.Usage, cacheKey: 4080, nativeLocalHighCache: true}
	usage := ClaudeUsage{InputTokens: 10000, CacheReadInputTokens: 600000}
	raw := ClaudeUsage{InputTokens: 301472}
	cap := sourceFinalCap(500000, 500000, 20000, 50000, cfg.Usage, usage, 610000, plan.usageSeed(), 0x4d528db9f7a62b3c)
	plan.shapeHit(&usage, raw)
	require.Less(t, cap, 500000)
	require.Equal(t, cap, usage.CacheReadInputTokens)
	require.Equal(t, 610000-cap, usage.InputTokens)
	require.Zero(t, usage.CacheCreationInputTokens)
}
