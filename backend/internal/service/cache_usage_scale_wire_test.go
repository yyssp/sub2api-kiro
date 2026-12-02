//go:build unit

package service

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestCacheUsageScaleGeminiNativeWire(t *testing.T) {
	for _, stream := range []bool{false, true} {
		for _, output := range []int{0, 1200} {
			group, account := geminiCacheTestGroup(t, CacheStrategyKindUsageScale)
			cfg := DefaultCacheStrategyConfigForProtocol(CacheStrategyKindUsageScale, PlatformGemini)
			cfg.UsageScale.Input.Multiplier = .5
			cfg.UsageScale.CacheRead.Multiplier = 2
			cfg.UsageScale.CacheRead.MaxTokens = 7500
			cfg.UsageScale.Output = CacheUsageScaleRule{Condition: "gte", ThresholdTokens: 1200, Multiplier: 1.5, MaxTokens: 1700}
			GlobalCacheStrategyRegistry().Put(&CacheStrategy{ID: *group.CacheStrategyID, Enabled: true, Revision: 2, Config: cfg})
			reply := `{"candidates":[{"content":{"role":"model","parts":[{"text":"nonempty text must not estimate zero usage"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":6000,"cachedContentTokenCount":4000,"candidatesTokenCount":1000,"thoughtsTokenCount":200,"totalTokenCount":7200}}`
			if output == 0 {
				reply = `{"candidates":[{"content":{"role":"model","parts":[{"text":"nonempty text must not estimate zero usage"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":0,"cachedContentTokenCount":0,"candidatesTokenCount":0,"thoughtsTokenCount":0,"totalTokenCount":0}}`
			}
			contentType, action := "application/json", "generateContent"
			if stream {
				reply = "data: " + reply + "\n\n"
				contentType, action = "text/event-stream", "streamGenerateContent"
			}
			c, rec := newGeminiNativeTestContext(t)
			SetCacheGroupContext(c, group)
			result, err := newGeminiSignalService(contentType, reply).ForwardNative(context.Background(), c, account, "gemini-2.5-pro", action, stream, []byte(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`))
			require.NoError(t, err)
			meta := gjson.Get(strings.TrimPrefix(strings.TrimSpace(rec.Body.String()), "data: "), "usageMetadata")
			if output == 0 {
				require.Zero(t, result.Usage.InputTokens)
				require.Zero(t, result.Usage.OutputTokens)
				require.Equal(t, int64(0), meta.Get("totalTokenCount").Int())
			} else {
				require.Equal(t, 1000, result.Usage.InputTokens)
				require.Equal(t, 7500, result.Usage.CacheReadInputTokens)
				require.Equal(t, 1700, result.Usage.OutputTokens)
				require.Equal(t, int64(8500), meta.Get("promptTokenCount").Int())
				require.Equal(t, int64(1700), meta.Get("candidatesTokenCount").Int()+meta.Get("thoughtsTokenCount").Int())
				require.Equal(t, int64(10200), meta.Get("totalTokenCount").Int())
			}
			require.Empty(t, globalCacheTracker.entries)
			require.Empty(t, globalCacheTracker.controls)
		}
	}
}

func TestCacheUsageScaleAnthropicSSEMatchesFinalUsage(t *testing.T) {
	p := scaleTestPlan(t, PlatformAnthropic)
	p.profile.policy.UsageScale.Output = CacheUsageScaleRule{Condition: "gt", ThresholdTokens: 1000, Multiplier: 1.5, MaxTokens: 1400}
	p.profile.policy.UsageScale.CacheCreation.Multiplier = .5
	for _, output := range []int{0, 1000, 1001, 2000} {
		raw := ClaudeUsage{InputTokens: 0, OutputTokens: output, CacheCreationInputTokens: 1000, CacheCreation5mTokens: 600, CacheCreation1hTokens: 400}
		event := map[string]any{"type": "message_delta", "usage": map[string]any{"output_tokens": output}}
		require.True(t, rewriteClaudeSSEUsageEvent(event, &raw, p))
		final := raw
		p.projectClaude(&final)
		usage := event["usage"].(map[string]any)
		require.Equal(t, final.InputTokens, usage["input_tokens"])
		require.Equal(t, final.OutputTokens, usage["output_tokens"])
		require.Equal(t, final.CacheCreationInputTokens, usage["cache_creation_input_tokens"])
		require.Zero(t, final.InputTokens)
		require.Equal(t, 300, final.CacheCreation5mTokens)
		require.Equal(t, 200, final.CacheCreation1hTokens)
	}
}

func TestCacheUsageScaleGeminiImagesAndCumulativeFrames(t *testing.T) {
	p := scaleTestPlan(t, PlatformGemini)
	p.profile.policy.UsageScale.Input.Multiplier = .5
	p.profile.policy.UsageScale.CacheRead.Multiplier = 2
	p.profile.policy.UsageScale.Output = CacheUsageScaleRule{Condition: "gt", ThresholdTokens: 1000, Multiplier: .5, MaxTokens: 2000}
	c, _ := newGeminiNativeTestContext(t)
	setCachePlanContext(c, p)
	first := []byte(`{"usageMetadata":{"promptTokenCount":6000,"cachedContentTokenCount":4000,"candidatesTokenCount":800,"thoughtsTokenCount":200,"promptTokensDetails":[{"modality":"TEXT","tokenCount":5000},{"modality":"IMAGE","tokenCount":1000}],"cacheTokensDetails":[{"modality":"TEXT","tokenCount":4000}],"candidatesTokensDetails":[{"modality":"TEXT","tokenCount":600},{"modality":"IMAGE","tokenCount":200}]}}`)
	body, usage := shapeGeminiResponse(c, first)
	require.Equal(t, 1000, usage.InputTokens)
	require.Equal(t, 8000, usage.CacheReadInputTokens)
	require.Equal(t, 1000, usage.OutputTokens)
	require.Equal(t, 200, usage.ImageOutputTokens)
	require.Equal(t, int64(9000), gjson.GetBytes(body, "usageMetadata.promptTokensDetails.0.tokenCount").Int()+gjson.GetBytes(body, "usageMetadata.promptTokensDetails.1.tokenCount").Int())
	second := []byte(`{"usageMetadata":{"candidatesTokenCount":801,"thoughtsTokenCount":200,"candidatesTokensDetails":[{"modality":"TEXT","tokenCount":600},{"modality":"IMAGE","tokenCount":201}]}}`)
	body, usage = shapeGeminiResponse(c, second)
	require.Equal(t, 1000, usage.InputTokens)
	require.Equal(t, 8000, usage.CacheReadInputTokens)
	require.Equal(t, 501, usage.OutputTokens)
	require.Equal(t, int(gjson.GetBytes(body, "usageMetadata.candidatesTokensDetails.1.tokenCount").Int()), usage.ImageOutputTokens)
	require.Equal(t, gjson.GetBytes(body, "usageMetadata.candidatesTokenCount").Int(), gjson.GetBytes(body, "usageMetadata.candidatesTokensDetails.0.tokenCount").Int()+gjson.GetBytes(body, "usageMetadata.candidatesTokensDetails.1.tokenCount").Int())
	body, usage = shapeGeminiResponse(c, []byte(`{"usageMetadata":{"promptTokenCount":0,"cachedContentTokenCount":0,"candidatesTokenCount":0,"thoughtsTokenCount":0,"candidatesTokensDetails":[]}}`))
	require.Zero(t, usage.InputTokens)
	require.Zero(t, usage.CacheReadInputTokens)
	require.Zero(t, usage.OutputTokens)
	require.Zero(t, usage.ImageOutputTokens)
	require.Zero(t, gjson.GetBytes(body, "usageMetadata.totalTokenCount").Int())
}
