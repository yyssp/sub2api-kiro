//go:build unit

package service

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func prepareNativeSplitPlan(t *testing.T, kind string, request int, customize func(*CacheStrategyConfig)) *cacheEmulationPlan {
	t.Helper()
	resetCacheTracker()
	t.Cleanup(resetCacheTracker)
	id := int64(900941)
	cfg := smallPayloadCacheConfig(kind)
	cfg.AllowDerivedSession = true
	cfg.CacheSystem = true
	cfg.CacheHistory = true
	cfg.CoverageRatio = .75
	cfg.MinCacheableTokens = 1
	cfg.HitShaping = CacheHitShapingPolicy{}
	cfg.ColdRequestGuard = false
	cfg.Compensation = nil
	cfg.Usage = CacheUsagePolicy{Enabled: true, Input: CacheUsageFieldPolicy{Mode: CacheUsageFieldPreserve}, Output: CacheUsageFieldPolicy{Mode: CacheUsageFieldPreserve}, CacheRead: CacheUsageFieldPolicy{Mode: CacheUsageFieldPreserve}, CacheCreation: CacheUsageFieldPolicy{Mode: CacheUsageFieldPreserve}, FinalOutputGuardEnabled: boolPtr(false)}
	cfg.ReportedInputMinTokens, cfg.ReportedInputMaxTokens, cfg.UncachedInputMinTokens, cfg.UncachedInputMaxTokens = 0, 0, 0, 0
	cfg.StableSegment.MinTotalInputTokens = 1
	cfg.StableSegment.MinSegmentTokens = 1
	cfg.StableSegment.ReportedInputMinTokens = 0
	cfg.StableSegment.ReportedInputMaxTokens = 0
	if customize != nil {
		customize(&cfg)
	}
	GlobalCacheStrategyRegistry().Put(&CacheStrategy{ID: id, Enabled: true, Revision: 1, Config: cfg})
	t.Cleanup(func() { GlobalCacheStrategyRegistry().Delete(id) })
	body, err := json.Marshal(map[string]any{"model": "claude-sonnet-4-6", "system": []map[string]any{{"type": "text", "text": strings.Repeat("stable system text ", 1500), "cache_control": map[string]any{"type": "ephemeral"}}}, "messages": []map[string]any{{"role": "user", "content": "first"}, {"role": "assistant", "content": "reply"}, {"role": "user", "content": "next"}}})
	require.NoError(t, err)
	p := (&GatewayService{}).prepareCacheEmulationUsage(context.Background(), &Account{ID: id + 1, Platform: PlatformKiro}, &Group{ID: id, Platform: PlatformAnthropic, CacheStrategyID: &id}, body, "claude-sonnet-4-6", request)
	require.NotNil(t, p)
	require.True(t, p.nativeLocalSplitCache)
	require.NotNil(t, p.nativeSplitTrackerUsage)
	require.NotNil(t, p.nativeSplitRatio)
	require.Positive(t, *p.nativeSplitRatio)
	return p
}

func TestNativeLocalSplitResponseBasisAndNoPrepareControl(t *testing.T) {
	for _, kind := range []string{CacheStrategyKindToolPlus, CacheStrategyKindStableSegment} {
		for _, response := range []int{6000, 15000} {
			t.Run(kind+"/"+strconv.Itoa(response), func(t *testing.T) {
				p := prepareNativeSplitPlan(t, kind, 10000, func(c *CacheStrategyConfig) {
					c.ToolPlus.Shaping = CacheShapingProfile{Input: CacheFieldShaping{Multiplier: 1}, Output: CacheFieldShaping{Multiplier: 1}, CacheRead: CacheFieldShaping{Multiplier: 1}, CacheCreation: CacheFieldShaping{Multiplier: 1}}
					c.CreationControl = CacheCreationControl{Enabled: true, CreationBudgetWindowSeconds: 300, MaxCreationTokensPerWindow: 1000000}
				})
				require.Empty(t, globalCacheTracker.controls)
				raw := ClaudeUsage{InputTokens: response, OutputTokens: 20}
				p.projectClaude(&raw)
				expected := sourceSplitCacheUsage(*p.nativeSplitTrackerUsage, max(10000, response), p.nativeSplitRatio, max(10000, response))
				require.Equal(t, expected.InputTokens, raw.InputTokens)
				require.Equal(t, expected.CacheReadInputTokens, raw.CacheReadInputTokens)
				require.Equal(t, expected.CacheCreationInputTokens, raw.CacheCreationInputTokens)
				require.Equal(t, response, raw.rawUsage.InputTokens)
				before := raw.billingUsageTokens()
				p.projectClaude(&raw)
				require.Equal(t, before, raw.billingUsageTokens())
				require.Empty(t, globalCacheTracker.controls)
				p.commit()
				if kind == CacheStrategyKindToolPlus {
					require.Equal(t, 1, globalCacheTracker.controlState(p.controlKey()).successfulRequests)
				} else {
					require.Empty(t, globalCacheTracker.controls)
				}
			})
		}
	}
}

