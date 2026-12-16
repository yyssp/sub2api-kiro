//go:build unit

package service

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestAnthropicCompatRoutesHonorUpstreamNoRetry503(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const messageBody = `{"model":"claude-sonnet-4-6","max_tokens":64,"messages":[{"role":"user","content":"hi"}]}`
	const terminalBody = `{"error":{"message":"capacity exhausted"}}`
	forwardMessages := func(s *GatewayService, c *gin.Context, a *Account, body []byte) error {
		_, err := s.Forward(context.Background(), c, a, &ParsedRequest{
			Model: "claude-sonnet-4-6",
			Body:  NewRequestBodyRef(body),
		})
		return err
	}
	for _, tt := range []struct {
		name        string
		passthrough bool
		badRequests []string
		path        string
		body        string
		run         func(*GatewayService, *gin.Context, *Account, []byte) error
	}{
		{name: "Messages", path: "/v1/messages", body: messageBody, run: forwardMessages},
		{name: "Messages passthrough", path: "/v1/messages", body: messageBody, run: forwardMessages, passthrough: true},
		{
			name: "Messages after signature retry", path: "/v1/messages", body: messageBody, run: forwardMessages,
			badRequests: []string{"invalid thinking signature"},
		},
		{
			name: "Messages after tool retry", path: "/v1/messages", body: messageBody, run: forwardMessages,
			badRequests: []string{"invalid thinking signature", "invalid tool_use signature"},
		},
		{
			name: "Messages after budget retry", path: "/v1/messages", body: messageBody, run: forwardMessages,
			badRequests: []string{"thinking.budget_tokens must be >= 1024"},
		},
		{
			name: "Chat Completions",
			path: "/v1/chat/completions",
			body: `{"model":"claude-sonnet-4-6","messages":[{"role":"user","content":"hi"}]}`,
			run: func(s *GatewayService, c *gin.Context, a *Account, body []byte) error {
				_, err := s.ForwardAsChatCompletions(context.Background(), c, a, body, nil)
				return err
			},
		},
		{
			name: "Responses",
			path: "/v1/responses",
			body: `{"model":"claude-sonnet-4-6","input":"hi"}`,
			run: func(s *GatewayService, c *gin.Context, a *Account, body []byte) error {
				_, err := s.ForwardAsResponses(context.Background(), c, a, body, nil)
				return err
			},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			terminal := &passthroughCloseTrackingReadCloser{Reader: strings.NewReader(terminalBody)}
			upstream := &httpUpstreamRecorder{resp: &http.Response{
				StatusCode: http.StatusServiceUnavailable,
				Header:     http.Header{"X-Should-Retry": {"false"}, "Retry-After": {"25"}, "Content-Type": {"application/json"}},
				Body:       terminal,
			}}
			for _, msg := range tt.badRequests {
				upstream.responses = append(upstream.responses, &http.Response{
					StatusCode: http.StatusBadRequest,
					Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"` + msg + `"}}`)),
				})
			}
			cfg := &config.Config{}
			repo := &relayPolicyUnscheduleRepo{}
			svc := &GatewayService{
				cfg: cfg,
				settingService: NewSettingService(&gatewayTTLSettingRepo{data: map[string]string{
					SettingKeyRectifierSettings: `{"enabled":true,"apikey_signature_enabled":true,"thinking_budget_enabled":true}`,
				}}, cfg),
				rateLimitService:    &RateLimitService{accountRepo: repo, cfg: cfg},
				httpUpstream:        upstream,
				tlsFPProfileService: &TLSFingerprintProfileService{},
			}
			account := newAnthropicAPIKeyAccountForTest()
			account.Extra["anthropic_passthrough"] = tt.passthrough
			account.Credentials["custom_error_codes_enabled"] = true
			account.Credentials["custom_error_codes"] = []any{float64(http.StatusTooManyRequests)}
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, tt.path, strings.NewReader(tt.body))

			err := tt.run(svc, c, account, []byte(tt.body))

			var failover *UpstreamFailoverError
			require.ErrorAs(t, err, &failover)
			require.Equal(t, http.StatusServiceUnavailable, failover.StatusCode)
			require.Equal(t, GatewayFailureReason(upstreamNoRetryReason), failover.Reason)
			require.Equal(t, NextAccountStop, failover.NextAccountAction)
			require.False(t, failover.RetryableOnSameAccount)
			require.Equal(t, "false", failover.ResponseHeaders.Get("X-Should-Retry"))
			require.Equal(t, "25", failover.ResponseHeaders.Get("Retry-After"))
			require.Equal(t, terminalBody, string(failover.ResponseBody))
			require.True(t, terminal.closed)
			require.Len(t, upstream.requests, len(tt.badRequests)+1)
			require.Zero(t, repo.calls)
			require.False(t, c.Writer.Written())
		})
	}
}
