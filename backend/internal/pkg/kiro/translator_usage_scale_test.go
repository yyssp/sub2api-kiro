package kiro

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestKiroTrustUpstreamUsageWire(t *testing.T) {
	for _, mode := range []string{"missing", "counters", "final-zero", "partial"} {
		t.Run(mode, func(t *testing.T) {
			makeStream := func() *bytes.Buffer {
				var stream bytes.Buffer
				_, _ = stream.Write(buildEventStreamFrame(t, "assistantResponseEvent", map[string]any{"assistantResponseEvent": map[string]any{"content": strings.Repeat("real output content ", 40)}}))
				if mode != "missing" {
					_, _ = stream.Write(buildEventStreamFrame(t, "messageMetadataEvent", map[string]any{"messageMetadataEvent": map[string]any{"tokenUsage": map[string]any{
						"uncachedInputTokens": 120, "outputTokens": 80, "cacheReadInputTokens": 300,
						"cacheCreationInputTokens": 100, "cacheCreation5mInputTokens": 60, "cacheCreation1hInputTokens": 40,
					}}}))
				}
				if mode == "final-zero" {
					_, _ = stream.Write(buildEventStreamFrame(t, "usageEvent", map[string]any{"usageEvent": map[string]any{
						"inputTokens": 0, "outputTokens": 0, "cacheReadInputTokens": 0, "cacheCreationInputTokens": 0,
						"cacheCreation5mInputTokens": 0, "cacheCreation1hInputTokens": 0,
					}}))
					_, _ = stream.Write(buildEventStreamFrame(t, "messageMetadataEvent", map[string]any{"messageMetadataEvent": map[string]any{"tokenUsage": map[string]any{
						"uncachedInputTokens": 0, "outputTokens": 0, "cacheReadInputTokens": 0, "cacheCreationInputTokens": 0,
						"cacheCreation5mInputTokens": 0, "cacheCreation1hInputTokens": 0,
					}}}))
				}
				if mode == "partial" {
					_, _ = stream.Write(buildEventStreamFrame(t, "usageEvent", map[string]any{"usageEvent": map[string]any{"outputTokens": 81}}))
				}
				_, _ = stream.Write(buildEventStreamFrame(t, "contextUsageEvent", map[string]any{"contextUsageEvent": map[string]any{"contextUsagePercentage": 50}}))
				_, _ = stream.Write(buildEventStreamFrame(t, "meteringEvent", map[string]any{"meteringEvent": map[string]any{"usage": 0.0283}}))
				_, _ = stream.Write(buildEventStreamFrame(t, "messageStopEvent", map[string]any{"messageStopEvent": map[string]any{"stop_reason": "end_turn"}}))
				return &stream
			}
			request := KiroRequestContext{
				TrustUpstreamUsage: true, EstimatedInputTokens: 9999, MaxOutputTokens: 1,
				CacheEmulationUsage: &Usage{InputTokens: 1, CacheReadInputTokens: 8888, OutputTokens: 999},
			}
			want := Usage{KiroCredits: 0.0283}
			if mode == "counters" || mode == "partial" {
				want.InputTokens, want.OutputTokens, want.CacheReadInputTokens = 120, 80, 300
				want.CacheCreationInputTokens, want.CacheCreation5mInputTokens, want.CacheCreation1hInputTokens = 100, 60, 40
				if mode == "partial" {
					want.OutputTokens = 81
				}
				want.TotalTokens = want.InputTokens + want.OutputTokens + want.CacheReadInputTokens + want.CacheCreationInputTokens
			}
			parsed, err := ParseNonStreamingEventStreamWithContext(makeStream(), "claude-sonnet-4-5", request)
			require.NoError(t, err)
			require.Equal(t, want, parsed.Usage)
			require.Equal(t, int64(want.OutputTokens), gjson.GetBytes(parsed.ResponseBody, "usage.output_tokens").Int())
			require.Equal(t, int64(want.CacheCreation1hInputTokens), gjson.GetBytes(parsed.ResponseBody, "usage.cache_creation.ephemeral_1h_input_tokens").Int())
			var wire bytes.Buffer
			streamed, err := StreamEventStreamAsAnthropicWithContext(context.Background(), makeStream(), &wire, "claude-sonnet-4-5", 7777, request)
			require.NoError(t, err)
			require.Equal(t, want, streamed.Usage)
			var final gjson.Result
			for _, line := range strings.Split(wire.String(), "\n") {
				if strings.HasPrefix(line, "data: ") {
					frame := gjson.Parse(strings.TrimPrefix(line, "data: "))
					if frame.Get("type").String() == "message_delta" {
						final = frame.Get("usage")
					}
					if frame.Get("type").String() == "message_start" {
						require.Zero(t, frame.Get("message.usage.input_tokens").Int(), "initial usage must not inherit fallback input")
						require.Zero(t, frame.Get("message.usage.cache_read_input_tokens").Int(), "initial usage must not inherit simulated cache")
					}
				}
			}
			require.True(t, final.Exists())
			require.Equal(t, int64(want.InputTokens), final.Get("input_tokens").Int())
			require.Equal(t, int64(want.OutputTokens), final.Get("output_tokens").Int())
			require.Equal(t, int64(want.CacheReadInputTokens), final.Get("cache_read_input_tokens").Int())
			require.Equal(t, int64(want.CacheCreationInputTokens), final.Get("cache_creation_input_tokens").Int())
			require.True(t, final.Get("cache_read_input_tokens").Exists(), "terminal explicit zero must clear earlier counters")
		})
	}
}

func TestKiroTrustUpstreamUsageInterruptedStreamDoesNotEstimate(t *testing.T) {
	var stream bytes.Buffer
	_, _ = stream.Write(buildEventStreamFrame(t, "assistantResponseEvent", map[string]any{"assistantResponseEvent": map[string]any{"content": "visible answer before upstream fails"}}))
	_, _ = stream.Write(buildExceptionFrame(t, "InternalServerException", "failed"))
	var wire bytes.Buffer
	_, err := StreamEventStreamAsAnthropicWithContext(context.Background(), &stream, &wire, "claude-sonnet-4-5", 7777, KiroRequestContext{TrustUpstreamUsage: true})
	var upstream *KiroUpstreamException
	require.ErrorAs(t, err, &upstream)
	require.NotNil(t, upstream.PartialUsage)
	require.Zero(t, upstream.PartialUsage.InputTokens)
	require.Zero(t, upstream.PartialUsage.OutputTokens)
}
