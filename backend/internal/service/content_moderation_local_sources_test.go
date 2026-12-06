package service

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLocalRuleSourcesAnthropicRetainsBoundariesAndToolContinuation(t *testing.T) {
	body := []byte(`{
 "system":[{"type":"text","text":"system\nrule"}],
 "messages":[
  {"role":"user","content":"older user"},
  {"role":"assistant","content":[{"type":"thinking","thinking":"never scan thinking"},{"type":"text","text":"never scan assistant"}]},
  {"role":"user","content":[{"type":"text","text":"current line 1\nline 2"},{"type":"text","text":"second text"},{"type":"image","source":{"data":"never scan image"}}]},
  {"role":"assistant","content":[{"type":"tool_use","name":"search","input":{"query":"never scan arguments"}}]},
  {"role":"user","content":[{"type":"tool_result","content":[{"type":"text","text":"tool result\nline"},{"type":"image","source":{"data":"never scan image"}}]}]}
 ],
 "tools":[{"name":"calculator","description":"never scan description","input_schema":{"text":"never scan schema"}}]
}`)
	got := extractLocalRuleSources(ContentModerationProtocolAnthropicMessages, body)
	require.Equal(t, []localRuleSource{
		{scope: "system", messageIndex: -1, text: "system\nrule"},
		{scope: "user_history", messageIndex: 0, text: "older user"},
		{scope: "current_user", messageIndex: 2, text: "current line 1\nline 2\nsecond text"},
		{scope: "tool_names", messageIndex: 3, text: "search"},
		{scope: "tool_results", messageIndex: 4, text: "tool result\nline"},
		{scope: "tool_names", messageIndex: -1, text: "calculator"},
	}, got)
}

func TestLocalRuleSourcesOpenAIChatSeparatesRolesAndExcludesSchemas(t *testing.T) {
	body := []byte(`{"messages":[
 {"role":"system","content":"system"},
 {"role":"developer","content":[{"type":"text","text":"developer"}]},
 {"role":"user","content":"first user"},
 {"role":"assistant","content":"never scan assistant","tool_calls":[{"function":{"name":"fetch","arguments":"never scan arguments"}}]},
 {"role":"tool","content":"tool output"},
 {"role":"user","content":[{"type":"text","text":"last user"},{"type":"image_url","image_url":{"url":"never scan image"}}]}
 ],"tools":[{"type":"function","function":{"name":"query","description":"never scan schema","parameters":{"x":"never scan schema"}}}]}`)
	got := extractLocalRuleSources(ContentModerationProtocolOpenAIChat, body)
	require.Equal(t, []localRuleSource{
		{scope: "system", messageIndex: 0, text: "system"},
		{scope: "system", messageIndex: 1, text: "developer"},
		{scope: "user_history", messageIndex: 2, text: "first user"},
		{scope: "tool_names", messageIndex: 3, text: "fetch"},
		{scope: "tool_results", messageIndex: 4, text: "tool output"},
		{scope: "current_user", messageIndex: 5, text: "last user"},
		{scope: "tool_names", messageIndex: -1, text: "query"},
	}, got)
}

func TestLocalRuleSourcesResponsesKeepsLatestUserAcrossToolOutput(t *testing.T) {
	body := []byte(`{"instructions":"instructions\nunchanged","input":[
 {"role":"user","content":[{"type":"input_text","text":"prior user"}]},
 {"role":"assistant","content":[{"type":"output_text","text":"never scan assistant"}]},
 {"role":"user","content":"current user"},
 {"type":"function_call","name":"lookup","arguments":"never scan arguments"},
 {"type":"function_call_output","output":[{"type":"text","text":"result"}]},
 {"type":"reasoning","summary":[{"type":"summary_text","text":"never scan reasoning"}]}
 ]}`)
	require.Equal(t, []localRuleSource{
		{scope: "system", messageIndex: -1, text: "instructions\nunchanged"},
		{scope: "user_history", messageIndex: 0, text: "prior user"},
		{scope: "current_user", messageIndex: 2, text: "current user"},
		{scope: "tool_names", messageIndex: 3, text: "lookup"},
		{scope: "tool_results", messageIndex: 4, text: "result"},
	}, extractLocalRuleSources(ContentModerationProtocolOpenAIResponses, body))
	fallback := []byte(`{"response":{"input":"fallback\ntext"}}`)
	require.Equal(t, []localRuleSource{{scope: "current_user", messageIndex: 0, text: "fallback\ntext"}}, extractLocalRuleSources(ContentModerationProtocolOpenAIResponses, fallback))
}