func TestNativeLocalStableAmplifiesOnlyCacheBeforeInputRange(t *testing.T) {
	p := prepareNativeSplitPlan(t, CacheStrategyKindStableSegment, 10000, func(c *CacheStrategyConfig) {
		c.TokenScale = 3
		c.ScaleMinInputTokens = 12000
		c.MaxSimulatedInputTokens = 0
		c.StableSegment.ReportedInputMinTokens = 32
		c.StableSegment.ReportedInputMaxTokens = 100
	})
	u := ClaudeUsage{InputTokens: 15000, OutputTokens: 20}
	p.projectClaude(&u)
	seed := p.profile.nativeSplitSeed()
	expected := sourceSplitCacheUsage(*p.nativeSplitTrackerUsage, 15000, p.nativeSplitRatio, cacheAmplifiedTotal(p.policyConfig(), 15000, seed))
	expected = sourceSplitInputRange(expected, 32, 100, seed)
	require.Equal(t, expected.InputTokens, p.nativeSplitControlled.InputTokens)
	require.Equal(t, expected.CacheCreationInputTokens, p.nativeSplitControlled.CacheCreationInputTokens)
	require.GreaterOrEqual(t, p.nativeSplitControlled.InputTokens, 32)
	require.LessOrEqual(t, p.nativeSplitControlled.InputTokens, 100)
}

func TestNativeLocalPlusRawModeRetainsSplitAndRequestTier(t *testing.T) {
	p := prepareNativeSplitPlan(t, CacheStrategyKindToolPlus, 10000, func(c *CacheStrategyConfig) {
		c.ToolPlus.SmallRequest.Enabled = true
		c.ToolPlus.SmallRequest.MaxInputTokens = 12000
		c.ToolPlus.SmallRequest.Mode = "raw"
		c.ToolPlus.SmallRequest.DisableCache = false
		c.CreationControl = CacheCreationControl{Enabled: true, MinCreationIntervalSeconds: 300}
	})
	u := ClaudeUsage{InputTokens: 15000, OutputTokens: 20}
	p.projectClaude(&u)
	expected := sourceSplitCacheUsage(*p.nativeSplitTrackerUsage, 15000, p.nativeSplitRatio, 15000)
	require.Equal(t, expected.InputTokens, u.InputTokens)
	require.Equal(t, expected.CacheCreationInputTokens, u.CacheCreationInputTokens)
	require.Positive(t, u.CacheCreationInputTokens)
	require.Nil(t, p.nativeSplitControlled)
}

func TestNativeLocalSplitMetadataSkipsTrackerCommit(t *testing.T) {
	for _, kind := range []string{CacheStrategyKindToolPlus, CacheStrategyKindStableSegment} {
		t.Run(kind, func(t *testing.T) {
			p := prepareNativeSplitPlan(t, kind, 10000, func(c *CacheStrategyConfig) {
				c.ToolPlus.Shaping = CacheShapingProfile{Input: CacheFieldShaping{Multiplier: 1}, Output: CacheFieldShaping{Multiplier: 1}, CacheRead: CacheFieldShaping{Multiplier: 1}, CacheCreation: CacheFieldShaping{Multiplier: 1}}
			})
			u := ClaudeUsage{InputTokens: 15000, OutputTokens: 20, CacheReadInputTokens: 4000, CacheCreationInputTokens: 1000, CacheCreation5mTokens: 1000}
			want := u.billingUsageTokens()
			p.projectClaude(&u)
			require.Equal(t, want, u.billingUsageTokens())
			require.False(t, p.nativeLocalCacheSource)
			p.commit()
			require.Empty(t, globalCacheTracker.entries)
			require.Empty(t, globalCacheTracker.controls)
		})
	}
}

func TestNativeSplitTrackerKeepsEarlierPointUnscaled(t *testing.T) {
	resetCacheTracker()
	t.Cleanup(resetCacheTracker)
	cfg := smallPayloadCacheConfig(CacheStrategyKindToolPlus)
	cfg.CoverageRatio = .95
	p := &cacheProfile{runtimeInputTokens: 1000, policy: cfg, policyEnabled: true, nativeLocalSplit: true, nativeSourceProfile: true, minCacheable: 1, committedCacheTokens: 950, blocks: []cacheBlock{{prefixFingerprint: [32]byte{1}, cumulativeTokens: 500}, {prefixFingerprint: [32]byte{2}, cumulativeTokens: 1000}}, breakpoints: []cacheBreakpoint{{blockIndex: 0, ttl: cacheDefaultTTL}, {blockIndex: 1, ttl: cacheDefaultTTL}}}
	globalCacheTracker.update(900961, p, nil)
	require.Equal(t, 500, globalCacheTracker.entries[900961][[32]byte{1}].tokens)
	require.Equal(t, 950, globalCacheTracker.entries[900961][[32]byte{2}].tokens)
	p.blocks[1].prefixFingerprint = [32]byte{3}
	usage := globalCacheTracker.compute(context.Background(), nil, 900961, p)
	require.Equal(t, 500, usage.CacheReadInputTokens)
	require.Equal(t, 450, usage.CacheCreationInputTokens)
}

func TestNativeLocalStableOutputUpliftIndependentOfOutputGuard(t *testing.T) {
	p := prepareNativeSplitPlan(t, CacheStrategyKindStableSegment, 10000, func(c *CacheStrategyConfig) {
		c.Usage.OutputUpliftEnabled = boolPtr(true)
		c.Usage.OutputUpliftMinTokens = 2000
		c.Usage.OutputUpliftPercent = 70
		c.Usage.FinalOutputGuardEnabled = boolPtr(false)
	})
	u := ClaudeUsage{InputTokens: 15000, OutputTokens: 2004}
	p.projectClaude(&u)
	require.Equal(t, 3407, u.OutputTokens)
}
