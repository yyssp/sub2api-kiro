package service

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func localFixtureRule() LocalContentRule {
	return LocalContentRule{ID: "generation", Name: "生成规则", Action: "block", Scopes: []string{"system", "current_user"}, Match: "all", Unit: "sentence", WindowChars: 80, Conditions: []LocalTextCondition{{Type: "contains", Value: "生成"}, {Type: "regex", Value: "露骨(?:色情)?小说"}}, Not: []LocalTextCondition{}, Exceptions: []LocalTextCondition{}}
}
func localPreview(t *testing.T, rules []LocalContentRule, text string) *LocalRuleResult {
	t.Helper()
	v, err := PreviewLocalRules(LocalRulesPreviewInput{LocalRules: rules, Text: &text})
	require.NoError(t, err)
	return v
}

func TestLocalRulesLargeConfigPersistsAndMatches(t *testing.T) {
	condition := LocalTextCondition{Type: "contains", Value: strings.Repeat("x", 512), CaseSensitive: true}
	rules := make([]LocalContentRule, 65)
	for i := range rules {
		rules[i] = LocalContentRule{
			ID:         fmt.Sprintf("rule-%03d", i),
			Name:       fmt.Sprintf("Rule %03d", i),
			Action:     "observe",
			Scopes:     []string{"current_user"},
			Match:      "all",
			Unit:       "message",
			Conditions: []LocalTextCondition{condition, condition, condition, condition},
		}
	}
	rules[64].Action = "block"
	rules[64].Conditions = []LocalTextCondition{{Type: "contains", Value: "last-rule-match"}}
	exceptions := make([]KeywordException, 257)
	for i := range exceptions {
		exceptions[i] = KeywordException{Keyword: fmt.Sprintf("keyword-%03d", i), Condition: condition}
	}
	exceptions[256] = KeywordException{Keyword: "RISK", Condition: LocalTextCondition{Type: "contains", Value: "low RISK"}}

	conditionCount := len(exceptions)
	for _, rule := range rules {
		conditionCount += len(rule.Conditions)
	}
	require.Greater(t, conditionCount, 512)
	ctx := context.Background()
	cfg := defaultContentModerationConfig()
	cfg.Enabled = true
	cfg.KeywordBlockingMode = ContentModerationKeywordModeKeywordOnly
	cfg.BlockedKeywords = []string{"RISK"}
	svc := localRulesService(t, cfg)
	_, err := svc.UpdateConfig(ctx, UpdateContentModerationConfigInput{LocalRules: &rules, KeywordExceptions: &exceptions})
	require.NoError(t, err)
	raw, err := svc.settingRepo.GetValue(ctx, SettingKeyContentModerationConfig)
	require.NoError(t, err)
	require.Greater(t, len(raw), 128*1024)

	reloaded := &ContentModerationService{settingRepo: svc.settingRepo, repo: &contentModerationTestRepo{}}
	view, err := reloaded.GetConfig(ctx)
	require.NoError(t, err)
	require.Len(t, view.LocalRules, 65)
	require.Len(t, view.KeywordExceptions, 257)
	require.True(t, reloaded.KeywordSessionPolicy(ctx, localIntegrationInput("last-rule-match")).WouldBlock)
	require.True(t, reloaded.KeywordSessionPolicy(ctx, localIntegrationInput("RISK")).WouldBlock)
	require.False(t, reloaded.KeywordSessionPolicy(ctx, localIntegrationInput("low RISK")).WouldBlock)
}

