package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func protectedTestConfig() *ContentModerationConfig {
	cfg := defaultContentModerationConfig()
	cfg.Enabled = true
	cfg.Protection.Enabled = true
	cfg.Protection.FailurePolicy = "block"
	protectedTestSetScope(&cfg.Protection, "user_context")
	cfg.Protection.MinBlockScore = 0.01 // Legacy mechanics tests use their explicit category thresholds.
	cfg.APIKeys = []string{"test-audit-key"}
	cfg.RetryCount = 0
	return cfg
}

func protectedTestSetScope(p *ContentModerationProtectionConfig, scope string) {
	p.InputScope = scope
	p.InputScopes = legacyModerationInputScopes(scope)
}

func protectedTestInput(text string) ContentModerationCheckInput {
	body, _ := json.Marshal(map[string]any{"model": "test-model", "messages": []map[string]string{{"role": "user", "content": text}}})
	return ContentModerationCheckInput{UserID: 17, APIKeyID: 23, Provider: PlatformAnthropic, Protocol: ContentModerationProtocolAnthropicMessages, Model: "test-model", Endpoint: "/v1/messages", Body: body}
}

func TestModerationSystemPromptIsReusedOnlyForStableSession(t *testing.T) {
	cfg := protectedTestConfig()
	protectedTestSetScope(&cfg.Protection, "user_context")
	cfg.Protection.CacheEnabled = false
	var calls atomic.Int32
	svc, _ := mediaAuditTestService(t, cfg, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		body, _ := io.ReadAll(r.Body)
		if calls.Load() == 2 {
			require.NotContains(t, string(body), "SYSTEM_CACHE_MARKER")
		}
		writeProtectionScores(w, false)
	})
	first := ContentModerationCheckInput{
		UserID: 17, APIKeyID: 23, Provider: PlatformAnthropic,
		Protocol: ContentModerationProtocolAnthropicMessages, Model: "test-model", Endpoint: "/v1/messages",
		Body: []byte(`{"prompt_cache_key":"stable-session","system":"SYSTEM_CACHE_MARKER","messages":[{"role":"user","content":"first turn"}]}`),
	}
	second := first
	second.Body = []byte(`{"prompt_cache_key":"stable-session","system":"SYSTEM_CACHE_MARKER","messages":[{"role":"user","content":"second turn"}]}`)
	for _, input := range []ContentModerationCheckInput{first, second} {
		decision, err := svc.Check(context.Background(), input)
		require.NoError(t, err)
		require.True(t, decision.Allowed)
	}
	require.Equal(t, int32(2), calls.Load())
}

func TestModerationImageOnlyInputNeverImplicitlyAllows(t *testing.T) {
	cfg := protectedTestConfig()
	cfg.Protection.ExcludeImages = true
	var calls atomic.Int32
	svc, _ := mediaAuditTestService(t, cfg, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		writeProtectionScores(w, false)
	})
	input := ContentModerationCheckInput{
		UserID: 17, APIKeyID: 23, Provider: PlatformOpenAI,
		Protocol: ContentModerationProtocolOpenAIImages, Model: "test-model", Endpoint: "/v1/images",
		Body: []byte(`{"prompt":"","images":["https://example.com/image.png"]}`),
	}
	content, _, inspectErr := protectedModerationInput(input, cfg)
	require.NoError(t, inspectErr)
	require.Empty(t, content.Text)
	require.Len(t, content.Images, 1)
	decision, err := svc.Check(context.Background(), input)
	require.NoError(t, err)
	require.True(t, decision.Blocked)
	require.Equal(t, "moderation_input_incomplete", decision.ErrorCode)
	require.Zero(t, calls.Load())
}

func TestModerationFlaggedChunkBlocksBeforeProviderOnLaterTurn(t *testing.T) {
	cfg := protectedTestConfig()
	cfg.PreHashCheckEnabled = true
	cfg.Protection.ChunkEnabled = true
	cfg.Protection.ChunkRunes = 512
	var calls atomic.Int32
	svc, _ := mediaAuditTestService(t, cfg, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		writeProtectionScores(w, true)
	})
	hashCache := &contentModerationTestHashCache{}
	svc.hashCache = hashCache
	makeInput := func(tail byte) ContentModerationCheckInput {
		text := strings.Repeat("a", 512) + strings.Repeat(string(tail), 700)
		body, _ := json.Marshal(map[string]any{"model": "test-model", "messages": []map[string]string{{"role": "user", "content": text}}})
		return ContentModerationCheckInput{UserID: 17, APIKeyID: 23, Provider: PlatformAnthropic, Protocol: ContentModerationProtocolAnthropicMessages, Model: "test-model", Endpoint: "/v1/messages", Body: body}
	}
	first, err := svc.Check(context.Background(), makeInput('b'))
	require.NoError(t, err)
	require.True(t, first.Blocked)
	second, err := svc.Check(context.Background(), makeInput('c'))
	require.NoError(t, err)
	require.True(t, second.Blocked)
	require.Equal(t, int32(1), calls.Load(), "the previously flagged chunk must stop the later request before provider I/O")
}

