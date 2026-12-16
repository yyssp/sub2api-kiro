//go:build unit

package service

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestGeminiAPIKey503NoRetryStopsBeforePolicyOrReplay(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tests := []struct {
		name string
		path string
		body string
		run  func(*GeminiMessagesCompatService, *gin.Context, *Account, []byte) error
	}{
		{
			name: "Claude messages compatibility",
			path: "/v1/messages",
			body: `{"model":"gemini-2.5-flash","max_tokens":64,"messages":[{"role":"user","content":"hi"}]}`,
			run: func(s *GeminiMessagesCompatService, c *gin.Context, a *Account, body []byte) error {
				_, err := s.Forward(context.Background(), c, a, body)
				return err
			},
		},
		{
			name: "Gemini native",
			path: "/v1beta/models/gemini-2.5-flash:generateContent",
			body: `{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`,
			run: func(s *GeminiMessagesCompatService, c *gin.Context, a *Account, body []byte) error {
				_, err := s.ForwardNative(context.Background(), c, a, "gemini-2.5-flash", "generateContent", false, body)
				return err
			},
		},
		{
			name: "Chat Completions compatibility",
			path: "/v1/chat/completions",
			body: `{"model":"gemini-2.5-flash","messages":[{"role":"user","content":"hi"}]}`,
			run: func(s *GeminiMessagesCompatService, c *gin.Context, a *Account, body []byte) error {
				_, err := s.ForwardAsChatCompletions(context.Background(), c, a, body)
				return err
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := &errorPolicyRepoStub{}
			upstream := &geminiCompatHTTPUpstreamStub{response: &http.Response{
				StatusCode: http.StatusServiceUnavailable,
				Header: http.Header{
					"X-Should-Retry": []string{"false"},
					"Content-Type":   []string{"application/json"},
				},
				Body: io.NopCloser(strings.NewReader(`{"error":{"message":"capacity exhausted"}}`)),
			}}
			cfg := &config.Config{}
			svc := &GeminiMessagesCompatService{
				httpUpstream:     upstream,
				cfg:              cfg,
				rateLimitService: NewRateLimitService(repo, nil, cfg, nil, nil),
			}
			account := geminiPoolModeAPIKeyAccount()
			account.Credentials["custom_error_codes_enabled"] = true
			account.Credentials["custom_error_codes"] = []any{float64(http.StatusTooManyRequests)}
			c, recorder := newGeminiNativeTestContext(t)
			c.Request = httptest.NewRequest(http.MethodPost, tt.path, strings.NewReader(tt.body))

			err := tt.run(svc, c, account, []byte(tt.body))

			var failover *UpstreamFailoverError
			require.True(t, errors.As(err, &failover), "got %T: %v", err, err)
			require.Equal(t, http.StatusServiceUnavailable, failover.StatusCode)
			require.Equal(t, NextAccountStop, failover.NextAccountAction)
			require.False(t, failover.RetryableOnSameAccount)
			require.Equal(t, "false", failover.ResponseHeaders.Get("X-Should-Retry"))
			require.Equal(t, 1, upstream.calls, "must not retry the same API-key account")
			require.Zero(t, repo.tempCalls, "request-scoped response must not cool the account")
			require.Zero(t, repo.setErrCalls)
			require.Empty(t, repo.modelRateLimitCalls)
			require.False(t, c.Writer.Written(), "account failover response is written by the handler")
			require.Zero(t, recorder.Body.Len())
		})
	}
}
