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
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestK1DiagnosticPassthroughSSEError(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, prefix := range []string{"", "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":12000,\"output_tokens\":0}}}\n\n"} {
		t.Run(map[bool]string{true: "error_only", false: "message_start_then_error"}[prefix == ""], func(t *testing.T) {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
			svc := &GatewayService{cfg: &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}}}
			resp := &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(prefix + "event: error\ndata: {\"type\":\"error\",\"status\":429,\"error\":{\"type\":\"rate_limit_error\",\"message\":\"retry\"}}\n\n"))}
			result, err := svc.handleStreamingResponseAnthropicAPIKeyPassthrough(context.Background(), resp, c, &Account{ID: 1, Platform: PlatformAnthropic}, time.Now(), "claude-opus-4-6")
			require.Error(t, err)
			var failover *UpstreamFailoverError
			require.ErrorAs(t, err, &failover, "SSE 429 before semantic output must permit failover; result=%+v wire=%q", result, rec.Body.String())
			require.Equal(t, 429, failover.StatusCode)
			require.Empty(t, rec.Body.String(), "failed stream must not be committed")
		})
	}
}

func TestK1PassthroughReplyEvidenceMatrix(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name, content string
		empty         bool
	}{
		{"text", `{"type":"content_block_delta","delta":{"type":"text_delta","text":"actual answer"}}`, false},
		{"thinking", `{"type":"content_block_delta","delta":{"type":"thinking_delta","thinking":"reasoning"}}`, false},
		{"tool", `{"type":"content_block_start","content_block":{"type":"tool_use","name":"lookup","input":{}}}`, false},
		{"redacted", `{"type":"content_block_start","content_block":{"type":"redacted_thinking","data":"opaque"}}`, false},
		{"empty", "", true},
		{"whitespace", `{"type":"content_block_delta","delta":{"type":"text_delta","text":"  "}}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := DefaultCacheStrategyConfig(CacheStrategyKindUsageMultiplier)
			cfg.UsageMultiplier.Output.Multiplier = 2
			p := usageMultiplierPlan(cfg, []byte(`{"stream":true,"max_tokens":128}`), "claude-sonnet-4-6", "anthropic_messages")
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest("POST", "/v1/messages", nil)
			setCachePlanContext(c, p)
			body := "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":100,\"output_tokens\":0}}}\n\n"
			if tc.content != "" {
				body += "data: " + tc.content + "\n\n"
			}
			body += "event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":0}}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"
			svc := &GatewayService{cfg: &config.Config{}}
			r, err := svc.handleStreamingResponseAnthropicAPIKeyPassthrough(context.Background(), &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, c, &Account{ID: 1}, time.Now(), "claude-sonnet-4-6")
			require.NoError(t, err)
			require.NotNil(t, r.usage.rawUsage)
			require.Equal(t, tc.empty, r.usage.rawUsage.EmptyResponse)
			require.Zero(t, r.usage.rawUsage.UpstreamTokens.OutputTokens)
			if tc.empty {
				require.Zero(t, r.usage.OutputTokens)
			} else {
				require.Positive(t, r.usage.OutputTokens)
				require.Equal(t, r.usage.rawUsage.OutputTokens*2, r.usage.OutputTokens)
			}
		})
	}
}

func TestK1FinalZeroOverridesMessageStartPlaceholder(t *testing.T) {
	u := &ClaudeUsage{}
	parseSSEUsagePassthrough(`{"type":"message_start","message":{"usage":{"input_tokens":100,"output_tokens":1}}}`, u)
	require.Equal(t, 1, u.OutputTokens)
	parseSSEUsagePassthrough(`{"type":"message_delta","usage":{"output_tokens":0}}`, u)
	require.Zero(t, u.OutputTokens)
	cfg := DefaultCacheStrategyConfig(CacheStrategyKindUsageMultiplier)
	p := usageMultiplierPlan(cfg, []byte(`{"stream":true}`), "claude-sonnet-4-6", "anthropic_messages")
	p.outputEvidence = &usageOutputEvidence{final: true}
	p.projectClaude(u)
	require.True(t, u.rawUsage.EmptyResponse)
	require.Zero(t, u.OutputTokens)
}

func TestK1PassthroughPostOutputErrorNeverFailsOver(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest("POST", "/v1/messages", nil)
	body := "data: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"already delivered\"}}\n\nevent: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"rate_limit_error\",\"message\":\"private upstream\"}}\n\n"
	svc := &GatewayService{cfg: &config.Config{}}
	_, err := svc.handleStreamingResponseAnthropicAPIKeyPassthrough(context.Background(), &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, c, &Account{ID: 1}, time.Now(), "claude-sonnet-4-6")
	require.Error(t, err)
	var retry *UpstreamFailoverError
	require.NotErrorAs(t, err, &retry)
	require.Contains(t, rec.Body.String(), "already delivered")
	require.NotContains(t, rec.Body.String(), "private upstream")
	require.NotContains(t, rec.Body.String(), `"type":"error"`)
}

func TestK1PreOutputGuardBoundsMetadata(t *testing.T) {
	guard := anthropicStreamGuard{limit: 128}
	for i := 0; i < 4; i++ {
		wire, err := guard.stage(strings.Repeat("x", 32), false)
		require.NoError(t, err)
		require.Empty(t, wire)
	}
	_, err := guard.stage("x", false)
	require.ErrorIs(t, err, errSSETransportLimit)
	require.False(t, guard.started)
}

func TestK1MissingUsageAtRealStopRepairsWireAndBilling(t *testing.T) {
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest("POST", "/v1/messages", nil)
	cfg := DefaultCacheStrategyConfig(CacheStrategyKindUsageMultiplier)
	cfg.UsageMultiplier.Output.Multiplier = 2
	p := usageMultiplierPlan(cfg, []byte(`{"stream":true}`), "claude-sonnet-4-6", "anthropic_messages")
	setCachePlanContext(c, p)
	body := "data: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":100,\"output_tokens\":0}}}\n\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"actual response without final usage\"}}\n\ndata: {\"type\":\"message_stop\"}\n\n"
	svc := &GatewayService{cfg: &config.Config{}}
	result, err := svc.handleStreamingResponseAnthropicAPIKeyPassthrough(context.Background(), &http.Response{Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, c, &Account{ID: 1}, time.Now(), "claude-sonnet-4-6")
	require.NoError(t, err)
	require.Positive(t, result.usage.OutputTokens)
	require.Zero(t, result.usage.rawUsage.UpstreamTokens.OutputTokens)
	require.Contains(t, rec.Body.String(), `"output_tokens":`+fmt.Sprint(result.usage.OutputTokens))
	require.Less(t, strings.Index(rec.Body.String(), "event: message_delta"), strings.Index(rec.Body.String(), `"type":"message_stop"`))
}

func TestK1PreOutputCancellationClosesUpstream(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest("POST", "/v1/messages", nil).WithContext(ctx)
	reader, writer := io.Pipe()
	defer func() { _ = writer.Close() }()
	svc := &GatewayService{cfg: &config.Config{}}
	go func() { time.Sleep(10 * time.Millisecond); cancel() }()
	_, err := svc.handleStreamingResponseAnthropicAPIKeyPassthrough(ctx, &http.Response{Header: http.Header{}, Body: reader}, c, &Account{ID: 1}, time.Now(), "claude-sonnet-4-6")
	require.ErrorIs(t, err, context.Canceled)
	require.Empty(t, rec.Body.String())
	_, err = writer.Write([]byte("x"))
	require.Error(t, err)
}

func TestK1FirstOutputTimeoutRespectsRetrySwitch(t *testing.T) {
	for _, retry := range []bool{false, true} {
		t.Run(fmt.Sprint(retry), func(t *testing.T) {
			cfg := DefaultCacheStrategyConfig(CacheStrategyKindUsageMultiplier)
			timeout := 1
			cfg.Stream = &CacheStreamPolicy{PreOutputRetryEnabled: &retry, FirstOutputTimeoutSeconds: &timeout}
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest("POST", "/v1/messages", nil)
			setCachePlanContext(c, usageMultiplierPlan(cfg, []byte(`{"stream":true}`), "claude-sonnet-4-6", "anthropic_messages"))
			reader, writer := io.Pipe()
			defer func() { _ = writer.Close() }()
			go func() {
				_, _ = io.WriteString(writer, "data: {\"type\":\"ping\"}\n\n")
			}()
			_, err := (&GatewayService{cfg: &config.Config{}}).handleStreamingResponseAnthropicAPIKeyPassthrough(context.Background(), &http.Response{Header: http.Header{}, Body: reader}, c, &Account{ID: 1}, time.Now(), "claude-sonnet-4-6")
			require.Error(t, err)
			var failover *UpstreamFailoverError
			if retry {
				require.ErrorAs(t, err, &failover)
			} else {
				require.NotErrorAs(t, err, &failover)
			}
		})
	}
}