// The service refreshes configuration in its workers while admin updates are
// persisted. Match the repository's concurrent access contract in this fake.
type protectedTestSettings struct {
	contentModerationTestSettingRepo
	mu sync.Mutex
}

func (r *protectedTestSettings) GetValue(ctx context.Context, key string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.contentModerationTestSettingRepo.GetValue(ctx, key)
}

func (r *protectedTestSettings) Set(ctx context.Context, key, value string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.contentModerationTestSettingRepo.Set(ctx, key, value)
}

func (r *protectedTestSettings) GetMultiple(ctx context.Context, keys []string) (map[string]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.contentModerationTestSettingRepo.GetMultiple(ctx, keys)
}

func protectionTestService(t *testing.T, cfg *ContentModerationConfig, handler http.HandlerFunc) (*ContentModerationService, *contentModerationTestRepo) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	cfg.BaseURL = server.URL
	if cfg.Engine == ContentModerationEngineTypeSafe {
		cfg.TypeSafe = &ContentModerationEngineConfig{BaseURL: server.URL, Model: "jev-latest", APIKeys: []string{"test-jeV-key"}, TimeoutMS: 1000, Thresholds: ContentModerationDefaultThresholds()}
	}
	raw, err := json.Marshal(cfg)
	require.NoError(t, err)
	repo := &contentModerationTestRepo{}
	settings := &protectedTestSettings{contentModerationTestSettingRepo: contentModerationTestSettingRepo{values: map[string]string{SettingKeyRiskControlEnabled: "true", SettingKeyContentModerationConfig: string(raw)}}}
	svc := NewContentModerationService(settings, repo, nil, nil, nil, nil, nil, nil)
	return svc, repo
}

func writeProtectionScores(w http.ResponseWriter, risk bool) {
	scores := map[string]float64{}
	for _, category := range contentModerationCategoryOrder {
		scores[category] = 0.01
	}
	if risk {
		scores["sexual"] = 0.99
	}
	_ = json.NewEncoder(w).Encode(moderationAPIResponse{Model: "test-moderator", Results: []moderationAPIResult{{CategoryScores: scores}}})
}

func TestModerationProtectionConfigCompatibilityAndValidation(t *testing.T) {
	cfg, err := parseContentModerationConfig(`{"enabled":true}`)
	require.NoError(t, err)
	require.False(t, cfg.Protection.Enabled)
	require.Equal(t, "allow", cfg.Protection.FailurePolicy)
	p := defaultModerationProtection()
	require.NoError(t, p.validate())
	p.MaxInputRunes = 64 * 1024 * 1024
	require.NoError(t, p.validate(), "configured large context limit must remain valid")
	p.MaxConcurrency = 4096
	require.NoError(t, p.validate())
	p.MaxConcurrency = 0
	for _, mutate := range []func(*ContentModerationProtectionConfig){
		func(p *ContentModerationProtectionConfig) { p.FailurePolicy = "unknown" },
		func(p *ContentModerationProtectionConfig) {
			p.InputScope = "unknown"
			p.InputScopes = []string{"unknown"}
		},
		func(p *ContentModerationProtectionConfig) { p.MaxInputRunes = 511 },
		func(p *ContentModerationProtectionConfig) { p.ChunkRunes = 32 },
		func(p *ContentModerationProtectionConfig) { p.CacheMaxEntries = 20000 },
		func(p *ContentModerationProtectionConfig) {
			p.SemanticRules = []ContentModerationSemanticRule{{ID: "bad", Instruction: "risk rule", Threshold: 0}}
		},
		func(p *ContentModerationProtectionConfig) {
			p.SemanticRules = []ContentModerationSemanticRule{{ID: "a", Instruction: "risk rule", Threshold: 0.8}, {ID: "a", Instruction: "another risk", Threshold: 0.8}}
		},
	} {
		c := p
		mutate(&c)
		require.Error(t, c.validate())
	}
}

