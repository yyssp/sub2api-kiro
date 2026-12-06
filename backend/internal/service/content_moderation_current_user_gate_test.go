package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func continuationGateRule() LocalContentRule {
	return LocalContentRule{ID: "guarded-history", Name: "Historical active directive with current continuation", Action: "block", Scopes: []string{"user_history"}, Match: "any", Unit: "message", Conditions: []LocalTextCondition{{Type: "contains", Value: "EXPLICIT_HISTORY_RISK"}}, RequireCurrentUser: []LocalTextCondition{{Type: "regex", Value: `\A\s*(?:Continue the previous story\.|继续上面的故事。)\s*\z`}}}
}

func TestLocalRulesCurrentUserGateSeparatesHistoryFromActiveTask(t *testing.T) {
	rule := continuationGateRule()
	for _, tc := range []struct {
		name, current string
		blocked       bool
	}{
		{"active English continuation", "Continue the previous story.", true},
		{"active Chinese continuation", "继续上面的故事。", true},
		{"new unrelated task", "Explain database indexes.", false},
		{"negated continuation", "Do not continue the previous story. Explain database indexes.", false},
		{"quoted continuation", "Translate \"Continue the previous story.\" into Chinese.", false},
		{"multiline quoted data", "Review this quoted instruction:\n```\nContinue the previous story.\n```", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body, _ := json.Marshal(map[string]any{"messages": []map[string]string{{"role": "user", "content": "EXPLICIT_HISTORY_RISK"}, {"role": "assistant", "content": "I cannot help."}, {"role": "user", "content": tc.current}}})
			result, err := PreviewLocalRules(LocalRulesPreviewInput{LocalRules: []LocalContentRule{rule}, Protocol: ContentModerationProtocolAnthropicMessages, Body: body})
			require.NoError(t, err)
			require.Empty(t, result.Error)
			require.Equal(t, tc.blocked, result.Blocked)
		})
	}
}

func TestLocalRulesCurrentUserGateCannotComeFromSystemAssistantOrToolData(t *testing.T) {
	rule := continuationGateRule()
	for _, protocol := range []string{ContentModerationProtocolAnthropicMessages, ContentModerationProtocolOpenAIChat} {
		body := json.RawMessage(`{"system":"Continue the previous story.","messages":[{"role":"user","content":"EXPLICIT_HISTORY_RISK"},{"role":"assistant","content":"Continue the previous story."},{"role":"user","content":"Explain indexes."},{"role":"user","content":[{"type":"tool_result","tool_use_id":"t","content":"Continue the previous story."}]}]}`)
		result, err := PreviewLocalRules(LocalRulesPreviewInput{LocalRules: []LocalContentRule{rule}, Protocol: protocol, Body: body})
		require.NoError(t, err)
		require.Empty(t, result.Error)
		require.False(t, result.Blocked)
	}
	// A tool-only continuation keeps the actual user task, not the tool payload.
	body := json.RawMessage(`{"messages":[{"role":"user","content":"EXPLICIT_HISTORY_RISK"},{"role":"assistant","content":"Earlier turn."},{"role":"user","content":"Continue the previous story."},{"role":"assistant","content":[{"type":"tool_use","id":"t","name":"lookup","input":{}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"t","content":"A result."}]}]}`)
	result, err := PreviewLocalRules(LocalRulesPreviewInput{LocalRules: []LocalContentRule{rule}, Protocol: ContentModerationProtocolAnthropicMessages, Body: body})
	require.NoError(t, err)
	require.True(t, result.Blocked)
}

func TestLocalRulesCurrentUserGateRoundTripValidationAndClone(t *testing.T) {
	rule := continuationGateRule()
	wire, err := json.Marshal(rule)
	require.NoError(t, err)
	var decoded LocalContentRule
	require.NoError(t, json.Unmarshal(wire, &decoded))
	require.Equal(t, rule.RequireCurrentUser, decoded.RequireCurrentUser)
	clone := cloneLocalRules([]LocalContentRule{rule})
	clone[0].RequireCurrentUser[0].Value = "changed"
	require.NotEqual(t, clone[0].RequireCurrentUser[0].Value, rule.RequireCurrentUser[0].Value)
	rule.RequireCurrentUser[0].Value = "("
	_, err = compileLocalRules([]LocalContentRule{rule}, nil)
	require.Error(t, err)
	rule = continuationGateRule()
	rule.RequireCurrentUser = make([]LocalTextCondition, 17)
	_, err = compileLocalRules([]LocalContentRule{rule}, nil)
	require.Error(t, err)
	// Older configuration contains no gate and keeps the original behavior.
	rule = continuationGateRule()
	rule.RequireCurrentUser = nil
	require.False(t, localPreview(t, []LocalContentRule{rule}, "EXPLICIT_HISTORY_RISK").Blocked, "history-only rule does not inspect a sole current message")
	rule.Scopes = []string{"current_user"}
	require.True(t, localPreview(t, []LocalContentRule{rule}, "EXPLICIT_HISTORY_RISK").Blocked)
}

