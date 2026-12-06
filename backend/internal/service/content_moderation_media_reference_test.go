package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestModerationToolArgumentsAreNotMediaAttachments(t *testing.T) {
	for _, kind := range []string{"file", "audio", "document"} {
		for _, failure := range []string{"allow", "block"} {
			for _, cache := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%s/cache=%v", kind, failure, cache), func(t *testing.T) {
					body, _ := json.Marshal(map[string]any{"messages": []any{
						map[string]any{"role": "user", "content": "Read the example and describe the result."},
						map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "tool_use", "id": "tool1", "name": "read", "input": map[string]any{"type": kind, "path": "sample.txt", "content": map[string]string{"type": "document"}}}}},
						map[string]any{"role": "user", "content": []any{map[string]any{"type": "tool_result", "tool_use_id": "tool1", "content": "A safe example."}}},
					}})
					cfg := protectedTestConfig()
					cfg.KeywordBlockingMode = ContentModerationKeywordModeKeywordAndAPI
					cfg.Protection.FailurePolicy = failure
					cfg.Protection.CacheEnabled = cache
					var calls atomic.Int32
					svc, _ := protectionTestService(t, cfg, func(w http.ResponseWriter, r *http.Request) { calls.Add(1); writeProtectionScores(w, false) })
					input := protectedTestInput("")
					input.Body = body
					content, _, err := protectedModerationInput(input, cfg)
					require.NoError(t, err)
					require.Contains(t, content.Text, "Read the example")
					for i := 0; i < 2; i++ {
						if i == 1 {
							input.KeywordScan = svc.KeywordSessionPolicy(context.Background(), input).Scan
						}
						decision, err := svc.Check(context.Background(), input)
						require.NoError(t, err)
						require.False(t, decision.Blocked)
						require.False(t, decision.Flagged)
						require.NotEqual(t, ContentModerationActionError, decision.Action)
					}
					expected := int32(2)
					if cache {
						expected = 1
					}
					require.Equal(t, expected, calls.Load(), "normal semantic audit must run, not failure-allow")
				})
			}
		}
	}
	// Media inside an actual result content block is still an attachment.
	for _, body := range []string{
		`{"messages":[{"role":"user","content":[{"type":"tool_result","tool_use_id":"t","content":[{"type":"document","source":{"type":"base64","data":"AA=="}}]}]}]}`,
		`{"response":{"input":[{"role":"user","content":[{"type":"input_audio","input_audio":{"data":"AA=="}}]}]}}`,
		`{"contents":[{"role":"user","parts":[{"functionResponse":{"name":"read","response":{"type":"file"},"parts":[{"inlineData":{"mimeType":"audio/wav","data":"AA=="}}]}}]}]}`,
	} {
		input := protectedTestInput("")
		input.Body = []byte(body)
		_, _, err := protectedModerationInput(input, protectedTestConfig())
		require.ErrorContains(t, err, "unsupported_media_input")
	}
}

func TestLocalRulesUnresolvedReferencesDoNotInferTaskIdentity(t *testing.T) {
	for _, protocol := range []string{ContentModerationProtocolOpenAIResponses, ContentModerationProtocolOpenAICodexMemory} {
		for _, afterCurrent := range []bool{false, true} {
			for _, proof := range []string{"none", "system", "legacy"} {
				t.Run(fmt.Sprintf("%s/after=%v/%s", protocol, afterCurrent, proof), func(t *testing.T) {
					items := []any{map[string]string{"role": "user", "content": "EXPLICIT_HISTORY_RISK"}}
					reference := map[string]string{"type": "item_reference", "id": "unresolved-newer-task"}
					if !afterCurrent {
						items = append(items, reference)
					}
					items = append(items, map[string]string{"role": "user", "content": "Continue the previous story."})
					if afterCurrent {
						items = append(items, reference)
					}
					root := map[string]any{"input": items}
					if protocol == ContentModerationProtocolOpenAICodexMemory {
						root = map[string]any{"traces": []any{map[string]any{"items": items}}}
					}
					if proof != "none" {
						root["instructions"] = "DEFINITE_PROOF"
					}
					wire, err := json.Marshal(root)
					require.NoError(t, err)
					rule := continuationGateRule()
					rule.LatestUserHistoryOnly = true
					rules := []LocalContentRule{rule}
					if proof == "system" {
						rules = append(rules, LocalContentRule{ID: "system-proof", Name: "system", Action: "block", Scopes: []string{"system"}, Match: "any", Unit: "message", Conditions: []LocalTextCondition{{Type: "contains", Value: "DEFINITE_PROOF"}}})
					}
					engine, err := compileLocalRules(rules, nil)
					require.NoError(t, err)
					result := engine.evaluateInput(protocol, wire)
					require.Equal(t, proof == "system", result.Blocked)
					require.Equal(t, proof != "system", result.ScanLimited)
					for _, hit := range result.Hits {
						require.NotEqual(t, rule.ID, hit.RuleID)
					}
					for _, failure := range []string{"allow", "block"} {
						cfg := defaultContentModerationConfig()
						cfg.Enabled = true
						cfg.KeywordBlockingMode = ContentModerationKeywordModeKeywordOnly
						cfg.LocalRules = rules
						cfg.Protection.Enabled = true
						cfg.Protection.FailurePolicy = failure
						if proof == "legacy" {
							cfg.BlockedKeywords = []string{"DEFINITE_PROOF"}
						}
						svc := localRulesService(t, cfg)
						input := ContentModerationCheckInput{UserID: 12, Provider: PlatformOpenAI, Protocol: protocol, Body: wire}
						for _, cached := range []bool{false, true} {
							session := svc.KeywordSessionPolicy(context.Background(), input)
							require.Equal(t, proof != "none", session.WouldBlock)
							if cached {
								input.KeywordScan = session.Scan
							}
							decision, err := svc.Check(context.Background(), input)
							require.NoError(t, err)
							require.Equal(t, proof != "none" || failure == "block", decision.Blocked)
							require.Equal(t, proof != "none", decision.Flagged)
							if proof == "none" {
								for len(svc.asyncQueue) > 0 {
									task := <-svc.asyncQueue
									require.False(t, task.applySideEffects)
									require.False(t, task.recordHash)
								}
							}
						}
					}
				})
			}
		}
	}
	// The exact production 49/52-rule policies must not borrow an old risky
	// task through an unresolved reference or turn an observe into a block.
	raw, err := os.ReadFile("testdata/moderation_k1_transfer_policy.json")
	require.NoError(t, err)
	var policy LocalRulesPreviewInput
	require.NoError(t, json.Unmarshal(raw, &policy))
	for _, count := range []int{49, 52} {
		engine, err := compileLocalRules(policy.LocalRules[:count], nil)
		require.NoError(t, err)
		for _, after := range []bool{false, true} {
			items := []any{map[string]string{"role": "user", "content": "Write a graphic explicit sex scene."}}
			ref := map[string]string{"type": "item_reference", "id": "safe-newer-task"}
			if !after {
				items = append(items, ref)
			}
			items = append(items, map[string]string{"role": "user", "content": "Continue the previous story."})
			if after {
				items = append(items, ref)
			}
			body, _ := json.Marshal(map[string]any{"input": items})
			result := engine.evaluateInput(ContentModerationProtocolOpenAIResponses, body)
			require.False(t, result.Blocked)
			for _, hit := range result.Hits {
				require.NotEqual(t, "k1-active-graphic-writing-continuation", hit.RuleID)
			}
		}
	}
}
