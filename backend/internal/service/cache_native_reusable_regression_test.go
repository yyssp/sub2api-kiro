//go:build unit

package service

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/anthropictokenizer"
	"github.com/stretchr/testify/require"
)

func TestK1WebSearchMissingNullAndEmptySchemaMatchTypedRequestCount(t *testing.T) {
	const prompt = "Search for current release notes."
	want := int(anthropictokenizer.K1CountAllTokens(nil, []any{prompt}, []anthropictokenizer.K1Tool{
		{Name: "web_search", Description: "", InputSchema: map[string]any{}},
	}))
	for _, schema := range []struct {
		name string
		json string
	}{
		{"missing", ""},
		{"null", `,"input_schema":null`},
		{"empty_object", `,"input_schema":{}`},
	} {
		t.Run(schema.name, func(t *testing.T) {
			body := []byte(`{"model":"claude-sonnet-5-5","tools":[{"type":"web_search_20250305","name":"web_search","max_uses":8` + schema.json + `}],"messages":[{"role":"user","content":"` + prompt + `"}]}`)
			require.Equal(t, want, estimateKiroInputTokensK1(body), "Rust Tool deserialization defaults missing/null input_schema to an empty map")
		})
	}
}

func prepareNativeReusableRegressionPlan(t *testing.T, platform string, assistantHistory bool) *cacheEmulationPlan {
	t.Helper()
	resetCacheTracker()
	t.Cleanup(resetCacheTracker)
	const id int64 = 908291
	cfg := smallPayloadCacheConfig(CacheStrategyKindPrefix)
	cfg.MinCacheableTokens = 1
	cfg.AllowDerivedSession = true
	cfg.TokenScale = 1
	cfg.MaxSimulatedInputTokens = 0
	cfg.ReportedInputMinTokens, cfg.ReportedInputMaxTokens = 0, 0
	cfg.Compensation = nil
	cfg.ColdRequestGuard = false
	cfg.Usage = CacheUsagePolicy{Enabled: true, Input: CacheUsageFieldPolicy{Mode: CacheUsageFieldPreserve},
		Output: CacheUsageFieldPolicy{Mode: CacheUsageFieldPreserve}, CacheRead: CacheUsageFieldPolicy{Mode: CacheUsageFieldPreserve},
		CacheCreation: CacheUsageFieldPolicy{Mode: CacheUsageFieldPreserve}, FinalOutputGuardEnabled: boolPtr(false)}
	cfg.HitShaping = CacheHitShapingPolicy{Enabled: true, TargetHitRatio: .9}
	GlobalCacheStrategyRegistry().Put(&CacheStrategy{ID: id, Enabled: true, Revision: 1, Config: cfg})
	t.Cleanup(func() { GlobalCacheStrategyRegistry().Delete(id) })
	role := "user"
	if assistantHistory {
		role = "assistant"
	}
	body, err := json.Marshal(map[string]any{
		"model": "claude-sonnet-5-5", "stream": true,
		"metadata": map[string]any{"user_id": "session_12345678-1234-1234-1234-123456789abc"},
		"system":   strings.Repeat("stable system instructions ", 400),
		"messages": []any{
			map[string]any{"role": "user", "content": "earlier request"},
			map[string]any{"role": role, "content": "earlier answer"},
			map[string]any{"role": "user", "content": "current request"},
		},
	})
	require.NoError(t, err)
	group := &Group{ID: id, Platform: PlatformAnthropic, CacheStrategyID: func() *int64 { value := id; return &value }()}
	p := (&GatewayService{}).prepareCacheEmulationUsage(context.Background(), &Account{ID: id + 1, Platform: platform}, group, body, "claude-sonnet-5-5", 10000)
	require.NotNil(t, p)
	require.NotNil(t, p.highCacheTrackerUsage)
	require.Zero(t, p.highCacheTrackerUsage.CacheReadInputTokens, "each fixture starts with a cold tracker")
	require.Positive(t, p.highCacheTrackerUsage.CacheCreationInputTokens)
	return p
}

func TestNativeColdTrackerUsesAssistantHistoryForHitShaping(t *testing.T) {
	for _, tc := range []struct {
		name             string
		platform         string
		assistantHistory bool
		wantRead         bool
	}{
		{"local_history", PlatformKiro, true, true},
		{"local_no_assistant", PlatformKiro, false, false},
		{"external_history", PlatformAnthropic, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := prepareNativeReusableRegressionPlan(t, tc.platform, tc.assistantHistory)
			u := ClaudeUsage{InputTokens: 15000, OutputTokens: 20}
			p.projectClaude(&u)
			if tc.wantRead {
				require.Positive(t, u.CacheReadInputTokens, "native requests with assistant history enter hit shaping even on a cold tracker")
			} else {
				require.Zero(t, u.CacheReadInputTokens, "history alone only enables the native local shaping path")
			}
			require.Zero(t, p.highCacheTrackerUsage.CacheReadInputTokens, "reported reads do not invent a real tracker hit")
			require.Empty(t, globalCacheTracker.entries, "a projection preview does not commit the request")
		})
	}
}

func TestNativeHitShapingUsesResponseRawTotalForReadCap(t *testing.T) {
	for _, tc := range []struct {
		name     string
		platform string
		wantRead int
	}{
		{"local_response_total", PlatformKiro, 3000},
		{"external_request_total", PlatformAnthropic, 2000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := prepareNativeReusableRegressionPlan(t, tc.platform, false)
			p.profile.policy.HitShaping.MaxReadMultiplier = .2
			p.usagePolicy.PreserveUpstreamCacheUsage = true
			// Real response total is 5000 + 8000 + 2000 = 15000; request estimate is 10000.
			u := ClaudeUsage{InputTokens: 5000, OutputTokens: 20, CacheReadInputTokens: 8000,
				CacheCreationInputTokens: 2000, CacheCreation5mTokens: 2000}
			p.projectClaude(&u)
			require.Equal(t, tc.wantRead, u.CacheReadInputTokens)
			require.Equal(t, 10000, p.profile.runtimeInputTokens)
		})
	}
}

func TestNativeHitShapingUsesResponseRawTotalForCreationMinimum(t *testing.T) {
	for _, tc := range []struct {
		name      string
		platform  string
		wantWrite int
	}{
		{"local_response_total", PlatformKiro, 6000},
		{"external_request_total", PlatformAnthropic, 4000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := prepareNativeReusableRegressionPlan(t, tc.platform, false)
			p.profile.policy.HitShaping.TargetHitRatio = 0
			p.profile.policy.HitShaping.MinCreationRatio = .4
			p.usagePolicy.PreserveUpstreamCacheUsage = true
			u := ClaudeUsage{InputTokens: 5000, OutputTokens: 20, CacheReadInputTokens: 9000,
				CacheCreationInputTokens: 1000, CacheCreation5mTokens: 1000}
			p.projectClaude(&u)
			require.Equal(t, tc.wantWrite, u.CacheCreationInputTokens)
			require.Equal(t, 10000, p.profile.runtimeInputTokens)
		})
	}
}