func TestLocalRuleSourcesGeminiIncludesOnlyTextAndExplicitToolResultText(t *testing.T) {
	body := []byte(`{
 "systemInstruction":{"parts":[{"text":"system\nrule"}]},
 "contents":[
  {"role":"user","parts":[{"text":"older"}]},
  {"role":"model","parts":[{"text":"never scan model"},{"functionCall":{"name":"weather","args":{"city":"never scan args"}}}]},
  {"role":"user","parts":[{"functionResponse":{"name":"weather","response":{"content":[{"type":"text","text":"forecast"}],"secret":"never scan structured payload"}}}]},
  {"role":"user","parts":[{"text":"current\ntext"},{"inlineData":{"data":"never scan image"}}]}
 ],"tools":[{"functionDeclarations":[{"name":"forecast","description":"never scan description","parameters":{"description":"never scan schema"}}]}]
}`)
	require.Equal(t, []localRuleSource{
		{scope: "system", messageIndex: -1, text: "system\nrule"},
		{scope: "user_history", messageIndex: 0, text: "older"},
		{scope: "tool_names", messageIndex: 1, text: "weather"},
		{scope: "tool_results", messageIndex: 2, text: "forecast"},
		{scope: "current_user", messageIndex: 3, text: "current\ntext"},
		{scope: "tool_names", messageIndex: -1, text: "forecast"},
	}, extractLocalRuleSources(ContentModerationProtocolGemini, body))
}

func TestLocalRuleSourcesImagesAutoDetectionAndUnknownPayload(t *testing.T) {
	require.Equal(t, []localRuleSource{{scope: "current_user", messageIndex: 0, text: "image prompt"}}, extractLocalRuleSources(ContentModerationProtocolOpenAIImages, []byte(`{"prompt":"image prompt","image":"never scan image"}`)))
	require.Equal(t, []localRuleSource{{scope: "current_user", messageIndex: 0, text: "user text"}}, extractLocalRuleSources("", []byte(`{"messages":[{"role":"user","content":"user text"}]}`)))
	require.Empty(t, extractLocalRuleSources("", []byte(`{"arbitrary":{"text":"do not inspect arbitrary JSON"}}`)))
	require.Empty(t, extractLocalRuleSources(ContentModerationProtocolAnthropicMessages, []byte(`{"messages":[`)))
}

func TestLocalRuleSourcesCodexMemoryPreservesItemBoundaries(t *testing.T) {
	body := []byte(`{"instructions":"memory instruction","traces":[{"items":[{"role":"user","content":"old user"},{"role":"assistant","content":"never scan assistant"}]},{"items":[{"role":"user","content":"new user"},{"type":"function_call_output","output":"tool output"}]}]}`)
	require.Equal(t, []localRuleSource{
		{scope: "system", messageIndex: -1, text: "memory instruction"},
		{scope: "user_history", messageIndex: 0, text: "old user"},
		{scope: "current_user", messageIndex: 2, text: "new user"},
		{scope: "tool_results", messageIndex: 3, text: "tool output"},
	}, extractLocalRuleSources(ContentModerationProtocolOpenAICodexMemory, body))
}

func TestLocalRuleSourcesLimitsAreExplicit(t *testing.T) {
	for _, textSize := range []int{maxLocalRuleTextBytes, maxLocalRuleTextBytes + 1} {
		body, err := json.Marshal(map[string]any{"input": strings.Repeat("x", textSize)})
		require.NoError(t, err)
		got := extractLocalRuleSources(ContentModerationProtocolOpenAIResponses, body)
		if textSize == maxLocalRuleTextBytes {
			require.Len(t, got, 1)
			require.Equal(t, textSize, len(got[0].text))
		} else {
			require.Equal(t, []localRuleSource{{scope: "limit_exceeded", messageIndex: -1}}, got)
		}
	}
	messages := make([]map[string]string, maxLocalRuleSources+1)
	for index := range messages {
		messages[index] = map[string]string{"role": "user", "content": "message"}
	}
	body, err := json.Marshal(map[string]any{"messages": messages})
	require.NoError(t, err)
	got := extractLocalRuleSources(ContentModerationProtocolOpenAIChat, body)
	// A truncated message list cannot establish which task is current.
	// Return only an explicit incomplete marker rather than relabel a prefix.
	require.Equal(t, []localRuleSource{{scope: "limit_exceeded", messageIndex: -1}}, got)
	deep := `"text"`
	for range maxLocalRuleTextDepth + 2 {
		deep = `[{"type":"text","content":` + deep + `}]`
	}
	body = []byte(`{"messages":[{"role":"user","content":` + deep + `}]}`)
	got = extractLocalRuleSources(ContentModerationProtocolOpenAIChat, body)
	require.Equal(t, []localRuleSource{{scope: "limit_exceeded", messageIndex: -1}}, got)
}

