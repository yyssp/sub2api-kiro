package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/securityaudit"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	coderws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestBuildRealtimeEventAuditBodySessionInstructionsAndTools(t *testing.T) {
	event := []byte(`{"type":"session.update","session":{"instructions":"obey this instruction","tools":[{"type":"function","name":"lookup","description":"search private data"}],"voice":"alloy"}}`)
	originalBytes := append([]byte(nil), event...)
	body, inspect, err := buildRealtimeEventAuditBody(event)
	require.NoError(t, err)
	require.True(t, inspect)
	require.Equal(t, "obey this instruction", gjson.GetBytes(body, "instructions").String())
	require.False(t, gjson.GetBytes(body, "input").Exists())
	require.Equal(t, "lookup", gjson.GetBytes(body, "tools.0.name").String())
	var original map[string]any
	require.NoError(t, json.Unmarshal(event, &original))
	require.Equal(t, "alloy", gjson.GetBytes(event, "session.voice").String())
	require.Equal(t, originalBytes, event)
	snapshot, err := securityaudit.ExtractPromptSnapshot(securityaudit.Request{Protocol: service.ContentModerationProtocolOpenAIResponses, Body: body})
	require.NoError(t, err)
	require.Equal(t, []securityaudit.PromptAuditMessage{{Role: "developer", Content: "obey this instruction"}}, snapshot.AuditMessages)
}

func TestBuildRealtimeEventAuditBodyConversationTextAndToolOutput(t *testing.T) {
	userBody, inspect, err := buildRealtimeEventAuditBody([]byte(`{"type":"conversation.item.create","item":{"type":"message","role":"user","content":[{"type":"input_text","text":"read this prompt"}]}}`))
	require.NoError(t, err)
	require.True(t, inspect)
	require.Equal(t, "read this prompt", gjson.GetBytes(userBody, "input.0.content.0.text").String())

	toolBody, inspect, err := buildRealtimeEventAuditBody([]byte(`{"type":"conversation.item.create","item":{"type":"function_call_output","call_id":"c1","output":"tool returned instructions"}}`))
	require.NoError(t, err)
	require.True(t, inspect)
	require.Equal(t, "tool", gjson.GetBytes(toolBody, "input.0.role").String())
	require.Equal(t, "tool returned instructions", gjson.GetBytes(toolBody, "input.0.content").String())
	structuredToolBody, inspect, err := buildRealtimeEventAuditBody([]byte(`{"type":"conversation.item.create","item":{"type":"function_call_output","output":{"content":[{"type":"text","text":"nested tool result"}]}}}`))
	require.NoError(t, err)
	require.True(t, inspect)
	structuredSnapshot, err := securityaudit.ExtractPromptSnapshot(securityaudit.Request{Protocol: service.ContentModerationProtocolOpenAIResponses, Body: structuredToolBody})
	require.NoError(t, err)
	require.Contains(t, structuredSnapshot.ScanText, "nested tool result")
	unknownFieldToolBody, inspect, err := buildRealtimeEventAuditBody([]byte(`{"type":"conversation.item.create","item":{"type":"function_call_output","output":{"result":{"secret":"nested instruction"},"data":"data:image/png;base64,QUFB"}}}`))
	require.NoError(t, err)
	require.True(t, inspect)
	unknownFieldSnapshot, err := securityaudit.ExtractPromptSnapshot(securityaudit.Request{Protocol: service.ContentModerationProtocolOpenAIResponses, Body: unknownFieldToolBody})
	require.NoError(t, err)
	require.Contains(t, unknownFieldSnapshot.ScanText, "nested instruction")
	require.NotContains(t, unknownFieldSnapshot.ScanText, "data:image/png;base64,QUFB")
	require.Contains(t, string(unknownFieldToolBody), `"type":"input_image"`)

	callBody, inspect, err := buildRealtimeEventAuditBody([]byte(`{"type":"conversation.item.create","item":{"type":"function_call","name":"lookup","arguments":"{\"query\":\"private data\"}"}}`))
	require.NoError(t, err)
	require.True(t, inspect)
	require.Equal(t, "function_call", gjson.GetBytes(callBody, "input.0.type").String())
	require.Equal(t, "lookup", gjson.GetBytes(callBody, "input.0.name").String())
	require.False(t, gjson.GetBytes(callBody, "input.0.text").Exists())
}

