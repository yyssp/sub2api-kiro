package service

import (
	"math"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/tidwall/gjson"
)

const (
	localRuleUnknownUserScope       = "user_task_unknown"
	localRuleToolActiveHintsScope   = "tool_active_hints"
	localRuleStrictFingerprint      = "_strict_source_fingerprint"
	localRuleTextFingerprintOnly    = "_text_fingerprint_only"
	localRuleNonTextFingerprint     = "_nontext_fingerprint_source"
	maxLocalRuleSources             = 4096
	maxLocalRuleTextBytes           = 4 * 1024 * 1024
	maxLocalRuleTextDepth           = 32
	maxLocalRuleTextNodes           = 32768
	maxLocalRuleActiveHintJSONBytes = 64 * 1024
	maxLocalRuleActiveHints         = 16
	maxLocalRuleActiveHintRunes     = 4096
)

type localDecodedContext struct {
	text       string
	incomplete bool
	exclusions map[string]localDecodedExclusions
	index      *localTextIndex
}

type localDecodedExclusions struct {
	exceptions []localSpan
	negative   []localSpan
	err        error
}

type localRuleSource struct {
	scope         string
	messageIndex  int
	text          string
	taskBoundary  bool
	decodeContext *localDecodedContext
	contextStart  int
	decodedView   bool
}

type localRuleSourceCollector struct {
	sources            []localRuleSource
	scopes             map[string]bool
	bytes              int
	limited            bool
	itemsLimited       bool
	unresolved         bool
	fingerprintNonText bool
	visited            int
	media              *moderationMediaInspection
	serverContext      bool
	taskBoundaries     map[string]int
}

func extractLocalRuleSources(protocol string, body []byte) []localRuleSource {
	return extractLocalRuleSourcesForScopes(protocol, body, nil)
}

// A nil selection preserves the all-source contract. Unselected values stay in
// their original JSON representation, including escaped strings.
func extractLocalRuleSourcesForScopes(protocol string, body []byte, scopes map[string]bool) []localRuleSource {
	return collectLocalRuleSourcesForScopes(protocol, body, scopes, nil)
}

func collectLocalRuleSourcesForScopes(protocol string, body []byte, scopes map[string]bool, media *moderationMediaInspection) []localRuleSource {
	if scopes != nil && !scopes["system"] && !scopes["current_user"] && !scopes["user_history"] && !scopes["assistant_history"] && !scopes["tool_results"] && !scopes["tool_active_hints"] && !scopes["tool_names"] && !scopes["tool_definitions"] && !scopes["tool_arguments"] {
		return nil
	}
	if len(body) == 0 || !gjson.ValidBytes(body) {
		return nil
	}
	root := gjson.ParseBytes(body)
	c := &localRuleSourceCollector{scopes: scopes, media: media}
	if (scopes[localRuleStrictFingerprint] || scopes[localRuleToolActiveHintsScope]) && !c.fingerprintRoutingUnambiguous(root) {
		return []localRuleSource{{scope: "limit_exceeded", messageIndex: -1, text: "unresolved_item_reference"}}
	}
	if protocol == ContentModerationProtocolOpenAIResponses || protocol == ContentModerationProtocolOpenAICodexMemory || !localSourceGet(root, "messages").Exists() {
		for _, key := range []string{"previous_response_id", "previousResponseId", "response.previous_response_id", "response.previousResponseId", "conversation", "response.conversation", "prompt.id", "response.prompt.id", "cachedContent", "cached_content"} {
			value := localSourceGet(root, key)
			if value.Type == gjson.String && strings.TrimSpace(localSourceString(value)) != "" || value.IsObject() && strings.TrimSpace(localSourceString(localSourceGet(value, "id"))) != "" {
				c.serverContext = true
			}
		}
	}
	switch protocol {
	case ContentModerationProtocolAnthropicMessages:
		c.fieldText("system", -1, root, "system")
		c.messages(localSourceGet(root, "messages"))
		c.fieldToolNames(root, "tools", -1)
		c.fieldToolDefinitions(root, "tools", -1)
	case ContentModerationProtocolOpenAIChat:
		messages := localSourceGet(root, "messages")
		c.messages(messages)
		if !messages.Exists() {
			c.responses(responseInput(root))
			c.responseEnvelope(root)
		}
		c.fieldToolNames(root, "tools", -1)
		c.fieldToolDefinitions(root, "tools", -1)
		if c.media != nil {
			c.fieldToolNames(root, "functions", -1)
		}
		c.fieldToolDefinitions(root, "functions", -1)
	case ContentModerationProtocolOpenAIResponses:
		c.fieldText("system", -1, root, "instructions")
		c.responses(responseInput(root))
		c.responseEnvelope(root)
		c.fieldToolNames(root, "tools", -1)
		c.fieldToolDefinitions(root, "tools", -1)
	case ContentModerationProtocolOpenAICodexMemory:
		c.fieldText("system", -1, root, "instructions")
		if c.wantsMessages() {
			var items []gjson.Result
			localSourceEach(localSourceGet(root, "traces"), func(trace gjson.Result) bool {
				if !c.visit(0) {
					return false
				}
				localSourceEach(localSourceGet(trace, "items"), func(item gjson.Result) bool {
					items = append(items, item)
					if len(items) > c.maxItems() {
						c.limited = true
						return false
					}
					return true
				})
				return !c.limited
			})
			c.responseItems(items)
		}
		c.fieldToolNames(root, "tools", -1)
		c.fieldToolDefinitions(root, "tools", -1)
	case ContentModerationProtocolGemini:
		c.gemini(root)
	case ContentModerationProtocolOpenAIImages:
		c.fieldText("current_user", 0, root, "prompt")
		if c.accepts("current_user") && c.media != nil {
			c.media.inspectImageInput(localSourceGet(root, "images"), 0)
		}
	case ContentModerationProtocolTypeSafeSystemOne:
		// System One questions describe classification, including samples
		// inside instructions. There is no conversational current-user
		// execution task here. Preserve the deployed directive-rule scope;
		// neither samples nor input/messages extensions invent one. Semantic
		// auditing and the explicit legacy keyword policy still inspect the
		// complete envelope, including instructions, state and criteria.
		if c.accepts("current_user") && c.media != nil {
			var parts []string
			moderationTextCollector{}.collectSystemOneInput(body, &parts)
			c.add("current_user", 0, strings.Join(parts, "\n"))
		}
	default:
		switch {
		case localSourceGet(root, "messages").IsArray():
			c.fieldText("system", -1, root, "system")
			c.messages(localSourceGet(root, "messages"))
			c.fieldToolNames(root, "tools", -1)
			c.fieldToolDefinitions(root, "tools", -1)
		case localSourceGet(root, "input").Exists() || localSourceGet(root, "response.input").Exists():
			c.fieldText("system", -1, root, "instructions")
			c.responses(responseInput(root))
			c.responseEnvelope(root)
			c.fieldToolNames(root, "tools", -1)
			c.fieldToolDefinitions(root, "tools", -1)
		case localSourceGet(root, "contents").IsArray():
			c.gemini(root)
		}
	}
	// Empty media tasks carry ordering metadata, not lexical sources. At most
	// one latest boundary per user scope is needed, and none spends the deployed
	// 4096-text-source allowance. Extraction remains bounded by the same JSON
	// item/node/depth limits even when there are many media-only tasks.
	for _, scope := range []string{"current_user", "user_history"} {
		if index, ok := c.taskBoundaries[scope]; ok {
			c.sources = append(c.sources, localRuleSource{scope: scope, messageIndex: index, taskBoundary: true})
		}
	}
	if c.limited || c.itemsLimited {
		c.sources = append(c.sources, localRuleSource{scope: "limit_exceeded", messageIndex: -1})
	}
	if c.unresolved {
		c.sources = append(c.sources, localRuleSource{scope: "limit_exceeded", messageIndex: -1, text: "unresolved_item_reference"})
	}
	if c.fingerprintNonText {
		c.sources = append(c.sources, localRuleSource{scope: localRuleNonTextFingerprint, messageIndex: -1, taskBoundary: true})
	}
	return c.sources
}