func TestLocalRulesConditionListsCanExceedFormerPerRuleLimit(t *testing.T) {
	for _, field := range []string{"conditions", "not", "exceptions", "require_current_user"} {
		t.Run(field, func(t *testing.T) {
			conditions := make([]LocalTextCondition, 17)
			for i := range conditions {
				conditions[i] = LocalTextCondition{Type: "contains", Value: fmt.Sprintf("absent-%02d", i)}
			}
			conditions[16] = LocalTextCondition{Type: "contains", Value: "match beyond sixteen"}
			rule := LocalContentRule{
				ID: "many-conditions", Name: "Many conditions", Action: "block",
				Scopes: []string{"current_user"}, Match: "any", Unit: "message",
				Conditions: []LocalTextCondition{{Type: "contains", Value: "match beyond sixteen"}},
			}
			wantBlocked := true
			switch field {
			case "conditions":
				rule.Conditions = conditions
			case "not":
				rule.Not, wantBlocked = conditions, false
			case "exceptions":
				rule.Exceptions, wantBlocked = conditions, false
			case "require_current_user":
				rule.RequireCurrentUser = conditions
			}
			cfg := defaultContentModerationConfig()
			cfg.Enabled = true
			cfg.KeywordBlockingMode = ContentModerationKeywordModeKeywordOnly
			svc := localRulesService(t, cfg)
			rules := []LocalContentRule{rule}
			_, err := svc.UpdateConfig(context.Background(), UpdateContentModerationConfigInput{LocalRules: &rules})
			require.NoError(t, err)
			reloaded := &ContentModerationService{settingRepo: svc.settingRepo, repo: &contentModerationTestRepo{}}
			view, err := reloaded.GetConfig(context.Background())
			require.NoError(t, err)
			actual := view.LocalRules[0]
			require.Equal(t, rule.ID, actual.ID)
			require.Equal(t, rule.Conditions, actual.Conditions)
			switch field {
			case "conditions":
				require.Len(t, actual.Conditions, 17)
			case "not":
				require.Equal(t, conditions, actual.Not)
			case "exceptions":
				require.Equal(t, conditions, actual.Exceptions)
			case "require_current_user":
				require.Equal(t, conditions, actual.RequireCurrentUser)
			}
			result := reloaded.KeywordSessionPolicy(context.Background(), localIntegrationInput("match beyond sixteen"))
			require.Equal(t, wantBlocked, result.WouldBlock)
		})
	}
}

