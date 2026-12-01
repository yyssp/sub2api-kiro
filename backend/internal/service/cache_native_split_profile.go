package service

import (
	"bytes"
	"encoding/json"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/pkg/anthropictokenizer"
)

func buildNativeSplitProfile(body []byte, model string, request int, cfg CacheStrategyConfig) (*cacheProfile, bool) {
	var payload map[string]any
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if decoder.Decode(&payload) != nil || payload == nil {
		return nil, false
	}
	if request <= 0 {
		request = int(anthropictokenizer.K1CountAllTokens(k1HighSystem(payload["system"]), k1HighMessages(payload["messages"]), k1HighTools(payload["tools"])))
	}
	p := &cacheProfile{model: model, runtimeInputTokens: max(request, 0), reportedInputTokens: max(request, 0), nativeLocalSplit: true, nativeSourceProfile: true, policy: cfg, policyEnabled: true, rawBody: append([]byte(nil), body...)}
	stable := cfg.Kind == CacheStrategyKindStableSegment
	defaultTTL := cacheDefaultTTL
	if stable && cfg.DefaultTTLSeconds > 0 {
		defaultTTL = time.Duration(cfg.DefaultTTLSeconds) * time.Second
	}
	explicitTTL := func(block map[string]any) *time.Duration {
		ttl := k1CacheTTL(block)
		if ttl == nil {
			return nil
		}
		if stable {
			t := defaultTTL
			if *ttl >= cacheOneHourTTL {
				t = time.Duration(max(cfg.HourTTLSeconds, 3600)) * time.Second
			}
			return &t
		}
		return ttl
	}
	add := func(value map[string]any, ttl *time.Duration) {
		block := value
		if nested, ok := value["block"].(map[string]any); ok {
			block = nested
		}
		typ, _ := block["type"].(string)
		text, _ := block["text"].(string)
		if (typ == "" || typ == "text") && strings.HasPrefix(strings.ToLower(strings.TrimLeftFunc(text, unicode.IsSpace)), "x-anthropic-billing-header:") {
			return
		}
		canonical, err := k1CacheCanonicalJSON(value)
		if err != nil {
			return
		}
		p.pendingBlocks = append(p.pendingBlocks, pendingCacheBlock{value: value, tokens: int(anthropictokenizer.K1CountTokens(string(canonical))), breakpointTTL: ttl})
	}
	if stable {
		add(map[string]any{"kind": "request_prelude", "tool_choice": payload["tool_choice"]}, nil)
	}
	if !stable || cfg.CacheTools {
		tools, _ := payload["tools"].([]any)
		for _, raw := range tools {
			tool, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			name, _ := tool["name"].(string)
			desc, _ := tool["description"].(string)
			schema := tool["input_schema"]
			if schema == nil {
				schema = map[string]any{}
			}
			value := map[string]any{"kind": "tool", "type": tool["type"], "name": name, "description": desc, "input_schema": schema, "max_uses": tool["max_uses"]}
			var ttl *time.Duration
			if !stable || cfg.StableSegment.HonorExplicitCacheControl {
				ttl = explicitTTL(tool)
			}
			if ttl == nil && stable && cfg.StableSegment.AutoCacheTools {
				ttl = durationPtr(defaultTTL)
			}
			add(value, ttl)
		}
	}
	system := normalizeKiroSystemBlocks(payload["system"])
	start := 0
	if !stable {
		for i, raw := range system {
			if block, ok := raw.(map[string]any); ok && block["cache_control"] != nil {
				start = i
				break
			}
		}
	}
	if !stable || cfg.CacheSystem {
		for _, raw := range system[start:] {
			systemBlock, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			text, _ := systemBlock["text"].(string)
			block := map[string]any{"type": "text", "text": text}
			var ttl *time.Duration
			if !stable || cfg.StableSegment.HonorExplicitCacheControl {
				ttl = explicitTTL(systemBlock)
			}
			if ttl == nil && stable && cfg.StableSegment.AutoCacheSystem {
				ttl = durationPtr(defaultTTL)
			}
			add(map[string]any{"kind": "system", "block": block}, ttl)
		}
	}
	if !stable && len(p.pendingBlocks) > 0 {
		last := &p.pendingBlocks[len(p.pendingBlocks)-1]
		if last.breakpointTTL == nil {
			last.breakpointTTL = durationPtr(defaultTTL)
		}
	}
	messages, _ := payload["messages"].([]any)
	historyEnd := len(messages)
	if stable && len(messages) > 0 {
		if last, ok := messages[len(messages)-1].(map[string]any); ok && strings.EqualFold(stringValue(last["role"]), "user") {
			historyEnd--
		}
	}
	appendMessage := func(message map[string]any, auto bool) {
		role := stringValue(message["role"])
		content := message["content"]
		items := []any{}
		switch v := content.(type) {
		case string:
			items = []any{map[string]any{"type": "text", "text": v}}
		case []any:
			items = v
		case nil:
		default:
			items = []any{v}
		}
		for i, item := range items {
			var ttl *time.Duration
			if block, ok := item.(map[string]any); ok && (!stable || cfg.StableSegment.HonorExplicitCacheControl) {
				ttl = explicitTTL(block)
			}
			if ttl == nil && auto && i == len(items)-1 {
				ttl = durationPtr(defaultTTL)
			}
			add(map[string]any{"kind": "message", "role": role, "block": item}, ttl)
		}
	}
	start = 0
	if stable && cfg.StableSegment.HistoryMessageLimit > 0 {
		start = max(historyEnd-cfg.StableSegment.HistoryMessageLimit, 0)
	}
	if !stable || cfg.CacheHistory {
		for i := start; i < historyEnd; i++ {
			message, ok := messages[i].(map[string]any)
			if !ok {
				continue
			}
			last := i == len(messages)-1
			if !stable && last && stringValue(message["role"]) == "user" && cfg.CacheCurrentUserStablePrefix && cfg.CurrentUserStablePrefixMaxTokens > 0 && !nativeMessageHasCacheControl(message) {
				if prefix := nativeCurrentUserPrefix(message, cfg.CurrentUserStablePrefixMaxTokens); prefix != nil {
					add(prefix, durationPtr(defaultTTL))
				}
				continue
			}
			appendMessage(message, !stable && !last || stable && cfg.StableSegment.AutoCacheHistoryMessageEnds)
		}
	}
	if stable && cfg.CacheCurrentUserStablePrefix && cfg.CurrentUserStablePrefixMaxTokens > 0 && historyEnd < len(messages) {
		if message, ok := messages[len(messages)-1].(map[string]any); ok && !nativeMessageHasCacheControl(message) {
			if prefix := nativeCurrentUserPrefix(message, cfg.CurrentUserStablePrefixMaxTokens); prefix != nil {
				add(prefix, durationPtr(defaultTTL))
			}
		}
	}
	p.totalInputTokens = request
	rebuildCacheProfile(p)
	if len(p.blocks) > 0 {
		p.totalInputTokens = max(request, p.blocks[len(p.blocks)-1].cumulativeTokens)
	}
	if len(p.breakpoints) == 0 {
		return nil, false
	}
	return p, true
}

