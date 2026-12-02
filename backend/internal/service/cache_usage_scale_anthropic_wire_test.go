//go:build unit

package service

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func scaleAnthropicWireContext(t *testing.T, stream bool) (*gin.Context, *httptest.ResponseRecorder) {
	t.Helper()
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	plan := scaleTestPlan(t, PlatformAnthropic)
	plan.nonStream = !stream
	setCachePlanContext(ctx, plan)
	return ctx, recorder
}

func TestCacheUsageScaleAnthropicTerminalZero(t *testing.T) {
	const payload = "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":100,\"output_tokens\":10,\"cache_read_input_tokens\":200,\"cache_creation_input_tokens\":300,\"cache_creation\":{\"ephemeral_5m_input_tokens\":100,\"ephemeral_1h_input_tokens\":200}}}}\n\nevent: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"input_tokens\":0,\"output_tokens\":0,\"cache_read_input_tokens\":0,\"cache_creation_input_tokens\":0}}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"
	for _, passthrough := range []bool{false, true} {
		t.Run(fmt.Sprint(passthrough), func(t *testing.T) {
			ctx, rec := scaleAnthropicWireContext(t, true)
			response := &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(payload))}
			service := newStreamingResponseTestGatewayService()
			var result *streamingResult
			var err error
			if passthrough {
				result, err = service.handleStreamingResponseAnthropicAPIKeyPassthrough(context.Background(), response, ctx, &Account{ID: 1}, time.Now(), "model")
			} else {
				result, err = service.handleStreamingResponse(context.Background(), response, ctx, &Account{ID: 1}, time.Now(), "model", "model", false)
			}
			require.NoError(t, err)
			require.NotNil(t, result)
			require.Zero(t, result.usage.InputTokens)
			require.Zero(t, result.usage.OutputTokens)
			require.Zero(t, result.usage.CacheReadInputTokens)
			require.Zero(t, result.usage.CacheCreationInputTokens)
			require.Zero(t, result.usage.CacheCreation5mTokens)
			require.Zero(t, result.usage.CacheCreation1hTokens)
			for _, line := range strings.Split(rec.Body.String(), "\n") {
				data, ok := extractAnthropicSSEDataLine(line)
				if ok && gjson.Get(data, "type").String() == "message_delta" {
					for _, field := range []string{"input_tokens", "output_tokens", "cache_read_input_tokens", "cache_creation_input_tokens", "cache_creation.ephemeral_5m_input_tokens", "cache_creation.ephemeral_1h_input_tokens"} {
						require.Zero(t, gjson.Get(data, "usage."+field).Int(), field)
					}
				}
			}
		})
	}
}

func TestCacheUsageScaleAnthropicRawPatchPresence(t *testing.T) {
	service := &GatewayService{}
	usage := ClaudeUsage{InputTokens: 100, OutputTokens: 10, CacheReadInputTokens: 20, CacheCreationInputTokens: 30, CacheCreation5mTokens: 10, CacheCreation1hTokens: 20}
	mergeSSEUsagePatch(&usage, service.extractSSEUsagePatch(map[string]any{"type": "message_delta", "usage": map[string]any{"output_tokens": 0}}, true))
	require.Equal(t, 100, usage.InputTokens)
	require.Zero(t, usage.OutputTokens)
	require.Equal(t, 20, usage.CacheReadInputTokens)
	require.Equal(t, 30, usage.CacheCreationInputTokens)
	parseRawAnthropicUsageNode(gjson.Parse(`{"cache_creation_input_tokens":0,"cache_creation":{"ephemeral_5m_input_tokens":999,"ephemeral_1h_input_tokens":999}}`), &usage)
	require.Zero(t, usage.CacheCreationInputTokens)
	require.Zero(t, usage.CacheCreation5mTokens)
	require.Zero(t, usage.CacheCreation1hTokens)
	require.Zero(t, usage.billingUsageTokens().CacheCreationTokens)
}