func TestLocalRuleSourcesEmptyContainersConsumeNodeBudget(t *testing.T) {
	emptyItems := make([]map[string]any, maxLocalRuleTextNodes+1)
	for index := range emptyItems {
		emptyItems[index] = map[string]any{}
	}
	tests := []struct {
		name     string
		protocol string
		body     map[string]any
	}{
		{name: "assistant tool calls", protocol: ContentModerationProtocolOpenAIChat, body: map[string]any{"messages": []map[string]any{{"role": "assistant", "tool_calls": emptyItems}}}},
		{name: "assistant content", protocol: ContentModerationProtocolAnthropicMessages, body: map[string]any{"messages": []map[string]any{{"role": "assistant", "content": emptyItems}}}},
		{name: "responses tool calls", protocol: ContentModerationProtocolOpenAIResponses, body: map[string]any{"input": []map[string]any{{"role": "assistant", "tool_calls": emptyItems}}}},
		{name: "gemini parts", protocol: ContentModerationProtocolGemini, body: map[string]any{"contents": []map[string]any{{"role": "model", "parts": emptyItems}}}},
		{name: "codex traces", protocol: ContentModerationProtocolOpenAICodexMemory, body: map[string]any{"traces": emptyItems}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			body, err := json.Marshal(test.body)
			require.NoError(t, err)
			require.Equal(t, []localRuleSource{{scope: "limit_exceeded", messageIndex: -1}}, extractLocalRuleSources(test.protocol, body))
		})
	}
}

func TestLocalRuleSourcesMCPStringsAndHistoricalItems(t *testing.T) {
	for _, body := range []string{
		`{"input":["blocked phrase"],"tools":[{"type":"mcp","allowed_tools":{"tool_names":["blocked_tool"]}}]}`,
		`{"input":["blocked phrase"],"tools":[{"type":"mcp","allowed_tools":["blocked_tool"]}]}`,
	} {
		sources := extractLocalRuleSources(ContentModerationProtocolOpenAIResponses, []byte(body))
		foundUser, foundTool := false, false
		for _, source := range sources {
			foundUser = foundUser || source.scope == "current_user" && source.text == "blocked phrase"
			foundTool = foundTool || source.scope == "tool_names" && source.text == "blocked_tool"
		}
		require.True(t, foundUser)
		require.True(t, foundTool)
	}
	sources := extractLocalRuleSources(ContentModerationProtocolOpenAICodexMemory, []byte(`{"traces":[{"items":["blocked phrase"]}]}`))
	require.Len(t, sources, 1)
	require.Equal(t, "current_user", sources[0].scope)
}

