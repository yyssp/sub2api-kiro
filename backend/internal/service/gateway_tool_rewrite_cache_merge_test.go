//go:build unit

package service

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/stretchr/testify/require"
)

func TestToolNameRestorationPreservesRawAndShapedUsageOnCompatStreams(t *testing.T) {
	for _, protocol := range []string{"chat", "responses"} {
		t.Run(protocol, func(t *testing.T) {
			c, rec, _ := newToolNameSplitContext(t)
			cfg := DefaultCacheStrategyConfig(CacheStrategyKindUsageMultiplier)
			cfg.UsageMultiplier.Input.Multiplier = 2
			cfg.UsageMultiplier.Output.Multiplier = 3
			setCachePlanContext(c, usageMultiplierPlan(cfg, []byte(`{"stream":true}`), "claude-sonnet-4-6", "anthropic_messages"))
			body := tnSSEEvent(`{"type":"message_start","message":{"id":"msg_merge","type":"message","role":"assistant","model":"claude-sonnet-4-6","content":[],"usage":{"input_tokens":100,"output_tokens":0}}}`) +
				tnSSEEvent(`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`) +
				tnSSEEvent(tnSSEDelta(t, 0, "text_delta", "text", "use analyze_")) +
				tnSSEEvent(tnSSEDelta(t, 0, "text_delta", "text", "rea01 now")) +
				tnSSEEvent(`{"type":"content_block_stop","index":0}`) +
				tnSSEEvent(`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":10,"kiro_credits":0.25}}`) +
				tnSSEEvent(`{"type":"message_stop"}`)
			resp := &http.Response{Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}
			svc := newToolNameSplitGatewayService()
			var result *ForwardResult
			var err error
			if protocol == "chat" {
				result, err = svc.handleCCStreamingFromAnthropic(resp, c, "claude-sonnet-4-6", "claude-sonnet-4-6", nil, time.Now())
				require.Equal(t, "use read now", tnClientJoined(rec.Body.String(), "choices.0.delta.content"))
			} else {
				result, err = svc.handleResponsesStreamingResponse(resp, c, "claude-sonnet-4-6", "claude-sonnet-4-6", nil, time.Now(), apicompat.ResponsesClientToolMapping{})
				require.Equal(t, "use read now", tnClientJoined(rec.Body.String(), "delta"))
			}
			require.NoError(t, err)
			require.Equal(t, 200, result.Usage.InputTokens)
			require.Equal(t, 30, result.Usage.OutputTokens)
			require.InDelta(t, 0.25, result.Usage.KiroCredits, 0.00001)
			require.NotNil(t, result.Usage.rawUsage)
			require.Equal(t, 100, result.Usage.rawUsage.InputTokens)
			require.Equal(t, 10, result.Usage.rawUsage.OutputTokens)
		})
	}
}
