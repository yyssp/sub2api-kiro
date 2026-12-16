package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	coderws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"go.uber.org/zap"
)

const realtimeAuditContextKey = "sub2api.security_audit.realtime_event"

// A copied Gin context has no underlying writer. Audit only reads response
// headers, so retain an isolated header snapshot without the live socket writer.
type realtimeAuditWriter struct {
	gin.ResponseWriter
	header http.Header
}

func (w *realtimeAuditWriter) Header() http.Header { return w.header }

func (h *OpenAIGatewayHandler) newRealtimeEventAudit(c *gin.Context, reqLog *zap.Logger, apiKey *service.APIKey, subject middleware2.AuthSubject, model string, conn *coderws.Conn) service.RealtimeEventAudit {
	if c == nil || c.Request == nil {
		return func(context.Context, []byte) error {
			return service.NewOpenAIWSClientCloseError(coderws.StatusInternalError, "realtime audit context unavailable", nil)
		}
	}
	snapshot := c.Copy()
	snapshot.Request = c.Request.Clone(c.Request.Context())
	header := c.Writer.Header().Clone()
	currentModel := clientRequestedModel(c, model)
	return func(ctx context.Context, payload []byte) error {
		if ctx == nil {
			ctx = snapshot.Request.Context()
		}
		body, inspect, err := buildRealtimeEventAuditBody(payload)
		if err != nil {
			return service.NewOpenAIWSClientCloseError(coderws.StatusPolicyViolation, "invalid realtime event payload", err)
		}
		eventModel := currentModel
		var candidates []string
		event := gjson.ParseBytes(payload)
		eventType := event.Get("type").String()
		switch eventType {
		case "session.update":
			candidates = []string{event.Get("session.model").String()}
		case "response.create":
			candidates = []string{event.Get("response.model").String(), event.Get("model").String()}
		}
		for _, candidate := range candidates {
			if strings.TrimSpace(candidate) != "" {
				eventModel = strings.TrimSpace(candidate)
			}
		}
		// session.update changes the model used by later turns. Validate the
		// effective model when response.create starts that turn, so the state
		// transition is retained and cannot be hidden by a frame-local override.
		if apiKey != nil && eventType == "response.create" {
			if blocked := blockedModelAllowlistCandidate(apiKey.Group, append([]string{eventModel}, candidates...)); blocked != "" {
				return service.NewOpenAIWSClientCloseError(coderws.StatusPolicyViolation, fmt.Sprintf("Model %q is not available for this group", blocked), nil)
			}
		}
		if inspect {
			auditContext := snapshot.Copy()
			auditContext.Writer = &realtimeAuditWriter{header: header.Clone()}
			auditContext.Request = snapshot.Request.Clone(context.WithValue(ctx, ctxkey.RequestedPublicModel, eventModel))
			auditContext.Set(realtimeAuditContextKey, true)
			decision := h.checkSecurityAuditStage(auditContext, reqLog, apiKey, subject, service.ContentModerationProtocolOpenAIResponses, eventModel, body, "realtime_event")
			if sessionKey, ok := auditContext.Get(keywordSessionBlockKeyContextKey); ok {
				snapshot.Set(keywordSessionBlockKeyContextKey, sessionKey)
			}
			if decision != nil && !decision.AllowNextStage {
				writeSecurityAuditWSError(ctx, conn, decision)
				return service.NewOpenAIWSClientCloseError(securityAuditWSCloseStatus(decision), securityAuditWSCloseReason(decision), nil)
			}
		}
		if eventType == "session.update" && strings.TrimSpace(candidates[0]) != "" {
			currentModel = strings.TrimSpace(candidates[0])
		}
		return nil
	}
}

// Only the audit copy is normalized. The relay forwards the original frame.
func buildRealtimeEventAuditBody(payload []byte) ([]byte, bool, error) {
	var event map[string]any
	if err := json.Unmarshal(payload, &event); err != nil || event == nil {
		return nil, false, fmt.Errorf("invalid realtime event payload")
	}
	eventType, _ := event["type"].(string)
	var body map[string]any
	var parameters map[string]any
	budget := 10000
	switch eventType {
	case "session.update":
		parameters, _ = event["session"].(map[string]any)
		body = realtimeAuditParameters(parameters)
	case "response.create":
		parameters = event
		if response, ok := event["response"].(map[string]any); ok {
			parameters = response
		}
		body = realtimeAuditParameters(parameters)
		if input, ok := parameters["input"]; ok {
			if normalized, inspect, normalizeErr := realtimeAuditInput(input, &budget); normalizeErr != nil {
				return nil, false, normalizeErr
			} else if inspect {
				body["input"] = normalized
			}
		}
	case "conversation.item.create":
		item, _ := event["item"].(map[string]any)
		if normalized, normalizeErr := realtimeAuditItem(item, &budget); normalizeErr != nil {
			return nil, false, normalizeErr
		} else if normalized != nil {
			body = map[string]any{"input": []any{normalized}}
		}
	}
	if len(body) == 0 {
		return nil, false, nil
	}
	// Session identifiers remain available to the existing session-block policy.
	for _, source := range []map[string]any{event, parameters} {
		for _, key := range []string{"metadata", "prompt_cache_key", "session_id", "conversation_id", "conversationId", "previous_response_id", "previousResponseId", "conversation"} {
			if value, ok := source[key]; ok {
				body[key] = value
			}
		}
	}
	encoded, err := json.Marshal(body)
	return encoded, err == nil, err
}