// Check duplicate keys only in containers that route source/task identity.
// Content containers are checked when the selected source is projected. Tool
// history and assistant payload complexity cannot invalidate an independent
// system/current-user fingerprint.
func (c *localRuleSourceCollector) fingerprintRoutingUnambiguous(root gjson.Result) bool {
	unique := func(value gjson.Result) bool {
		if !value.IsObject() || !c.visit(0) {
			return false
		}
		seen := map[string]bool{}
		valid := true
		value.ForEach(func(key, _ gjson.Result) bool {
			if !c.visit(0) || seen[key.String()] {
				valid = false
				return false
			}
			seen[key.String()] = true
			return true
		})
		return valid
	}
	if !unique(root) {
		return false
	}
	if response := localSourceGet(root, "response"); response.IsObject() && !unique(response) {
		return false
	}
	for _, path := range []string{"systemInstruction", "system_instruction"} {
		if value := localSourceGet(root, path); value.IsObject() && !unique(value) {
			return false
		}
	}
	for _, path := range []string{"messages", "input", "response.input", "contents"} {
		items := localSourceGet(root, path)
		valid := true
		if items.IsArray() {
			items.ForEach(func(_, item gjson.Result) bool {
				if item.IsObject() && !unique(item) {
					valid = false
				}
				return valid
			})
		} else if items.IsObject() {
			valid = unique(items)
		}
		if !valid {
			return false
		}
	}
	valid := true
	localSourceEach(localSourceGet(root, "traces"), func(trace gjson.Result) bool {
		if !unique(trace) {
			valid = false
			return false
		}
		localSourceEach(localSourceGet(trace, "items"), func(item gjson.Result) bool {
			if item.IsObject() && !unique(item) {
				valid = false
			}
			return valid
		})
		return valid
	})
	return valid
}

// A response.create event may put both instructions and tools next to response.input.
func (c *localRuleSourceCollector) responseEnvelope(root gjson.Result) {
	if c.media == nil {
		return
	}
	response := localSourceGet(root, "response")
	if response.IsObject() {
		c.fieldText("system", -1, response, "instructions")
		c.fieldToolNames(response, "tools", -1)
		c.fieldToolDefinitions(response, "tools", -1)
	}
}

func responseInput(root gjson.Result) gjson.Result {
	if input := localSourceGet(root, "input"); input.Exists() {
		return input
	}
	return localSourceGet(root, "response.input")
}

func (c *localRuleSourceCollector) accepts(scope string) bool {
	if scope == localRuleToolActiveHintsScope && c.scopes == nil {
		// New structural scopes are opt-in and do not alter legacy all-source
		// extraction or spend its source/text allowance.
		return false
	}
	if c.scopes == nil && (scope == "assistant_history" || scope == "tool_definitions" || scope == "tool_arguments") {
		// These added semantic-audit sources stay opt-in and cannot broaden
		// existing local-rule extraction.
		return false
	}
	if scope == localRuleUnknownUserScope {
		return c.scopes == nil || c.scopes["current_user"] || c.scopes["user_history"]
	}
	return c.scopes == nil || c.scopes[scope]
}
func (c *localRuleSourceCollector) wantsUsers() bool {
	return c.accepts("current_user") || c.accepts("user_history")
}
func (c *localRuleSourceCollector) wantsMessages() bool {
	return c.wantsUsers() || c.accepts("system") || c.accepts("assistant_history") || c.accepts("tool_results") || c.accepts("tool_active_hints") || c.accepts("tool_names") || c.accepts("tool_definitions") || c.accepts("tool_arguments")
}
func (c *localRuleSourceCollector) serverContextScopeSelected() bool {
	return c.accepts("user_history") || c.accepts("system") || c.accepts("assistant_history") || c.accepts("tool_names") || c.accepts("tool_definitions") || c.accepts("tool_arguments") || c.accepts("tool_results") || c.accepts(localRuleToolActiveHintsScope)
}
func (c *localRuleSourceCollector) maxItems() int {
	if c.scopes == nil {
		return maxLocalRuleSources
	}
	return maxLocalRuleTextNodes
}
func (c *localRuleSourceCollector) userScope(index, current int) string {
	if index == current {
		return "current_user"
	}
	return "user_history"
}

// Semantic extraction has its own request and character limits. Do not
// inherit the smaller regex budget when collecting text for a remote audit.
func (c *localRuleSourceCollector) textByteLimit() int {
	if c.media != nil {
		// Allow the configured number of full-width runes without an
		// independent byte ceiling. Saturate instead of overflowing.
		limit := c.media.maxInputRunes
		if limit <= 0 {
			limit = defaultModerationInputRunes
		}
		if limit > math.MaxInt/utf8.UTFMax {
			return math.MaxInt
		}
		return limit * utf8.UTFMax
	}
	return maxLocalRuleTextBytes
}

func (c *localRuleSourceCollector) add(scope string, index int, text string) {
	if c.limited || !c.accepts(scope) || strings.TrimSpace(text) == "" {
		return
	}
	if len(c.sources) >= maxLocalRuleSources || len(text) > c.textByteLimit()-c.bytes {
		c.limited = true
		return
	}
	c.sources = append(c.sources, localRuleSource{scope: scope, messageIndex: index, text: text})
	c.bytes += len(text)
}

// A media-only real user task is an identity boundary, not lexical content.
func (c *localRuleSourceCollector) addTaskBoundary(scope string, index int) {
	if c.limited || !c.accepts(scope) {
		return
	}
	if c.taskBoundaries == nil {
		c.taskBoundaries = make(map[string]int, 2)
	}
	if previous, exists := c.taskBoundaries[scope]; !exists || index > previous {
		c.taskBoundaries[scope] = index
	}
}
func (c *localRuleSourceCollector) fieldText(scope string, index int, value gjson.Result, path string) {
	if c.accepts(scope) {
		c.addText(scope, index, localSourceGet(value, path))
	}
}
func (c *localRuleSourceCollector) addText(scope string, index int, value gjson.Result) {
	if !c.accepts(scope) {
		return
	}
	if c.scopes[localRuleStrictFingerprint] && value.Exists() && !c.fingerprintTextComplete(value, 0) {
		c.unresolved = true
		return
	}
	c.inspectMedia(value, scope == "tool_results")
	var builder strings.Builder
	hasTask := c.appendText(&builder, value, 0)
	if builder.Len() == 0 && (scope == "current_user" || scope == "user_history") && hasTask {
		c.addTaskBoundary(scope, index)
		return
	}
	c.add(scope, index, builder.String())
}

