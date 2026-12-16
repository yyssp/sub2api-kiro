package service

import (
	"context"
	"errors"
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

const filteredToolOutputBody = `{"type":"error","error":{"type":"api_error","message":"The upstream returned only tool calls that are unavailable for this request.","code":"local_tool_output_filtered","source":"local","status":502,"tags":["local_output_filter","local:tool_output_filtered","upstream:tool_constraint_violation"]},"request_id":"request-1"}`

type toolOutputUpstream struct {
	anthropicHTTPUpstreamRecorder
	calls int
}

func (u *toolOutputUpstream) DoWithTLS(r *http.Request, proxy string, id int64, concurrency int, profile *tlsfingerprint.Profile) (*http.Response, error) {
	u.calls++
	if u.calls > 1 {
		return nil, errors.New("unexpected replay of filtered tool output")
	}
	return u.anthropicHTTPUpstreamRecorder.DoWithTLS(r, proxy, id, concurrency, profile)
}

func TestAnthropicFilteredToolOutputStopsReplayWithoutCoolingAccount(t *testing.T) {
	for _, tt := range []struct {
		name                        string
		stream, ping, internalRetry bool
		status                      int
	}{
		{"stream", true, false, false, http.StatusOK},
		{"after_heartbeat", true, true, false, http.StatusOK},
		{"http_error", false, false, false, http.StatusBadGateway},
		{"http_error_retry_enabled", false, false, true, http.StatusBadGateway},
		{"json_error_with_success_status", false, false, false, http.StatusOK},
	} {
		t.Run(tt.name, func(t *testing.T) {
			account := newAnthropicAPIKeyAccountForTest()
			account.Credentials["pool_mode"] = true
			if tt.internalRetry {
				account.Credentials["custom_error_codes_enabled"] = true
				account.Credentials["custom_error_codes"] = []any{float64(429)}
			}
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
			header := http.Header{"Content-Type": {"application/json"}}
			body := filteredToolOutputBody
			if tt.stream {
				header.Set("Content-Type", "text/event-stream")
				body = "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"not_delivered\",\"usage\":{\"input_tokens\":501}}}\n\n"
				if tt.ping {
					account.Extra["anthropic_stream_relay_policy"] = map[string]any{"pre_output_keepalive": true}
					body += "event: ping\ndata: {\"type\":\"ping\"}\n\n"
				}
				body += "event: error\ndata: " + filteredToolOutputBody + "\n\n"
			} else if tt.status == http.StatusBadGateway && !tt.internalRetry {
				header.Set("X-Error-Source", "local")
				header.Set("X-Error-Code", "local_tool_output_filtered")
			}
			upstream := &toolOutputUpstream{}
			upstream.resp = &http.Response{StatusCode: tt.status, Header: header, Body: io.NopCloser(strings.NewReader(body))}
			repo := &relayPolicyUnscheduleRepo{}
			svc := &GatewayService{cfg: &config.Config{}, accountRepo: repo, httpUpstream: upstream, rateLimitService: &RateLimitService{accountRepo: repo}}
			ctx := context.Background()
			result, err := svc.forwardAnthropicAPIKeyPassthrough(ctx, c, account, []byte(`{"model":"test-model","messages":[{"role":"user","content":"hi"}]}`), "test-model", "test-model", tt.stream, time.Now())
			require.Error(t, err)
			require.Nil(t, result, "failed pre-output attempt must not generate partial usage")
			require.Equal(t, 1, upstream.calls)
			var failure *UpstreamFailoverError
			require.ErrorAs(t, err, &failure)
			require.Equal(t, http.StatusBadGateway, failure.StatusCode)
			require.False(t, failure.ShouldRetryNextAccount())
			require.False(t, failure.RetryableOnSameAccount)
			require.False(t, failure.ShouldReportAccountScheduleFailure())
			require.Equal(t, GatewayFailureScopeRequest, failure.Scope)
			svc.TempUnscheduleRetryableError(ctx, account.ID, failure)
			require.Zero(t, repo.calls)
			if tt.ping {
				require.Equal(t, ": ping\n\n", rec.Body.String())
			} else {
				require.Empty(t, rec.Body.String())
			}
		})
	}
}

func TestAnthropicFilteredToolOutputDoesNotMatchOrdinaryUpstreamFailures(t *testing.T) {
	for name, payload := range map[string]string{
		"message_only":     `{"type":"error","error":{"type":"api_error","message":"upstream_tool_output_filtered"}}`,
		"no_source":        strings.Replace(filteredToolOutputBody, `"source":"local",`, "", 1),
		"upstream_source":  strings.Replace(filteredToolOutputBody, `"source":"local"`, `"source":"upstream"`, 1),
		"other_code":       strings.Replace(filteredToolOutputBody, "local_tool_output_filtered", "local_other", 1),
		"ambiguous_source": strings.Replace(filteredToolOutputBody, `"source":"local"`, `"source":"local","source":"upstream"`, 1),
		"unstructured":     `{"type":"error","error":{"type":"api_error","message":"upstream temporarily unavailable"}}`,
	} {
		t.Run(name, func(t *testing.T) {
			account := relayPolicyTestAccount(map[string]any{"request_scoped_failures": true})
			repo := &relayPolicyUnscheduleRepo{}
			svc := &GatewayService{accountRepo: repo}
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			err := svc.anthropicPassthroughStreamFailure(context.Background(), c, account, &http.Response{}, "model", payload, false)
			var failure *UpstreamFailoverError
			require.ErrorAs(t, err, &failure)
			require.True(t, failure.ShouldRetryNextAccount())
			require.True(t, failure.RetryableOnSameAccount)
			svc.TempUnscheduleRetryableError(context.Background(), account.ID, failure)
			require.Equal(t, 1, repo.calls)
		})
	}
}
