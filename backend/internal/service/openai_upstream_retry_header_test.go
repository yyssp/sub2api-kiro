package service

import (
	"bytes"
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

func TestUpstreamStopsRetryRequiresAPIKey503AndOneFalseValue(t *testing.T) {
	tests := []struct {
		name    string
		account *Account
		resp    *http.Response
		want    bool
	}{
		{
			name:    "API key 503 false",
			account: &Account{Type: AccountTypeAPIKey},
			resp:    &http.Response{StatusCode: http.StatusServiceUnavailable, Header: http.Header{"X-Should-Retry": {"false"}}},
			want:    true,
		},
		{
			name:    "trim horizontal whitespace",
			account: &Account{Type: AccountTypeAPIKey},
			resp:    &http.Response{StatusCode: http.StatusServiceUnavailable, Header: http.Header{"x-should-retry": {" \tfalse\t "}}},
			want:    true,
		},
		{
			name:    "different status",
			account: &Account{Type: AccountTypeAPIKey},
			resp:    &http.Response{StatusCode: http.StatusBadGateway, Header: http.Header{"X-Should-Retry": {"false"}}},
		},
		{
			name:    "OAuth is unchanged",
			account: &Account{Type: AccountTypeOAuth},
			resp:    &http.Response{StatusCode: http.StatusServiceUnavailable, Header: http.Header{"X-Should-Retry": {"false"}}},
		},
		{
			name:    "missing signal",
			account: &Account{Type: AccountTypeAPIKey},
			resp:    &http.Response{StatusCode: http.StatusServiceUnavailable, Header: http.Header{}},
		},
		{
			name:    "ambiguous duplicate values",
			account: &Account{Type: AccountTypeAPIKey},
			resp:    &http.Response{StatusCode: http.StatusServiceUnavailable, Header: http.Header{"X-Should-Retry": {"false", "false"}}},
		},
		{
			name:    "invalid value",
			account: &Account{Type: AccountTypeAPIKey},
			resp:    &http.Response{StatusCode: http.StatusServiceUnavailable, Header: http.Header{"X-Should-Retry": {"False"}}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, upstreamStopsRetry(tt.account, tt.resp))
		})
	}
}

func TestUpstreamNoRetryErrorStopsFailoverAndAccountCooldown(t *testing.T) {
	repo := &tempUnschedulableOpenAIAccountRepo{}
	svc := &OpenAIGatewayService{
		rateLimitService: NewRateLimitService(repo, nil, &config.Config{}, nil, nil),
	}
	account := &Account{
		ID: 7301, Name: "shared-upstream", Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "sk-test", "pool_mode": true},
		Status:      StatusActive, Schedulable: true,
	}
	resp := &http.Response{
		StatusCode: http.StatusServiceUnavailable,
		Header: http.Header{
			"X-Should-Retry": {"false"},
			"Retry-After":    {"30"},
		},
	}

	err := svc.failoverOpenAIUpstreamHTTPError(
		context.Background(), nil, account, resp,
		[]byte(`{"error":{"message":"upstream is unavailable"}}`),
		"upstream is unavailable", "gpt-5.5",
	)

	require.NotNil(t, err)
	require.Equal(t, NextAccountStop, err.NextAccountAction)
	require.False(t, err.ShouldRetryNextAccount())
	require.False(t, err.RetryableOnSameAccount)
	require.False(t, err.ShouldReportAccountScheduleFailure())
	require.True(t, err.ShouldSignalNoRetry())
	require.Equal(t, "false", err.ResponseHeaders.Get("X-Should-Retry"))
	require.Equal(t, "30", err.ResponseHeaders.Get("Retry-After"))
	require.False(t, svc.isOpenAIAccountRuntimeBlocked(account))
	require.False(t, svc.isOpenAIAccountModelRuntimeBlocked(account, "gpt-5.5"))
	require.Zero(t, repo.modelRateLimitAccountID)
}