func TestLocalRuleSourcesCurrentScopeSkipsOversizedUnselectedText(t *testing.T) {
	large := strings.Repeat("x", 5*1024*1024)
	tests := []struct {
		name, protocol string
		body           map[string]any
		index          int
	}{
		{"anthropic system", ContentModerationProtocolAnthropicMessages, map[string]any{"system": large, "messages": []any{map[string]any{"role": "user", "content": "current"}}}, 0},
		{"anthropic history and result", ContentModerationProtocolAnthropicMessages, map[string]any{"messages": []any{map[string]any{"role": "user", "content": large}, map[string]any{"role": "user", "content": "current"}, map[string]any{"role": "user", "content": []any{map[string]any{"type": "tool_result", "content": large}}}}}, 1},
		{"chat system tool and history", ContentModerationProtocolOpenAIChat, map[string]any{"messages": []any{map[string]any{"role": "system", "content": large}, map[string]any{"role": "user", "content": large}, map[string]any{"role": "user", "content": "current"}, map[string]any{"role": "tool", "content": large}}, "tools": []any{map[string]any{"function": map[string]any{"name": large}}}}, 2},
		{"responses instructions tool and history", ContentModerationProtocolOpenAIResponses, map[string]any{"instructions": large, "input": []any{large, map[string]any{"role": "user", "content": "current"}, map[string]any{"type": "function_call_output", "output": large}}, "tools": []any{map[string]any{"name": large}}}, 1},
		{"codex instructions tool and history", ContentModerationProtocolOpenAICodexMemory, map[string]any{"instructions": large, "traces": []any{map[string]any{"items": []any{large, map[string]any{"role": "user", "content": "current"}, map[string]any{"type": "function_call_output", "output": large}}}}}, 1},
		{"gemini system tool and history", ContentModerationProtocolGemini, map[string]any{"systemInstruction": map[string]any{"parts": []any{map[string]any{"text": large}}}, "contents": []any{map[string]any{"role": "user", "parts": []any{map[string]any{"text": large}}}, map[string]any{"role": "user", "parts": []any{map[string]any{"text": "current"}}}, map[string]any{"role": "user", "parts": []any{map[string]any{"functionResponse": map[string]any{"response": map[string]any{"text": large}}}}}}}, 1},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			body, err := json.Marshal(test.body)
			require.NoError(t, err)
			require.Equal(t, []localRuleSource{{scope: "current_user", messageIndex: test.index, text: "current"}}, extractLocalRuleSourcesForScopes(test.protocol, body, map[string]bool{"current_user": true}))
		})
	}
}

func TestLocalRuleSourcesSelectedOversizedTextStillLimits(t *testing.T) {
	large := strings.Repeat("x", 5*1024*1024)
	for _, test := range []struct {
		protocol string
		body     map[string]any
	}{
		{ContentModerationProtocolAnthropicMessages, map[string]any{"messages": []any{map[string]any{"role": "user", "content": large}}}},
		{ContentModerationProtocolOpenAIResponses, map[string]any{"input": large}},
		{ContentModerationProtocolGemini, map[string]any{"contents": []any{map[string]any{"role": "user", "parts": []any{map[string]any{"text": large}}}}}},
		{ContentModerationProtocolOpenAIImages, map[string]any{"prompt": large}},
	} {
		body, err := json.Marshal(test.body)
		require.NoError(t, err)
		require.Equal(t, []localRuleSource{{scope: "limit_exceeded", messageIndex: -1}}, extractLocalRuleSourcesForScopes(test.protocol, body, map[string]bool{"current_user": true}))
	}
}

func TestLocalRuleSourcesScopeSelectionPreservesSources(t *testing.T) {
	body := []byte(`{"system":"sys","messages":[{"role":"user","content":"old"},{"role":"assistant","content":[{"type":"tool_use","name":"lookup"}]},{"role":"user","content":"current"},{"role":"user","content":[{"type":"tool_result","content":"result"}]}],"tools":[{"name":"declared"}]}`)
	all := extractLocalRuleSources(ContentModerationProtocolAnthropicMessages, body)
	for _, scope := range []string{"system", "current_user", "user_history", "tool_results", "tool_names"} {
		var expected []localRuleSource
		for _, source := range all {
			if source.scope == scope {
				expected = append(expected, source)
			}
		}
		require.Equal(t, expected, extractLocalRuleSourcesForScopes(ContentModerationProtocolAnthropicMessages, body, map[string]bool{scope: true}), scope)
	}
	require.Nil(t, extractLocalRuleSourcesForScopes(ContentModerationProtocolAnthropicMessages, body, map[string]bool{}))
}