func realtimeAuditParameters(parameters map[string]any) map[string]any {
	body := map[string]any{}
	if value, ok := realtimeAuditContent(parameters["instructions"], 0); ok {
		body["instructions"] = value
	}
	if tools, ok := parameters["tools"].([]any); ok && len(tools) > 0 {
		body["tools"] = tools
	}
	return body
}

func realtimeAuditInput(value any, budget *int) (any, bool, error) {
	switch typed := value.(type) {
	case string:
		return typed, strings.TrimSpace(typed) != "", nil
	case []any:
		items := make([]any, 0, len(typed))
		for _, item := range typed {
			if text, ok := item.(string); ok && strings.TrimSpace(text) != "" {
				items = append(items, text)
			} else if object, ok := item.(map[string]any); ok {
				if normalized, err := realtimeAuditItem(object, budget); err != nil {
					return nil, false, err
				} else if normalized != nil {
					items = append(items, normalized)
				}
			}
		}
		return items, len(items) > 0, nil
	case map[string]any:
		item, err := realtimeAuditItem(typed, budget)
		return item, item != nil, err
	}
	return nil, false, nil
}

func realtimeAuditItem(item map[string]any, budget *int) (map[string]any, error) {
	if item == nil {
		return nil, nil
	}
	clone := make(map[string]any, len(item))
	for key, value := range item {
		clone[key] = value
	}
	typeName, _ := item["type"].(string)
	switch typeName {
	case "function_call", "custom_tool_call", "mcp_tool_call", "mcp_call", "mcp_approval_request":
		return clone, nil
	case "function_call_output", "custom_tool_call_output", "mcp_call_output", "mcp_tool_call_output", "tool_search_output":
		content, ok, err := realtimeAuditToolOutputWithin(item["output"], 0, budget)
		if err != nil {
			return nil, err
		}
		if !ok {
			content, ok, err = realtimeAuditToolOutputWithin(item["content"], 0, budget)
			if err != nil {
				return nil, err
			}
		}
		if !ok {
			return nil, nil
		}
		return map[string]any{"type": "message", "role": "tool", "content": content}, nil
	}
	if content, ok := realtimeAuditContent(item["content"], 0); ok {
		clone["content"] = content
		return clone, nil
	}
	if audioOnlyRealtimeContent(item["content"]) {
		delete(clone, "content")
		return nil, nil
	}
	if text, ok := item["text"].(string); ok && strings.TrimSpace(text) != "" {
		return clone, nil
	}
	// Keep unknown and referenced items so the established completeness
	// validators can reject opaque input instead of silently losing it.
	return clone, nil
}

