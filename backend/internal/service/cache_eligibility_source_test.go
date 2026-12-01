//go:build unit

package service

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func eligibilitySourceGroup(t *testing.T, kind string, strict bool) (*Group, *Account) {
	t.Helper()
	resetCacheTracker()
	t.Cleanup(resetCacheTracker)
	id := int64(908180)
	cfg := smallPayloadCacheConfig(kind)
	cfg.MinCacheableTokens = 0
	cfg.TokenScale = 1
	cfg.ScaleMinInputTokens, cfg.MaxSimulatedInputTokens = 0, 0
	cfg.Compensation = nil
	cfg.ColdRequestGuard = false
	cfg.HitShaping.Enabled = false
	cfg.Usage.StrictCacheEligibilityStream = strict
	cfg.Usage.StrictCacheEligibilityNonStream = strict
	cfg.Usage.SkipNonStreamUsageProjection = false
	cfg.StableSegment.MinTotalInputTokens = 0
	cfg.StableSegment.MinSegmentTokens = 1
	cfg.UsageMultiplier.Input = CacheUsageMultiplierRule{Multiplier: 2}
	GlobalCacheStrategyRegistry().Put(&CacheStrategy{ID: id, Enabled: true, Revision: 1, Config: cfg})
	t.Cleanup(func() { GlobalCacheStrategyRegistry().Delete(id) })
	return &Group{ID: id, Platform: PlatformAnthropic, CacheStrategyID: &id}, &Account{ID: id + 1, Platform: PlatformAnthropic}
}

func eligibilitySourceBody(t *testing.T, model, prefix, tail string, marker, stream bool) []byte {
	t.Helper()
	block := map[string]any{"type": "text", "text": prefix}
	if marker {
		block["cache_control"] = map[string]any{"type": "ephemeral"}
	}
	messages := []any{map[string]any{"role": "user", "content": []any{block}}}
	if tail != "" {
		messages = append(messages, map[string]any{"role": "assistant", "content": tail})
	}
	body, err := json.Marshal(map[string]any{"model": model, "stream": stream, "max_tokens": 64, "metadata": map[string]any{"user_id": `{"session_id":"11111111-2222-4333-8444-555555555555"}`}, "messages": messages})
	require.NoError(t, err)
	return body
}

// Source request qualification uses flatten_cache_blocks, even when strict is off.
func TestSourceEligibilityShortRequestPreservesRawAndNeverCommits(t *testing.T) {
	for _, kind := range []string{CacheStrategyKindPrefix, CacheStrategyKindBounded, CacheStrategyKindToolPlus, CacheStrategyKindStableSegment} {
		for _, stream := range []bool{false, true} {
			t.Run(kind+map[bool]string{true: "/stream", false: "/json"}[stream], func(t *testing.T) {
				group, account := eligibilitySourceGroup(t, kind, false)
				body := eligibilitySourceBody(t, "claude-sonnet-4-6", "short prompt", "", false, stream)
				plan := (&GatewayService{}).prepareCacheEmulationUsage(context.Background(), account, group, body, "claude-sonnet-4-6", 100000)
				require.NotNil(t, plan)
				require.True(t, plan.projectionIneligible, "a large metering estimate cannot substitute for a cacheable prefix")
				raw := ClaudeUsage{InputTokens: 27, OutputTokens: 11, CacheReadInputTokens: 8, CacheCreationInputTokens: 4, CacheCreation5mTokens: 4}
				got := raw
				plan.projectClaude(&got)
				require.Equal(t, raw.billingUsageTokens(), got.billingUsageTokens())
				plan.commit()
				require.False(t, plan.committed.Load())
				require.Empty(t, globalCacheTracker.entries)
				require.Empty(t, globalCacheTracker.controls)
			})
		}
	}
}

func TestSourceEligibilityLongRequestActivatesIndependentKinds(t *testing.T) {
	for _, kind := range []string{CacheStrategyKindPrefix, CacheStrategyKindBounded, CacheStrategyKindToolPlus, CacheStrategyKindStableSegment} {
		t.Run(kind, func(t *testing.T) {
			group, account := eligibilitySourceGroup(t, kind, false)
			body := eligibilitySourceBody(t, "claude-sonnet-4-6", strings.Repeat("persistent prompt ", 500), "assistant history", true, true)
			plan := (&GatewayService{}).prepareCacheEmulationUsage(context.Background(), account, group, body, "claude-sonnet-4-6", 4000)
			require.NotNil(t, plan)
			require.False(t, plan.projectionIneligible)
			require.NotNil(t, plan.result())
			require.Positive(t, plan.result().CacheReadInputTokens+plan.result().CacheCreationInputTokens)
			plan.commit()
			require.True(t, plan.committed.Load())
			require.NotEmpty(t, globalCacheTracker.entries)
		})
	}
}

