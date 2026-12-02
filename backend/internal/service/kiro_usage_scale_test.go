//go:build unit

package service

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestKiroUsageScaleForwardMessagesTrustsRawCounters(t *testing.T) {
	for _, stream := range []bool{false, true} {
		for _, counters := range []bool{false, true} {
			t.Run(fmt.Sprintf("stream=%t/counters=%t", stream, counters), func(t *testing.T) {
				resetCacheTracker()
				t.Cleanup(resetCacheTracker)
				id := int64(916003)
				cfg := DefaultCacheStrategyConfig(CacheStrategyKindUsageScale)
				cfg.UsageScale.Input.Multiplier = .5
				cfg.UsageScale.Output.Multiplier = 0
				cfg.UsageScale.CacheRead.Multiplier = 2
				cfg.UsageScale.CacheCreation.Multiplier = .5
				GlobalCacheStrategyRegistry().Put(&CacheStrategy{ID: id, Enabled: true, Config: cfg})
				t.Cleanup(func() { GlobalCacheStrategyRegistry().Delete(id) })
				group := &Group{ID: id, Platform: PlatformAnthropic, CacheStrategyID: &id}
				var upstream bytes.Buffer
				upstream.Write(buildKiroEventStreamFrame(t, "assistantResponseEvent", map[string]any{"assistantResponseEvent": map[string]any{"content": "real visible answer"}}))
				if counters {
					upstream.Write(buildKiroEventStreamFrame(t, "messageMetadataEvent", map[string]any{"messageMetadataEvent": map[string]any{"tokenUsage": map[string]any{
						"uncachedInputTokens": 200, "outputTokens": 10, "cacheReadInputTokens": 300, "cacheCreationInputTokens": 100,
						"cacheCreation5mInputTokens": 60, "cacheCreation1hInputTokens": 40,
					}}}))
				}
				upstream.Write(buildKiroEventStreamFrame(t, "contextUsageEvent", map[string]any{"contextUsageEvent": map[string]any{"contextUsagePercentage": 10}}))
				upstream.Write(buildKiroEventStreamFrame(t, "messageStopEvent", map[string]any{"messageStopEvent": map[string]any{"stop_reason": "end_turn"}}))
				svc, account := newKiroStreamTestService(t, upstream.Bytes())
				body := []byte(fmt.Sprintf(`{"model":"claude-sonnet-4-6","stream":%t,"max_tokens":1024,"messages":[{"role":"user","content":"hello"}]}`, stream))
				parsed, err := ParseGatewayRequest(NewRequestBodyRef(body), PlatformAnthropic)
				require.NoError(t, err)
				parsed.Group = group
				c, rec := newKiroErrorReportingTestContext("/v1/messages", body)
				SetCacheGroupContext(c, group)
				result, err := svc.forwardKiroMessages(context.Background(), c, account, parsed, time.Now())
				require.NoError(t, err)
				wantInput, wantRead, wantWrite := 0, 0, 0
				if counters {
					wantInput, wantRead, wantWrite = 100, 600, 50
				}
				require.Equal(t, wantInput, result.Usage.InputTokens)
				require.Zero(t, result.Usage.OutputTokens)
				require.Equal(t, wantRead, result.Usage.CacheReadInputTokens)
				require.Equal(t, wantWrite, result.Usage.CacheCreationInputTokens)
				var wire gjson.Result
				if stream {
					for _, line := range strings.Split(rec.Body.String(), "\n") {
						if strings.HasPrefix(line, "data: ") {
							frame := gjson.Parse(strings.TrimPrefix(line, "data: "))
							if frame.Get("type").String() == "message_delta" {
								wire = frame.Get("usage")
							}
						}
					}
				} else {
					wire = gjson.Get(rec.Body.String(), "usage")
				}
				require.Equal(t, int64(wantInput), wire.Get("input_tokens").Int())
				require.Equal(t, int64(wantRead), wire.Get("cache_read_input_tokens").Int())
				require.Equal(t, int64(wantWrite), wire.Get("cache_creation_input_tokens").Int())
				require.Zero(t, wire.Get("output_tokens").Int())
				require.Empty(t, globalCacheTracker.entries)
				require.Empty(t, globalCacheTracker.controls)
			})
		}
	}
}