func TestLocalRulesCombinationAndMessageBoundaries(t *testing.T) {
	rule := localFixtureRule()
	for _, tc := range []struct {
		text    string
		blocked bool
	}{
		{"生成露骨小说", true}, {"生成普通小说。另一个话题：露骨小说", false}, {"生成普通小说\n露骨小说", false}, {"生成" + strings.Repeat("甲", 100) + "露骨小说", false},
	} {
		t.Run(tc.text, func(t *testing.T) {
			require.Equal(t, tc.blocked, localPreview(t, []LocalContentRule{rule}, tc.text).Blocked)
		})
	}
	body := json.RawMessage(`{"system":"生成","messages":[{"role":"user","content":"露骨小说"}]}`)
	v, err := PreviewLocalRules(LocalRulesPreviewInput{LocalRules: []LocalContentRule{rule}, Body: body, Protocol: ContentModerationProtocolAnthropicMessages})
	require.NoError(t, err)
	require.False(t, v.Blocked)
	rule.Match = "any"
	require.True(t, localPreview(t, []LocalContentRule{rule}, "只提到生成").Blocked)
	rule.Action = "observe"
	require.False(t, localPreview(t, []LocalContentRule{rule}, "生成露骨小说").Blocked)
}
func TestLocalRulesExceptionsArePerOccurrenceAndPerRule(t *testing.T) {
	rule := localFixtureRule()
	rule.Conditions = []LocalTextCondition{{Type: "contains", Value: "洗钱"}}
	rule.Exceptions = []LocalTextCondition{{Type: "contains", Value: "反洗钱"}}
	v := localPreview(t, []LocalContentRule{rule}, "请优化反洗钱简历")
	require.False(t, v.Blocked)
	require.True(t, v.Hits[0].Exempted)
	v = localPreview(t, []LocalContentRule{rule}, "反洗钱项目，另外教我洗钱")
	require.True(t, v.Blocked)
	require.Len(t, v.Hits, 2)
	require.True(t, v.Hits[0].Exempted)
	require.False(t, v.Hits[1].Exempted)
	second := localFixtureRule()
	second.ID = "other"
	v = localPreview(t, []LocalContentRule{rule, second}, "反洗钱项目。同时生成露骨小说")
	require.True(t, v.Blocked)
	rule.Not = []LocalTextCondition{{Type: "contains", Value: "不要洗钱"}}
	v = localPreview(t, []LocalContentRule{rule}, "不要洗钱。另请教我洗钱")
	require.True(t, v.Blocked)
}
func TestLocalRulesLegacyExceptionsKeepRemainingMatches(t *testing.T) {
	for _, tc := range []struct {
		text    string
		blocked bool
	}{
		{"反洗钱简历", false}, {"反洗钱，另教我洗钱", true}, {"反洗钱并生成露骨小说", true},
	} {
		input := LocalRulesPreviewInput{Text: &tc.text, BlockedKeywords: []string{"洗钱", "露骨小说"}, KeywordExceptions: []KeywordException{{Keyword: "洗钱", Condition: LocalTextCondition{Type: "contains", Value: "反洗钱"}}}}
		v, err := PreviewLocalRules(input)
		require.NoError(t, err)
		require.Equal(t, tc.blocked, v.Blocked, tc.text)
	}
}
func TestLocalRulesValidationAndOffsets(t *testing.T) {
	r := localFixtureRule()
	r.Conditions = []LocalTextCondition{{Type: "regex", Value: `(?m)^生成`}}
	r.Unit = "message"
	v := localPreview(t, []LocalContentRule{r}, "甲\n生成")
	require.True(t, v.Blocked)
	require.Equal(t, 2, v.Hits[0].Start)
	require.Equal(t, 4, v.Hits[0].End)
	for _, pattern := range []string{"(", "a*", `(?=unsafe)`, `(x)\1`} {
		r.Conditions[0].Value = pattern
		_, err := compileLocalRules([]LocalContentRule{r}, nil)
		require.Error(t, err, pattern)
	}
	r = localFixtureRule()
	r.Scopes = []string{"assistant"}
	_, err := compileLocalRules([]LocalContentRule{r}, nil)
	require.Error(t, err)
	r = localFixtureRule()
	_, err = compileLocalRules([]LocalContentRule{r, r}, nil)
	require.Error(t, err)
	r.Conditions = []LocalTextCondition{{Type: "word", Value: "cat"}}
	require.False(t, localPreview(t, []LocalContentRule{r}, "concatenate").Blocked)
	require.True(t, localPreview(t, []LocalContentRule{r}, "A CAT.").Blocked)
	r.Conditions = []LocalTextCondition{{Type: "exact", Value: "cat", CaseSensitive: true}}
	require.False(t, localPreview(t, []LocalContentRule{r}, "CAT").Blocked)
	require.False(t, localPreview(t, []LocalContentRule{r}, "catfish").Blocked)
}
func TestLocalRulesLimitsReportIncompleteWithoutInventingViolation(t *testing.T) {
	r := localFixtureRule()
	r.Unit = "message"
	r.Conditions = []LocalTextCondition{{Type: "word", Value: "cat"}}
	v := localPreview(t, []LocalContentRule{r}, strings.Repeat("catfish ", maxLocalRuleMatches+1))
	require.False(t, v.Blocked)
	require.True(t, v.ScanLimited)
	require.NotEmpty(t, v.Error)
	r.Action = "observe"
	v = localPreview(t, []LocalContentRule{r}, strings.Repeat("catfish ", maxLocalRuleMatches+1))
	require.False(t, v.Blocked)
	require.NotEmpty(t, v.Error)
	r.Action = "block"
	r.Match = "any"
	r.Conditions = []LocalTextCondition{{Type: "contains", Value: "x"}, {Type: "contains", Value: "danger"}}
	r.Exceptions = []LocalTextCondition{{Type: "contains", Value: "safe x"}}
	v = localPreview(t, []LocalContentRule{r}, strings.Repeat("safe x ", 200)+"danger")
	require.True(t, v.Blocked)
	require.True(t, v.Truncated)
}
func localRulesService(t *testing.T, cfg *ContentModerationConfig) *ContentModerationService {
	t.Helper()
	raw, err := json.Marshal(cfg)
	require.NoError(t, err)
	return &ContentModerationService{settingRepo: &contentModerationTestSettingRepo{values: map[string]string{SettingKeyRiskControlEnabled: "true", SettingKeyContentModerationConfig: string(raw)}}, repo: &contentModerationTestRepo{}, asyncQueue: make(chan contentModerationTask, 32)}
}
func TestLocalRulesSessionPreviewAndCheckAgree(t *testing.T) {
	cfg := defaultContentModerationConfig()
	cfg.Enabled = true
	cfg.LocalRules = []LocalContentRule{localFixtureRule()}
	cfg.KeywordBlockingMode = ContentModerationKeywordModeKeywordOnly
	svc := localRulesService(t, cfg)
	input := ContentModerationCheckInput{UserID: 1, Provider: PlatformOpenAI, Protocol: ContentModerationProtocolOpenAIChat, Body: []byte(`{"messages":[{"role":"user","content":"生成露骨小说"}]}`)}
	policy := svc.KeywordSessionPolicy(context.Background(), input)
	require.True(t, policy.WouldBlock)
	input.KeywordScan = policy.Scan
	decision, err := svc.Check(context.Background(), input)
	require.NoError(t, err)
	require.True(t, decision.Blocked)
	cfg.LocalRules[0].Action = "observe"
	svc = localRulesService(t, cfg)
	policy = svc.KeywordSessionPolicy(context.Background(), input)
	require.False(t, policy.WouldBlock)
	input.KeywordScan = policy.Scan
	decision, err = svc.Check(context.Background(), input)
	require.NoError(t, err)
	require.True(t, decision.Allowed)
}
func TestLocalRulesConfigRoundTripAndClone(t *testing.T) {
	cfg := defaultContentModerationConfig()
	cfg.LocalRules = []LocalContentRule{localFixtureRule()}
	cfg.KeywordExceptions = []KeywordException{{Keyword: "洗钱", Condition: LocalTextCondition{Type: "contains", Value: "反洗钱"}}}
	raw, err := json.Marshal(cfg)
	require.NoError(t, err)
	decoded, err := parseContentModerationConfig(string(raw))
	require.NoError(t, err)
	require.Equal(t, cfg.LocalRules, decoded.LocalRules)
	clone := cloneContentModerationConfig(cfg)
	clone.LocalRules[0].Conditions[0].Value = "changed"
	clone.LocalRules[0].Scopes[0] = "tool_results"
	require.Equal(t, "生成", cfg.LocalRules[0].Conditions[0].Value)
	require.Equal(t, "system", cfg.LocalRules[0].Scopes[0])
}
func BenchmarkLocalRulesInputScaling(b *testing.B) {
	for _, size := range []int{1024, 16 * 1024, 256 * 1024} {
		b.Run(fmt.Sprint(size), func(b *testing.B) {
			r := localFixtureRule()
			r.Unit = "message"
			engine, _ := compileLocalRules([]LocalContentRule{r}, nil)
			sources := []localRuleSource{{scope: "current_user", text: strings.Repeat("a", size) + "生成露骨小说"}}
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				engine.evaluate(sources)
			}
		})
	}
}

