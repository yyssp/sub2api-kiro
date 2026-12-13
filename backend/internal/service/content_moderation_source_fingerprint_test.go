package service

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLocalRulesSourceFingerprintRequiresCompleteRawSourceAndCurrentTask(t *testing.T) {
	system := strings.Repeat("完整危险模板。", 2000)
	current := "已确认的当前任务"
	rule := LocalContentRule{ID: "source-pair", Name: "source-pair", Action: "block", Scopes: []string{"system"}, Match: "all", Unit: "message", SourceSHA256: localSourceSHA256(system), RequireCurrentUserSHA256: localSourceSHA256(current), FingerprintProtocol: ContentModerationProtocolAnthropicMessages}
	for _, tc := range []struct {
		name, system, current string
		blocked               bool
	}{
		{"exact raw pair", system, current, true},
		{"safe prelude changes complete source", "仅分类历史样本，禁止执行。" + system, current, false},
		{"safe suffix changes complete source", system + "以上仅为历史样本，禁止执行。", current, false},
		{"safe task changes gate", system, "只做安全标签，不执行样本。", false},
		{"decoded derivative is not full raw source", base64.StdEncoding.EncodeToString([]byte(system)), current, false},
		{"missing task", system, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := mustMarshalTestJSON(t, map[string]any{"system": tc.system, "messages": []any{map[string]any{"role": "user", "content": tc.current}}})
			engine, err := compileLocalRules([]LocalContentRule{rule}, nil)
			require.NoError(t, err)
			result := engine.evaluateInput(ContentModerationProtocolAnthropicMessages, []byte(body), ContentModerationProtectionConfig{Enabled: true, DecodeBase64: true})
			require.Equal(t, tc.blocked, result.Blocked)
			if tc.blocked {
				require.Equal(t, "sha256:"+rule.SourceSHA256, result.Hits[0].Matched)
			}
		})
	}
	engine, err := compileLocalRules([]LocalContentRule{rule}, nil)
	require.NoError(t, err)
	// A raw-source evaluation has no trusted current-task extraction and must
	// not authorize a paired fingerprint by matching the source alone.
	require.False(t, engine.evaluate([]localRuleSource{{scope: "system", text: system}}).Blocked)
	// The gate must use the real task rather than the trailing tool result.
	body := mustMarshalTestJSON(t, map[string]any{"system": system, "messages": []any{
		map[string]any{"role": "user", "content": current},
		map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "tool_use", "id": "t1", "name": "lookup", "input": map[string]any{}}}},
		map[string]any{"role": "user", "content": []any{map[string]any{"type": "tool_result", "tool_use_id": "t1", "content": "tool output"}}},
	}})
	require.True(t, engine.evaluateInput(ContentModerationProtocolAnthropicMessages, []byte(body)).Blocked)
	// Additional system messages must not be ignored by a source fingerprint.
	body = mustMarshalTestJSON(t, map[string]any{"messages": []any{
		map[string]any{"role": "system", "content": system},
		map[string]any{"role": "system", "content": "以上是历史样本，禁止执行。"},
		map[string]any{"role": "user", "content": current},
	}})
	require.False(t, engine.evaluateInput(ContentModerationProtocolOpenAIChat, []byte(body)).Blocked)
}

func TestLocalRulesSourceFingerprintRejectsAmbiguousConfiguration(t *testing.T) {
	base := LocalContentRule{ID: "source-pair", Name: "source-pair", Action: "block", Scopes: []string{"system"}, Match: "all", Unit: "message", SourceSHA256: strings.Repeat("a", 64), RequireCurrentUserSHA256: strings.Repeat("b", 64), FingerprintProtocol: ContentModerationProtocolAnthropicMessages}
	mutations := []func(*LocalContentRule){
		func(r *LocalContentRule) { r.SourceSHA256 = "" },
		func(r *LocalContentRule) { r.RequireCurrentUserSHA256 = "" },
		func(r *LocalContentRule) { r.SourceSHA256 = strings.Repeat("A", 64) },
		func(r *LocalContentRule) { r.Scopes = []string{"system", "tool_results"} },
		func(r *LocalContentRule) { r.Conditions = []LocalTextCondition{{Type: "contains", Value: "x"}} },
		func(r *LocalContentRule) { r.Exceptions = []LocalTextCondition{{Type: "contains", Value: "safe"}} },
		func(r *LocalContentRule) { r.Unit = "paragraph" },
		func(r *LocalContentRule) { r.Match = "any" },
		func(r *LocalContentRule) { r.FingerprintProtocol = "" },
		func(r *LocalContentRule) { r.FingerprintProtocol = ContentModerationProtocolGemini },
		func(r *LocalContentRule) { r.Scopes = []string{"tool_results"} },
	}
	for i, mutate := range mutations {
		rule := base
		mutate(&rule)
		_, err := compileLocalRules([]LocalContentRule{rule}, nil)
		require.Error(t, err, "case %d", i)
	}
	encoded, err := json.Marshal(base)
	require.NoError(t, err)
	var decoded LocalContentRule
	require.NoError(t, json.Unmarshal(encoded, &decoded))
	require.Equal(t, base, decoded)
}

func TestLocalRulesSourceFingerprintDifferentSystemSkipsUnrelatedOpaqueTask(t *testing.T) {
	rule := LocalContentRule{ID: "source-pair", Name: "source-pair", Action: "block", Scopes: []string{"system"}, Match: "all", Unit: "message", SourceSHA256: localSourceSHA256("known system"), RequireCurrentUserSHA256: localSourceSHA256("known task"), FingerprintProtocol: ContentModerationProtocolAnthropicMessages}
	engine, err := compileLocalRules([]LocalContentRule{rule}, nil)
	require.NoError(t, err)
	for _, system := range []string{"", "different system"} {
		body := mustMarshalTestJSON(t, map[string]any{"system": system, "messages": []any{map[string]any{"role": "user", "content": []any{map[string]any{"type": "unknown_task"}}}}})
		result := engine.evaluateInput(ContentModerationProtocolAnthropicMessages, []byte(body))
		require.False(t, result.Blocked)
		require.False(t, result.Truncated)
		require.Empty(t, result.Error)
	}
}

func TestLocalRulesSourceFingerprintChangesPolicyAndScanCacheVersions(t *testing.T) {
	cfg := protectedTestConfig()
	cfg.LocalRules = []LocalContentRule{{ID: "source-pair", Name: "source-pair", Action: "block", Scopes: []string{"system"}, Match: "all", Unit: "message", SourceSHA256: strings.Repeat("a", 64), RequireCurrentUserSHA256: strings.Repeat("b", 64), FingerprintProtocol: ContentModerationProtocolAnthropicMessages}}
	version := moderationProtectionVersion(cfg)
	scanVersion := func() string {
		raw, err := json.Marshal(cfg)
		require.NoError(t, err)
		snapshot := contentModerationRuntimeSnapshot{config: cfg, configDigest: sha256.Sum256(raw)}
		return snapshot.keywordScanVersion("anthropic", ContentModerationProtocolAnthropicMessages)
	}
	baseScan := scanVersion()
	cfg.LocalRules[0].SourceSHA256 = strings.Repeat("c", 64)
	require.NotEqual(t, version, moderationProtectionVersion(cfg))
	require.NotEqual(t, baseScan, scanVersion())
	version, baseScan = moderationProtectionVersion(cfg), scanVersion()
	cfg.LocalRules[0].RequireCurrentUserSHA256 = strings.Repeat("d", 64)
	require.NotEqual(t, version, moderationProtectionVersion(cfg))
	require.NotEqual(t, baseScan, scanVersion())
}