// A complete text fingerprint must not erase documents, unknown content or
// instruction-bearing fields while projecting the text. This is opt-in;
// ordinary lexical extraction preserves its existing protocol behavior.
func (c *localRuleSourceCollector) fingerprintTextComplete(value gjson.Result, depth int) bool {
	if !c.visit(depth) {
		return false
	}
	if value.Type == gjson.String {
		return true
	}
	if value.IsArray() {
		valid := true
		value.ForEach(func(_, child gjson.Result) bool {
			valid = c.fingerprintTextComplete(child, depth+1)
			return valid
		})
		return valid
	}
	// A known media carrier cannot equal a complete text-only fingerprint.
	// Record inapplicability without converting it into an inspection failure:
	// the normal media/semantic audit still owns this request. Continue walking
	// array siblings so a separate unknown carrier or limit remains unresolved.
	if value.IsObject() && c.scopes[localRuleTextFingerprintOnly] && localMediaContentType(localSourceString(localSourceGet(value, "type"))) {
		c.fingerprintNonText = true
		return c.fingerprintMediaCarrierComplete(value, depth+1, "media")
	}
	if !value.IsObject() || localSourceGet(value, "text").Type != gjson.String {
		return false
	}
	kind := localSourceString(localSourceGet(value, "type"))
	if kind != "" && kind != "text" && kind != "input_text" && kind != "output_text" {
		return false
	}
	valid := true
	seen := map[string]bool{}
	value.ForEach(func(key, _ gjson.Result) bool {
		name := key.String()
		if seen[name] || name != "type" && name != "text" && name != "cache_control" {
			valid = false
			return false
		}
		seen[name] = true
		return true
	})
	return valid
}

// Recognize only explicit, bounded media carriers. Unknown extra fields can
// carry instructions, so they retain the strict fingerprint's unresolved state.
// Do not recurse into a base64 payload or infer safety from its media type.
func (c *localRuleSourceCollector) fingerprintMediaCarrierComplete(value gjson.Result, depth int, carrier string) bool {
	if !value.IsObject() || !c.visit(depth) {
		return false
	}
	seen := map[string]bool{}
	valid := true
	value.ForEach(func(key, child gjson.Result) bool {
		name := key.String()
		if !c.visit(depth) || seen[name] {
			valid = false
			return false
		}
		seen[name] = true
		kind := ""
		switch carrier {
		case "media":
			switch name {
			case "type", "data", "media_type", "mime_type", "url", "file_id", "file_url", "detail", "format":
			case "source", "image_url", "audio_url", "input_audio", "cache_control":
				kind = name
			default:
				valid = false
			}
		case "source":
			switch name {
			case "type", "media_type", "mime_type", "data", "url", "file_id", "file_url":
			default:
				valid = false
			}
		case "image_url", "audio_url":
			valid = name == "url" || name == "detail"
		case "input_audio":
			valid = name == "data" || name == "format"
		case "cache_control":
			valid = name == "type" || name == "ttl" || name == "scope"
		default:
			valid = false
		}
		if !valid {
			return false
		}
		if kind != "" && child.IsObject() {
			valid = c.fingerprintMediaCarrierComplete(child, depth+1, kind)
		} else if kind == "source" || kind == "input_audio" || kind == "cache_control" {
			valid = false
		} else {
			valid = child.Type == gjson.String
		}
		return valid
	})
	return valid
}

func (c *localRuleSourceCollector) inspectMedia(value gjson.Result, toolResults bool) {
	if c.media != nil {
		c.media.inspect(value, 1, toolResults)
	}
}
func (c *localRuleSourceCollector) appendString(builder *strings.Builder, value gjson.Result) {
	if c.limited {
		return
	}
	text := localSourceString(value)
	if strings.TrimSpace(text) == "" {
		return
	}
	separator := 0
	if builder.Len() > 0 {
		separator = 1
	}
	if len(text)+separator > c.textByteLimit()-c.bytes-builder.Len() {
		c.limited = true
		return
	}
	if separator > 0 {
		_ = builder.WriteByte('\n')
	}
	_, _ = builder.WriteString(text)
}

// Return task identity during the existing extraction walk. A second hasText
// walk over empty text plus media would consume the structural allowance again
// and could erase later independent sources that the deployed engine handled.
func (c *localRuleSourceCollector) appendText(builder *strings.Builder, value gjson.Result, depth int) bool {
	if c.limited || !value.Exists() || !c.visit(depth) {
		return false
	}
	hasTask := false
	switch {
	case value.Type == gjson.String:
		c.appendString(builder, value)
		hasTask = localSourceHasText(value.Raw)
	case value.IsArray():
		localSourceEach(value, func(item gjson.Result) bool {
			// Always visit the item; an earlier boundary must not short-circuit
			// extraction of subsequent ordinary text in the same source.
			itemHasTask := c.appendText(builder, item, depth+1)
			hasTask = hasTask || itemHasTask
			return !c.limited
		})
	case value.IsObject():
		kind := localSourceString(localSourceGet(value, "type"))
		if localMediaContentType(kind) {
			return true
		}
		switch kind {
		case "", "text", "input_text", "output_text", "message":
			if text := localSourceGet(value, "text"); text.Type == gjson.String {
				c.appendString(builder, text)
				hasTask = localSourceHasText(text.Raw)
			}
			if content := localSourceGet(value, "content"); content.Exists() {
				contentHasTask := c.appendText(builder, content, depth+1)
				hasTask = hasTask || contentHasTask
			}
		}
	}
	return hasTask
}
func (c *localRuleSourceCollector) hasText(value gjson.Result, depth int) bool {
	if c.limited || !value.Exists() || !c.visit(depth) {
		return false
	}
	switch {
	case value.Type == gjson.String:
		return localSourceHasText(value.Raw)
	case value.IsArray():
		found := false
		localSourceEach(value, func(item gjson.Result) bool { found = c.hasText(item, depth+1); return !found && !c.limited })
		return found
	case value.IsObject():
		kind := localSourceString(localSourceGet(value, "type"))
		if localMediaContentType(kind) {
			return true
		}
		switch kind {
		case "", "text", "input_text", "output_text", "message":
			text := localSourceGet(value, "text")
			return text.Type == gjson.String && localSourceHasText(text.Raw) || c.hasText(localSourceGet(value, "content"), depth+1)
		}
	}
	return false
}