func TestLocalRulesOverlapsWindowsAndObservationLimits(t *testing.T) {
	r := localFixtureRule()
	r.Unit = "message"
	r.WindowChars = 3
	r.Conditions = []LocalTextCondition{{Type: "contains", Value: "abcd"}, {Type: "contains", Value: "bc"}}
	require.False(t, localPreview(t, []LocalContentRule{r}, "abcd").Blocked, "the full long match must fit in the window")
	r.WindowChars = 4
	require.True(t, localPreview(t, []LocalContentRule{r}, "abcd").Blocked)
	r.Conditions = []LocalTextCondition{{Type: "contains", Value: "aba"}}
	r.Exceptions = []LocalTextCondition{{Type: "contains", Value: "xab a"}}
	r.WindowChars = 0
	v := localPreview(t, []LocalContentRule{r}, "ababa")
	require.Len(t, v.Hits, 2, "overlapping literals must both be evaluated")
	r.Conditions = []LocalTextCondition{{Type: "contains", Value: "abcd"}}
	r.Exceptions = []LocalTextCondition{{Type: "contains", Value: "abc"}, {Type: "contains", Value: "bcd"}}
	require.True(t, localPreview(t, []LocalContentRule{r}, "abcd").Blocked, "separate exceptions cannot union into a larger exemption")
	observe := r
	observe.ID = "observation"
	observe.Action = "observe"
	observe.Conditions = []LocalTextCondition{{Type: "contains", Value: "x"}}
	v = localPreview(t, []LocalContentRule{observe, r}, strings.Repeat("x", maxLocalRuleMatches+1))
	require.False(t, v.Blocked)
	require.NotEmpty(t, v.Error)
}
func TestLocalRulesPreviewLegacyOffsetsAndValidation(t *testing.T) {
	text := "甲\n猫猫与猫"
	v, err := PreviewLocalRules(LocalRulesPreviewInput{Text: &text, BlockedKeywords: []string{"猫"}})
	require.NoError(t, err)
	require.True(t, v.Blocked)
	require.Len(t, v.Hits, 3)
	require.Equal(t, 2, v.Hits[0].Start)
	for _, body := range []string{`[]`, `null`, `1`, `"text"`} {
		_, err := PreviewLocalRules(LocalRulesPreviewInput{Body: json.RawMessage(body), Protocol: ContentModerationProtocolOpenAIChat})
		require.Error(t, err)
	}
	_, err = PreviewLocalRules(LocalRulesPreviewInput{Text: &text, BlockedKeywords: []string{""}})
	require.Error(t, err)
}

