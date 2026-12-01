package service

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/Wei-Shaw/sub2api/internal/pkg/anthropictokenizer"
)

// kiro.rs 5b5bfaf4 prompt_cache.rs: flatten_cache_blocks and build_profile_with_blocks.
func buildK1HighCacheProfile(body []byte, model string, inputTokens int) (*cacheProfile, bool) {
	var payload map[string]any
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if decoder.Decode(&payload) != nil || payload == nil {
		return nil, false
	}
	if inputTokens <= 0 {
		inputTokens = int(anthropictokenizer.K1CountAllTokens(k1HighSystem(payload["system"]), k1HighMessages(payload["messages"]), k1HighTools(payload["tools"])))
	}
	p := &cacheProfile{model: model, rawBody: body, k1HighCacheBlocks: true, runtimeInputTokens: max(inputTokens, 0), scaleBreakpointsToInputTokens: true}
	metadata, _ := payload["metadata"].(map[string]any)
	userID, _ := metadata["user_id"].(string)
	hasConversation := false
	var metadataUser map[string]any
	if json.Unmarshal([]byte(userID), &metadataUser) == nil {
		if session, ok := metadataUser["session_id"].(string); ok {
			hasConversation = looksLikeUUID(session)
		}
	}
	if i := strings.Index(userID, "session_"); i >= 0 && len(userID[i+8:]) >= 36 {
		hasConversation = hasConversation || looksLikeUUID(userID[i+8:i+44])
	}
	firstTurn := true
	initialMessages, _ := payload["messages"].([]any)
	for _, raw := range initialMessages {
		if message, ok := raw.(map[string]any); ok {
			role, _ := message["role"].(string)
			if strings.EqualFold(role, "assistant") {
				firstTurn = false
			}
		}
	}
	p.suppressFirstTurnFallbackRead = !hasConversation && firstTurn
	add := func(value map[string]any, messageIndex *int, messageEnd bool) {
		block := value
		if nested, ok := value["block"].(map[string]any); ok {
			block = nested
		}
		kind, _ := block["type"].(string)
		text, _ := block["text"].(string)
		if (kind == "" || kind == "text") && strings.HasPrefix(strings.ToLower(strings.TrimLeftFunc(text, unicode.IsSpace)), "x-anthropic-billing-header:") {
			return
		}
		canonical, err := k1CacheCanonicalJSON(value)
		if err != nil {
			return
		}
		p.pendingBlocks = append(p.pendingBlocks, pendingCacheBlock{value: value, tokens: int(anthropictokenizer.K1CountTokens(string(canonical))), breakpointTTL: k1CacheTTL(block), messageIndex: messageIndex, isMessageEnd: messageEnd})
	}
	add(map[string]any{"kind": "request_prelude", "tool_choice": payload["tool_choice"]}, nil, false)
	tools, _ := payload["tools"].([]any)
	for _, raw := range tools {
		tool, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		name, _ := tool["name"].(string)
		description, _ := tool["description"].(string)
		schema := tool["input_schema"]
		if schema == nil {
			schema = map[string]any{}
		}
		value := map[string]any{"kind": "tool", "type": tool["type"], "name": name, "description": description, "input_schema": schema, "max_uses": tool["max_uses"]}
		if cc, ok := tool["cache_control"]; ok {
			value["cache_control"] = cc
		}
		add(value, nil, false)
	}
	for _, raw := range normalizeKiroSystemBlocks(payload["system"]) {
		system, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		text, _ := system["text"].(string)
		block := map[string]any{"type": "text", "text": text}
		if cc, ok := system["cache_control"]; ok {
			block["cache_control"] = cc
		}
		add(map[string]any{"kind": "system", "block": block}, nil, false)
	}
	messages, _ := payload["messages"].([]any)
	for i, raw := range messages {
		message, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		role, _ := message["role"].(string)
		content := message["content"]
		switch value := content.(type) {
		case nil:
		case []any:
			for j, block := range value {
				add(map[string]any{"kind": "message", "role": role, "block": block}, &i, j == len(value)-1)
			}
		case string:
			add(map[string]any{"kind": "message", "role": role, "block": map[string]any{"type": "text", "text": value}}, &i, true)
		default:
			add(map[string]any{"kind": "message", "role": role, "block": value}, &i, true)
		}
	}
	if len(p.pendingBlocks) == 0 {
		return nil, false
	}
	for _, block := range p.pendingBlocks {
		p.totalInputTokens = saturatingAddInt(p.totalInputTokens, block.tokens)
	}
	p.totalInputTokens = max(p.totalInputTokens, p.runtimeInputTokens)
	p.reportedInputTokens = p.runtimeInputTokens
	rebuildCacheProfile(p)
	if len(p.breakpoints) == 0 {
		// The synthesized generic profile uses a single marker, while lookup still covers every block.
		p.breakpoints = []cacheBreakpoint{{blockIndex: len(p.blocks) - 1, ttl: cacheDefaultTTL}}
		p.defaultedBreakpoints = true
		p.pendingBlocks[len(p.pendingBlocks)-1].breakpointTTL = durationPtr(cacheDefaultTTL)
	}
	return p, true
}