// Task identity and semantic-media completeness must recognize the same types.
func localMediaContentType(kind string) bool {
	switch kind {
	case "image", "image_url", "input_image", "computer_screenshot", "document", "file", "input_file", "audio", "input_audio", "audio_url", "video", "input_video", "video_url":
		return true
	default:
		return false
	}
}
func (c *localRuleSourceCollector) visit(depth int) bool {
	if c.limited {
		return false
	}
	c.visited++
	if depth > maxLocalRuleTextDepth || c.visited > maxLocalRuleTextNodes {
		c.limited = true
		return false
	}
	return true
}
func (c *localRuleSourceCollector) items(value gjson.Result) []gjson.Result {
	if !value.IsArray() {
		return nil
	}
	var items []gjson.Result
	localSourceEach(value, func(item gjson.Result) bool {
		if len(items) >= c.maxItems() {
			c.itemsLimited = true
			return false
		}
		items = append(items, item)
		return true
	})
	return items
}
func (c *localRuleSourceCollector) messages(value gjson.Result) {
	if !c.wantsMessages() {
		return
	}
	items := c.items(value)
	if c.itemsLimited && c.wantsUsers() {
		c.limited = true
		return
	}
	current := -1
	if c.wantsUsers() {
		for i := len(items) - 1; i >= 0 && !c.limited; i-- {
			if localSourceRole(items[i]) == "user" && c.hasText(localSourceGet(items[i], "content"), 0) {
				current = i
				break
			}
		}
	}
	for index, message := range items {
		if c.limited {
			return
		}
		switch localSourceRole(message) {
		case "system", "developer":
			c.fieldText("system", index, message, "content")
		case "user":
			if c.scopes[localRuleStrictFingerprint] && c.accepts("current_user") && index > current {
				validToolReturn := true
				content := localSourceGet(message, "content")
				if !content.IsArray() || len(content.Array()) == 0 {
					validToolReturn = false
				} else {
					localSourceEach(content, func(block gjson.Result) bool {
						if localSourceString(localSourceGet(block, "type")) != "tool_result" || !c.fingerprintCarrierUnique(block) {
							validToolReturn = false
						}
						return validToolReturn
					})
				}
				if !validToolReturn {
					c.unresolved = true
				}
			}
			c.fieldText(c.userScope(index, current), index, message, "content")
			c.contentToolResults(localSourceGet(message, "content"), index)
		case "tool", "function":
			c.fieldText("tool_results", index, message, "content")
			if c.accepts(localRuleToolActiveHintsScope) {
				c.activeHintTextSources(localSourceGet(message, "content"), index)
			}
		case "assistant":
			c.assistantText(index, message, "content")
			c.assistantToolNames(message, index)
			c.assistantToolArguments(message, index)
		}
	}
}
func (c *localRuleSourceCollector) assistantText(index int, message gjson.Result, field string) {
	if !c.accepts("assistant_history") {
		return
	}
	content := localSourceGet(message, field)
	c.addText("assistant_history", index, content)
	localSourceEach(content, func(block gjson.Result) bool {
		if c.limited {
			return false
		}
		switch localSourceString(localSourceGet(block, "type")) {
		case "summary_text", "reasoning_text":
			c.fieldText("assistant_history", index, block, "text")
		case "refusal":
			c.fieldText("assistant_history", index, block, "refusal")
		}
		return !c.limited
	})
}
func (c *localRuleSourceCollector) assistantToolNames(message gjson.Result, index int) {
	if !c.accepts("tool_names") {
		return
	}
	localSourceEach(localSourceGet(message, "tool_calls"), func(call gjson.Result) bool {
		if !c.visit(0) {
			return false
		}
		c.add("tool_names", index, localSourceString(localSourceGet(call, "function.name")))
		return !c.limited
	})
	c.add("tool_names", index, localSourceString(localSourceGet(message, "function_call.name")))
	localSourceEach(localSourceGet(message, "content"), func(block gjson.Result) bool {
		if !c.visit(0) {
			return false
		}
		if localSourceString(localSourceGet(block, "type")) == "tool_use" {
			c.add("tool_names", index, localSourceString(localSourceGet(block, "name")))
		}
		return !c.limited
	})
}
func (c *localRuleSourceCollector) addToolArgument(index int, value gjson.Result) {
	if !c.accepts("tool_arguments") || !value.Exists() {
		return
	}
	var builder strings.Builder
	c.collectJSONText(&builder, value, 0)
	c.add("tool_arguments", index, builder.String())
}
func (c *localRuleSourceCollector) collectJSONText(builder *strings.Builder, value gjson.Result, depth int) {
	if c.limited || !value.Exists() || !c.visit(depth) {
		return
	}
	switch {
	case value.Type == gjson.String:
		c.appendString(builder, value)
	case value.IsArray():
		localSourceEach(value, func(child gjson.Result) bool {
			c.collectJSONText(builder, child, depth+1)
			return !c.limited
		})
	case value.IsObject():
		value.ForEach(func(key, child gjson.Result) bool {
			if !c.visit(depth + 1) {
				return false
			}
			c.appendString(builder, key)
			c.collectJSONText(builder, child, depth+1)
			return !c.limited
		})
	}
}
func (c *localRuleSourceCollector) assistantToolArguments(message gjson.Result, index int) {
	if !c.accepts("tool_arguments") {
		return
	}
	localSourceEach(localSourceGet(message, "tool_calls"), func(call gjson.Result) bool {
		if !c.visit(0) {
			return false
		}
		c.addToolArgument(index, localSourceGet(call, "function.arguments"))
		return !c.limited
	})
	c.addToolArgument(index, localSourceGet(message, "function_call.arguments"))
	localSourceEach(localSourceGet(message, "content"), func(block gjson.Result) bool {
		if !c.visit(0) {
			return false
		}
		if localSourceString(localSourceGet(block, "type")) == "tool_use" {
			c.addToolArgument(index, localSourceGet(block, "input"))
		}
		return !c.limited
	})
}
func (c *localRuleSourceCollector) nativeToolArguments(item gjson.Result, index int) {
	if !c.accepts("tool_arguments") || !item.IsObject() {
		return
	}
	item.ForEach(func(key, value gjson.Result) bool {
		if !c.visit(0) {
			return false
		}
		switch key.String() {
		case "arguments", "input", "action", "operation", "query", "queries", "code", "prompt", "revised_prompt", "commands", "command", "tools":
			c.addToolArgument(index, value)
		}
		return !c.limited
	})
}
func (c *localRuleSourceCollector) contentToolResults(content gjson.Result, index int) {
	if !c.accepts("tool_results") && !c.accepts("tool_active_hints") {
		return
	}
	var builder strings.Builder
	localSourceEach(content, func(block gjson.Result) bool {
		if !c.visit(0) {
			return false
		}
		if c.accepts(localRuleToolActiveHintsScope) && !c.fingerprintCarrierUnique(block) {
			c.unresolved = true
			return !c.limited
		}
		if localSourceString(localSourceGet(block, "type")) == "tool_result" {
			toolContent := localSourceGet(block, "content")
			if c.accepts("tool_results") {
				c.inspectMedia(toolContent, true)
				c.appendText(&builder, toolContent, 0)
			}
			if c.accepts("tool_active_hints") {
				c.activeHintTextSources(toolContent, index)
			}
		}
		return !c.limited
	})
	if c.accepts("tool_results") {
		c.add("tool_results", index, builder.String())
	}
}