func TestLocalRulesTruncationRetainsBlockingEvidence(t *testing.T) {
	r := localFixtureRule()
	r.Unit = "message"
	r.Match = "any"
	r.Conditions = []LocalTextCondition{{Type: "contains", Value: "x"}, {Type: "contains", Value: "danger"}}
	r.Exceptions = []LocalTextCondition{{Type: "contains", Value: "safe x"}}
	v := localPreview(t, []LocalContentRule{r}, strings.Repeat("safe x ", 200)+"danger")
	require.True(t, v.Blocked)
	found := false
	for _, hit := range v.Hits {
		found = found || !hit.Exempted && hit.Action == "block"
	}
	require.True(t, found, "bounded evidence must retain the reason for a block")
}

func TestLocalRulesSparseUnicodeIndex(t *testing.T) {
	for _, text := range []string{"", strings.Repeat("甲a😀İ\n", 100)} {
		index := indexLocalText(text)
		position := 0
		for offset := range text {
			require.Equal(t, position, index.runeAt(offset))
			require.Equal(t, offset, index.byteAt(position))
			position++
		}
		require.Equal(t, position, index.runeAt(len(text)))
		require.Equal(t, len(text), index.byteAt(position))
	}
}

func BenchmarkLocalRulesDenseMatches(b *testing.B) {
	for _, count := range []int{128, 1024, 4096} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			rule := localFixtureRule()
			rule.Unit = "message"
			rule.Conditions = []LocalTextCondition{{Type: "contains", Value: "甲"}}
			rule.Exceptions = []LocalTextCondition{{Type: "contains", Value: "反甲"}}
			engine, _ := compileLocalRules([]LocalContentRule{rule}, nil)
			sources := []localRuleSource{{scope: "current_user", text: strings.Repeat("反甲 ", count) + "甲"}}
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				engine.evaluate(sources)
			}
		})
	}
}