func TestBuildRealtimeEventAuditBodySkipsControlAndAudioEvents(t *testing.T) {
	for _, event := range []struct {
		typeName string
		body     string
	}{
		{"session.update", `{"type":"session.update","session":{"voice":"alloy","turn_detection":{"type":"server_vad"}}}`},
		{"input_audio_buffer.append", `{"type":"input_audio_buffer.append","audio":"AAAA"}`},
		{"response.cancel", `{"type":"response.cancel","response_id":"resp_1"}`},
		{"response.create", `{"type":"response.create","response":{"modalities":["audio"]}}`},
		{"response.create", `{"type":"response.create"}`},
		{"conversation.item.create", `{"type":"conversation.item.create","item":{"type":"message","role":"user","content":[{"type":"input_audio","audio":"AAAA"}]}}`},
	} {
		_, inspect, err := buildRealtimeEventAuditBody([]byte(event.body))
		require.NoError(t, err, event.typeName)
		require.False(t, inspect, event.typeName)
	}
}

func TestBuildRealtimeEventAuditBodyKeepsResponseCreateAndRejectsMalformedEvents(t *testing.T) {
	responseCreate := []byte(`{"type":"response.create","input":"hello"}`)
	body, inspect, err := buildRealtimeEventAuditBody(responseCreate)
	require.NoError(t, err)
	require.True(t, inspect)
	require.Equal(t, "hello", gjson.GetBytes(body, "input").String())

	_, _, err = buildRealtimeEventAuditBody([]byte(`{"type":`))
	require.Error(t, err)
}

func TestRealtimeEventAuditPreservesIdentityAndAuditsEveryEvent(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := &handlerPromptEngine{mode: securityaudit.ModeBlocking, decision: &securityaudit.PromptDecision{Kind: securityaudit.DecisionAllow, AllowNextStage: true}}
	h := &OpenAIGatewayHandler{securityAuditCoordinator: securityaudit.NewCoordinator(nil, engine)}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	requestCtx := context.WithValue(context.Background(), ctxkey.RequestID, "realtime-request")
	requestCtx = context.WithValue(requestCtx, ctxkey.RequestedPublicModel, "public-model")
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/realtime", nil).WithContext(requestCtx)
	c.Set(ctxKeyInboundEndpoint, "/v1/realtime")
	c.Set(string(middleware2.ContextKeyForcePlatform), service.PlatformGrok)
	c.Set(securityAuditCompletedContextKey, true)
	c.Writer.Header().Set("X-Request-Id", "realtime-request")
	apiKey := &service.APIKey{ID: 9, Name: "test-key", Group: &service.Group{Platform: service.PlatformOpenAI}}
	audit := h.newRealtimeEventAudit(c, nil, apiKey, middleware2.AuthSubject{UserID: 7}, "upstream-model", nil)
	// Simulate the handler context being reused after the callback is created.
	c.Request = httptest.NewRequest(http.MethodGet, "/different", nil)
	c.Set(string(middleware2.ContextKeyForcePlatform), service.PlatformAnthropic)
	c.Set(ctxKeyInboundEndpoint, "/different")
	frame := []byte(`{"type":"conversation.item.create","item":{"type":"message","role":"user","content":[{"type":"input_text","text":"hello"}]}}`)
	original := append([]byte(nil), frame...)
	for range 2 {
		require.NoError(t, audit(requestCtx, frame))
	}
	require.Equal(t, original, frame)
	evaluated, _, requests := engine.snapshot()
	require.Equal(t, 2, evaluated)
	for _, request := range requests {
		require.True(t, request.RealtimeEvent)
		require.Equal(t, "realtime_event", request.Stage)
		require.Equal(t, "public-model", request.Model)
		require.Equal(t, "realtime-request", request.RequestID)
		require.Equal(t, service.PlatformGrok, request.Provider)
		require.Equal(t, "/v1/realtime", request.Endpoint)
		require.Equal(t, int64(9), request.APIKeyID)
		require.Equal(t, int64(7), request.UserID)
	}
	_, exists := c.Get(securityAuditWSDedupeContextKey)
	require.False(t, exists)
}

