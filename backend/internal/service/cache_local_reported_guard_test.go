//go:build unit

package service

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestNativeReportedGuardRepeatsOnlyWhenSourceRequires(t *testing.T) {
	p := prepareNativeLocalBasisPlan(t, CacheStrategyKindPrefix, PlatformKiro, 10000, nil)
	p.usagePolicy.OutputUpliftEnabled = boolPtr(true)
	p.usagePolicy.FinalOutputGuardEnabled = boolPtr(true)
	p.usagePolicy.OutputUpliftMinTokens = 10
	p.usagePolicy.OutputUpliftPercent = 70
	raw := ClaudeUsage{InputTokens: 15000, OutputTokens: 100}
	u := ClaudeUsage{InputTokens: 15000, OutputTokens: 170, CacheCreationInputTokens: 1000, CacheCreation5mTokens: 1000}
	p.ensureNativeLocalReportedUsage(&u, raw)
	require.Equal(t, 289, u.OutputTokens, "source canonical pipeline applies preserve-output uplift again at the record guard")

	p.usagePolicy.OutputUpliftEnabled = boolPtr(false)
	p.usagePolicy.CacheCreation = CacheUsageFieldPolicy{Mode: CacheUsageFieldSampleTarget, TargetTokens: 9000}
	u = ClaudeUsage{InputTokens: 15000, OutputTokens: 100, CacheCreationInputTokens: 1000, CacheCreation5mTokens: 1000}
	want := u.billingUsageTokens()
	p.ensureNativeLocalReportedUsage(&u, raw)
	require.Equal(t, want, u.billingUsageTokens(), "creation target alone does not trigger source's second rewrite")
}

func TestNativeReportedGuardRestoresRawWhenFirstPassHasNoCache(t *testing.T) {
	p := prepareNativeLocalBasisPlan(t, CacheStrategyKindPrefix, PlatformKiro, 10000, nil)
	raw := ClaudeUsage{InputTokens: 15000, OutputTokens: 20}
	u := ClaudeUsage{InputTokens: 1000, OutputTokens: 20}
	p.ensureNativeLocalReportedUsage(&u, raw)
	require.Equal(t, raw.billingUsageTokens(), u.billingUsageTokens())

	p.nativeLocalHighCache = false
	u.InputTokens = 1000
	p.ensureNativeLocalReportedUsage(&u, raw)
	require.Equal(t, 1000, u.InputTokens, "external projection has no local record guard")
}

func TestNativeReportedGuardRawModesRestoreZeroFields(t *testing.T) {
	policy := CacheUsagePolicy{Enabled: true}
	policy.Input.Mode = CacheUsageFieldRaw
	policy.Output.Mode = CacheUsageFieldRaw
	policy.CacheRead.Mode = CacheUsageFieldPreserve
	policy.CacheCreation.Mode = CacheUsageFieldRaw
	policy.FinalCacheReadMaxTokens = 900
	policy.FinalCacheReadJitterMinTokens, policy.FinalCacheReadJitterMaxTokens = 0, 0
	policy.FinalCacheCreationMaxTokens = 0
	policy.OutputUpliftEnabled = boolPtr(false)
	p := &cacheEmulationPlan{nativeLocalHighCache: true, usagePolicy: policy}
	u := ClaudeUsage{InputTokens: 2000, OutputTokens: 200, CacheReadInputTokens: 1000, CacheCreationInputTokens: 700, CacheCreation5mTokens: 700}
	p.ensureNativeLocalReportedUsage(&u, ClaudeUsage{})
	require.Zero(t, u.InputTokens, "source input_base_value restores raw zero")
	require.Zero(t, u.OutputTokens, "source field_base_value restores raw zero")
	require.Equal(t, 900, u.CacheReadInputTokens, "the final read cap triggers the second pass")
	require.Zero(t, u.CacheCreationInputTokens)
	require.Zero(t, u.CacheCreation5mTokens)
	require.Zero(t, u.CacheCreation1hTokens)
}

func TestNativeReportedGuardKeepsTotalBeforeRawBucketOverride(t *testing.T) {
	policy := CacheUsagePolicy{Enabled: true}
	policy.Input.Mode = CacheUsageFieldPreserve
	policy.Output = CacheUsageFieldPolicy{Mode: CacheUsageFieldSampleMax, MaxTokens: 100}
	policy.CacheRead.Mode = CacheUsageFieldRaw
	policy.CacheCreation.Mode = CacheUsageFieldPreserve
	policy.FinalCacheReadMaxTokens = 0
	policy.FinalCacheCreationMaxTokens = 900
	policy.FinalCacheCreationJitterMinTokens, policy.FinalCacheCreationJitterMaxTokens = 100, 200
	policy.OutputUpliftEnabled = boolPtr(false)
	policy.FinalOutputGuardEnabled = boolPtr(false)
	p := &cacheEmulationPlan{nativeLocalHighCache: true, usagePolicy: policy}
	u := ClaudeUsage{InputTokens: 2000, OutputTokens: 200, CacheReadInputTokens: 500, CacheCreationInputTokens: 1000, CacheCreation5mTokens: 1000}
	raw := ClaudeUsage{InputTokens: 6000, OutputTokens: 80}
	p.ensureNativeLocalReportedUsage(&u, raw)
	// Fixed-source Rust random_for_usage/sample_field/final_cache_creation_effective_cap:
	// total=3500 => output6/write781; recomputing after read.Raw gives total3000 => 7/791.
	require.Equal(t, 2000, u.InputTokens)
	require.Equal(t, 6, u.OutputTokens)
	require.Zero(t, u.CacheReadInputTokens)
	require.Equal(t, 781, u.CacheCreationInputTokens)
	require.Equal(t, 781, u.CacheCreation5mTokens)
	require.Zero(t, u.CacheCreation1hTokens)
}

func TestNativeReportedGuardZeroUpliftPercentDoesNotResample(t *testing.T) {
	policy := CacheUsagePolicy{Enabled: true}
	policy.Input.Mode, policy.Output.Mode, policy.CacheRead.Mode = CacheUsageFieldPreserve, CacheUsageFieldPreserve, CacheUsageFieldPreserve
	policy.CacheCreation = CacheUsageFieldPolicy{Mode: CacheUsageFieldSampleTarget, TargetTokens: 6000, NormalMaxMultiplier: 1.25}
	policy.OutputUpliftEnabled = boolPtr(true)
	policy.FinalOutputGuardEnabled = boolPtr(true)
	policy.OutputUpliftMinTokens, policy.OutputUpliftPercent = 10, 0
	policy.FinalCacheReadMaxTokens, policy.FinalCacheCreationMaxTokens, policy.FinalOutputMaxTokens = 0, 0, 0
	p := &cacheEmulationPlan{nativeLocalHighCache: true, usagePolicy: policy}
	u := ClaudeUsage{InputTokens: 2000, OutputTokens: 200, CacheReadInputTokens: 500, CacheCreationInputTokens: 1000, CacheCreation5mTokens: 1000}
	want := u.billingUsageTokens()
	p.ensureNativeLocalReportedUsage(&u, ClaudeUsage{InputTokens: 6000, OutputTokens: 80})
	require.Equal(t, want, u.billingUsageTokens(), "source output_uplift_would_apply requires a positive percentage; creation sampling alone never triggers rewriting")
}
