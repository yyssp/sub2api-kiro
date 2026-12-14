//go:build unit

package service

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"github.com/gin-gonic/gin"
	"io"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func prepareNativeLocalBasisPlan(t *testing.T, kind, platform string, request int, configure func(*CacheStrategyConfig)) *cacheEmulationPlan {
	t.Helper()
	resetCacheTracker()
	t.Cleanup(resetCacheTracker)
	id := int64(900931)
	cfg := smallPayloadCacheConfig(kind)
	cfg.TokenScale = 2
	cfg.MaxSimulatedInputTokens = 0
	cfg.MinCacheableTokens = 1
	cfg.AllowDerivedSession = true
	cfg.ReportedInputMinTokens, cfg.ReportedInputMaxTokens = 0, 0
	cfg.Usage = CacheUsagePolicy{Enabled: true, Input: CacheUsageFieldPolicy{Mode: CacheUsageFieldPreserve}, Output: CacheUsageFieldPolicy{Mode: CacheUsageFieldPreserve}, CacheRead: CacheUsageFieldPolicy{Mode: CacheUsageFieldPreserve}, CacheCreation: CacheUsageFieldPolicy{Mode: CacheUsageFieldPreserve}, FinalOutputGuardEnabled: boolPtr(false)}
	cfg.HitShaping = CacheHitShapingPolicy{}
	cfg.ColdRequestGuard = false
	cfg.Compensation = nil
	if configure != nil {
		configure(&cfg)
	}
	GlobalCacheStrategyRegistry().Put(&CacheStrategy{ID: id, Enabled: true, Revision: 1, Config: cfg})
	t.Cleanup(func() { GlobalCacheStrategyRegistry().Delete(id) })
	group := &Group{ID: id, Platform: PlatformAnthropic, CacheStrategyID: &id}
	account := &Account{ID: id + 1, Platform: platform}
	p := (&GatewayService{}).prepareCacheEmulationUsage(context.Background(), account, group, cacheRequestBody("native-response-basis", false), "claude-sonnet-4-6", request)
	require.NotNil(t, p)
	require.NotNil(t, p.highCacheTrackerUsage)
	require.Equal(t, platform == PlatformKiro, p.nativeLocalHighCache)
	return p
}

func TestNativeLocalHighCacheSeparatesSimulationAndRawInput(t *testing.T) {
	for _, kind := range []string{CacheStrategyKindPrefix, CacheStrategyKindBounded} {
		for _, response := range []int{6000, 15000} {
			t.Run(kind+"/"+strconv.Itoa(response), func(t *testing.T) {
				p := prepareNativeLocalBasisPlan(t, kind, PlatformKiro, 10000, func(c *CacheStrategyConfig) { c.Usage.Input.Mode = CacheUsageFieldRaw })
				originalBreakpoints := append([]cacheBreakpoint(nil), p.profile.breakpoints...)
				u := ClaudeUsage{InputTokens: response, OutputTokens: 20}
				p.projectClaude(&u)
				basis := max(response, 10000)
				seed, _ := cacheProfileSourceSeed(p.profile)
				expectedTarget := cacheRounded(float64(cacheAmplifiedTotal(p.policyConfig(), basis, seed)) * cacheEffectiveTargetRatio(p.policyConfig().CoverageRatio, p.profile))
				require.Equal(t, response, u.InputTokens, "raw input remains the response count")
				require.Equal(t, expectedTarget, u.CacheCreationInputTokens)
				require.Equal(t, basis+expectedTarget, p.highCacheComputedTotal)
				require.Equal(t, 10000, p.profile.runtimeInputTokens)
				require.Equal(t, originalBreakpoints, p.profile.breakpoints, "response totals cannot rewrite real cache entries")
				require.True(t, p.nativeLocalCacheSource)
			})
		}
	}
}