func realtimeAuditToolOutputWithin(value any, depth int, budget *int) (any, bool, error) {
	if depth > 64 || *budget <= 0 {
		return nil, false, fmt.Errorf("structured realtime tool output exceeds audit extraction limits")
	}
	*budget--
	switch typed := value.(type) {
	case string:
		return typed, strings.TrimSpace(typed) != "", nil
	case []any:
		items := make([]any, 0, len(typed))
		for _, item := range typed {
			normalized, ok, err := realtimeAuditToolOutputWithin(item, depth+1, budget)
			if err != nil {
				return nil, false, err
			}
			if ok {
				if text, isText := normalized.(string); isText {
					items = append(items, map[string]any{"type": "input_text", "text": text})
				} else if children, isList := normalized.([]any); isList {
					items = append(items, children...)
				} else {
					items = append(items, normalized)
				}
			}
		}
		return items, len(items) > 0, nil
	case map[string]any:
		typeName, _ := typed["type"].(string)
		blocks := make([]any, 0, len(typed))
		visited := map[string]bool{"type": true, "role": true}
		appendChild := func(child any) error {
			normalized, ok, err := realtimeAuditToolOutputWithin(child, depth+1, budget)
			if err != nil {
				return err
			}
			if !ok {
				return nil
			}
			if text, isText := normalized.(string); isText {
				blocks = append(blocks, map[string]any{"type": "input_text", "text": text})
			} else if children, isList := normalized.([]any); isList {
				blocks = append(blocks, children...)
			} else {
				blocks = append(blocks, normalized)
			}
			return nil
		}
		mediaCarrier := realtimeAuditMediaCarrier(typeName) || realtimeAuditInlineMediaCarrier(typed) || realtimeAuditMimeDataCarrier(typed)
		if mediaCarrier {
			media := typed
			if typeName == "" && realtimeAuditMimeDataCarrier(typed) {
				media = make(map[string]any, len(typed)+1)
				for key, value := range typed {
					media[key] = value
				}
				media["type"] = "input_image"
			}
			blocks = append(blocks, media)
		}
		if child, exists := typed["text"]; exists {
			visited["text"] = true
			if err := appendChild(child); err != nil {
				return nil, false, err
			}
		}
		if child, exists := typed["transcript"]; exists {
			visited["transcript"] = true
			if err := appendChild(child); err != nil {
				return nil, false, err
			}
		}
		for _, key := range []string{"content", "parts", "logs", "stdout", "stderr", "output", "outputs", "results"} {
			if child, exists := typed[key]; exists {
				visited[key] = true
				if err := appendChild(child); err != nil {
					return nil, false, err
				}
			}
		}
		keys := make([]string, 0, len(typed))
		for key := range typed {
			if !visited[key] {
				keys = append(keys, key)
			}
		}
		sort.Strings(keys)
		for _, key := range keys {
			child := typed[key]
			if key == "data" && realtimeAuditImageDataURL(child) {
				blocks = append(blocks, map[string]any{"type": "input_image", "image_url": child})
				continue
			}
			if mediaCarrier && (key == "data" || key == "mime_type" || key == "mimeType" || key == "url" || key == "file_url" || key == "file_id" || key == "detail" || key == "format" || realtimeAuditBinaryField(key)) {
				continue
			}
			if key == "image_url" || key == "image" {
				blocks = append(blocks, map[string]any{"type": "input_image", "image_url": child})
				continue
			}
			if realtimeAuditBinaryField(key) {
				continue
			}
			if err := appendChild(child); err != nil {
				return nil, false, err
			}
		}
		if len(blocks) > 0 {
			return blocks, true, nil
		}
		return typed, true, nil
	default:
		return nil, false, nil
	}
}

func realtimeAuditMediaCarrier(typeName string) bool {
	switch strings.ToLower(strings.TrimSpace(typeName)) {
	case "image", "input_image", "image_url", "audio", "input_audio", "output_audio", "audio_url", "video", "input_video", "video_url", "file", "input_file", "document", "computer_screenshot":
		return true
	default:
		return false
	}
}

func realtimeAuditInlineMediaCarrier(value map[string]any) bool {
	for _, key := range []string{"inlineData", "inline_data", "fileData", "file_data"} {
		if _, exists := value[key]; exists {
			return true
		}
	}
	return false
}

func realtimeAuditMimeDataCarrier(value map[string]any) bool {
	mime, _ := value["mime_type"].(string)
	if mime == "" {
		mime, _ = value["mimeType"].(string)
	}
	data, _ := value["data"].(string)
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(mime)), "image/") && strings.TrimSpace(data) != ""
}

func realtimeAuditImageDataURL(value any) bool {
	text, ok := value.(string)
	if !ok {
		return false
	}
	text = strings.ToLower(strings.TrimSpace(text))
	return strings.HasPrefix(text, "data:image/") && strings.Contains(text, ";base64,")
}

func realtimeAuditBinaryField(key string) bool {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "audio", "image", "image_url", "input_audio", "input_image", "inline_data", "inlinedata", "file_data", "filedata", "bytes", "base64":
		return true
	default:
		return false
	}
}

func audioOnlyRealtimeContent(value any) bool {
	switch typed := value.(type) {
	case []any:
		if len(typed) == 0 {
			return false
		}
		for _, item := range typed {
			if !audioOnlyRealtimeContent(item) {
				return false
			}
		}
		return true
	case map[string]any:
		typeName, _ := typed["type"].(string)
		switch typeName {
		case "audio", "input_audio", "output_audio", "audio_url":
			_, hasTranscript := typed["transcript"]
			transcript, _ := typed["transcript"].(string)
			return !hasTranscript || strings.TrimSpace(transcript) == ""
		default:
			return false
		}
	default:
		return false
	}
}

func realtimeAuditContent(value any, depth int) (any, bool) {
	if depth > 64 {
		// Leave excessive nesting to the existing inspection budget checks.
		return value, true
	}
	switch typed := value.(type) {
	case string:
		return typed, strings.TrimSpace(typed) != ""
	case []any:
		filtered := make([]any, 0, len(typed))
		for _, item := range typed {
			if content, ok := realtimeAuditContent(item, depth+1); ok {
				filtered = append(filtered, content)
			}
		}
		return filtered, len(filtered) > 0
	case map[string]any:
		typeName, _ := typed["type"].(string)
		switch typeName {
		case "audio", "input_audio", "output_audio", "audio_url":
			if transcript, ok := typed["transcript"].(string); ok && strings.TrimSpace(transcript) != "" {
				return map[string]any{"type": "input_text", "text": transcript}, true
			}
			return nil, false
		default:
			// Preserve supported media and unknown blocks for existing fail-closed
			// inspection, including source and attachment validation.
			return typed, true
		}
	}
	return nil, false
}
