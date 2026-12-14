//go:build unit

package service

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/kirocooldown"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// Responses / Chat Completions 的 Kiro 分支必须把可换号错误交回 handler，
// 而不是自己写 502：否则粘性会话绑定的号一进冷却，后续请求全部 8ms 失败。
func TestKiroCompatEndpointsReturnFailoverErrorInsteadOf502(t *testing.T) {
	gin.SetMode(gin.TestMode)

	endpoints := []struct {
		name    string
		path    string
		body    string
		forward func(*GatewayService, *gin.Context, *Account, []byte, *ParsedRequest) (*ForwardResult, error)
	}{
		{
			name: "responses",
			path: "/v1/responses",
			body: `{"model":"claude-sonnet-4-6","stream":true,"input":[{"role":"user","content":"hi"}]}`,
			forward: func(s *GatewayService, c *gin.Context, a *Account, b []byte, p *ParsedRequest) (*ForwardResult, error) {
				return s.ForwardAsResponses(context.Background(), c, a, b, p)
			},
		},
		{
			name: "chat_completions",
			path: "/v1/chat/completions",
			body: `{"model":"claude-sonnet-4-6","stream":true,"messages":[{"role":"user","content":"hi"}]}`,
			forward: func(s *GatewayService, c *gin.Context, a *Account, b []byte, p *ParsedRequest) (*ForwardResult, error) {
				return s.ForwardAsChatCompletions(context.Background(), c, a, b, p)
			},
		},
	}

	cases := []struct {
		name             string
		cooldown         error
		upstream         *http.Response
		wantStatus       int
		wantUpstreams    int
		wantOpsRequestID string
		accountExtra     map[string]any
	}{
		{
			name:          "cooldown_gate",
			cooldown:      kirocooldown.NewError(30*time.Second, kirocooldown.CooldownReason429),
			wantStatus:    http.StatusTooManyRequests,
			wantUpstreams: 0,
		},
		{
			name: "quota_exhausted_402",
			upstream: &http.Response{
				StatusCode: http.StatusPaymentRequired,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"message":"You have reached the limit.","reason":"MONTHLY_REQUEST_COUNT"}`)),
			},
			wantStatus:    http.StatusPaymentRequired,
			wantUpstreams: 1,
		},
		{
			name: "throttled_request_records_configured_k1_request_id",
			upstream: &http.Response{
				StatusCode: http.StatusTooManyRequests,
				Header: http.Header{
					"Request-Id":       []string{"k1-official-error-id"},
					"X-Request-Id":     []string{"transport-error-id"},
					"X-K1-Correlation": []string{"k1-configured-correlation-id"},
				},
				Body: io.NopCloser(strings.NewReader(`{"message":"slow down"}`)),
			},
			wantStatus:       http.StatusTooManyRequests,
			wantUpstreams:    1,
			wantOpsRequestID: "k1-configured-correlation-id",
			accountExtra: map[string]any{
				AccountExtraUpstreamRequestIDHeader: "X-K1-Correlation",
			},
		},
		{
			name: "pre_output_eventstream_failover_records_configured_request_id",
			upstream: &http.Response{
				StatusCode: http.StatusOK,
				Header: http.Header{
					"Content-Type":     []string{"application/vnd.amazon.eventstream"},
					"Request-Id":       []string{"k1-official-eventstream-id"},
					"X-K1-Correlation": []string{"k1-configured-correlation-id"},
				},
				Body: io.NopCloser(bytes.NewReader(buildKiroExceptionFrameForTest(t, "ThrottlingException"))),
			},
			wantStatus:       http.StatusTooManyRequests,
			wantUpstreams:    1,
			wantOpsRequestID: "k1-configured-correlation-id",
			accountExtra: map[string]any{
				AccountExtraUpstreamRequestIDHeader: "X-K1-Correlation",
			},
		},
	}

	for _, ep := range endpoints {
		for _, tc := range cases {
			t.Run(ep.name+"/"+tc.name, func(t *testing.T) {
				resetKiroCacheTracker()
				upstream := &httpUpstreamRecorder{}
				if tc.upstream != nil {
					response := *tc.upstream
					if tc.upstream.Body != nil {
						responseBody, readErr := io.ReadAll(tc.upstream.Body)
						require.NoError(t, readErr)
						tc.upstream.Body = io.NopCloser(bytes.NewReader(responseBody))
						response.Body = io.NopCloser(bytes.NewReader(responseBody))
					}
					upstream.responses = []*http.Response{&response}
				}
				svc := &GatewayService{
					httpUpstream:        upstream,
					kiroCooldownStore:   &stubKiroCooldownStore{checkErr: tc.cooldown},
					tlsFPProfileService: &TLSFingerprintProfileService{},
				}
				account := &Account{
					ID:          7897,
					Name:        "kiro-failover",
					Platform:    PlatformKiro,
					Type:        AccountTypeAPIKey,
					Concurrency: 1,
					Credentials: map[string]any{"api_key": "ksk_test"},
					Extra:       tc.accountExtra,
				}
				body := []byte(ep.body)
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				c.Request = httptest.NewRequest(http.MethodPost, ep.path, bytes.NewReader(body))
				c.Request.Header.Set("Content-Type", "application/json")

				result, err := ep.forward(svc, c, account, body, &ParsedRequest{Group: kiroCacheGroup(1)})

				require.Nil(t, result)
				var failoverErr *UpstreamFailoverError
				require.True(t, errors.As(err, &failoverErr), "want *UpstreamFailoverError, got %T: %v", err, err)
				require.Equal(t, tc.wantStatus, failoverErr.StatusCode)
				if tc.name == "pre_output_eventstream_failover_records_configured_request_id" {
					require.Equal(t, "k1-configured-correlation-id", failoverErr.ResponseHeaders.Get("X-K1-Correlation"),
						"pre-output failover must retain raw K1 response headers for diagnostics")
				}
				require.False(t, c.Writer.Written(), "must not write a client response before failover; got %d %s", rec.Code, rec.Body.String())
				require.Len(t, upstream.requests, tc.wantUpstreams)
				if tc.wantOpsRequestID != "" {
					raw, ok := c.Get(OpsUpstreamErrorsKey)
					require.True(t, ok)
					events, ok := raw.([]*OpsUpstreamErrorEvent)
					require.True(t, ok)
					require.NotEmpty(t, events)
					require.Equal(t, tc.wantOpsRequestID, events[len(events)-1].UpstreamRequestID)
				}
			})
		}
	}
}