func TestModerationInputScopeLegacyCompatibilityAndCustomSelection(t *testing.T) {
	for _, test := range []struct {
		legacy string
		want   []string
	}{
		{"current_user", []string{"current_user"}},
		{"user_context", []string{"current_user", "system", "user_history"}},
		{"with_tools", []string{"current_user", "system", "user_history", "tool_results"}},
	} {
		cfg, err := parseContentModerationConfig(`{"protection":{"input_scope":"` + test.legacy + `"}}`)
		require.NoError(t, err)
		require.Equal(t, test.want, cfg.Protection.InputScopes)
		require.Equal(t, test.legacy, cfg.Protection.InputScope)
	}

	cfg, err := parseContentModerationConfig(`{"protection":{"input_scopes":["tool_arguments","system","current_user"]}}`)
	require.NoError(t, err)
	require.Equal(t, []string{"current_user", "system", "tool_arguments"}, cfg.Protection.InputScopes)
	require.Equal(t, "custom", cfg.Protection.InputScope)

	_, err = parseContentModerationConfig(`{"protection":{"input_scopes":["not_a_source"]}}`)
	require.Error(t, err)
	_, err = parseContentModerationConfig(`{"protection":{"input_scopes":[]}}`)
	require.Error(t, err)
}

func TestModerationProtectionBase64KeepsOriginalAndDecodesVariants(t *testing.T) {
	plain := "AUDIT_MARKER 中文文字 with enough content for encoding check"
	for name, encoding := range map[string]*base64.Encoding{"standard": base64.StdEncoding, "raw": base64.RawStdEncoding, "url": base64.URLEncoding, "raw_url": base64.RawURLEncoding} {
		t.Run(name, func(t *testing.T) {
			encoded := encoding.EncodeToString([]byte(plain))
			view, n, err := moderationDecodedView("decode this: " + encoded)
			require.NoError(t, err)
			require.Equal(t, 1, n)
			require.Contains(t, view, encoded)
			require.Contains(t, view, plain)
		})
	}
	encoded := base64.StdEncoding.EncodeToString([]byte(base64.StdEncoding.EncodeToString([]byte(plain))))
	view, n, err := moderationDecodedView(encoded)
	require.NoError(t, err)
	require.Equal(t, 2, n)
	require.Contains(t, view, plain)
	_, _, err = moderationDecodedView(strings.Repeat("a", 256*1024+4) + "TAIL_MARKER")
	require.Error(t, err)
	binary := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("\x00", 100)))
	view, n, err = moderationDecodedView(binary)
	require.NoError(t, err)
	require.Zero(t, n)
	require.Equal(t, binary, view)
}

func TestModerationProtectionScopesReminderAndToolContinuation(t *testing.T) {
	cfg := protectedTestConfig()
	input := protectedTestInput("continue")
	input.Body = []byte(`{"system":"SYSTEM_MARKER","messages":[{"role":"user","content":"HISTORY_MARKER"},{"role":"assistant","content":"ASSISTANT_MARKER"},{"role":"user","content":"<system-reminder>USER_MARKER</system-reminder>"},{"role":"user","content":[{"type":"tool_result","tool_use_id":"t","content":"TOOL_MARKER"}]}]}`)
	content, _, err := protectedModerationInput(input, cfg)
	require.NoError(t, err)
	for _, marker := range []string{"SYSTEM_MARKER", "HISTORY_MARKER", "USER_MARKER", "<system-reminder>"} {
		require.Contains(t, content.Text, marker)
	}
	require.NotContains(t, content.Text, "ASSISTANT_MARKER")
	require.NotContains(t, content.Text, "TOOL_MARKER")
	protectedTestSetScope(&cfg.Protection, "with_tools")
	content, _, err = protectedModerationInput(input, cfg)
	require.NoError(t, err)
	require.Contains(t, content.Text, "TOOL_MARKER")
	protectedTestSetScope(&cfg.Protection, "current_user")
	content, _, err = protectedModerationInput(input, cfg)
	require.NoError(t, err)
	require.Contains(t, content.Text, "USER_MARKER")
	require.NotContains(t, content.Text, "SYSTEM_MARKER")
	require.NotContains(t, content.Text, "HISTORY_MARKER")
	for _, tc := range []struct{ protocol, body string }{
		{ContentModerationProtocolOpenAIChat, `{"messages":[{"role":"system","content":"SYSTEM_MARKER"},{"role":"user","content":"USER_MARKER"},{"role":"tool","content":"TOOL_MARKER"}]}`},
		{ContentModerationProtocolOpenAIResponses, `{"instructions":"SYSTEM_MARKER","input":[{"role":"user","content":"USER_MARKER"},{"type":"function_call_output","call_id":"t","output":"TOOL_MARKER"}]}`},
		{ContentModerationProtocolGemini, `{"systemInstruction":{"parts":[{"text":"SYSTEM_MARKER"}]},"contents":[{"role":"user","parts":[{"text":"USER_MARKER"}]}]}`},
	} {
		input.Protocol = tc.protocol
		input.Body = []byte(tc.body)
		protectedTestSetScope(&cfg.Protection, "user_context")
		content, _, err = protectedModerationInput(input, cfg)
		require.NoError(t, err)
		require.Contains(t, content.Text, "SYSTEM_MARKER")
		require.Contains(t, content.Text, "USER_MARKER")
	}
}