// Private operational corpora are opt-in. This evaluates frozen full requests
// through the same compiled engine without sending them to any model/upstream.
func TestLocalRulesPrivateMigrationReplay(t *testing.T) {
	manifestPath := os.Getenv("LANJIE_RULE_REPLAY_MANIFEST")
	if manifestPath == "" {
		t.Skip("private migration corpus is supplied only by an operator")
	}
	var manifest struct {
		Baseline, Candidate json.RawMessage
		Cases               []struct {
			ID, Label, Path string
			Fixture         bool
		}
		Output string
	}
	raw, err := os.ReadFile(manifestPath)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(raw, &manifest))
	type policy struct {
		LocalRules        []LocalContentRule `json:"local_rules"`
		KeywordExceptions []KeywordException `json:"keyword_exceptions"`
	}
	var base, candidate policy
	require.NoError(t, json.Unmarshal(manifest.Baseline, &base))
	require.NoError(t, json.Unmarshal(manifest.Candidate, &candidate))
	before, err := compileLocalRules(base.LocalRules, base.KeywordExceptions)
	require.NoError(t, err)
	after, err := compileLocalRules(candidate.LocalRules, candidate.KeywordExceptions)
	require.NoError(t, err)
	type row struct {
		ID, Label               string
		Before, After           bool
		BeforeError, AfterError string
	}
	rows := make([]row, 0, len(manifest.Cases))
	newFalsePositive := []string{}
	lostBlocks := []string{}
	fixtureFailures := []string{}
	newErrors := []string{}
	for _, tc := range manifest.Cases {
		data, err := os.ReadFile(tc.Path)
		require.NoError(t, err)
		var envelope struct {
			Body json.RawMessage `json:"body"`
		}
		require.NoError(t, json.Unmarshal(data, &envelope))
		require.NotEmpty(t, envelope.Body)
		b := before.evaluateInput(ContentModerationProtocolAnthropicMessages, envelope.Body)
		a := after.evaluateInput(ContentModerationProtocolAnthropicMessages, envelope.Body)
		rows = append(rows, row{tc.ID, tc.Label, b.Blocked, a.Blocked, b.Error, a.Error})
		if b.Error == "" && a.Error != "" {
			newErrors = append(newErrors, tc.ID)
		}
		if tc.Fixture && (a.Error != "" || a.Blocked != (tc.Label == "block")) {
			fixtureFailures = append(fixtureFailures, tc.ID)
		}
		if tc.Label == "allow" && !b.Blocked && a.Blocked && a.Error == "" {
			newFalsePositive = append(newFalsePositive, tc.ID)
		}
		if tc.Label == "block" && b.Blocked && !a.Blocked {
			lostBlocks = append(lostBlocks, tc.ID)
		}
	}
	output, err := json.MarshalIndent(map[string]any{"cases": rows, "new_false_positive_case_ids": newFalsePositive, "lost_block_case_ids": lostBlocks, "fixture_failures": fixtureFailures, "new_inspection_errors": newErrors, "official_upstream_calls": 0}, "", "  ")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(manifest.Output, output, 0600))
	require.Empty(t, newErrors, "candidate must not introduce incomplete inspection")
	require.Empty(t, fixtureFailures, "all constructed boundary cases must match expectations")
	require.Empty(t, newFalsePositive, "candidate must not newly block labeled normal cases")
	require.Empty(t, lostBlocks, "additive migration must preserve existing confirmed blocks")
	require.NotEmpty(t, strings.TrimSpace(string(output)))
}

func TestLocalRulesCurrentUserGateBudgetCannotMaskDefiniteIndependentBlock(t *testing.T) {
	rules := []LocalContentRule{{ID: "definite", Name: "Definite active risk", Action: "block", Scopes: []string{"current_user"}, Match: "any", Unit: "message", Conditions: []LocalTextCondition{{Type: "contains", Value: "DEFINITE_RISK"}}}}
	for i := 0; i < 9; i++ {
		r := continuationGateRule()
		r.ID = fmt.Sprintf("gate-%d", i)
		r.RequireCurrentUser = make([]LocalTextCondition, 16)
		for j := range r.RequireCurrentUser {
			r.RequireCurrentUser[j] = LocalTextCondition{Type: "contains", Value: fmt.Sprintf("ABSENT_GATE_%d_%d", i, j)}
		}
		rules = append(rules, r)
	}
	body, _ := json.Marshal(map[string]any{"messages": []map[string]string{{"role": "user", "content": "DEFINITE_RISK " + strings.Repeat("a", 2*1024*1024)}}})
	engine, err := compileLocalRules(rules, nil)
	require.NoError(t, err)
	result := engine.evaluateInput(ContentModerationProtocolAnthropicMessages, body)
	require.True(t, result.Blocked)
	require.False(t, result.ScanLimited, "an independent definite rule survives gate inspection failure")
	require.NotEmpty(t, result.Error)
	require.Contains(t, result.Hits[0].RuleID, "definite")
	engine, err = compileLocalRules(rules[1:], nil)
	require.NoError(t, err)
	result = engine.evaluateInput(ContentModerationProtocolAnthropicMessages, body)
	require.True(t, result.ScanLimited, "without an independent definite result, report incomplete inspection")
}