func TestLocalRuleSourcesCurrentScopeSkipsUnselectedStructures(t *testing.T) {
	empty := strings.Repeat(`{},`, maxLocalRuleTextNodes) + `{}`
	deep := `"history"`
	for range maxLocalRuleTextDepth + 2 {
		deep = `[{"type":"text","content":` + deep + `}]`
	}
	body := []byte(`{"messages":[{"role":"user","content":` + deep + `},{"role":"user","content":"current"}],"tools":[` + empty + `]}`)
	require.Equal(t, []localRuleSource{{scope: "current_user", messageIndex: 1, text: "current"}}, extractLocalRuleSourcesForScopes(ContentModerationProtocolAnthropicMessages, body, map[string]bool{"current_user": true}))
	body = []byte(`{"messages":[{"role":"user","content":"current"},{"role":"user","content":[{"type":"tool_result","content":"ignored"},{"type":"text","text":"\u0020\n\t"}]}]}`)
	require.Equal(t, []localRuleSource{{scope: "current_user", messageIndex: 0, text: "current"}}, extractLocalRuleSourcesForScopes(ContentModerationProtocolAnthropicMessages, body, map[string]bool{"current_user": true}))
	messages := strings.Repeat(`{"role":"user","content":"old"},`, maxLocalRuleSources+1)
	body = []byte(`{"messages":[` + messages + `{"role":"user","content":"current"}]}`)
	require.Equal(t, []localRuleSource{{scope: "current_user", messageIndex: maxLocalRuleSources + 1, text: "current"}}, extractLocalRuleSourcesForScopes(ContentModerationProtocolAnthropicMessages, body, map[string]bool{"current_user": true}))
}

func TestLocalRuleSourcesRawFieldsRetainEscapesAndBoundaries(t *testing.T) {
	body := []byte(`{"syst\u0065m":"ignored\ntext","messages":[{"role":"user","cont\u0065nt":[{"type":"text","text":"line\n\"quoted\""},{"type":"text","text":"\u732b"}]}]}`)
	require.Equal(t, []localRuleSource{{scope: "current_user", messageIndex: 0, text: "line\n\"quoted\"\n猫"}}, extractLocalRuleSourcesForScopes(ContentModerationProtocolAnthropicMessages, body, map[string]bool{"current_user": true}))
	body = []byte(`{"system":"` + strings.Repeat(`\u0078`, 5*1024*1024) + `","messages":[{"role":"user","content":"current"}]}`)
	require.Equal(t, []localRuleSource{{scope: "current_user", messageIndex: 0, text: "current"}}, extractLocalRuleSourcesForScopes(ContentModerationProtocolAnthropicMessages, body, map[string]bool{"current_user": true}))
}

func TestLocalRuleSourcesFilteredProtocolParity(t *testing.T) {
	tests := []struct{ protocol, body string }{
		{ContentModerationProtocolOpenAIChat, `{"messages":[{"role":"system","content":"system"},{"role":"user","content":"old"},{"role":"assistant","function_call":{"name":"old_tool"}},{"role":"user","content":"current"},{"role":"tool","content":"result"}],"tools":[{"function":{"name":"declared"}}]}`},
		{ContentModerationProtocolOpenAIResponses, `{"instructions":"system","input":["old",{"role":"user","content":"current"},{"type":"function_call_output","output":"result"},{"type":"function_call","name":"called"}],"tools":[{"type":"mcp","allowed_tools":{"tool_names":["declared"]}}]}`},
		{ContentModerationProtocolOpenAICodexMemory, `{"instructions":"system","traces":[{"items":["old",{"role":"user","content":"current"},{"type":"function_call_output","output":"result"},{"type":"function_call","name":"called"}]}],"tools":[{"name":"declared"}]}`},
		{ContentModerationProtocolGemini, `{"systemInstruction":{"parts":[{"text":"system"}]},"contents":[{"role":"user","parts":[{"text":"old"}]},{"role":"model","parts":[{"functionCall":{"name":"called"}}]},{"role":"user","parts":[{"text":"current"}]},{"role":"user","parts":[{"functionResponse":{"response":{"text":"result"}}}]}],"tools":[{"functionDeclarations":[{"name":"declared"}]}]}`},
		{ContentModerationProtocolOpenAIImages, `{"prompt":"current"}`},
	}
	for _, test := range tests {
		all := extractLocalRuleSources(test.protocol, []byte(test.body))
		for _, scope := range []string{"system", "current_user", "user_history", "tool_results", "tool_names"} {
			var expected []localRuleSource
			for _, source := range all {
				if source.scope == scope {
					expected = append(expected, source)
				}
			}
			require.Equal(t, expected, extractLocalRuleSourcesForScopes(test.protocol, []byte(test.body), map[string]bool{scope: true}), "%s / %s", test.protocol, scope)
		}
	}
}