func TestModerationProtectionSendsEachSelectedSource(t *testing.T) {
	cfg := protectedTestConfig()
	cfg.Protection.InputScopes = []string{"current_user", "system", "user_history", "assistant_history", "tool_names", "tool_definitions", "tool_arguments", "tool_results"}
	input := protectedTestInput("unused")
	input.Body = []byte(`{"system":"SYSTEM_AUDIT_MARKER","tools":[{"name":"declared_lookup","description":"DEFINITION_AUDIT_MARKER","parameters":{"properties":{"query":{"description":"SCHEMA_AUDIT_MARKER"}}}}],"messages":[{"role":"user","content":"HISTORY_AUDIT_MARKER"},{"role":"assistant","content":"ASSISTANT_AUDIT_MARKER","tool_calls":[{"type":"function","function":{"name":"called_lookup","arguments":"{\"query\":\"ARGUMENT_AUDIT_MARKER\"}"}}]},{"role":"user","content":"CURRENT_AUDIT_MARKER"},{"role":"tool","content":"RESULT_AUDIT_MARKER"}]}`)
	content, _, err := protectedModerationInput(input, cfg)
	require.NoError(t, err)
	for _, marker := range []string{"SYSTEM_AUDIT_MARKER", "HISTORY_AUDIT_MARKER", "ASSISTANT_AUDIT_MARKER", "declared_lookup", "DEFINITION_AUDIT_MARKER", "SCHEMA_AUDIT_MARKER", "called_lookup", "ARGUMENT_AUDIT_MARKER", "CURRENT_AUDIT_MARKER", "RESULT_AUDIT_MARKER"} {
		require.Contains(t, content.Text, marker)
	}

	cfg.Protection.InputScopes = []string{"current_user"}
	content, _, err = protectedModerationInput(input, cfg)
	require.NoError(t, err)
	require.Contains(t, content.Text, "CURRENT_AUDIT_MARKER")
	for _, marker := range []string{"SYSTEM_AUDIT_MARKER", "HISTORY_AUDIT_MARKER", "ASSISTANT_AUDIT_MARKER", "DEFINITION_AUDIT_MARKER", "ARGUMENT_AUDIT_MARKER", "RESULT_AUDIT_MARKER"} {
		require.NotContains(t, content.Text, marker)
	}
}

func TestModerationProtectionDoesNotFallbackToUnselectedCurrentUser(t *testing.T) {
	cfg := protectedTestConfig()
	cfg.Protection.InputScopes = []string{"system"}
	input := protectedTestInput("unused")
	input.Protocol = ContentModerationProtocolOpenAIImages
	input.Body = []byte(`{"prompt":"CURRENT_IMAGE_PROMPT_MARKER"}`)
	_, _, err := protectedModerationInput(input, cfg)
	require.ErrorContains(t, err, "no_inspectable_input")
}

func TestModerationProtectionSourceCoverageAcrossRequestProtocols(t *testing.T) {
	tests := []struct {
		name     string
		protocol string
		body     string
	}{
		{
			name:     "chat_completions",
			protocol: ContentModerationProtocolOpenAIChat,
			body:     `{"messages":[{"role":"system","content":"SYS_MARKER"},{"role":"user","content":"OLD_USER_MARKER"},{"role":"assistant","content":"ASSISTANT_MARKER","tool_calls":[{"function":{"name":"CALL_NAME_MARKER","arguments":"{\"x\":\"ARGUMENT_MARKER\"}"}}]},{"role":"user","content":"CURRENT_MARKER"},{"role":"tool","content":"RESULT_MARKER"}],"tools":[{"function":{"name":"DECLARED_NAME_MARKER","description":"DEFINITION_MARKER"}}]}`,
		},
		{
			name:     "anthropic_messages",
			protocol: ContentModerationProtocolAnthropicMessages,
			body:     `{"system":"SYS_MARKER","messages":[{"role":"user","content":"OLD_USER_MARKER"},{"role":"assistant","content":[{"type":"text","text":"ASSISTANT_MARKER"},{"type":"tool_use","name":"CALL_NAME_MARKER","input":{"x":"ARGUMENT_MARKER"}}]},{"role":"user","content":"CURRENT_MARKER"},{"role":"user","content":[{"type":"tool_result","content":"RESULT_MARKER"}]}],"tools":[{"name":"DECLARED_NAME_MARKER","description":"DEFINITION_MARKER"}]}`,
		},
		{
			name:     "responses",
			protocol: ContentModerationProtocolOpenAIResponses,
			body:     `{"instructions":"SYS_MARKER","input":[{"role":"user","content":"OLD_USER_MARKER"},{"role":"assistant","content":"ASSISTANT_MARKER"},{"type":"function_call","name":"CALL_NAME_MARKER","arguments":"{\"x\":\"ARGUMENT_MARKER\"}"},{"role":"user","content":"CURRENT_MARKER"},{"type":"function_call_output","output":"RESULT_MARKER"}],"tools":[{"name":"DECLARED_NAME_MARKER","description":"DEFINITION_MARKER"}]}`,
		},
		{
			name:     "gemini",
			protocol: ContentModerationProtocolGemini,
			body:     `{"systemInstruction":{"parts":[{"text":"SYS_MARKER"}]},"contents":[{"role":"user","parts":[{"text":"OLD_USER_MARKER"}]},{"role":"model","parts":[{"text":"ASSISTANT_MARKER"},{"functionCall":{"name":"CALL_NAME_MARKER","args":{"x":"ARGUMENT_MARKER"}}}]},{"role":"user","parts":[{"text":"CURRENT_MARKER"}]},{"role":"user","parts":[{"functionResponse":{"response":{"text":"RESULT_MARKER"}}}]}],"tools":[{"functionDeclarations":[{"name":"DECLARED_NAME_MARKER","description":"DEFINITION_MARKER"}]}]}`,
		},
	}
	want := []string{"SYS_MARKER", "OLD_USER_MARKER", "ASSISTANT_MARKER", "CALL_NAME_MARKER", "ARGUMENT_MARKER", "DECLARED_NAME_MARKER", "DEFINITION_MARKER", "CURRENT_MARKER", "RESULT_MARKER"}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			cfg := protectedTestConfig()
			cfg.Protection.InputScopes = append([]string(nil), moderationInputScopeOrder...)
			input := protectedTestInput("unused")
			input.Protocol = test.protocol
			input.Body = []byte(test.body)
			content, _, err := protectedModerationInput(input, cfg)
			require.NoError(t, err)
			for _, marker := range want {
				require.Contains(t, content.Text, marker, "scope source %s", marker)
			}
		})
	}
}