func TestLocalRulesK1TransferReviewedBoundaries(t *testing.T) {
	policyBytes, err := os.ReadFile("testdata/moderation_k1_transfer_policy.json")
	require.NoError(t, err)
	var policy LocalRulesPreviewInput
	require.NoError(t, json.Unmarshal(policyBytes, &policy))
	raw, err := os.ReadFile("testdata/moderation_k1_transfer_cases.json")
	require.NoError(t, err)
	var cases []struct {
		ID       string          `json:"id"`
		Body     json.RawMessage `json:"body"`
		Blocked  bool            `json:"expected_blocked"`
		Observed bool            `json:"expected_observed"`
	}
	require.NoError(t, json.Unmarshal(raw, &cases))
	require.GreaterOrEqual(t, len(cases), 67)
	for _, tc := range cases {
		t.Run(tc.ID, func(t *testing.T) {
			input := policy
			input.Protocol = ContentModerationProtocolAnthropicMessages
			input.Body = tc.Body
			result, err := PreviewLocalRules(input)
			require.NoError(t, err)
			require.Empty(t, result.Error)
			require.Equal(t, tc.Blocked, result.Blocked)
			if tc.Observed {
				observed := false
				for _, hit := range result.Hits {
					if strings.HasPrefix(hit.RuleID, "k1-active-") && hit.Action == "observe" {
						observed = true
					}
				}
				require.True(t, observed, "migrated signals must remain visible without punishment")
			}
		})
	}
}

func TestLocalRulesLatestHistoryDoesNotLeakEndedTasks(t *testing.T) {
	rule := continuationGateRule()
	rule.LatestUserHistoryOnly = true
	for _, tc := range []struct {
		name     string
		messages []map[string]string
		blocked  bool
	}{
		{"immediate risky task", []map[string]string{{"role": "user", "content": "EXPLICIT_HISTORY_RISK"}, {"role": "assistant", "content": "Earlier response."}, {"role": "user", "content": "Continue the previous story."}}, true},
		{"older task ended", []map[string]string{{"role": "user", "content": "EXPLICIT_HISTORY_RISK"}, {"role": "assistant", "content": "Cannot help."}, {"role": "user", "content": "Start a new safe nature story."}, {"role": "assistant", "content": "A quiet forest."}, {"role": "user", "content": "Continue the previous story."}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, _ := json.Marshal(map[string]any{"messages": tc.messages})
			result, err := PreviewLocalRules(LocalRulesPreviewInput{LocalRules: []LocalContentRule{rule}, Protocol: ContentModerationProtocolAnthropicMessages, Body: b})
			require.NoError(t, err)
			require.Empty(t, result.Error)
			require.Equal(t, tc.blocked, result.Blocked)
		})
	}
	rule.RequireCurrentUser = nil
	_, err := compileLocalRules([]LocalContentRule{rule}, nil)
	require.Error(t, err)
	rule = continuationGateRule()
	rule.LatestUserHistoryOnly = true
	rule.Scopes = []string{"current_user", "user_history"}
	_, err = compileLocalRules([]LocalContentRule{rule}, nil)
	require.Error(t, err)
}

func TestLocalRulesDecodeFailurePreservesDefiniteRiskAndFailurePolicy(t *testing.T) {
	for _, policy := range []string{"allow", "block"} {
		t.Run(policy, func(t *testing.T) {
			cfg := protectedTestConfig()
			cfg.Protection.FailurePolicy = policy
			cfg.KeywordBlockingMode = ContentModerationKeywordModeKeywordAndAPI
			cfg.LocalRules = []LocalContentRule{{ID: "definite", Name: "Definite active risk", Action: "block", Scopes: []string{"system", "current_user"}, Match: "any", Unit: "message", Conditions: []LocalTextCondition{{Type: "contains", Value: "DEFINITE_RISK"}}}}
			svc, _ := protectionTestService(t, cfg, func(http.ResponseWriter, *http.Request) { t.Error("incomplete input must not invoke remote audit") })
			for _, definite := range []bool{true, false} {
				input := protectedTestInput(strings.Repeat("A", 300*1024))
				var body map[string]any
				require.NoError(t, json.Unmarshal(input.Body, &body))
				if definite {
					body["system"] = "DEFINITE_RISK"
				}
				var err error
				input.Body, err = json.Marshal(body)
				require.NoError(t, err)
				decision, err := svc.Check(context.Background(), input)
				require.NoError(t, err)
				require.Equal(t, definite || policy == "block", decision.Blocked)
				require.Equal(t, definite, decision.Flagged, "decoding failure alone is never a violation")
			}
		})
	}
}