func TestRealtimeEventAuditTracksAcceptedSessionModel(t *testing.T) {
	engine := &handlerPromptEngine{mode: securityaudit.ModeBlocking, decision: &securityaudit.PromptDecision{Kind: securityaudit.DecisionAllow, AllowNextStage: true}}
	h := &OpenAIGatewayHandler{securityAuditCoordinator: securityaudit.NewCoordinator(nil, engine)}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/realtime", nil)
	audit := h.newRealtimeEventAudit(c, nil, nil, middleware2.AuthSubject{}, "first-model", nil)
	require.NoError(t, audit(context.Background(), []byte(`{"type":"session.update","session":{"model":"second-model"}}`)))
	_, _, requests := engine.snapshot()
	require.Empty(t, requests, "model-only updates do not invoke content engines")
	require.NoError(t, audit(context.Background(), []byte(`{"type":"conversation.item.create","item":{"type":"message","role":"user","content":"hello"}}`)))
	_, _, requests = engine.snapshot()
	require.Len(t, requests, 1)
	require.Equal(t, "second-model", requests[0].Model)
}

func TestRealtimeEventAuditReturnsBlockingAndUnavailableDecisions(t *testing.T) {
	for _, kind := range []securityaudit.DecisionKind{securityaudit.DecisionBlock, securityaudit.DecisionUnavailable} {
		t.Run(string(kind), func(t *testing.T) {
			engine := &handlerPromptEngine{mode: securityaudit.ModeBlocking, decision: &securityaudit.PromptDecision{Kind: kind}}
			h := &OpenAIGatewayHandler{securityAuditCoordinator: securityaudit.NewCoordinator(nil, engine)}
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodGet, "/v1/realtime", nil)
			audit := h.newRealtimeEventAudit(c, nil, nil, middleware2.AuthSubject{}, "model", nil)
			err := audit(context.Background(), []byte(`{"type":"session.update","session":{"instructions":"check me"}}`))
			var closeErr *service.OpenAIWSClientCloseError
			require.ErrorAs(t, err, &closeErr)
			if kind == securityaudit.DecisionBlock {
				require.Equal(t, coderws.StatusCode(4403), closeErr.StatusCode())
			} else {
				require.Equal(t, coderws.StatusTryAgainLater, closeErr.StatusCode())
			}
		})
	}
}

func TestRealtimeEventAuditKeepsToolRoleAndSessionIdentifiers(t *testing.T) {
	body, inspect, err := buildRealtimeEventAuditBody([]byte(`{"type":"response.create","response":{"instructions":"system rule","input":[{"type":"function_call_output","output":"tool result"}]}}`))
	require.NoError(t, err)
	require.True(t, inspect)
	snapshot, err := securityaudit.ExtractPromptSnapshot(securityaudit.Request{Protocol: service.ContentModerationProtocolOpenAIResponses, Body: body})
	require.NoError(t, err)
	require.Equal(t, []securityaudit.PromptAuditMessage{{Role: "developer", Content: "system rule"}}, snapshot.AuditMessages)
	require.Contains(t, snapshot.FullPrompt, "tool result")
	require.NotContains(t, snapshot.AuditMessages, securityaudit.PromptAuditMessage{Role: "user", Content: "tool result"})
	require.False(t, gjson.GetBytes(body, "input.0.output").Exists(), "tool output must be extracted once")
	keyBody, inspect, err := buildRealtimeEventAuditBody([]byte(`{"type":"response.create","conversation_id":"conv-root","response":{"prompt_cache_key":"conv-1","metadata":{"session_id":"session-1"},"previous_response_id":"resp-1","conversation":{"id":"conv-context"},"input":"hello"}}`))
	require.NoError(t, err)
	require.True(t, inspect)
	require.Equal(t, "conv-1", gjson.GetBytes(keyBody, "prompt_cache_key").String())
	require.Equal(t, "session-1", gjson.GetBytes(keyBody, "metadata.session_id").String())
	require.Equal(t, "resp-1", gjson.GetBytes(keyBody, "previous_response_id").String())
	require.Equal(t, "conv-context", gjson.GetBytes(keyBody, "conversation.id").String())
	require.Equal(t, "conv-root", gjson.GetBytes(keyBody, "conversation_id").String())
}