func TestNativeLocalHighCacheProjectionAndCommitUseResponseCandidate(t *testing.T) {
	p := prepareNativeLocalBasisPlan(t, CacheStrategyKindPrefix, PlatformKiro, 10000, func(c *CacheStrategyConfig) {
		c.CreationControl = CacheCreationControl{Enabled: true, CreationBudgetWindowSeconds: 300, MaxCreationTokensPerWindow: 1000000}
	})
	u := ClaudeUsage{InputTokens: 15000, OutputTokens: 20}
	p.projectClaude(&u)
	first := u.billingUsageTokens()
	candidate := *p.highCacheComputed
	p.projectClaude(&u)
	require.Equal(t, first, u.billingUsageTokens(), "reusing a projected usage must read its raw snapshot")
	require.Equal(t, candidate, *p.highCacheComputed, "preview cannot amplify an amplified candidate")
	require.Empty(t, globalCacheTracker.controls)
	p.commit()
	state := globalCacheTracker.controlState(p.controlKey())
	require.Equal(t, candidate.CacheCreationInputTokens, state.windowTokens)
	require.Equal(t, 1, state.successfulRequests)
	p.commit()
	require.Equal(t, 1, globalCacheTracker.controlState(p.controlKey()).successfulRequests)
}

func TestNativeLocalHighCacheMetadataAndNoSimulationDoNotCommit(t *testing.T) {
	for _, metadata := range []bool{false, true} {
		t.Run(map[bool]string{false: "no_simulation", true: "metadata"}[metadata], func(t *testing.T) {
			p := prepareNativeLocalBasisPlan(t, CacheStrategyKindPrefix, PlatformKiro, 10000, nil)
			u := ClaudeUsage{InputTokens: 15000, OutputTokens: 20}
			if metadata {
				u.CacheReadInputTokens = 4000
				u.CacheCreationInputTokens = 1000
				u.CacheCreation5mTokens = 1000
			} else {
				p.highCacheTrackerUsage = nil
			}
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

func TestExternalHighCacheKeepsPreparedInputBasis(t *testing.T) {
	p := prepareNativeLocalBasisPlan(t, CacheStrategyKindPrefix, PlatformAnthropic, 10000, func(c *CacheStrategyConfig) { c.Usage.Input.Mode = CacheUsageFieldRaw })
	before := *p.highCacheComputed
	u := ClaudeUsage{InputTokens: 15000, OutputTokens: 20}
	p.projectClaude(&u)
	require.Equal(t, 10000, u.InputTokens)
	require.Equal(t, before, *p.highCacheComputed)
	p.commit()
	require.NotEmpty(t, globalCacheTracker.entries)
}

func TestNativeLocalHighCachePreservesPartialAndFullHitEvidence(t *testing.T) {
	for _, partial := range []bool{false, true} {
		t.Run(map[bool]string{false: "full", true: "partial"}[partial], func(t *testing.T) {
			p := prepareNativeLocalBasisPlan(t, CacheStrategyKindPrefix, PlatformKiro, 10000, nil)
			p.highCacheTrackerUsage = &cacheEmulationUsage{CacheReadInputTokens: 4000}
			if partial {
				p.highCacheTrackerUsage.CacheCreationInputTokens = 1000
				p.highCacheTrackerUsage.CacheCreation1hInputTokens = 1000
			}
			u := ClaudeUsage{InputTokens: 15000, OutputTokens: 20}
			p.projectClaude(&u)
			seed, _ := cacheProfileSourceSeed(p.profile)
			target := cacheRounded(float64(cacheAmplifiedTotal(p.policyConfig(), 15000, seed)) * cacheEffectiveTargetRatio(p.policyConfig().CoverageRatio, p.profile))
			if partial {
				require.Equal(t, 4000, u.CacheReadInputTokens, "partial hit keeps the real unamplified prefix")
				require.Equal(t, target-4000, u.CacheCreationInputTokens)
				require.Equal(t, target-4000, p.highCacheComputed.CacheCreation1hInputTokens)
			} else {
				require.Equal(t, target, u.CacheReadInputTokens)
				require.Zero(t, u.CacheCreationInputTokens)
			}
		})
	}
}

func TestNativeLocalHighCacheStreamKeepsTranslatorUsageRaw(t *testing.T) {
	p := prepareNativeLocalBasisPlan(t, CacheStrategyKindPrefix, PlatformKiro, 10000, nil)
	var upstream bytes.Buffer
	_, _ = upstream.Write(buildKiroEventStreamFrame(t, "assistantResponseEvent", map[string]any{"assistantResponseEvent": map[string]any{"content": "hello"}}))
	_, _ = upstream.Write(buildKiroEventStreamFrame(t, "messageMetadataEvent", map[string]any{"messageMetadataEvent": map[string]any{"tokenUsage": map[string]any{"uncachedInputTokens": 15000, "outputTokens": 20}}}))
	svc, account := newKiroStreamTestService(t, upstream.Bytes())
	response, _, _, err := svc.openKiroAnthropicStreamResponse(context.Background(), account, nil, kiroStreamTestBody(t), "claude-sonnet-4-6", "claude-sonnet-4-6", nil, nil, p)
	require.NoError(t, err)
	defer func() { _ = response.Body.Close() }()
	data, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	var raw ClaudeUsage
	scanner := bufio.NewScanner(bytes.NewReader(data))
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var event struct {
			Usage *ClaudeUsage `json:"usage"`
		}
		if json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &event) == nil && event.Usage != nil {
			raw = *event.Usage
		}
	}
	require.NoError(t, scanner.Err())
	require.Equal(t, 15000, raw.InputTokens, "translator must retain provider input before group projection")
	require.Zero(t, raw.CacheCreationInputTokens)
	require.Zero(t, raw.CacheReadInputTokens)
	require.Empty(t, globalCacheTracker.entries, "translator completion must wait for final group projection before committing")
	require.Empty(t, globalCacheTracker.controls)
	p.projectClaude(&raw)
	require.Equal(t, 15000, raw.rawUsage.InputTokens, "account cost snapshot remains raw")
	require.Zero(t, raw.rawUsage.CacheCreationTokens)
	require.Positive(t, raw.CacheCreationInputTokens)
	require.True(t, p.nativeLocalCacheSource)
}

func TestNativeLocalFallbackPlanRetainsResponseAndSkipsCommit(t *testing.T) {
	resetCacheTracker()
	t.Cleanup(resetCacheTracker)
	id := int64(900951)
	cfg := smallPayloadCacheConfig(CacheStrategyKindToolPlus)
	cfg.AllowDerivedSession = false
	cfg.ToolPlus.Shaping = CacheShapingProfile{Input: CacheFieldShaping{Multiplier: 1}, Output: CacheFieldShaping{Multiplier: 1}, CacheRead: CacheFieldShaping{Multiplier: 1}, CacheCreation: CacheFieldShaping{Multiplier: 1}}
	cfg.Usage = CacheUsagePolicy{Enabled: true, Input: CacheUsageFieldPolicy{Mode: CacheUsageFieldRaw}, Output: CacheUsageFieldPolicy{Mode: CacheUsageFieldPreserve}, CacheRead: CacheUsageFieldPolicy{Mode: CacheUsageFieldPreserve}, CacheCreation: CacheUsageFieldPolicy{Mode: CacheUsageFieldPreserve}, FinalOutputGuardEnabled: boolPtr(false)}
	cfg.HitShaping = CacheHitShapingPolicy{}
	cfg.ColdRequestGuard = false
	GlobalCacheStrategyRegistry().Put(&CacheStrategy{ID: id, Enabled: true, Revision: 1, Config: cfg})
	t.Cleanup(func() { GlobalCacheStrategyRegistry().Delete(id) })
	body, err := json.Marshal(map[string]any{"model": "claude-sonnet-4-6", "system": strings.Repeat("long cacheless session body ", 1500), "messages": []map[string]any{{"role": "user", "content": "hello"}}})
	require.NoError(t, err)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/messages", nil)
	p := prepareCachePlanForContext(context.Background(), c, &Account{ID: 900952, Platform: PlatformKiro}, &Group{ID: id, Platform: PlatformAnthropic, CacheStrategyID: &id}, body, "claude-sonnet-4-6", "anthropic_messages", 10000)
	require.NotNil(t, p)
	require.True(t, p.nativeLocalSplitCache)
	require.Nil(t, p.nativeSplitTrackerUsage)
	u := ClaudeUsage{InputTokens: 15000, OutputTokens: 20}
	p.projectClaude(&u)
	require.Equal(t, 15000, u.InputTokens)
	require.False(t, p.nativeLocalCacheSource)
	p.commit()
	require.Empty(t, globalCacheTracker.entries)
	require.Empty(t, globalCacheTracker.controls)
}