func TestCacheUsageScaleAnthropicNonStreamingExplicitZero(t *testing.T) {
	for _, passthrough := range []bool{false, true} {
		t.Run(fmt.Sprint(passthrough), func(t *testing.T) {
			ctx, _ := scaleAnthropicWireContext(t, false)
			body := `{"id":"msg_zero","type":"message","role":"assistant","content":[{"type":"text","text":"present"}],"usage":{"input_tokens":0,"output_tokens":0,"cache_read_input_tokens":0,"cached_tokens":999,"cache_creation_input_tokens":0,"cache_creation":{"ephemeral_5m_input_tokens":999,"ephemeral_1h_input_tokens":999}}}`
			response := &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}
			service := newStreamingResponseTestGatewayService()
			var usage *ClaudeUsage
			var err error
			if passthrough {
				usage, err = service.handleNonStreamingResponseAnthropicAPIKeyPassthrough(context.Background(), response, ctx, &Account{ID: 1})
			} else {
				usage, err = service.handleNonStreamingResponse(context.Background(), response, ctx, &Account{ID: 1}, "model", "model")
			}
			require.NoError(t, err)
			require.Zero(t, usage.InputTokens)
			require.Zero(t, usage.OutputTokens)
			require.Zero(t, usage.CacheReadInputTokens)
			require.Zero(t, usage.CacheCreationInputTokens)
			require.Zero(t, usage.CacheCreation5mTokens)
			require.Zero(t, usage.CacheCreation1hTokens)
			require.Zero(t, usage.rawUsage.UpstreamTokens.CacheCreationTokens)
		})
	}
}

func TestCacheUsageScaleAnthropicTTLOverridesIgnored(t *testing.T) {
	for _, mode := range []string{"account/5m", "account/1h", "global", "account/1h/global"} {
		for _, route := range []string{"nonstream", "stream", "passthrough-nonstream", "passthrough-stream"} {
			t.Run(mode+"/"+route, func(t *testing.T) {
				account, settings, _ := cacheTTLOverrideBoundaryAccount(t, mode)
				stream := strings.HasSuffix(route, "stream") && !strings.HasSuffix(route, "nonstream")
				ctx, rec := scaleAnthropicWireContext(t, stream)
				test := cacheTTLOverrideBoundaryCase{snapshots: []string{`{"cache_creation_input_tokens":300,"cache_creation":{"ephemeral_5m_input_tokens":100,"ephemeral_1h_input_tokens":200}}`}, aggregate: 300, present: true, ttl5m: 100, ttl1h: 200}
				payload := cacheTTLOverrideBoundaryResponse(test, stream, 7)
				response := &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(payload))}
				service := &GatewayService{cfg: &config.Config{}, rateLimitService: &RateLimitService{}, settingService: settings}
				var usage *ClaudeUsage
				var err error
				if stream {
					var result *streamingResult
					if strings.HasPrefix(route, "passthrough") {
						result, err = service.handleStreamingResponseAnthropicAPIKeyPassthrough(context.Background(), response, ctx, account, time.Now(), "k3")
					} else {
						result, err = service.handleStreamingResponse(context.Background(), response, ctx, account, time.Now(), "k3", "k3", false)
					}
					require.NoError(t, err)
					require.NotNil(t, result)
					usage = result.usage
				} else if strings.HasPrefix(route, "passthrough") {
					usage, err = service.handleNonStreamingResponseAnthropicAPIKeyPassthrough(context.Background(), response, ctx, account)
				} else {
					usage, err = service.handleNonStreamingResponse(context.Background(), response, ctx, account, "k3", "k3")
				}
				require.NoError(t, err)
				require.Equal(t, 300, usage.CacheCreationInputTokens)
				require.Equal(t, 100, usage.CacheCreation5mTokens)
				require.Equal(t, 200, usage.CacheCreation1hTokens)
				require.NotEmpty(t, rec.Body.String())
				require.Equal(t, 100, usage.rawUsage.UpstreamTokens.CacheCreation5mTokens)
				require.Equal(t, 200, usage.rawUsage.UpstreamTokens.CacheCreation1hTokens)
				assertScaleAnthropicRecordTTL(t, *usage, account, settings)
			})
		}
	}
}