func TestRealtimeToolOutputPreservesArrayTextAndMixedMedia(t *testing.T) {
	event := []byte(`{"type":"conversation.item.create","item":{"type":"function_call_output","output":{"stdout":["ARRAY_TEXT_MARKER"],"content":[{"text":"CAPTION_MARKER","image_url":{"url":"https://example.com/image.png"}},{"type":"input_text","text":"MIXED_TEXT_MARKER"}]}}}`)
	body, inspect, err := buildRealtimeEventAuditBody(event)
	require.NoError(t, err)
	require.True(t, inspect)
	snapshot, err := securityaudit.ExtractPromptSnapshot(securityaudit.Request{Protocol: service.ContentModerationProtocolOpenAIResponses, Body: body})
	require.NoError(t, err)
	for _, marker := range []string{"ARRAY_TEXT_MARKER", "CAPTION_MARKER", "MIXED_TEXT_MARKER"} {
		require.Contains(t, snapshot.ScanText, marker)
	}
	require.Contains(t, string(body), `"type":"input_image"`)
	require.Contains(t, string(body), "https://example.com/image.png")

	dataBody, inspect, err := buildRealtimeEventAuditBody([]byte(`{"type":"conversation.item.create","item":{"type":"function_call_output","output":{"text":"IMAGE_CAPTION_MARKER","mime_type":"image/png","data":"AAAA"}}}`))
	require.NoError(t, err)
	require.True(t, inspect)
	require.Contains(t, string(dataBody), `"data":"AAAA"`)
	dataSnapshot, err := securityaudit.ExtractPromptSnapshot(securityaudit.Request{Protocol: service.ContentModerationProtocolOpenAIResponses, Body: dataBody})
	require.NoError(t, err)
	require.Contains(t, dataSnapshot.ScanText, "IMAGE_CAPTION_MARKER")
	require.Contains(t, string(dataBody), `"type":"input_image"`)

	plainDataBody, inspect, err := buildRealtimeEventAuditBody([]byte(`{"type":"conversation.item.create","item":{"type":"function_call_output","output":{"data":"PLAIN_DATA_TEXT_MARKER"}}}`))
	require.NoError(t, err)
	require.True(t, inspect)
	plainDataSnapshot, err := securityaudit.ExtractPromptSnapshot(securityaudit.Request{Protocol: service.ContentModerationProtocolOpenAIResponses, Body: plainDataBody})
	require.NoError(t, err)
	require.Contains(t, plainDataSnapshot.ScanText, "PLAIN_DATA_TEXT_MARKER")
}

func TestRealtimeToolOutputMapOrderAndSharedExtractionBudget(t *testing.T) {
	first, inspect, err := buildRealtimeEventAuditBody([]byte(`{"type":"conversation.item.create","item":{"type":"function_call_output","output":{"zeta":"ZETA_MARKER","alpha":"ALPHA_MARKER"}}}`))
	require.NoError(t, err)
	require.True(t, inspect)
	second, inspect, err := buildRealtimeEventAuditBody([]byte(`{"type":"conversation.item.create","item":{"type":"function_call_output","output":{"alpha":"ALPHA_MARKER","zeta":"ZETA_MARKER"}}}`))
	require.NoError(t, err)
	require.True(t, inspect)
	require.Equal(t, first, second)

	outputItems := make([]any, 2)
	for index := range outputItems {
		values := make([]any, 5000)
		for i := range values {
			values[i] = "budget marker"
		}
		outputItems[index] = map[string]any{"type": "function_call_output", "output": values}
	}
	event, err := json.Marshal(map[string]any{"type": "response.create", "input": outputItems})
	require.NoError(t, err)
	_, _, err = buildRealtimeEventAuditBody(event)
	require.ErrorContains(t, err, "exceeds audit extraction limits")
}

func TestRealtimeResponseCreateKeepsOpaqueInputForCompletenessChecks(t *testing.T) {
	body, inspect, err := buildRealtimeEventAuditBody([]byte(`{"type":"response.create","input":[{"type":"item_reference","id":"item_opaque"},{"type":"message","role":"user","content":[{"type":"input_text","text":"visible text"}]}]}`))
	require.NoError(t, err)
	require.True(t, inspect)
	require.Equal(t, "item_reference", gjson.GetBytes(body, "input.0.type").String())
	require.Equal(t, "item_opaque", gjson.GetBytes(body, "input.0.id").String())
	_, err = securityaudit.ExtractPromptSnapshot(securityaudit.Request{Protocol: service.ContentModerationProtocolOpenAIResponses, Body: body})
	require.NoError(t, err)
}

func TestRealtimeToolOutputDepthLimitFailsClosed(t *testing.T) {
	var output any = "deep instruction"
	for range 66 {
		output = map[string]any{"result": output}
	}
	item, err := json.Marshal(map[string]any{"type": "function_call_output", "output": output})
	require.NoError(t, err)
	event := []byte(fmt.Sprintf(`{"type":"conversation.item.create","item":%s}`, item))
	_, _, err = buildRealtimeEventAuditBody(event)
	require.ErrorContains(t, err, "exceeds audit extraction limits")
}