func TestOpenAIPassthrough503NoRetrySignalStopsBeforePoolRetry(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	body := []byte(`{"model":"gpt-5.2","input":"hello"}`)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(body))
	c.Request.Header.Set("X-Should-Retry", "false")

	upstream := &httpUpstreamRecorder{
		responses: []*http.Response{
			{
				StatusCode: http.StatusServiceUnavailable,
				Header: http.Header{
					"Content-Type":     {"application/json"},
					"X-Should-Retry":   {"false"},
					"Retry-After":      {"30"},
					"Set-Cookie":       {"upstream-secret=do-not-copy"},
					"X-Private-Marker": {"do-not-copy"},
				},
				Body: io.NopCloser(strings.NewReader(`{"error":{"message":"shared pool unavailable"}}`)),
			},
			{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"id":"should-not-be-called"}`)),
			},
		},
	}
	svc := &OpenAIGatewayService{
		cfg:          &config.Config{Gateway: config.GatewayConfig{ForceCodexCLI: false}},
		httpUpstream: upstream,
	}
	account := &Account{
		ID: 7302, Name: "openai-passthrough", Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
		Concurrency: 1,
		Credentials: map[string]any{
			"api_key":                      "sk-test",
			"base_url":                     "https://api.example.test",
			"pool_mode":                    true,
			"pool_mode_retry_status_codes": []any{float64(http.StatusServiceUnavailable)},
		},
		Extra:       map[string]any{"openai_passthrough": true},
		Status:      StatusActive,
		Schedulable: true,
	}

	_, err := svc.Forward(context.Background(), c, account, body)

	var failoverErr *UpstreamFailoverError
	require.ErrorAs(t, err, &failoverErr)
	require.Equal(t, 1, len(upstream.requests), "a terminal upstream response must not be replayed")
	require.Equal(t, NextAccountStop, failoverErr.NextAccountAction)
	require.False(t, failoverErr.RetryableOnSameAccount)
	require.True(t, failoverErr.ShouldSignalNoRetry())
	require.False(t, c.Writer.Written())
	require.Equal(t, "false", failoverErr.ResponseHeaders.Get("X-Should-Retry"))
	require.Equal(t, "30", failoverErr.ResponseHeaders.Get("Retry-After"))
	require.Empty(t, failoverErr.ResponseHeaders.Get("Set-Cookie"))
	require.Empty(t, failoverErr.ResponseHeaders.Get("X-Private-Marker"))
}

func TestOpenAIClientRetryHeaderCannotForgeUpstreamSignal(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	c.Request.Header.Set("X-Should-Retry", "false")

	require.False(t, upstreamStopsRetry(
		&Account{Type: AccountTypeAPIKey},
		&http.Response{StatusCode: http.StatusServiceUnavailable, Header: http.Header{}},
	))
}

func TestOpenAIIndependentRoutesHonorUpstreamNoRetry503(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, route := range []string{"images", "embeddings", "alpha search", "alpha search responses fallback", "websocket HTTP bridge"} {
		t.Run(route, func(t *testing.T) {
			body := []byte(`{"model":"gpt-5.2","input":"hello"}`)
			upstream := &httpUpstreamRecorder{resp: &http.Response{
				StatusCode: http.StatusServiceUnavailable,
				Header: http.Header{
					"X-Should-Retry": {"false"},
					"Retry-After":    {"30"},
					"Content-Type":   {"application/json"},
				},
				Body: io.NopCloser(strings.NewReader(`{"error":{"message":"capacity exhausted"}}`)),
			}}
			repo := &tempUnschedulableOpenAIAccountRepo{}
			svc := &OpenAIGatewayService{
				cfg: &config.Config{}, httpUpstream: upstream,
				rateLimitService: NewRateLimitService(repo, nil, &config.Config{}, nil, nil),
			}
			account := &Account{
				ID: 7303, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Concurrency: 1,
				Credentials: map[string]any{"api_key": "sk-test", "base_url": "https://api.example.test", "pool_mode": true},
			}
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(body))
			c.Request.Header.Set("Content-Type", "application/json")
			var err error
			switch route {
			case "images":
				body = []byte(`{"model":"gpt-image-2","prompt":"cat"}`)
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(body))
				c.Request.Header.Set("Content-Type", "application/json")
				parsed, parseErr := svc.ParseOpenAIImagesRequest(c, body)
				require.NoError(t, parseErr)
				_, err = svc.ForwardImages(context.Background(), c, account, body, parsed, "")
			case "embeddings":
				_, err = svc.ForwardEmbeddings(context.Background(), c, account, body, "")
			case "alpha search":
				_, err = svc.ForwardAlphaSearch(context.Background(), c, account, body)
			case "alpha search responses fallback":
				_, err = svc.forwardAlphaSearchViaResponsesWebSearch(context.Background(), c, account, body, "sk-test", "", "gpt-5.2", "gpt-5.2")
			case "websocket HTTP bridge":
				payload := []byte(`{"type":"response.create","model":"gpt-5.2","input":[{"role":"user","content":"hello"}]}`)
				_, err = svc.proxyOpenAIWSHTTPBridgeTurn(context.Background(), c, account, "sk-test", payload, len(payload), "gpt-5.2", "", "", "", "", 2, func([]byte) error {
					t.Fatal("terminal upstream error must return before writing a websocket event")
					return nil
				})
			}
			var failover *UpstreamFailoverError
			require.ErrorAs(t, err, &failover)
			require.True(t, failover.ShouldSignalNoRetry())
			require.False(t, failover.ShouldRetryNextAccount())
			require.False(t, failover.RetryableOnSameAccount)
			require.False(t, failover.ShouldReportAccountScheduleFailure())
			require.Equal(t, "30", failover.ResponseHeaders.Get("Retry-After"))
			require.Len(t, upstream.requests, 1)
			require.False(t, svc.isOpenAIAccountRuntimeBlocked(account))
			require.Zero(t, repo.modelRateLimitAccountID)
			require.False(t, c.Writer.Written())
		})
	}
}
