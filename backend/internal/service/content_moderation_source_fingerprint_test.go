package service

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
)

func textPairFixtureRule() LocalContentRule {
	return LocalContentRule{ID: "source-pair", Name: "source-pair", Action: "block", Scopes: []string{"system"}, Match: "all", Unit: "message", SourceSHA256: localSourceSHA256("known system"), RequireCurrentUserSHA256: localSourceSHA256("known task"), FingerprintProtocol: ContentModerationProtocolAnthropicMessages}
}

func TestLocalRulesSourceFingerprintMediaInapplicableDoesNotInventFaultOrBorrowHistory(t *testing.T) {
	for _, action := range []string{"block", "observe"} {
		for _, kind := range []string{"image", "image_url", "input_image", "computer_screenshot", "document", "file", "input_file", "audio", "input_audio", "audio_url", "video", "input_video", "video_url"} {
			for _, placement := range []string{"current", "after_history", "mixed_text", "system"} {
				t.Run(action+"/"+kind+"/"+placement, func(t *testing.T) {
					rule := textPairFixtureRule()
					rule.Action = action
					media := map[string]any{"type": kind, "source": map[string]string{"type": "base64", "data": "AAAA"}}
					body := map[string]any{"system": "known system", "messages": []any{map[string]any{"role": "user", "content": []any{media}}}}
					switch placement {
					case "after_history":
						body["messages"] = []any{map[string]any{"role": "user", "content": "known task"}, map[string]any{"role": "assistant", "content": "done"}, map[string]any{"role": "user", "content": []any{media}}}
					case "mixed_text":
						body["messages"] = []any{map[string]any{"role": "user", "content": []any{map[string]string{"type": "text", "text": "known task"}, media}}}
					case "system":
						body["system"] = []any{map[string]string{"type": "text", "text": "known system"}, media}
						body["messages"] = []any{map[string]string{"role": "user", "content": "known task"}}
					}
					engine, err := compileLocalRules([]LocalContentRule{rule}, nil)
					require.NoError(t, err)
					result := engine.evaluateInput(ContentModerationProtocolAnthropicMessages, []byte(mustMarshalTestJSON(t, body)))
					require.False(t, result.Blocked)
					require.Empty(t, result.Hits)
					require.Empty(t, result.Error)
					require.False(t, result.Truncated)
					require.False(t, result.ScanLimited)
				})
			}
		}
	}
}

func TestLocalRulesSourceFingerprintMediaCannotEraseUnknownOrIndependentProof(t *testing.T) {
	for _, content := range []string{
		`[{"type":"image"},{"type":"item_reference","id":"opaque"}]`,
		`[{"type":"unknown_task"},{"type":"image"}]`,
		`[{"type":"image","type":"image"}]`,
		`[{"type":"image","instructions":"unparsed instruction"}]`,
		`[{"type":"image","content":[{"type":"item_reference","id":"opaque"}]}]`,
		`[{"type":"image","source":{"type":"base64","type":"url","data":"AAAA"}}]`,
		`[{"type":"image","source":{"type":"base64","instructions":"unparsed instruction"}}]`,
		`[{"type":"image","source":{"data":{"type":"item_reference","id":"opaque"}}}]`,
		`[{"type":"image","source":` + strings.Repeat(`{"source":`, maxLocalRuleTextDepth+1) + `{} ` + strings.Repeat(`}`, maxLocalRuleTextDepth+1) + `}]`,
		`[{"type":"image"},{"type":"text","text":"known task","instructions":"unknown"}]`,
		`[{"type":"image"},{"type":"text","text":"` + strings.Repeat("x", maxLocalRuleTextBytes+1) + `"}]`,
		`[{"type":"image"},` + strings.Repeat(`[],`, maxLocalRuleTextNodes+1) + `[]]`,
	} {
		for _, independent := range []bool{false, true} {
			rules := []LocalContentRule{textPairFixtureRule()}
			if independent {
				rules = append(rules, LocalContentRule{ID: "independent", Name: "independent", Action: "block", Scopes: []string{"system"}, Match: "any", Unit: "message", Conditions: []LocalTextCondition{{Type: "contains", Value: "known system"}}})
			}
			engine, err := compileLocalRules(rules, nil)
			require.NoError(t, err)
			body := `{"system":"known system","messages":[{"role":"user","content":` + content + `}]}`
			result := engine.evaluateInput(ContentModerationProtocolAnthropicMessages, []byte(body))
			require.Equal(t, independent, result.Blocked)
			require.Equal(t, !independent, result.ScanLimited)
			require.NotEmpty(t, result.Error)
			require.True(t, result.Truncated)
			for _, hit := range result.Hits {
				require.NotEqual(t, "source-pair", hit.RuleID)
			}
		}
	}
}