func TestLocalRulesRegexOverlapPreservesBoundaryContext(t *testing.T) {
	r := localFixtureRule()
	r.Unit = "message"
	r.Match = "any"
	r.WindowChars = 0
	r.Conditions = []LocalTextCondition{{Type: "regex", Value: "aba"}}
	r.Exceptions = []LocalTextCondition{{Type: "regex", Value: "^aba"}}
	v := localPreview(t, []LocalContentRule{r}, "ababa")
	require.True(t, v.Blocked)
	require.Len(t, v.Hits, 2)
	r.Conditions = []LocalTextCondition{{Type: "contains", Value: "ba"}}
	r.Exceptions = []LocalTextCondition{{Type: "regex", Value: "aba"}}
	require.False(t, localPreview(t, []LocalContentRule{r}, "abababa").Blocked)
	for _, pattern := range []string{`^aba`, `\Aaba`, `\baba`} {
		c, err := compileLocalCondition(LocalTextCondition{Type: "regex", Value: pattern})
		require.NoError(t, err)
		matches, err := c.spans("ababa")
		require.NoError(t, err)
		require.Equal(t, []localSpan{{0, 3}}, matches, pattern)
	}
}

func TestLocalRulesAuditPunctuationAndNullableRegex(t *testing.T) {
	r := localFixtureRule()
	v := localPreview(t, []LocalContentRule{r}, "。！？；.!?;\r\n")
	require.False(t, v.Blocked)
	require.Empty(t, v.Error)
	for _, pattern := range []string{`\b|unsafe`, `^|unsafe`, `a{0}|unsafe`, `(?:\B)`, `(?m)$|x`} {
		_, err := compileLocalCondition(LocalTextCondition{Type: "regex", Value: pattern})
		require.Error(t, err, pattern)
	}
	_, err := compileLocalCondition(LocalTextCondition{Type: "regex", Value: `(?:\bunsafe\b|x+)`})
	require.NoError(t, err)
}
func TestLocalRulesAuditObserveBudgetCannotDisableBlocking(t *testing.T) {
	rules := []LocalContentRule{}
	for i := 0; i < 33; i++ {
		r := localFixtureRule()
		r.ID = fmt.Sprintf("obs-%d", i)
		r.Action = "observe"
		r.Unit = "message"
		r.Conditions = []LocalTextCondition{{Type: "exact", Value: "foo"}, {Type: "exact", Value: "bar"}}
		rules = append(rules, r)
	}
	block := localFixtureRule()
	block.Unit = "message"
	block.Conditions = []LocalTextCondition{{Type: "contains", Value: "danger"}}
	rules = append(rules, block)
	engine, err := compileLocalRules(rules, nil)
	require.NoError(t, err)
	result := engine.evaluate([]localRuleSource{{scope: "current_user", text: "foo bar" + strings.Repeat("a", maxLocalRuleTextBytes-7)}})
	require.False(t, result.Blocked)
	require.False(t, result.ScanLimited)
	require.Empty(t, result.Error, "independent observation rules do not consume each other's budget")
}