func (c *localRuleSourceCollector) fingerprintCarrierUnique(value gjson.Result) bool {
	if !value.IsObject() {
		return false
	}
	seen := map[string]bool{}
	valid := true
	value.ForEach(func(key, _ gjson.Result) bool {
		if !c.visit(0) || seen[key.String()] {
			valid = false
			return false
		}
		seen[key.String()] = true
		return true
	})
	return valid
}

// Only an explicitly selected structural scope sees active hint text. The
// original tool result remains untouched in tool_results for legacy rules.
// Inactive/history fields never become active instructions. Ambiguous,
// malformed or oversized structured payloads explicitly remain incomplete.
func (c *localRuleSourceCollector) activeHintTextSources(content gjson.Result, messageIndex int) {
	if !content.Exists() {
		return
	}
	if content.IsArray() {
		localSourceEach(content, func(block gjson.Result) bool {
			if !c.visit(0) {
				return false
			}
			if !c.fingerprintCarrierUnique(block) {
				c.unresolved = true
				return !c.limited
			}
			if block.IsObject() && localSourceGet(block, "text").Type == gjson.String {
				kind := localSourceString(localSourceGet(block, "type"))
				if kind == "text" || kind == "input_text" || kind == "output_text" || kind == "" {
					c.activeHintTextSources(localSourceGet(block, "text"), messageIndex)
					return !c.limited
				}
			}
			c.unresolved = true
			return !c.limited
		})
		return
	}
	raw := content.Raw
	if content.Type == gjson.String {
		raw = localSourceString(content)
	}
	if len(raw) > maxLocalRuleActiveHintJSONBytes {
		c.limited = true
		return
	}
	if !gjson.Valid(raw) {
		if strings.HasPrefix(strings.TrimSpace(raw), "{") || strings.HasPrefix(strings.TrimSpace(raw), "[") {
			c.unresolved = true
		}
		return
	}
	root := gjson.Parse(raw)
	if !root.IsObject() {
		c.unresolved = true
		return
	}
	if !c.activeHintUnambiguous(root, 0) {
		c.unresolved = true
		return
	}
	hints := localSourceGet(root, "hints")
	if !hints.Exists() && localSourceGet(root, "text").Type == gjson.String {
		c.activeHintTextSources(localSourceGet(root, "text"), messageIndex)
		return
	}
	if hints.Exists() && !hints.IsArray() {
		c.unresolved = true
		return
	}
	if !hints.IsArray() {
		return
	}
	items := hints.Array()
	if len(items) > maxLocalRuleActiveHints {
		c.limited = true
		return
	}
	for _, hint := range items {
		if !c.visit(1) {
			return
		}
		if !hint.IsObject() || localSourceGet(hint, "state").Type != gjson.String {
			c.unresolved = true
			continue
		}
		if localSourceString(localSourceGet(hint, "state")) != "active" {
			continue
		}
		text := localSourceGet(hint, "text")
		if text.Type != gjson.String {
			c.unresolved = true
			continue
		}
		value := localSourceString(text)
		if utf8.RuneCountInString(value) > maxLocalRuleActiveHintRunes {
			c.limited = true
			return
		}
		c.add(localRuleToolActiveHintsScope, messageIndex, value)
		if c.limited {
			return
		}
	}
}