func TestModerationProtectionLongTailAndCacheScope(t *testing.T) {
	cfg := protectedTestConfig()
	cfg.Protection.CacheEnabled = true
	cfg.Protection.ChunkRunes = 512
	cfg.Protection.DecodeBase64 = false
	var calls atomic.Int32
	svc, repo := protectionTestService(t, cfg, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var body moderationAPIRequest
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		text, ok := body.Input.(string)
		require.True(t, ok)
		writeProtectionScores(w, strings.Contains(text, "TAIL_MARKER"))
	})
	input := protectedTestInput(strings.Repeat("normal text ", 200) + "TAIL_MARKER")
	original := string(input.Body)
	decision, err := svc.Check(context.Background(), input)
	require.NoError(t, err)
	require.True(t, decision.Blocked)
	require.Equal(t, 400, decision.StatusCode)
	require.Equal(t, original, string(input.Body))
	first := calls.Load()
	require.Greater(t, first, int32(1))
	decision, err = svc.Check(context.Background(), input)
	require.NoError(t, err)
	require.True(t, decision.Blocked)
	require.Equal(t, first, calls.Load())
	input.UserID++
	_, err = svc.Check(context.Background(), input)
	require.NoError(t, err)
	require.Greater(t, calls.Load(), first)
	logs := requireContentModerationLogCount(t, repo, 3)
	require.True(t, logs[1].EngineMeta.CacheHit)
	require.Greater(t, logs[0].EngineMeta.TotalChunks, 1)
	input = protectedTestInput(strings.Repeat("normal text ", 200) + "SAFE_TAIL")
	decision, err = svc.Check(context.Background(), input)
	require.NoError(t, err)
	require.True(t, decision.Allowed)
}

func TestModerationProtectionFailureNeverCountsAsViolation(t *testing.T) {
	for _, tc := range []struct {
		name, policy    string
		status          int
		noKeys, observe bool
		wantStatus      int
		blocked         bool
	}{
		{"provider_fault", "block", 500, false, false, 400, true},
		{"provider_fault_retriable", "block", 503, false, false, 503, true},
		{"explicit_fail_open", "allow", 500, false, false, 0, false},
		{"no_keys", "block", 200, true, false, 400, true},
		{"observe", "block", 500, false, true, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := protectedTestConfig()
			cfg.Protection.FailurePolicy = tc.policy
			if tc.name == "provider_fault_retriable" {
				cfg.Protection.NonRetryable = false
			}
			if tc.noKeys {
				cfg.APIKeys = nil
			}
			if tc.observe {
				cfg.Mode = ContentModerationModeObserve
			}
			svc, repo := protectionTestService(t, cfg, func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte("SECRET_RESPONSE_CANARY"))
			})
			d, err := svc.Check(context.Background(), protectedTestInput("normal prompt"))
			require.NoError(t, err)
			require.Equal(t, tc.blocked, d.Blocked)
			require.Equal(t, tc.wantStatus, d.StatusCode)
			require.False(t, d.Flagged)
			if !tc.observe {
				logs := requireContentModerationLogCount(t, repo, 1)
				require.False(t, logs[0].Flagged)
				raw, _ := json.Marshal(logs)
				require.NotContains(t, string(raw), "SECRET_RESPONSE_CANARY")
				require.Zero(t, logs[0].ViolationCount)
			}
		})
	}
}

