package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

const filteredToolOutputUpstreamText = "The upstream returned only tool calls that are unavailable for this request."

func newFilteredToolOutputFailover() *service.UpstreamFailoverError {
	return &service.UpstreamFailoverError{
		StatusCode:        http.StatusBadGateway,
		ResponseBody:      []byte(`{"type":"error","error":{"type":"api_error","message":"The upstream returned only tool calls that are unavailable for this request.","code":"local_tool_output_filtered","source":"local","status":502}}`),
		Stage:             service.GatewayFailureStageRequestCompatibility,
		Scope:             service.GatewayFailureScopeRequest,
		Reason:            "local_tool_output_filtered",
		NextAccountAction: service.NextAccountStop,
	}
}

func TestAnthropicFilteredToolOutputHTTPResponseIsRequestScoped(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)

	(&GatewayHandler{}).handleFailoverExhausted(c, newFilteredToolOutputFailover(), service.PlatformAnthropic, false)

	require.Equal(t, http.StatusBadGateway, recorder.Code)
	require.Equal(t, "false", recorder.Header().Get("X-Should-Retry"))
	var response struct {
		Error struct {
			Code    string `json:"code"`
			Source  string `json:"source"`
			Status  int    `json:"status"`
			Message string `json:"message"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &response))
	require.Contains(t, recorder.Header().Get("Content-Type"), "application/json")
	require.NotContains(t, recorder.Body.String(), filteredToolOutputUpstreamText)
	require.Equal(t, "local_tool_output_filtered", response.Error.Code)
	require.Equal(t, "local", response.Error.Source)
	require.Equal(t, http.StatusBadGateway, response.Error.Status)
	require.NotEmpty(t, response.Error.Message)
	require.NotContains(t, strings.ToLower(response.Error.Message), "upstream")
}

func TestAnthropicFilteredToolOutputStreamingErrorStaysInCurrentStream(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	c.Writer.WriteHeader(http.StatusOK)
	_, err := c.Writer.Write([]byte(": ping\n\n"))
	require.NoError(t, err)
	c.Writer.Flush()

	(&GatewayHandler{}).handleFailoverExhausted(c, newFilteredToolOutputFailover(), service.PlatformAnthropic, true)

	require.Equal(t, http.StatusOK, recorder.Code)
	require.Equal(t, 1, strings.Count(recorder.Body.String(), "event:error"), recorder.Body.String())
	require.Contains(t, recorder.Body.String(), "local_tool_output_filtered")
	require.NotContains(t, recorder.Body.String(), filteredToolOutputUpstreamText)
}