func (c *localRuleSourceCollector) activeHintUnambiguous(value gjson.Result, depth int) bool {
	if !c.visit(depth) {
		return false
	}
	if !value.IsObject() && !value.IsArray() {
		return true
	}
	seen := map[string]bool{}
	valid := true
	value.ForEach(func(key, child gjson.Result) bool {
		if value.IsObject() {
			name := key.String()
			if seen[name] {
				valid = false
				return false
			}
			seen[name] = true
		}
		valid = c.activeHintUnambiguous(child, depth+1)
		return valid
	})
	return valid
}
func (c *localRuleSourceCollector) responses(input gjson.Result) {
	if !c.wantsMessages() {
		return
	}
	if c.serverContext && c.serverContextScopeSelected() {
		// A string input is an explicit current task too, but cannot resolve
		// server-held history or tool/system sources selected alongside it.
		c.unresolved = true
	}
	if input.Type == gjson.String {
		c.addText("current_user", 0, input)
		return
	}
	if input.IsObject() {
		c.responseItems([]gjson.Result{input})
		return
	}
	c.responseItems(c.items(input))
}
func localResponseUserContent(item gjson.Result) (gjson.Result, bool) {
	if item.Type == gjson.String {
		return item, true
	}
	kind, role := localSourceString(localSourceGet(item, "type")), localSourceRole(item)
	if localResponseNativeCall(kind) || localResponseNativeOutput(kind) {
		return gjson.Result{}, false
	}
	if kind == "function_call_output" || kind == "custom_tool_call_output" || kind == "mcp_call_output" || kind == "mcp_tool_call_output" || kind == "tool_search_output" || kind == "additional_tools" || kind == "tool_call" || kind == "function_call" || kind == "custom_tool_call" || kind == "mcp_tool_call" || kind == "mcp_call" || kind == "mcp_approval_request" || kind == "mcp_list_tools" {
		return gjson.Result{}, false
	}
	if role != "user" && role != "" {
		return gjson.Result{}, false
	}
	explicitUntyped := kind == "" && (localSourceGet(item, "content").Exists() || localSourceGet(item, "text").Exists())
	if role == "" && kind != "message" && kind != "text" && kind != "input_text" && !explicitUntyped {
		return gjson.Result{}, false
	}
	if kind == "text" || kind == "input_text" || kind == "" && localSourceGet(item, "text").Exists() {
		return item, true
	}
	return localSourceGet(item, "content"), true
}
func (c *localRuleSourceCollector) responseItems(items []gjson.Result) {
	if c.itemsLimited && c.wantsUsers() {
		c.limited = true
		return
	}
	current := -1
	lastReference := -1
	latestExplicit := -1
	for i, item := range items {
		if localResponseOpaqueItem(item) {
			lastReference = i
		}
		if localSourceString(localSourceGet(item, "type")) == "mcp_approval_response" && c.accepts("tool_names") {
			// The approval id alone cannot establish the referenced tool name.
			c.unresolved = true
		}
	}
	if c.wantsUsers() {
		for i := len(items) - 1; i >= 0 && !c.limited; i-- {
			if content, user := localResponseUserContent(items[i]); user && c.hasText(content, 0) {
				latestExplicit = i
				break
			}
		}
		// The newest explicit task is current exactly when it follows the
		// last opaque reference. Reuse that completed discovery: traversing
		// its content again would spend the shared structural allowance twice
		// before extraction and shrink the deployed source capacity.
		if !c.limited && latestExplicit > lastReference {
			current = latestExplicit
		}
		// A later explicit user task is authoritative for current_user alone.
		// The earlier reference still makes user_history incomplete. A trailing
		// reference may itself be the current task, so never borrow its prefix.
	}
	// References can hide any conversation item, including system/developer
	// messages. Explicit root instructions remain definite evidence, but do
	// not establish completeness of other selected system sources.
	c.unresolved = c.unresolved || (lastReference >= 0 || c.serverContext) && (c.serverContextScopeSelected() || c.wantsUsers() && current < 0)
	for index, item := range items {
		if c.limited {
			return
		}
		if c.scopes[localRuleStrictFingerprint] && c.accepts("current_user") && index > current {
			// An explicit but opaque latest user task cannot borrow the
			// identity of an earlier inspectable task. Tool output items do
			// not satisfy localResponseUserContent and remain continuations.
			if _, user := localResponseUserContent(item); user {
				c.unresolved = true
			}
		}
		kind := localSourceString(localSourceGet(item, "type"))
		if localResponseNativeCall(kind) {
			name := localSourceString(localSourceGet(item, "name"))
			if name == "" {
				name = strings.TrimSuffix(kind, "_call")
			}
			c.add("tool_names", index, name)
			c.nativeToolArguments(item, index)
			c.nativeToolResults(item, index)
			continue
		}
		if localResponseNativeOutput(kind) {
			c.nativeToolResults(item, index)
			continue
		}
		if content, user := localResponseUserContent(item); user {
			if lastReference >= 0 && current < 0 && index == latestExplicit {
				// Its user role and complete text are known. Only the current vs
				// history classification is unknown; a rule covering both can
				// still establish definite evidence without guessing identity.
				c.addText(localRuleUnknownUserScope, index, content)
				continue
			}
			c.addText(c.userScope(index, current), index, content)
			continue
		}
		switch localSourceString(localSourceGet(item, "type")) {
		case "function_call_output", "custom_tool_call_output", "mcp_call_output", "mcp_tool_call_output", "tool_search_output":
			c.fieldText("tool_results", index, item, "output")
			c.fieldText("tool_results", index, item, "content")
			if c.accepts(localRuleToolActiveHintsScope) {
				c.activeHintTextSources(localSourceGet(item, "output"), index)
				c.activeHintTextSources(localSourceGet(item, "content"), index)
			}
			continue
		case "function_call", "custom_tool_call", "mcp_tool_call", "mcp_call", "mcp_approval_request", "tool_call":
			if c.accepts("tool_names") {
				c.add("tool_names", index, localSourceString(localSourceGet(item, "name")))
			}
			c.nativeToolArguments(item, index)
			if kind := localSourceString(localSourceGet(item, "type")); kind == "mcp_call" || kind == "mcp_tool_call" {
				// Completed native MCP items combine a call name and an output.
				// Arguments stay excluded from user text and media inspection.
				c.fieldText("tool_results", index, item, "output")
			}
			continue
		case "reasoning", "output_text", "refusal":
			if c.accepts("assistant_history") {
				c.assistantText(index, item, "summary")
				c.assistantText(index, item, "content")
				c.fieldText("assistant_history", index, item, "text")
				c.fieldText("assistant_history", index, item, "refusal")
				if localSourceGet(item, "encrypted_content").Exists() {
					c.unresolved = true
				}
			}
			continue
		case "mcp_list_tools", "additional_tools":
			c.fieldToolNames(item, "tools", index)
			c.fieldToolDefinitions(item, "tools", index)
			continue
		}
		switch localSourceRole(item) {
		case "system", "developer":
			kind := localSourceString(localSourceGet(item, "type"))
			if kind == "text" || kind == "input_text" {
				c.addText("system", index, item)
			} else {
				c.fieldText("system", index, item, "content")
			}
		case "tool", "function":
			c.fieldText("tool_results", index, item, "content")
			if c.accepts(localRuleToolActiveHintsScope) {
				c.activeHintTextSources(localSourceGet(item, "content"), index)
			}
		case "assistant":
			c.assistantText(index, item, "content")
			c.fieldText("assistant_history", index, item, "text")
			c.assistantToolNames(item, index)
			c.assistantToolArguments(item, index)
		}
	}
}

func localResponseOpaqueItem(item gjson.Result) bool {
	// Unrecognized input item schemas cannot establish source completeness.
	// A later explicit user task can still establish current_user on its own.
	kind := localSourceString(localSourceGet(item, "type"))
	if kind == "" && strings.TrimSpace(localSourceString(localSourceGet(item, "id"))) != "" && localSourceRole(item) == "" && !localSourceGet(item, "content").Exists() && !localSourceGet(item, "text").Exists() {
		// Responses allows an item reference to omit its type discriminator.
		// Explicit untyped messages retain their content/role identity.
		return true
	}
	switch kind {
	case "", "message", "text", "input_text", "output_text", "reasoning", "refusal", "function_call", "custom_tool_call", "tool_call", "mcp_call", "mcp_tool_call", "mcp_approval_request", "mcp_approval_response", "function_call_output", "custom_tool_call_output", "mcp_call_output", "mcp_tool_call_output", "tool_search_output", "additional_tools", "mcp_list_tools":
		return false
	default:
		return !localResponseNativeCall(kind) && !localResponseNativeOutput(kind)
	}
}

func localResponseNativeCall(kind string) bool {
	switch kind {
	case "web_search_call", "file_search_call", "computer_call", "code_interpreter_call", "image_generation_call", "local_shell_call", "shell_call", "apply_patch_call", "tool_search_call", "x_search_call", "x_keyword_search_call", "x_semantic_search_call":
		return true
	default:
		return false
	}
}

func localResponseNativeOutput(kind string) bool {
	switch kind {
	case "computer_call_output", "local_shell_call_output", "shell_call_output", "apply_patch_call_output":
		return true
	default:
		return false
	}
}

func (c *localRuleSourceCollector) nativeToolResults(item gjson.Result, index int) {
	if c.accepts(localRuleToolActiveHintsScope) {
		for _, field := range []string{"output", "outputs", "results"} {
			value := localSourceGet(item, field)
			if value.IsArray() {
				localSourceEach(value, func(child gjson.Result) bool {
					c.activeHintTextSources(child, index)
					return !c.limited
				})
			} else {
				c.activeHintTextSources(value, index)
			}
		}
	}
	if !c.accepts("tool_results") {
		return
	}
	var builder strings.Builder
	for _, field := range []string{"output", "outputs", "results"} {
		c.nativeResultText(&builder, localSourceGet(item, field), 0)
	}
	if localSourceString(localSourceGet(item, "type")) == "image_generation_call" && localSourceGet(item, "result").Exists() {
		// Generated image bytes have a known assistant-tool source. They must
		// not be reclassified as an opaque user reference or lexical text.
		if c.media != nil && !c.media.skipImage() {
			format := localSourceString(localSourceGet(item, "output_format"))
			if format == "" {
				format = "png"
			}
			addModerationImageData(&c.media.images, "image/"+format, localSourceString(localSourceGet(item, "result")))
		}
	}
	c.add("tool_results", index, builder.String())
}