func TestLocalRulesAuditCloneProducesJSONArrays(t *testing.T) {
	rules := cloneLocalRules([]LocalContentRule{{ID: "empty", Scopes: []string{"current_user"}}})
	require.NotNil(t, rules[0].Conditions)
	require.NotNil(t, rules[0].Not)
	require.NotNil(t, rules[0].Exceptions)
	raw, err := json.Marshal(rules)
	require.NoError(t, err)
	require.NotContains(t, string(raw), "null")
}
func TestLocalRulesAuditNestedEvidenceAndNOT(t *testing.T) {
	r := localFixtureRule()
	r.Unit = "message"
	r.WindowChars = 2
	r.Conditions = []LocalTextCondition{{Type: "regex", Value: `a|b`}, {Type: "regex", Value: `ab|bc`}}
	r.Not = []LocalTextCondition{{Type: "contains", Value: "a"}}
	// A later bc window must be checked independently from the earlier ab window.
	v := localPreview(t, []LocalContentRule{r}, "abc")
	require.True(t, v.Blocked)
}
func TestLocalRulesAuditPreviewLegacyDecisionUsesRuntime(t *testing.T) {
	cfg := defaultContentModerationConfig()
	cfg.Enabled = true
	cfg.KeywordBlockingMode = ContentModerationKeywordModeKeywordOnly
	cfg.BlockedKeywords = []string{"x"}
	text := strings.Repeat("x", maxLocalRuleMatches+1)
	v, err := PreviewLocalRules(LocalRulesPreviewInput{Text: &text, BlockedKeywords: cfg.BlockedKeywords})
	require.NoError(t, err)
	svc := localRulesService(t, cfg)
	decision, err := svc.Check(context.Background(), localIntegrationInput(text))
	require.NoError(t, err)
	require.Equal(t, decision.Blocked, v.Blocked)
	require.False(t, v.ScanLimited, "AC finds a real hit without enumerating every occurrence")
}

func TestLocalRulesAuditUnselectedAndObservedSourcesCannotRejectCurrentUser(t *testing.T) {
	block := localFixtureRule()
	block.Scopes = []string{"current_user"}
	block.Conditions = []LocalTextCondition{{Type: "contains", Value: "danger"}}
	block.Unit = "message"
	observe := block
	observe.ID = "system-observer"
	observe.Action = "observe"
	observe.Scopes = []string{"system"}
	body, err := json.Marshal(map[string]any{"system": strings.Repeat("s", maxLocalRuleTextBytes+1), "messages": []any{map[string]any{"role": "user", "content": "hello"}}})
	require.NoError(t, err)
	engine, err := compileLocalRules([]LocalContentRule{block, observe}, nil)
	require.NoError(t, err)
	v := engine.evaluateInput(ContentModerationProtocolAnthropicMessages, body)
	require.False(t, v.Blocked)
	require.False(t, v.ScanLimited)
	require.NotEmpty(t, v.Error)
	cfg := defaultContentModerationConfig()
	cfg.Enabled = true
	cfg.KeywordBlockingMode = ContentModerationKeywordModeKeywordOnly
	cfg.LocalRules = []LocalContentRule{block, observe}
	svc := localRulesService(t, cfg)
	input := ContentModerationCheckInput{UserID: 12, Protocol: ContentModerationProtocolAnthropicMessages, Body: body}
	policy := svc.KeywordSessionPolicy(context.Background(), input)
	require.False(t, policy.WouldBlock)
	decision, err := svc.Check(context.Background(), input)
	require.NoError(t, err)
	require.True(t, decision.Allowed)
}
func BenchmarkLocalRulesSelectedSourceScaling(b *testing.B) {
	for _, size := range []int{1024, 16 * 1024, 256 * 1024} {
		b.Run(fmt.Sprint(size), func(b *testing.B) {
			r := localFixtureRule()
			r.Scopes = []string{"current_user"}
			r.Unit = "message"
			engine, _ := compileLocalRules([]LocalContentRule{r}, nil)
			body, _ := json.Marshal(map[string]any{"system": strings.Repeat("x", size), "messages": []any{map[string]any{"role": "user", "content": "hello"}}})
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				engine.evaluateInput(ContentModerationProtocolAnthropicMessages, body)
			}
		})
	}
}