func TestSourceEligibilityStrictCountsOnlyMarkedPrefix(t *testing.T) {
	group, account := eligibilitySourceGroup(t, CacheStrategyKindPrefix, true)
	body := eligibilitySourceBody(t, "claude-sonnet-4-6", "short marked prefix", strings.Repeat("long uncached tail ", 1000), true, true)
	profile, ok := buildK1HighCacheProfile(body, "claude-sonnet-4-6", 9000)
	require.True(t, ok)
	require.True(t, requestQualifiesForPromptCacheMode(profile, false), "whole request exceeds the minimum")
	require.False(t, requestQualifiesForPromptCacheMode(profile, true), "only the short marked prefix counts")
	plan := (&GatewayService{}).prepareCacheEmulationUsage(context.Background(), account, group, body, "claude-sonnet-4-6", 9000)
	require.True(t, plan.projectionIneligible)
	plan.commit()
	require.Empty(t, globalCacheTracker.entries)

	var payload map[string]any
	require.NoError(t, json.Unmarshal(body, &payload))
	payload["cache_control"] = map[string]any{"type": "ephemeral"}
	automatic, err := json.Marshal(payload)
	require.NoError(t, err)
	profile, ok = buildK1HighCacheProfile(automatic, "claude-sonnet-4-6", 9000)
	require.True(t, ok)
	profile.rawBody = automatic
	require.True(t, requestQualifiesForPromptCacheMode(profile, true), "top-level automatic marker covers the full request")
	plan = (&GatewayService{}).prepareCacheEmulationUsage(context.Background(), account, group, automatic, "claude-sonnet-4-6", 9000)
	require.NotNil(t, plan)
	require.False(t, plan.projectionIneligible, "prepare must retain the top-level marker during qualification")
}

func TestSourceEligibilityModelMinimumBoundaries(t *testing.T) {
	for _, tc := range []struct {
		model   string
		minimum int
	}{
		{"claude-sonnet-4-6", 1024},
		{"claude-haiku-3-5", 2048},
		{"claude-haiku-4-5", 4096},
		{"opus", 4096},
		{"opusplan", 4096},
		{"claude-opus-4-5", 4096},
		{"claude-opus-4-6", 4096},
		{"claude-opus-4-7", 4096},
		{"claude-opus-4-8", 1024},
		{"claude-opus-5-5", 1024},
	} {
		t.Run(tc.model, func(t *testing.T) {
			profile := &cacheProfile{model: tc.model, rawBody: []byte(`{}`), pendingBlocks: []pendingCacheBlock{{tokens: tc.minimum - 1}}}
			require.False(t, requestQualifiesForPromptCacheMode(profile, false))
			profile.pendingBlocks[0].tokens++
			require.True(t, requestQualifiesForPromptCacheMode(profile, false))
		})
	}
}

func TestSourceEligibilityDoesNotGateUsageMultiplier(t *testing.T) {
	group, account := eligibilitySourceGroup(t, CacheStrategyKindUsageMultiplier, true)
	body := eligibilitySourceBody(t, "claude-opus-4-6", "hi", "", false, false)
	plan := (&GatewayService{}).prepareCacheEmulationUsage(context.Background(), account, group, body, "claude-opus-4-6", 1)
	require.NotNil(t, plan)
	require.False(t, plan.projectionIneligible)
	usage := ClaudeUsage{InputTokens: 10, OutputTokens: 4}
	plan.projectClaude(&usage)
	require.Equal(t, 20, usage.InputTokens)
	require.Equal(t, 4, usage.OutputTokens)
}

func TestSourceEligibilityTopLevelProbeDistinguishesPresenceFromTTL(t *testing.T) {
	for _, tc := range []struct {
		name      string
		marker    any
		qualified bool
	}{
		{"null", nil, false},
		{"empty object", map[string]any{}, true},
		{"false value", false, true},
		{"ephemeral", map[string]any{"type": "ephemeral"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			group, account := eligibilitySourceGroup(t, CacheStrategyKindPrefix, true)
			body := eligibilitySourceBody(t, "claude-sonnet-4-6", strings.Repeat("whole request is long ", 500), "", false, true)
			var payload map[string]any
			require.NoError(t, json.Unmarshal(body, &payload))
			payload["cache_control"] = tc.marker
			body, err := json.Marshal(payload)
			require.NoError(t, err)
			plan := (&GatewayService{}).prepareCacheEmulationUsage(context.Background(), account, group, body, "claude-sonnet-4-6", 4000)
			require.NotNil(t, plan)
			require.Equal(t, !tc.qualified, plan.projectionIneligible, "source request_facts probes any non-null top-level cache_control separately from TTL")
		})
	}
}
