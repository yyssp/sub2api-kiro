package service

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type anthropicForwardResponseQueue struct {
	responses []*http.Response
	calls     int
}

func (u *anthropicForwardResponseQueue) Do(req *http.Request, proxy string, id int64, concurrency int) (*http.Response, error) {
	return u.next()
}

func (u *anthropicForwardResponseQueue) DoWithTLS(req *http.Request, proxy string, id int64, concurrency int, profile *tlsfingerprint.Profile) (*http.Response, error) {
	return u.next()
}

func (u *anthropicForwardResponseQueue) next() (*http.Response, error) {
	if u.calls >= len(u.responses) {
		return nil, io.ErrUnexpectedEOF
	}
	resp := u.responses[u.calls]
	u.calls++
	return resp, nil
}

func anthropicFilteredToolOutputHTTPResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": {"application/json"}, "X-Request-Id": {"filtered-tool-output"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func TestGenericAnthropicAPIKeyForwardStopsFilteredToolOutputBeforeRetryOrFailoverEffects(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tests := []struct {
		name        string
		customCodes []any
		responses   []*http.Response
		wantCalls   int
	}{
		{
			name:        "before same account retry",
			customCodes: []any{float64(http.StatusTooManyRequests)},
			responses:   []*http.Response{anthropicFilteredToolOutputHTTPResponse(http.StatusBadGateway, filteredToolOutputBody)},
			wantCalls:   1,
		},
		{
			name:        "before ordinary failover",
			customCodes: []any{float64(http.StatusBadGateway)},
			responses:   []*http.Response{anthropicFilteredToolOutputHTTPResponse(http.StatusBadGateway, filteredToolOutputBody)},
			wantCalls:   1,
		},
		{
			name:        "after retry exhaustion",
			customCodes: []any{float64(http.StatusTooManyRequests)},
			responses: []*http.Response{
				anthropicFilteredToolOutputHTTPResponse(http.StatusBadGateway, `{"type":"error","error":{"type":"api_error","message":"ordinary upstream failure"}}`),
				anthropicFilteredToolOutputHTTPResponse(http.StatusBadGateway, `{"type":"error","error":{"type":"api_error","message":"ordinary upstream failure"}}`),
				anthropicFilteredToolOutputHTTPResponse(http.StatusBadGateway, `{"type":"error","error":{"type":"api_error","message":"ordinary upstream failure"}}`),
				anthropicFilteredToolOutputHTTPResponse(http.StatusBadGateway, `{"type":"error","error":{"type":"api_error","message":"ordinary upstream failure"}}`),
				anthropicFilteredToolOutputHTTPResponse(http.StatusBadGateway, filteredToolOutputBody),
			},
			wantCalls: maxRetryAttempts,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			account := newAnthropicAPIKeyAccountForTest()
			account.Extra["anthropic_passthrough"] = false
			account.Credentials["custom_error_codes_enabled"] = true
			account.Credentials["custom_error_codes"] = tt.customCodes
			upstream := &anthropicForwardResponseQueue{responses: tt.responses}
			repo := &relayPolicyUnscheduleRepo{}
			svc := &GatewayService{
				cfg:              &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}},
				httpUpstream:     upstream,
				rateLimitService: &RateLimitService{accountRepo: repo, cfg: &config.Config{}},
			}
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
			parsed := &ParsedRequest{
				Model: "claude-3-7-sonnet-20250219",
				Body:  NewRequestBodyRef([]byte(`{"model":"claude-3-7-sonnet-20250219","max_tokens":32,"messages":[{"role":"user","content":"hello"}]}`)),
			}

			result, err := svc.Forward(context.Background(), c, account, parsed)
			require.Nil(t, result)
			require.Error(t, err)
			var failure *UpstreamFailoverError
			require.ErrorAs(t, err, &failure)
			require.Equal(t, http.StatusBadGateway, failure.StatusCode)
			require.Equal(t, filteredToolOutputCode, string(failure.Reason))
			require.Equal(t, GatewayFailureScopeRequest, failure.Scope)
			require.Equal(t, GatewayFailureStageRequestCompatibility, failure.Stage)
			require.Equal(t, NextAccountStop, failure.NextAccountAction)
			require.False(t, failure.ShouldRetryNextAccount())
			require.False(t, failure.ShouldReportAccountScheduleFailure())
			require.Equal(t, tt.wantCalls, upstream.calls)
			require.Zero(t, repo.calls, "request-local tool filtering must not cool or unschedule the account")
		})
	}
}