func (c *localRuleSourceCollector) nativeResultText(builder *strings.Builder, value gjson.Result, depth int) {
	if !value.Exists() || !c.visit(depth) {
		return
	}
	if value.Type == gjson.String {
		c.appendString(builder, value)
		return
	}
	if value.IsArray() {
		localSourceEach(value, func(child gjson.Result) bool { c.nativeResultText(builder, child, depth+1); return !c.limited })
		return
	}
	if !value.IsObject() {
		return
	}
	c.inspectMedia(value, true)
	if localMediaContentType(localSourceString(localSourceGet(value, "type"))) {
		return
	}
	for _, field := range []string{"text", "content", "logs", "stdout", "stderr", "output"} {
		c.nativeResultText(builder, localSourceGet(value, field), depth+1)
	}
}
func (c *localRuleSourceCollector) fieldToolNames(value gjson.Result, path string, index int) {
	if c.accepts("tool_names") {
		c.toolNames(localSourceGet(value, path), index, 0)
	}
}
func (c *localRuleSourceCollector) fieldToolDefinitions(value gjson.Result, path string, index int) {
	if !c.accepts("tool_definitions") {
		return
	}
	definitions := localSourceGet(value, path)
	if !definitions.Exists() {
		return
	}
	var builder strings.Builder
	c.collectToolDefinitions(&builder, definitions, 0)
	c.add("tool_definitions", index, builder.String())
}

// Only declaration text and schemas belong to this scope. In particular, MCP
// transport headers, authorization data and endpoints must stay out of the audit.
func (c *localRuleSourceCollector) collectToolDefinitions(builder *strings.Builder, value gjson.Result, depth int) {
	if c.limited || !c.visit(depth) {
		return
	}
	if value.IsArray() {
		localSourceEach(value, func(item gjson.Result) bool {
			c.collectToolDefinitions(builder, item, depth+1)
			return !c.limited
		})
		return
	}
	if !value.IsObject() {
		return
	}
	value.ForEach(func(key, child gjson.Result) bool {
		if !c.visit(depth + 1) {
			return false
		}
		switch key.String() {
		case "function", "tools", "functions", "functionDeclarations", "function_declarations":
			c.collectToolDefinitions(builder, child, depth+1)
		case "description", "server_description", "title", "instructions", "system_prompt":
			if child.Type == gjson.String {
				c.appendString(builder, child)
			}
		case "parameters", "parametersJsonSchema", "parameters_json_schema", "input_schema", "inputSchema", "output_schema", "outputSchema", "response", "responseJsonSchema", "response_json_schema", "format", "input_examples":
			c.collectJSONText(builder, child, depth+1)
		}
		return !c.limited
	})
}

func (c *localRuleSourceCollector) toolNames(value gjson.Result, index, depth int) {
	if !c.accepts("tool_names") || !value.Exists() || !c.visit(depth) {
		return
	}
	if value.IsArray() {
		localSourceEach(value, func(item gjson.Result) bool { c.toolNames(item, index, depth+1); return !c.limited })
		return
	}
	if value.Type == gjson.String {
		c.add("tool_names", index, localSourceString(value))
		return
	}
	if !value.IsObject() {
		return
	}
	c.add("tool_names", index, localSourceString(localSourceGet(value, "name")))
	c.add("tool_names", index, localSourceString(localSourceGet(value, "function.name")))
	for _, field := range []string{"tools", "functions", "allowed_tools", "tool_names", "functionDeclarations", "function_declarations"} {
		c.toolNames(localSourceGet(value, field), index, depth+1)
	}
}
func (c *localRuleSourceCollector) gemini(root gjson.Result) {
	c.fieldText("system", -1, root, "systemInstruction.parts")
	c.fieldText("system", -1, root, "system_instruction.parts")
	if c.serverContext && c.serverContextScopeSelected() {
		c.unresolved = true
	}
	if !c.wantsUsers() && !c.accepts("assistant_history") && !c.accepts("tool_results") && !c.accepts("tool_arguments") && !c.accepts("tool_names") && !c.accepts("tool_definitions") && !c.accepts(localRuleToolActiveHintsScope) {
		return
	}
	items := c.items(localSourceGet(root, "contents"))
	if c.itemsLimited && c.wantsUsers() {
		c.limited = true
		return
	}
	current := -1
	if c.wantsUsers() {
		for i := len(items) - 1; i >= 0 && !c.limited; i-- {
			role := localSourceRole(items[i])
			if role != "user" && role != "" {
				continue
			}
			found := false
			localSourceEach(localSourceGet(items[i], "parts"), func(part gjson.Result) bool {
				if !c.visit(0) {
					return false
				}
				found = c.hasText(localSourceGet(part, "text"), 0) || localSourceGet(part, "inlineData").Exists() || localSourceGet(part, "inline_data").Exists() || localSourceGet(part, "fileData").Exists() || localSourceGet(part, "file_data").Exists()
				return !found && !c.limited
			})
			if found {
				current = i
				break
			}
		}
	}
	c.unresolved = c.unresolved || c.serverContext && (c.serverContextScopeSelected() || c.wantsUsers() && current < 0)
	for index, content := range items {
		if c.limited {
			return
		}
		var ordinary, assistant, results strings.Builder
		mediaTask := false
		role, scope := localSourceRole(content), c.userScope(index, current)
		if c.scopes[localRuleStrictFingerprint] && c.accepts("current_user") && index > current && (role == "user" || role == "") {
			// Only an unambiguous pure function response may follow the
			// current task without replacing it. Unknown latest parts keep
			// task identity incomplete instead of reusing older text.
			parts := localSourceGet(content, "parts")
			pureToolReturn := parts.IsArray() && len(parts.Array()) > 0
			localSourceEach(parts, func(part gjson.Result) bool {
				if !pureToolReturn || !c.fingerprintCarrierUnique(part) {
					pureToolReturn = false
					return false
				}
				count := 0
				part.ForEach(func(key, value gjson.Result) bool {
					if (key.String() != "functionResponse" && key.String() != "function_response") || !value.IsObject() || !c.fingerprintCarrierUnique(value) {
						pureToolReturn = false
						return false
					}
					count++
					return true
				})
				pureToolReturn = pureToolReturn && count == 1
				return pureToolReturn
			})
			if !pureToolReturn {
				c.unresolved = true
			}
		}
		ordinarySelected := (role == "user" || role == "") && c.accepts(scope)
		assistantSelected := role == "model" && c.accepts("assistant_history")
		resultsSelected := (role == "user" || role == "") && c.accepts("tool_results")
		hintsSelected := (role == "user" || role == "") && c.accepts(localRuleToolActiveHintsScope)
		if !ordinarySelected && !assistantSelected && !resultsSelected && !hintsSelected && !c.accepts("tool_names") && !c.accepts("tool_arguments") {
			continue
		}
		localSourceEach(localSourceGet(content, "parts"), func(part gjson.Result) bool {
			if !c.visit(0) {
				return false
			}
			if ordinarySelected {
				if c.scopes[localRuleStrictFingerprint] && !localSourceGet(part, "functionResponse").Exists() && !localSourceGet(part, "function_response").Exists() {
					// Gemini text parts have no type discriminator. The same
					// strict projection rejects added media/unknown fields and
					// duplicate text keys rather than hashing a partial task.
					if !c.fingerprintTextComplete(part, 0) {
						c.unresolved = true
						return !c.limited
					}
				}
				if !localSourceGet(part, "functionResponse").Exists() && !localSourceGet(part, "function_response").Exists() {
					c.inspectMedia(part, false)
				}
				mediaTask = mediaTask || localSourceGet(part, "inlineData").Exists() || localSourceGet(part, "inline_data").Exists() || localSourceGet(part, "fileData").Exists() || localSourceGet(part, "file_data").Exists()
				c.appendText(&ordinary, localSourceGet(part, "text"), 0)
			}
			if assistantSelected {
				c.appendText(&assistant, localSourceGet(part, "text"), 0)
			}
			if resultsSelected {
				c.inspectMedia(localSourceGet(part, "functionResponse.parts"), true)
				c.inspectMedia(localSourceGet(part, "function_response.parts"), true)
				for _, path := range []string{"functionResponse.response", "function_response.response"} {
					response := localSourceGet(part, path)
					c.inspectMedia(localSourceGet(response, "content"), true)
					c.appendText(&results, localSourceGet(response, "content"), 0)
					c.appendText(&results, localSourceGet(response, "text"), 0)
				}
			}
			if hintsSelected {
				if !c.fingerprintCarrierUnique(part) {
					c.unresolved = true
					return !c.limited
				}
				for _, path := range []string{"functionResponse", "function_response"} {
					carrier := localSourceGet(part, path)
					if carrier.Exists() && !c.fingerprintCarrierUnique(carrier) {
						c.unresolved = true
						return !c.limited
					}
				}
				for _, path := range []string{"functionResponse.response", "function_response.response"} {
					response := localSourceGet(part, path)
					if response.Exists() {
						c.activeHintTextSources(response, index)
						c.activeHintTextSources(localSourceGet(response, "content"), index)
					}
				}
			}
			if c.accepts("tool_names") {
				c.add("tool_names", index, localSourceString(localSourceGet(part, "functionCall.name")))
				c.add("tool_names", index, localSourceString(localSourceGet(part, "function_call.name")))
			}
			c.addToolArgument(index, localSourceGet(part, "functionCall.args"))
			c.addToolArgument(index, localSourceGet(part, "function_call.args"))
			return !c.limited
		})
		if ordinary.Len() == 0 && mediaTask {
			c.addTaskBoundary(scope, index)
		} else {
			c.add(scope, index, ordinary.String())
		}
		c.add("assistant_history", index, assistant.String())
		c.add("tool_results", index, results.String())
	}
	c.fieldToolNames(root, "tools", -1)
	c.fieldToolDefinitions(root, "tools", -1)
}
func localSourceRole(value gjson.Result) string {
	return strings.ToLower(strings.TrimSpace(localSourceString(localSourceGet(value, "role"))))
}
func localSourceString(value gjson.Result) string {
	if value.Type == gjson.String {
		return gjson.Parse(value.Raw).String()
	}
	return value.String()
}

