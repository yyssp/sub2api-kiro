//go:build unit

package handler

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func retryHeaderFailover(signal bool) *service.UpstreamFailoverError {
	err := &service.UpstreamFailoverError{
		StatusCode: http.StatusServiceUnavailable,
		ResponseHeaders: http.Header{
			"X-Should-Retry": {"false"},
			"Retry-After":    {"3"},
			"Set-Cookie":     {"secret=must-not-leak"},
		},
		NextAccountAction: service.NextAccountStop,
	}
	if !signal {
		err.NextAccountAction = service.NextAccountLegacyRetry
	}
	return err
}

func TestWriteFailoverRetryHeadersOnlyEmitsTrustedNoRetrySignal(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tt := range []struct {
		name        string
		failover    *service.UpstreamFailoverError
		wantNoRetry bool
	}{
		{name: "trusted upstream signal", failover: retryHeaderFailover(true), wantNoRetry: true},
		{name: "legacy retry action", failover: retryHeaderFailover(false)},
		{name: "no failover error"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			writeFailoverRetryHeaders(c, tt.failover)
			require.Equal(t, tt.wantNoRetry, recorder.Header().Get(shouldRetryResponseHeader) == "false")
			if tt.failover != nil {
				require.Equal(t, "3", recorder.Header().Get("Retry-After"))
			} else {
				require.Empty(t, recorder.Header().Get("Retry-After"))
			}
			require.Empty(t, recorder.Header().Get("Set-Cookie"), "arbitrary upstream headers must not be copied")
		})
	}
}

func TestNoRetryFailoverKeeps503WhenBodyMatchesSilentRefusal(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name   string
		render func(*gin.Context, *service.UpstreamFailoverError)
	}{
		{
			name: "gateway",
			render: func(c *gin.Context, err *service.UpstreamFailoverError) {
				(&GatewayHandler{}).handleFailoverExhausted(c, err, service.PlatformOpenAI, false)
			},
		},
		{
			name: "responses",
			render: func(c *gin.Context, err *service.UpstreamFailoverError) {
				(&GatewayHandler{}).handleResponsesFailoverExhausted(c, err, false)
			},
		},
		{
			name: "chat completions",
			render: func(c *gin.Context, err *service.UpstreamFailoverError) {
				(&GatewayHandler{}).handleCCFailoverExhausted(c, err, false)
			},
		},
		{
			name: "openai",
			render: func(c *gin.Context, err *service.UpstreamFailoverError) {
				(&OpenAIGatewayHandler{}).handleFailoverExhausted(c, err, false)
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/", nil)
			err := retryHeaderFailover(true)
			err.ResponseBody = []byte(`{"error":{"code":"openai_silent_refusal","message":"upstream refused"}}`)

			tc.render(c, err)

			require.Equal(t, http.StatusServiceUnavailable, recorder.Code)
			require.Equal(t, "false", recorder.Header().Get("X-Should-Retry"))
		})
	}
}

func TestWriteFailoverRetryHeadersDoesNotModifyCommittedResponse(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	c.Writer.WriteHeader(http.StatusOK)
	c.Writer.WriteHeaderNow()

	writeFailoverRetryHeaders(c, retryHeaderFailover(true))

	require.Empty(t, recorder.Header().Get(shouldRetryResponseHeader))
	require.Empty(t, recorder.Header().Get("Retry-After"))
}

func TestFailoverExhaustedHTTPHandlersPreserveTrustedNoRetrySignal(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name   string
		render func(*gin.Context, *service.UpstreamFailoverError)
	}{
		{
			name: "gateway",
			render: func(c *gin.Context, err *service.UpstreamFailoverError) {
				(&GatewayHandler{}).handleFailoverExhausted(c, err, service.PlatformOpenAI, false)
			},
		},
		{
			name: "responses",
			render: func(c *gin.Context, err *service.UpstreamFailoverError) {
				(&GatewayHandler{}).handleResponsesFailoverExhausted(c, err, false)
			},
		},
		{
			name: "chat completions",
			render: func(c *gin.Context, err *service.UpstreamFailoverError) {
				(&GatewayHandler{}).handleCCFailoverExhausted(c, err, false)
			},
		},
		{
			name: "anthropic messages",
			render: func(c *gin.Context, err *service.UpstreamFailoverError) {
				(&OpenAIGatewayHandler{}).handleAnthropicFailoverExhausted(c, err, false)
			},
		},
		{
			name: "openai",
			render: func(c *gin.Context, err *service.UpstreamFailoverError) {
				(&OpenAIGatewayHandler{}).handleFailoverExhausted(c, err, false)
			},
		},
		{
			name: "gemini cached content",
			render: func(c *gin.Context, err *service.UpstreamFailoverError) {
				err.BoundUpstreamPassthrough = true
				err.ResponseBody = []byte(`{"error":{"code":503,"message":"capacity exhausted","status":"UNAVAILABLE"}}`)
				(&GatewayHandler{}).handleGeminiCachedContentFailoverExhausted(c, err)
			},
		},
		{
			name: "gemini",
			render: func(c *gin.Context, err *service.UpstreamFailoverError) {
				(&GatewayHandler{}).handleGeminiFailoverExhausted(c, err)
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/", nil)
			tc.render(c, retryHeaderFailover(true))
			require.Equal(t, "false", recorder.Header().Get(shouldRetryResponseHeader))
			require.Equal(t, "3", recorder.Header().Get("Retry-After"))
			require.Equal(t, http.StatusServiceUnavailable, recorder.Code)
			require.Empty(t, recorder.Header().Get("Set-Cookie"))
		})
	}
}