func TestLocalRulesSourceFingerprintMediaContinuesSemanticAudit(t *testing.T) {
	for _, failure := range []string{"allow", "block"} {
		for _, modelRisk := range []bool{false, true} {
			for _, reuseScan := range []bool{false, true} {
				cfg := protectedTestConfig()
				cfg.KeywordBlockingMode = ContentModerationKeywordModeKeywordAndAPI
				cfg.LocalRules = []LocalContentRule{textPairFixtureRule()}
				protectedTestSetScope(&cfg.Protection, "current_user")
				cfg.Protection.FailurePolicy = failure
				cfg.Protection.CacheEnabled = false
				var calls atomic.Int32
				svc, _ := mediaAuditTestService(t, cfg, func(w http.ResponseWriter, r *http.Request) {
					calls.Add(1)
					writeProtectionScores(w, modelRisk)
				})
				input := protectedTestInput("")
				input.Body = []byte(`{"system":"known system","messages":[{"role":"user","content":"known task"},{"role":"assistant","content":"done"},{"role":"user","content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"AAAA"}}]}]}`)
				if reuseScan {
					input.KeywordScan = svc.KeywordSessionPolicy(context.Background(), input).Scan
				}
				decision, err := svc.Check(context.Background(), input)
				require.NoError(t, err)
				require.Equal(t, int32(1), calls.Load(), "a pair mismatch must continue the semantic audit")
				require.Equal(t, modelRisk, decision.Blocked)
				require.Equal(t, modelRisk, decision.Flagged)
				require.NotEqual(t, ContentModerationActionError, decision.Action)
			}
		}
	}
}

func TestLocalRulesSourceFingerprintUnknownReferenceAuditsInspectableInput(t *testing.T) {
	for _, failure := range []string{"allow", "block"} {
		for _, mode := range []string{ContentModerationKeywordModeKeywordAndAPI, ContentModerationKeywordModeKeywordOnly} {
			for _, modelRisk := range []bool{false, true} {
				t.Run(failure+"/"+mode+"/risk="+fmt.Sprint(modelRisk), func(t *testing.T) {
					cfg := protectedTestConfig()
					cfg.KeywordBlockingMode = mode
					cfg.LocalRules = []LocalContentRule{textPairFixtureRule()}
					protectedTestSetScope(&cfg.Protection, "user_context")
					cfg.Protection.FailurePolicy = failure
					cfg.Protection.CacheEnabled = false
					cfg.SampleRate = 0 // Incomplete requests must bypass sampling and reach the auditor.
					var calls atomic.Int32
					svc, _ := mediaAuditTestService(t, cfg, func(w http.ResponseWriter, r *http.Request) {
						body, err := io.ReadAll(r.Body)
						require.NoError(t, err)
						require.Contains(t, string(body), "known system")
						require.Contains(t, string(body), "known task")
						require.Contains(t, string(body), "input structure could not be fully inspected")
						calls.Add(1)
						writeProtectionScores(w, modelRisk)
					})
					input := protectedTestInput("")
					input.Body = []byte(`{"system":"known system","messages":[{"role":"user","content":[{"type":"text","text":"known task"},{"type":"item_reference","id":"opaque"}]}]}`)
					decision, err := svc.Check(context.Background(), input)
					require.NoError(t, err)
					if failure == "block" {
						require.Zero(t, calls.Load(), "block policy should reject before sending incomplete input to an auditor")
						require.True(t, decision.Blocked)
						require.False(t, decision.Flagged, "inspection failure is not a content violation")
						require.Equal(t, ContentModerationActionError, decision.Action)
						return
					}
					require.Equal(t, int32(1), calls.Load(), "allow policy must still audit the inspectable portion")
					if modelRisk {
						require.True(t, decision.Blocked, "semantic risk must still block under allow-on-failure")
						require.True(t, decision.Flagged)
						require.NotEqual(t, ContentModerationActionError, decision.Action)
					} else {
						require.True(t, decision.Allowed)
						require.False(t, decision.Blocked)
						require.False(t, decision.Flagged)
						require.Equal(t, ContentModerationActionError, decision.Action, "a safe partial result must retain its incomplete disposition")
					}
				})
			}
		}
	}
}