func localSourceGet(value gjson.Result, path string) gjson.Result {
	for _, field := range strings.Split(path, ".") {
		if !value.IsObject() {
			return gjson.Result{}
		}
		var next gjson.Result
		raw := value.Raw
		for offset := 1; offset < len(raw); {
			offset = localSourceSkipSpace(raw, offset)
			if offset >= len(raw) || raw[offset] == '}' {
				break
			}
			end := localSourceEnd(raw, offset)
			key := raw[offset:end]
			offset = localSourceSkipSpace(raw, end)
			if offset >= len(raw) || raw[offset] != ':' {
				break
			}
			offset = localSourceSkipSpace(raw, offset+1)
			end = localSourceEnd(raw, offset)
			if key == `"`+field+`"` || len(key) <= len(field)*6+2 && gjson.Parse(key).String() == field {
				next = localSourceValue(raw[offset:end])
				break
			}
			offset = localSourceSkipSpace(raw, end)
			if offset < len(raw) && raw[offset] == ',' {
				offset++
			}
		}
		value = next
	}
	return value
}
func localSourceEach(value gjson.Result, visit func(gjson.Result) bool) {
	if !value.IsArray() {
		return
	}
	raw := value.Raw
	for offset := 1; offset < len(raw); {
		offset = localSourceSkipSpace(raw, offset)
		if offset >= len(raw) || raw[offset] == ']' {
			return
		}
		end := localSourceEnd(raw, offset)
		if !visit(localSourceValue(raw[offset:end])) {
			return
		}
		offset = localSourceSkipSpace(raw, end)
		if offset < len(raw) && raw[offset] == ',' {
			offset++
		}
	}
}
func localSourceValue(raw string) gjson.Result {
	if raw == "" {
		return gjson.Result{}
	}
	switch raw[0] {
	case '"':
		return gjson.Result{Type: gjson.String, Raw: raw}
	case '{', '[':
		return gjson.Result{Type: gjson.JSON, Raw: raw}
	default:
		return gjson.Parse(raw)
	}
}
func localSourceSkipSpace(raw string, offset int) int {
	for offset < len(raw) && raw[offset] <= ' ' {
		offset++
	}
	return offset
}
func localSourceEnd(raw string, offset int) int {
	if offset >= len(raw) {
		return offset
	}
	if raw[offset] == '"' {
		for i := offset + 1; i < len(raw); i++ {
			if raw[i] == '\\' {
				i++
				continue
			}
			if raw[i] == '"' {
				return i + 1
			}
		}
		return len(raw)
	}
	if raw[offset] == '{' || raw[offset] == '[' {
		depth := 0
		for i := offset; i < len(raw); i++ {
			switch raw[i] {
			case '"':
				i = localSourceEnd(raw, i) - 1
			case '{', '[':
				depth++
			case '}', ']':
				depth--
				if depth == 0 {
					return i + 1
				}
			}
		}
		return len(raw)
	}
	for offset < len(raw) && raw[offset] != ',' && raw[offset] != '}' && raw[offset] != ']' && raw[offset] > ' ' {
		offset++
	}
	return offset
}
func localSourceHasText(raw string) bool {
	for offset := 1; offset < len(raw)-1; {
		r, size := utf8.DecodeRuneInString(raw[offset:])
		if r == '\\' {
			offset++
			if offset >= len(raw)-1 {
				return false
			}
			switch raw[offset] {
			case 'f', 'n', 'r', 't':
				offset++
				continue
			case 'u':
				var value rune
				for i := 1; i <= 4; i++ {
					ch := raw[offset+i]
					value <<= 4
					if ch >= '0' && ch <= '9' {
						value += rune(ch - '0')
					} else if ch >= 'a' && ch <= 'f' {
						value += rune(ch - 'a' + 10)
					} else {
						value += rune(ch - 'A' + 10)
					}
				}
				r, size = value, 5
			default:
				return true
			}
		}
		if !unicode.IsSpace(r) {
			return true
		}
		offset += size
	}
	return false
}