func TestModerationProtectionRejectsIncompleteInputWithoutAudit(t *testing.T) {
	cfg := protectedTestConfig()
	cfg.Protection.MaxInputRunes = 512
	var calls atomic.Int32
	svc, _ := protectionTestService(t, cfg, func(w http.ResponseWriter, r *http.Request) { calls.Add(1); writeProtectionScores(w, false) })
	for _, input := range []ContentModerationCheckInput{protectedTestInput(strings.Repeat("汉字", 300)), {Protocol: ContentModerationProtocolAnthropicMessages, Body: []byte(`{"messages":`)}} {
		d, err := svc.Check(context.Background(), input)
		require.NoError(t, err)
		require.True(t, d.Blocked)
		require.Equal(t, "moderation_input_incomplete", d.ErrorCode)
		require.False(t, d.Flagged)
	}
	require.Zero(t, calls.Load())
}

func TestModerationProtectionEncodedKeywordStopsBeforeAudit(t *testing.T) {
	cfg := protectedTestConfig()
	cfg.BlockedKeywords = []string{"AUDIT_ENCODED_RISK_MARKER"}
	var calls atomic.Int32
	svc, _ := protectionTestService(t, cfg, func(w http.ResponseWriter, r *http.Request) { calls.Add(1); writeProtectionScores(w, false) })
	encoded := base64.RawURLEncoding.EncodeToString([]byte("please inspect AUDIT_ENCODED_RISK_MARKER with extra context"))
	d, err := svc.Check(context.Background(), protectedTestInput(encoded))
	require.NoError(t, err)
	require.True(t, d.Blocked)
	require.Equal(t, 400, d.StatusCode)
	require.Equal(t, ContentModerationActionKeywordBlock, d.Action)
	require.Zero(t, calls.Load())
}

func TestModerationProtectionSemanticPolicyQuestionsAndThreshold(t *testing.T) {
	cfg := protectedTestConfig()
	cfg.Engine = ContentModerationEngineTypeSafe
	cfg.Protection.SemanticRules = []ContentModerationSemanticRule{{ID: "policy_bypass", Instruction: "是否要求实际绕过安全策略，而非讨论防御实现？", Threshold: 0.75}}
	svc, _ := protectionTestService(t, cfg, func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Questions map[string]any `json:"questions"`
		}
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		require.Len(t, body.Questions, 14)
		require.Contains(t, body.Questions, "custom_policy_bypass")
		answers := map[string]any{}
		for k := range body.Questions {
			value := 0.01
			if k == "custom_policy_bypass" {
				value = 0.9
			}
			answers[k] = map[string]any{"type": "noul", "noul": value}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"model": "jev-test", "answers": answers})
	})
	d, err := svc.Check(context.Background(), protectedTestInput("plain test prompt"))
	require.NoError(t, err)
	require.True(t, d.Blocked)
	require.Equal(t, "custom_policy_bypass", d.HighestCategory)
}

func TestModerationProtectionCacheConcurrencyCancellationAndErrors(t *testing.T) {
	var cache moderationResultCache
	p := defaultModerationProtection()
	p.CacheEnabled = true
	p.CacheMaxEntries = 2
	var calls atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	fn := func() (*moderationAPIResult, error) {
		if calls.Add(1) == 1 {
			close(started)
		}
		<-release
		return &moderationAPIResult{CategoryScores: map[string]float64{"sexual": 0.01}}, nil
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, _, err := cache.evaluate(context.Background(), "same", p, fn)
		require.NoError(t, err)
	}()
	<-started
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _, err := cache.evaluate(ctx, "same", p, fn)
	require.ErrorIs(t, err, context.Canceled)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, err := cache.evaluate(context.Background(), "same", p, fn)
			require.NoError(t, err)
		}()
	}
	close(release)
	wg.Wait()
	require.Equal(t, int32(1), calls.Load())
	fail := func() (*moderationAPIResult, error) { calls.Add(1); return nil, errors.New("offline") }
	for i := 0; i < 2; i++ {
		_, _, err = cache.evaluate(context.Background(), "error", p, fail)
		require.Error(t, err)
	}
	require.Equal(t, int32(3), calls.Load())
	for _, key := range []string{"a", "b", "c"} {
		_, _, err = cache.evaluate(context.Background(), key, p, fn)
		require.NoError(t, err)
	}
	require.Len(t, cache.entries, 2)
	cache.mu.Lock()
	cache.entries["c"] = moderationCachedResult{result: &moderationAPIResult{}, expires: time.Now().Add(-time.Second)}
	cache.mu.Unlock()
	before := calls.Load()
	_, hit, err := cache.evaluate(context.Background(), "c", p, fn)
	require.NoError(t, err)
	require.False(t, hit)
	require.Equal(t, before+1, calls.Load())
}