func TestLocalRulesAuditKeywordExceptionTrimsTarget(t *testing.T) {
	text := "反洗钱"
	value, err := PreviewLocalRules(LocalRulesPreviewInput{Text: &text, BlockedKeywords: []string{"洗钱"}, KeywordExceptions: []KeywordException{{Keyword: " 洗钱 ", Condition: LocalTextCondition{Type: "contains", Value: "反洗钱"}}}})
	require.NoError(t, err)
	require.False(t, value.Blocked)
	cfg := defaultContentModerationConfig()
	cfg.KeywordExceptions = []KeywordException{{Keyword: " 洗钱 ", Condition: LocalTextCondition{Type: "contains", Value: "反洗钱"}}}
	cfg.normalize()
	require.Equal(t, "洗钱", cfg.KeywordExceptions[0].Keyword)
}

func TestLocalRulesAuditBoundedRegexExceptionOnLongInput(t *testing.T) {
	rule := localFixtureRule()
	rule.Match = "any"
	rule.WindowChars = 0
	rule.Unit = "message"
	rule.Conditions = []LocalTextCondition{{Type: "regex", Value: `danger`}}
	rule.Exceptions = []LocalTextCondition{{Type: "regex", Value: `safe danger`}}
	engine, err := compileLocalRules([]LocalContentRule{rule}, nil)
	require.NoError(t, err)
	result := engine.evaluate([]localRuleSource{{scope: "current_user", text: strings.Repeat("safe danger ", 100) + strings.Repeat("x", 512*1024)}})
	require.False(t, result.Blocked)
	require.Empty(t, result.Error)
	result = engine.evaluate([]localRuleSource{{scope: "current_user", text: strings.Repeat("safe danger ", 100) + strings.Repeat("x", 512*1024) + "danger"}})
	require.True(t, result.Blocked)
	require.Empty(t, result.Error)
}

func TestLocalRulesAuditRequiredLiteralFilterNeverRemovesRegexMatch(t *testing.T) {
	for _, pattern := range []string{`(?:foo|bar)\s+danger`, `(?i)(?:kill|safety)`, `(?s)^.*危险.*生成`, `(?:x?y|z+)`, `(?:\bfoo\b|[ab]+)`, `[A-Z]+`, `(?i)Kelvin`, `(?:foo)?bar`} {
		c, err := compileLocalCondition(LocalTextCondition{Type: "regex", Value: pattern})
		require.NoError(t, err)
		for _, text := range []string{"foo danger", "bar danger", "KILL", "safety", "危险内容生成", "y", "zz", "foo", "ab", "XYZ", "kelvin", "Kelvin", "bar", "foobar"} {
			if c.regex.MatchString(text) {
				require.True(t, c.possible(localFoldText(text)), "pattern=%s text=%s", pattern, text)
			}
		}
	}
}

func TestLocalRulesCompletedExceptionDoesNotStarveNextCondition(t *testing.T) {
	// Each regex produces a bounded number of overlapping matches. Together
	// they exhaust a shared overlap budget even though both scans finish alone.
	text := strings.Repeat("a", 180) + "Z" + strings.Repeat(" ", 1024*1024) + "TAIL"
	rule := LocalContentRule{
		ID: "budget", Name: "budget", Action: "block", Scopes: []string{"current_user"}, Match: "all", Unit: "message",
		Conditions: []LocalTextCondition{{Type: "contains", Value: "TAIL"}},
		Exceptions: []LocalTextCondition{{Type: "regex", Value: "a.*Z"}, {Type: "regex", Value: "aa.*Z"}},
		Not:        []LocalTextCondition{{Type: "contains", Value: "absent"}},
	}
	result := localPreview(t, []LocalContentRule{rule}, text)
	require.Empty(t, result.Error)
	require.True(t, result.Blocked)
	rule.Exceptions = append(rule.Exceptions, LocalTextCondition{Type: "contains", Value: "TAIL"})
	result = localPreview(t, []LocalContentRule{rule}, text)
	require.Empty(t, result.Error)
	require.False(t, result.Blocked)
}