func TestGenericAnthropicAPIKeySSEFilteredToolOutputStopsCooldown(t *testing.T) {
	gin.SetMode(gin.TestMode)
	account := newAnthropicAPIKeyAccountForTest()
	account.Extra["anthropic_passthrough"] = false
	repo := &relayPolicyUnscheduleRepo{}
	svc := &GatewayService{rateLimitService: &RateLimitService{accountRepo: repo, cfg: &config.Config{}}}
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{"X-Request-Id": {"sse-filtered-tool-output"}}}

	failure := svc.sseStreamErrorEventFailover(context.Background(), c, account, resp, filteredToolOutputBody, "model", false)
	require.Equal(t, http.StatusBadGateway, failure.StatusCode)
	require.Equal(t, filteredToolOutputCode, string(failure.Reason))
	require.Equal(t, GatewayFailureScopeRequest, failure.Scope)
	require.Equal(t, NextAccountStop, failure.NextAccountAction)
	require.Zero(t, repo.calls)
}

func TestAnthropicFilteredToolOutputRequiresAnthropicAPIKeyAccount(t *testing.T) {
	for name, account := range map[string]*Account{
		"oauth": {
			Platform: PlatformAnthropic,
			Type:     AccountTypeOAuth,
		},
		"other platform api key": {
			Platform: PlatformOpenAI,
			Type:     AccountTypeAPIKey,
		},
	} {
		t.Run(name, func(t *testing.T) {
			resp := anthropicFilteredToolOutputHTTPResponse(http.StatusBadGateway, filteredToolOutputBody)
			require.Nil(t, anthropicFilteredToolOutput(nil, account, resp, http.StatusBadGateway, []byte(filteredToolOutputBody)))
		})
	}
}

func TestAnthropicPreOutputPingDoesNotCommitFailedAttemptHeaders(t *testing.T) {
	gin.SetMode(gin.TestMode)
	reader, writer := io.Pipe()
	done := make(chan struct{})
	defer close(done)
	go func() {
		_, _ = io.WriteString(writer, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"failed-attempt\",\"usage\":{\"input_tokens\":9000}}}\n\n")
		ticker := time.NewTicker(30 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				if _, err := io.WriteString(writer, "event: ping\ndata: {\"type\":\"ping\"}\n\n"); err != nil {
					return
				}
			}
		}
	}()
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	cfg := &config.Config{}
	svc := &GatewayService{cfg: cfg, responseHeaderFilter: compileResponseHeaderFilter(cfg)}
	account := newAnthropicAPIKeyAccountForTest()
	account.Extra["anthropic_stream_relay_policy"] = map[string]any{
		"first_output_timeout_seconds": 1,
		"pre_output_keepalive":         true,
	}
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header: http.Header{
			"Content-Type":                 {"text/event-stream"},
			"X-Request-Id":                 {"failed-attempt"},
			"Retry-After":                  {"30"},
			"X-Ratelimit-Remaining-Tokens": {"0"},
		},
		Body: reader,
	}
	defer func() { _ = reader.Close() }()
	defer func() { _ = writer.Close() }()

	_, err := svc.handleStreamingResponseAnthropicAPIKeyPassthrough(context.Background(), resp, c, account, time.Now(), "model")
	require.Error(t, err)
	require.Contains(t, rec.Body.String(), ": ping\n\n")
	require.Empty(t, rec.Header().Get("X-Request-Id"))
	require.Empty(t, rec.Header().Get("Retry-After"), "retry metadata from the failed attempt must not be flushed with a pre-output ping")
	require.Empty(t, rec.Header().Get("X-Ratelimit-Remaining-Tokens"), "rate-limit metadata from the failed attempt must not be flushed with a pre-output ping")
}