func assertScaleAnthropicRecordTTL(t *testing.T, usage ClaudeUsage, account *Account, settings *SettingService) {
	t.Helper()
	id := int64(915019)
	cfg := DefaultCacheStrategyConfig(CacheStrategyKindUsageScale)
	GlobalCacheStrategyRegistry().Put(&CacheStrategy{ID: id, Enabled: true, Config: cfg})
	t.Cleanup(func() { GlobalCacheStrategyRegistry().Delete(id) })
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	billingRepo := &openAIRecordUsageBillingRepoStub{}
	svc := newGatewayRecordUsageServiceWithBillingRepoForTest(usageRepo, billingRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{})
	svc.settingService = settings
	svc.billingService = newTestBillingServiceWithPrices(map[string]*ModelPricing{"claude-sonnet-4": {InputPricePerToken: .001, OutputPricePerToken: .002, CacheCreationPricePerToken: .002, SupportsCacheBreakdown: true, CacheCreation5mPrice: .002, CacheCreation1hPrice: .004}})
	groupID := int64(10)
	result := &ForwardResult{RequestID: "scale_ttl", Model: "claude-sonnet-4", UpstreamModel: "claude-sonnet-4", Usage: usage}
	require.NoError(t, svc.RecordUsage(context.Background(), &RecordUsageInput{Result: result, APIKey: &APIKey{ID: 501, GroupID: &groupID, Group: &Group{ID: groupID, Platform: PlatformAnthropic, RateMultiplier: 1, CacheStrategyID: &id}}, User: &User{ID: 601}, Account: account}))
	require.NotNil(t, usageRepo.lastLog)
	require.False(t, usageRepo.lastLog.CacheTTLOverridden)
	require.Equal(t, 100, usageRepo.lastLog.CacheCreation5mTokens)
	require.Equal(t, 200, usageRepo.lastLog.CacheCreation1hTokens)
	require.InDelta(t, 1.0, usageRepo.lastLog.CacheCreationCost, 1e-12)
}

func TestCacheUsageScaleAnthropicCompatTerminalZero(t *testing.T) {
	payload := strings.Join([]string{
		`event: message_start`,
		`data: {"type":"message_start","message":{"id":"m","type":"message","role":"assistant","content":[],"model":"model","usage":{"input_tokens":100,"output_tokens":10,"cache_read_input_tokens":200,"cache_creation_input_tokens":300}}}`,
		``, `event: content_block_start`, `data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":"real content"}}`,
		``, `event: message_delta`, `data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"input_tokens":0,"output_tokens":0,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}`,
		``, `event: message_stop`, `data: {"type":"message_stop"}`, ``, ``,
	}, "\n")
	for _, wire := range []string{"chat", "responses"} {
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/%t", wire, stream), func(t *testing.T) {
				c, rec := scaleAnthropicWireContext(t, stream)
				resp := &http.Response{Header: http.Header{}, Body: io.NopCloser(strings.NewReader(payload))}
				svc := &GatewayService{}
				var result *ForwardResult
				var err error
				if wire == "chat" {
					if stream {
						result, err = svc.handleCCStreamingFromAnthropic(resp, c, "model", "model", nil, time.Now())
					} else {
						result, err = svc.handleCCBufferedFromAnthropic(resp, c, "model", "model", nil, time.Now())
					}
				} else if stream {
					result, err = svc.handleResponsesStreamingResponse(resp, c, "model", "model", nil, time.Now(), apicompat.ResponsesClientToolMapping{})
				} else {
					result, err = svc.handleResponsesBufferedStreamingResponse(resp, c, "model", "model", nil, time.Now(), apicompat.ResponsesClientToolMapping{})
				}
				require.NoError(t, err)
				require.Zero(t, result.Usage.InputTokens)
				require.Zero(t, result.Usage.OutputTokens)
				require.Zero(t, result.Usage.CacheReadInputTokens)
				require.Zero(t, result.Usage.CacheCreationInputTokens)
				require.NotEmpty(t, rec.Body.String())
			})
		}
	}
}