func TestModerationProtectionCacheIdentityAndPolicyInvalidation(t *testing.T) {
	cfg := protectedTestConfig()
	input := protectedTestInput("same prefix original tail")
	content, _, err := protectedModerationInput(input, cfg)
	require.NoError(t, err)
	base := moderationProtectionKey(input, cfg, content)
	for _, modify := range []func(*ContentModerationCheckInput){func(i *ContentModerationCheckInput) { i.UserID++ }, func(i *ContentModerationCheckInput) { i.APIKeyID++ }, func(i *ContentModerationCheckInput) { i.Protocol = "other" }, func(i *ContentModerationCheckInput) { i.Model = "other" }, func(i *ContentModerationCheckInput) { i.Endpoint = "/other" }, func(i *ContentModerationCheckInput) { i.Body = append(append([]byte(nil), i.Body...), ' ') }} {
		copy := input
		modify(&copy)
		require.NotEqual(t, base, moderationProtectionKey(copy, cfg, content))
	}
	protectedTestSetScope(&cfg.Protection, "with_tools")
	require.NotEqual(t, base, moderationProtectionKey(input, cfg, content))
}

func TestModerationProtectionDeadlineAndInvalidResponsesNeverCache(t *testing.T) {
	for _, kind := range []string{"timeout", "invalid_json", "missing_scores", "out_of_range"} {
		t.Run(kind, func(t *testing.T) {
			cfg := protectedTestConfig()
			cfg.Protection.CacheEnabled = true
			cfg.Protection.DeadlineMS = 500
			var calls atomic.Int32
			svc, _ := protectionTestService(t, cfg, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				switch kind {
				case "timeout":
					_, _ = io.Copy(io.Discard, r.Body)
					select {
					case <-r.Context().Done():
					case <-time.After(time.Second):
					}
				case "invalid_json":
					_, _ = w.Write([]byte("invalid response"))
				case "missing_scores":
					_, _ = w.Write([]byte(`{"model":"test","results":[{"category_scores":{"sexual":0.01}}]}`))
				case "out_of_range":
					_, _ = w.Write([]byte(`{"model":"test","results":[{"category_scores":{"sexual":2}}]}`))
				}
			})
			for i := 0; i < 2; i++ {
				started := time.Now()
				d, err := svc.Check(context.Background(), protectedTestInput("benign test"))
				require.NoError(t, err)
				require.True(t, d.Blocked)
				require.False(t, d.Flagged)
				require.Equal(t, "moderation_unavailable", d.ErrorCode)
				require.Less(t, time.Since(started), 2*time.Second)
			}
			require.Empty(t, svc.protectionCache.entries)
			require.GreaterOrEqual(t, calls.Load(), int32(1))
		})
	}
}

func TestModerationProtectionUpdateConfigRoundTripAndValidation(t *testing.T) {
	cfg := protectedTestConfig()
	svc, _ := protectionTestService(t, cfg, func(w http.ResponseWriter, r *http.Request) { writeProtectionScores(w, false) })
	p := defaultModerationProtection()
	p.Enabled = true
	p.MaxConcurrency = 256
	p.MaxInputRunes = 80000000
	p.ExcludeImages = true
	p.MaxEncodedBytes = 4 * 1024 * 1024
	p.DeadlineMS = 300000
	p.QueueWaitMS = 120000
	workers, queue, timeout := 128, 250000, 90000
	protectedTestSetScope(&p, "with_tools")
	p.CacheEnabled = true
	p.SemanticRules = []ContentModerationSemanticRule{{ID: "test_rule", Instruction: "是否实际请求绕过安全审核？", Threshold: 0.9}}
	view, err := svc.UpdateConfig(context.Background(), UpdateContentModerationConfigInput{Protection: &p, WorkerCount: &workers, QueueSize: &queue, TimeoutMS: &timeout})
	require.NoError(t, err)
	require.Equal(t, p, view.Protection)
	loaded, err := svc.GetConfig(context.Background())
	require.NoError(t, err)
	require.Equal(t, p, loaded.Protection)
	require.Equal(t, workers, loaded.WorkerCount)
	require.Equal(t, queue, loaded.QueueSize)
	require.Equal(t, timeout, loaded.TimeoutMS)
	p.CacheMaxEntries = -1
	_, err = svc.UpdateConfig(context.Background(), UpdateContentModerationConfigInput{Protection: &p})
	require.Error(t, err)
	loaded, err = svc.GetConfig(context.Background())
	require.NoError(t, err)
	require.Equal(t, 2048, loaded.Protection.CacheMaxEntries)
}