func durationPtr(value time.Duration) *time.Duration { return &value }

func k1CacheTTL(block map[string]any) *time.Duration {
	cc, ok := block["cache_control"].(map[string]any)
	if !ok {
		return nil
	}
	kind, _ := cc["type"].(string)
	if !strings.EqualFold(kind, "ephemeral") {
		return nil
	}
	ttl := cacheDefaultTTL
	var seconds float64
	switch value := cc["ttl"].(type) {
	case json.Number:
		seconds, _ = value.Float64()
	case string:
		value = strings.ToLower(strings.TrimSpace(value))
		if parsed, err := time.ParseDuration(value); err == nil {
			seconds = parsed.Seconds()
		} else if integer, err := strconv.ParseUint(value, 10, 64); err == nil {
			seconds = float64(integer)
		}
	}
	if seconds > cacheDefaultTTL.Seconds() {
		ttl = cacheOneHourTTL
	}
	return &ttl
}

func k1CacheCanonicalJSON(value any) ([]byte, error) {
	return anthropictokenizer.K1MarshalJSON(k1CacheCanonicalValue(value))
}

func k1CacheCanonicalValue(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(typed))
		for key, child := range typed {
			if key == "cache_control" {
				continue
			}
			if key == "tool_index" || key == "system_index" || key == "message_index" || key == "block_index" || isCacheVolatileKey(key, child, typed) {
				out[key] = nil
			} else {
				out[key] = k1CacheCanonicalValue(child)
			}
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for i, child := range typed {
			out[i] = k1CacheCanonicalValue(child)
		}
		return out
	default:
		return value
	}
}

func k1HighSystem(value any) any {
	if _, ok := value.(string); ok {
		return value
	}
	items, _ := value.([]any)
	out := make([]anthropictokenizer.K1SystemMessage, 0, len(items))
	for _, item := range items {
		if block, ok := item.(map[string]any); ok {
			text, _ := block["text"].(string)
			out = append(out, anthropictokenizer.K1SystemMessage{Text: text})
		}
	}
	return out
}

func k1HighMessages(value any) []any {
	items, _ := value.([]any)
	out := make([]any, 0, len(items))
	for _, item := range items {
		if message, ok := item.(map[string]any); ok {
			out = append(out, message["content"])
		}
	}
	return out
}

func k1HighTools(value any) []anthropictokenizer.K1Tool {
	items, _ := value.([]any)
	out := make([]anthropictokenizer.K1Tool, 0, len(items))
	for _, item := range items {
		if tool, ok := item.(map[string]any); ok {
			name, _ := tool["name"].(string)
			description, _ := tool["description"].(string)
			out = append(out, anthropictokenizer.K1Tool{Name: name, Description: description, InputSchema: tool["input_schema"]})
		}
	}
	return out
}