func nativeMessageHasCacheControl(message map[string]any) bool {
	switch content := message["content"].(type) {
	case map[string]any:
		_, ok := content["cache_control"]
		return ok
	case []any:
		for _, item := range content {
			if block, ok := item.(map[string]any); ok {
				if _, has := block["cache_control"]; has {
					return true
				}
			}
		}
	}
	return false
}

func nativeCurrentUserPrefix(message map[string]any, capTokens int) map[string]any {
	text := ""
	switch c := message["content"].(type) {
	case string:
		text = c
	case []any:
		parts := []string{}
		for _, item := range c {
			if b, ok := item.(map[string]any); ok && b["type"] == "text" {
				if s, ok := b["text"].(string); ok {
					parts = append(parts, s)
				}
			}
		}
		text = strings.Join(parts, "\n")
	}
	text = strings.TrimSpace(text)
	if text == "" || capTokens <= 0 {
		return nil
	}
	truncate := func(text string, n int) string {
		n = min(n, len(text))
		for n > 0 && !utf8.ValidString(text[:n]) {
			n--
		}
		return strings.TrimRightFunc(text[:n], unicode.IsSpace)
	}
	if tokens := int(anthropictokenizer.K1CountTokens(text)); tokens > capTokens {
		text = truncate(text, max(int(float64(len(text))*float64(capTokens)/float64(tokens)), 1))
	}
	for text != "" && int(anthropictokenizer.K1CountTokens(text)) > capTokens {
		text = truncate(text, len(text)*9/10)
	}
	for text != "" {
		value := map[string]any{"kind": "current_user_stable_prefix", "role": message["role"], "block": map[string]any{"type": "text", "text": text}}
		canonical, err := k1CacheCanonicalJSON(value)
		if err != nil {
			return nil
		}
		if int(anthropictokenizer.K1CountTokens(string(canonical))) <= capTokens {
			return value
		}
		text = truncate(text, len(text)*9/10)
	}
	return nil
}