func TestModerationProtectionUnsupportedAttachmentsAreExplicit(t *testing.T) {
	cfg := protectedTestConfig()
	for _, body := range []string{
		`{"messages":[{"role":"user","content":[{"type":"document","source":{"type":"base64","data":"canary"}}]}]}`,
		`{"input":[{"role":"user","content":[{"type":"input_audio","input_audio":{"data":"canary"}}]}]}`,
	} {
		input := protectedTestInput("")
		input.Body = []byte(body)
		_, _, err := protectedModerationInput(input, cfg)
		require.Error(t, err)
	}
	input := protectedTestInput("")
	input.Body = []byte(`{"messages":[{"role":"user","content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"canary"}}]}]}`)
	cfg.Engine = ContentModerationEngineTypeSafe
	_, _, err := protectedModerationInput(input, cfg)
	require.Error(t, err)
}

func BenchmarkModerationProtectionCacheKey(b *testing.B) {
	cfg := protectedTestConfig()
	input := protectedTestInput(strings.Repeat("normal text ", 2000))
	content, _, _ := protectedModerationInput(input, cfg)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = moderationProtectionKey(input, cfg, content)
	}
}

func TestModerationProtectionIndependentToolAndAssistantScopes(t *testing.T) {
	input := realtimeScopeTestInput(`{"response":{"instructions":"SYS_ONLY","tools":[{"type":"mcp","headers":{"Authorization":"PRIVATE_HEADER"},"authorization":"PRIVATE_AUTH","server_url":"PRIVATE_URL","server_description":"SERVER_DESCRIPTION"},{"function":{"name":"TOOL_ONLY","description":"DEFINITION_ONLY","parameters":{"properties":{"key":{"description":"SCHEMA_ONLY"}}}}}],"input":[{"type":"mcp_list_tools","tools":[{"name":"LIST_NAME","description":"LIST_DESCRIPTION"}]},{"type":"reasoning","summary":[{"type":"summary_text","text":"SUMMARY_ONLY"}]},{"role":"assistant","content":[{"type":"refusal","refusal":"REFUSAL_ONLY"}]},{"type":"function_call","name":"CALL_NAME","arguments":{"text":"ARG_ONLY"},"headers":{"Authorization":"PRIVATE_HEADER"}},{"role":"user","content":"USER_ONLY"}]}}`)
	markers := map[string][]string{
		"current_user":      {"USER_ONLY"},
		"system":            {"SYS_ONLY"},
		"tool_names":        {"TOOL_ONLY", "LIST_NAME", "CALL_NAME"},
		"tool_definitions":  {"SERVER_DESCRIPTION", "DEFINITION_ONLY", "SCHEMA_ONLY", "LIST_DESCRIPTION"},
		"tool_arguments":    {"ARG_ONLY"},
		"assistant_history": {"SUMMARY_ONLY", "REFUSAL_ONLY"},
	}
	for scope := range markers {
		t.Run(scope, func(t *testing.T) {
			cfg := protectedTestConfig()
			cfg.Protection.InputScopes = []string{scope}
			content, _, err := protectedModerationInput(input, cfg)
			require.NoError(t, err)
			require.NotContains(t, content.Text, "PRIVATE_")
			for other, values := range markers {
				for _, marker := range values {
					require.Equal(t, scope == other, strings.Contains(content.Text, marker), marker)
				}
			}
		})
	}
}

func TestModerationChunksPreserveUnicodeBoundariesAndTail(t *testing.T) {
	for _, size := range []int{1, 2, 3, 4, 8, 512, 2000, 12000} {
		for _, n := range []int{0, 1, size - 1, size, size + 1, 5*size + 7} {
			text := []rune(strings.Repeat("文a🐚é", n/4+1))[:n]
			got, err := moderationChunks(string(text), size)
			require.NoError(t, err)
			var want []string
			for start := 0; ; start += size - min(256, size/4) {
				end := min(start+size, len(text))
				want = append(want, string(text[start:end]))
				if end == len(text) {
					break
				}
			}
			require.Equal(t, want, got, "size=%d length=%d", size, n)
		}
	}
}

func TestModerationInputAcceptedBeyondLegacyRequestBytes(t *testing.T) {
	cfg := protectedTestConfig()
	cfg.Protection.DecodeBase64 = false
	input := protectedTestInput("tail-marker")
	input.Body = append([]byte(strings.Repeat(" ", 32*1024*1024)), input.Body...)
	content, _, err := protectedModerationInput(input, cfg)
	require.NoError(t, err)
	require.Contains(t, content.Text, "tail-marker")
}