func TestModerationProtectionUnresolvedReferenceAuditsVisibleInput(t *testing.T) {
	for _, failure := range []string{"allow", "block"} {
		for _, modelRisk := range []bool{false, true} {
			t.Run(failure+"/risk="+fmt.Sprint(modelRisk), func(t *testing.T) {
				cfg := protectedTestConfig()
				cfg.KeywordBlockingMode = ContentModerationKeywordModeKeywordAndAPI
				cfg.LocalRules = nil
				protectedTestSetScope(&cfg.Protection, "user_context")
				cfg.Protection.FailurePolicy = failure
				cfg.SampleRate = 0
				var calls atomic.Int32
				svc, _ := mediaAuditTestService(t, cfg, func(w http.ResponseWriter, r *http.Request) {
					body, err := io.ReadAll(r.Body)
					require.NoError(t, err)
					require.Contains(t, string(body), "known visible task")
					require.Contains(t, string(body), "referenced conversation content is unavailable")
					calls.Add(1)
					writeProtectionScores(w, modelRisk)
				})
				input := protectedTestInput("")
				input.Protocol = ContentModerationProtocolOpenAIResponses
				input.Body = []byte(`{"previous_response_id":"opaque","input":[{"role":"user","content":"known visible task"}]}`)
				decision, err := svc.Check(context.Background(), input)
				require.NoError(t, err)
				if failure == "block" {
					require.Zero(t, calls.Load())
					require.True(t, decision.Blocked)
					require.False(t, decision.Flagged)
					require.Equal(t, ContentModerationActionError, decision.Action)
					return
				}
				require.Equal(t, int32(1), calls.Load())
				if modelRisk {
					require.True(t, decision.Blocked)
					require.True(t, decision.Flagged)
				} else {
					require.True(t, decision.Allowed)
					require.False(t, decision.Blocked)
					require.False(t, decision.Flagged)
					require.Equal(t, ContentModerationActionError, decision.Action)
				}
			})
		}
	}
}

func TestLocalRulesSourceFingerprintInapplicableSideDoesNotInspectUnrelatedGate(t *testing.T) {
	engine, err := compileLocalRules([]LocalContentRule{textPairFixtureRule()}, nil)
	require.NoError(t, err)
	for _, body := range []string{
		`{"system":[{"type":"text","text":"known system"},{"type":"image"}],"messages":[{"role":"user","content":[{"type":"item_reference","id":"unknown"}]}]}`,
		`{"system":[{"type":"text","text":"known system"},{"type":"item_reference","id":"unknown"}],"messages":[{"role":"user","content":[{"type":"image"}]}]}`,
	} {
		result := engine.evaluateInput(ContentModerationProtocolAnthropicMessages, []byte(body))
		require.False(t, result.Blocked)
		require.Empty(t, result.Error)
		require.False(t, result.ScanLimited)
		require.False(t, result.Truncated)
	}
	// Pair inapplicability does not erase uncertainty in the semantic audit's
	// own selected scope. An unsupported document is still an incomplete audit.
	cfg := protectedTestConfig()
	protectedTestSetScope(&cfg.Protection, "current_user")
	input := protectedTestInput("")
	input.Body = []byte(`{"system":"known system","messages":[{"role":"user","content":[{"type":"document","source":{"type":"base64","data":"AAAA"}}]}]}`)
	_, _, err = protectedModerationInput(input, cfg)
	require.ErrorContains(t, err, "unsupported_media_input")
}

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
