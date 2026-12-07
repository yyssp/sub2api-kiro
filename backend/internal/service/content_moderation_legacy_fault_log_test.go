package service

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func faultLogInput(t *testing.T, protocol, text string) ContentModerationCheckInput {
	t.Helper()
	body := map[string]any{"messages": []any{map[string]string{"role": "user", "content": text}}}
	if protocol == ContentModerationProtocolOpenAIResponses {
		body = map[string]any{"input": text}
	}
	if protocol == ContentModerationProtocolOpenAICodexMemory {
		body = map[string]any{"traces": []any{map[string]any{"items": []any{map[string]string{"role": "user", "content": text}}}}}
	}
	raw, err := json.Marshal(body)
	require.NoError(t, err)
	return ContentModerationCheckInput{UserID: 12, Provider: PlatformOpenAI, Protocol: protocol, Body: raw, RequestID: "fault-regression"}
}

func assertSingleTechnicalFault(t *testing.T, svc *ContentModerationService, wantFault, wantFaultBlocked bool) []contentModerationTask {
	t.Helper()
	tasks := []contentModerationTask{}
	faults := 0
	cache := &contentModerationTestHashCache{}
	svc.hashCache = cache
	for len(svc.asyncQueue) > 0 {
		task := <-svc.asyncQueue
		tasks = append(tasks, task)
		if task.log != nil && task.log.Error != "" {
			faults++
			expectedAction := ContentModerationActionError
			if task.input.riskControlLogOnly {
				expectedAction = ContentModerationActionAllow
				require.Equal(t, ContentModerationModeRiskControlLogOnly, task.log.Mode)
			}
			require.Equal(t, expectedAction, task.log.Action, "trusted-user log action preserves the existing buildLog contract")
			require.False(t, task.log.Flagged)
			require.NotNil(t, task.log.EngineMeta)
			require.NotEmpty(t, task.log.EngineMeta.FailureReason)
			require.Equal(t, "local_rules", task.log.EngineMeta.Engine, "legacy/local lexical failure must not impersonate the remote audit provider")
			disposition := "allowed"
			if wantFaultBlocked {
				disposition = "blocked"
			}
			require.Equal(t, disposition, task.log.EngineMeta.FailureDisposition, "fault policy must not inherit independent risk rejection")
			require.False(t, task.recordHash)
			require.False(t, task.applySideEffects)
			require.Empty(t, task.inputHash)
			require.Nil(t, task.input.Body)
			require.Nil(t, task.input.KeywordScan)
			require.Zero(t, task.log.ViolationCount)
			require.False(t, task.log.AutoBanned)
			require.False(t, task.log.EmailSent)
			svc.persistContentModerationLog(context.Background(), task.config, task.log, task.inputHash, task.recordHash, task.applySideEffects)
		}
	}
	expected := 0
	if wantFault {
		expected = 1
	}
	require.Equal(t, expected, faults, "one lexical technical fact, not missing or duplicated")
	require.Empty(t, cache.snapshotRecorded(), "technical failure cannot become a risk hash")
	return tasks
}

func TestLocalRulesLegacyUnknownLogsOneFaultAcrossProtocolsAndPolicySets(t *testing.T) {
	raw, err := os.ReadFile("testdata/moderation_k1_transfer_policy.json")
	require.NoError(t, err)
	var policy LocalRulesPreviewInput
	require.NoError(t, json.Unmarshal(raw, &policy))
	text := strings.Repeat("A", 300*1024) + " LEGACY_RISK"
	checks := 0
	for _, count := range []int{0, 49, 52} {
		for _, protocol := range []string{ContentModerationProtocolAnthropicMessages, ContentModerationProtocolOpenAIChat, ContentModerationProtocolOpenAIResponses, ContentModerationProtocolOpenAICodexMemory} {
			for _, failure := range []string{"allow", "block"} {
				for _, cached := range []bool{false, true} {
					t.Run(fmt.Sprintf("%d/%s/%s/cached=%v", count, protocol, failure, cached), func(t *testing.T) {
						cfg := defaultContentModerationConfig()
						cfg.Enabled = true
						cfg.KeywordBlockingMode = ContentModerationKeywordModeKeywordOnly
						cfg.Protection.Enabled = true
						cfg.Protection.DecodeBase64 = true
						cfg.Protection.FailurePolicy = failure
						cfg.LocalRules = policy.LocalRules[:count]
						cfg.BlockedKeywords = []string{"LEGACY_RISK"}
						cfg.KeywordExceptions = []KeywordException{{Keyword: "LEGACY_RISK", Condition: LocalTextCondition{Type: "regex", Value: `LEGACY_RISK\s+FUTURE_SAFE`, CaseSensitive: true}}}
						svc := localRulesService(t, cfg)
						input := faultLogInput(t, protocol, text)
						session := svc.KeywordSessionPolicy(context.Background(), input)
						require.False(t, session.WouldBlock)
						require.NotNil(t, session.Scan)
						require.NotEmpty(t, session.Scan.ScanError)
						if cached {
							input.KeywordScan = session.Scan
						}
						decision, err := svc.Check(context.Background(), input)
						require.NoError(t, err)
						require.Equal(t, failure == "block", decision.Blocked)
						require.Equal(t, failure == "allow", decision.Allowed)
						require.False(t, decision.Flagged)
						require.Empty(t, decision.InputHash)
						assertSingleTechnicalFault(t, svc, true, failure == "block")
						checks++
					})
				}
			}
		}
	}
	t.Logf("ACTUAL_UNKNOWN_AUDIT_PROTOCOL_POLICY_CACHE_CASES=%d", checks)
}

func TestLocalRulesLegacyFaultMergesLocalFaultAndKeepsIndependentRisk(t *testing.T) {
	for _, risk := range []string{"none", "local", "legacy"} {
		for _, localFault := range []bool{false, true} {
			for _, failure := range []string{"allow", "block"} {
				for _, trusted := range []bool{false, true} {
					t.Run(fmt.Sprintf("risk=%s/localFault=%v/%s/trusted=%v", risk, localFault, failure, trusted), func(t *testing.T) {
						text := strings.Repeat("A", 300*1024) + " LEGACY_RISK"
						if risk != "none" {
							text = "REAL_RISK " + text
						}
						cfg := defaultContentModerationConfig()
						cfg.Enabled = true
						cfg.KeywordBlockingMode = ContentModerationKeywordModeKeywordOnly
						cfg.Protection.Enabled = true
						cfg.Protection.DecodeBase64 = true
						cfg.Protection.FailurePolicy = failure
						cfg.BlockedKeywords = []string{"LEGACY_RISK"}
						cfg.KeywordExceptions = []KeywordException{{Keyword: "LEGACY_RISK", Condition: LocalTextCondition{Type: "regex", Value: `LEGACY_RISK\s+FUTURE_SAFE`, CaseSensitive: true}}}
						if risk == "legacy" {
							cfg.BlockedKeywords = append(cfg.BlockedKeywords, "REAL_RISK")
						}
						if risk == "local" {
							cfg.LocalRules = append(cfg.LocalRules, LocalContentRule{ID: "independent-real", Name: "independent-real", Action: "block", Scopes: []string{"current_user"}, Match: "any", Unit: "message", Conditions: []LocalTextCondition{{Type: "contains", Value: "REAL_RISK"}}})
						}
						if localFault {
							text = strings.Repeat("x ", maxLocalRuleMatches+1) + text
							cfg.LocalRules = append(cfg.LocalRules, LocalContentRule{ID: "local-audit-incomplete", Name: "local-audit-incomplete", Action: "observe", Scopes: []string{"current_user"}, Match: "any", Unit: "message", Conditions: []LocalTextCondition{{Type: "contains", Value: "x"}}, Exceptions: []LocalTextCondition{{Type: "contains", Value: "SAFE_X"}}})
						}
						svc := localRulesService(t, cfg)
						if trusted {
							testRepo, ok := svc.settingRepo.(*contentModerationTestSettingRepo)
							require.True(t, ok)
							testRepo.values[SettingKeyCyberPolicyUserAllowlist] = "12"
						}
						input := faultLogInput(t, ContentModerationProtocolOpenAIChat, text)
						decision, err := svc.Check(context.Background(), input)
						require.NoError(t, err)
						expectedBlock := !trusted && (risk != "none" || failure == "block")
						require.Equal(t, expectedBlock, decision.Blocked)
						require.Equal(t, !expectedBlock, decision.Allowed)
						if risk == "none" {
							require.False(t, decision.Flagged)
						}
						tasks := assertSingleTechnicalFault(t, svc, true, !trusted && risk == "none" && failure == "block")
						flagged := 0
						for _, task := range tasks {
							if task.log != nil && task.log.Flagged {
								flagged++
								require.Empty(t, task.log.Error)
								require.NotEqual(t, ContentModerationActionError, task.log.Action)
							}
						}
						if !trusted && risk != "none" {
							require.Greater(t, flagged, 0, "independent real risk keeps its original log")
						}
					})
				}
			}
		}
	}
}

func TestLocalRulesKnownLegacyDoesNotInventTechnicalFault(t *testing.T) {
	for _, decode := range []bool{false, true} {
		for _, text := range []string{"ordinary normal request", "LEGACY_RISK", "SAFE LEGACY_RISK"} {
			cfg := defaultContentModerationConfig()
			cfg.Enabled = true
			cfg.KeywordBlockingMode = ContentModerationKeywordModeKeywordOnly
			cfg.Protection.Enabled = true
			cfg.Protection.DecodeBase64 = decode
			cfg.BlockedKeywords = []string{"LEGACY_RISK"}
			cfg.KeywordExceptions = []KeywordException{{Keyword: "LEGACY_RISK", Condition: LocalTextCondition{Type: "contains", Value: "SAFE LEGACY_RISK", CaseSensitive: true}}}
			svc := localRulesService(t, cfg)
			decision, err := svc.Check(context.Background(), faultLogInput(t, ContentModerationProtocolOpenAIChat, text))
			require.NoError(t, err)
			require.Equal(t, text == "LEGACY_RISK", decision.Blocked)
			assertSingleTechnicalFault(t, svc, false, false)
		}
	}
}

func TestLocalRulesObserveOnlyFaultDoesNotBecomeTechnicalRejection(t *testing.T) {
	for _, trusted := range []bool{false, true} {
		cfg := defaultContentModerationConfig()
		cfg.Enabled = true
		cfg.KeywordBlockingMode = ContentModerationKeywordModeKeywordOnly
		cfg.Protection.Enabled = true
		cfg.Protection.DecodeBase64 = false
		cfg.Protection.FailurePolicy = "block"
		cfg.LocalRules = []LocalContentRule{{ID: "only-observe-incomplete", Name: "only-observe-incomplete", Action: "observe", Scopes: []string{"current_user"}, Match: "any", Unit: "message", Conditions: []LocalTextCondition{{Type: "contains", Value: "x"}}, Exceptions: []LocalTextCondition{{Type: "contains", Value: "SAFE_X"}}}}
		svc := localRulesService(t, cfg)
		if trusted {
			testRepo, ok := svc.settingRepo.(*contentModerationTestSettingRepo)
			require.True(t, ok)
			testRepo.values[SettingKeyCyberPolicyUserAllowlist] = "12"
		}
		decision, err := svc.Check(context.Background(), faultLogInput(t, ContentModerationProtocolOpenAIChat, strings.Repeat("x ", maxLocalRuleMatches+1)))
		require.NoError(t, err)
		// Existing behavior itself is part of the oracle: a partial Observe hit
		// never qualifies as a request refusal even under failure_policy=block.
		require.True(t, decision.Allowed)
		require.False(t, decision.Blocked)
		require.False(t, decision.Flagged)
		assertSingleTechnicalFault(t, svc, true, false)
	}
}

func TestLocalRulesFaultDispositionFollowsActualLocalFailureBranch(t *testing.T) {
	for _, legacyProof := range []bool{false, true} {
		for _, failure := range []string{"allow", "block"} {
			for _, trusted := range []bool{false, true} {
				t.Run(fmt.Sprintf("legacyProof=%v/%s/trusted=%v", legacyProof, failure, trusted), func(t *testing.T) {
					text := strings.Repeat("safe x ", maxLocalRuleMatches+1)
					cfg := defaultContentModerationConfig()
					cfg.Enabled = true
					cfg.KeywordBlockingMode = ContentModerationKeywordModeKeywordOnly
					cfg.Protection.Enabled = true
					cfg.Protection.DecodeBase64 = false
					cfg.Protection.FailurePolicy = failure
					cfg.LocalRules = []LocalContentRule{{ID: "covered-overflow", Name: "covered-overflow", Action: "block", Scopes: []string{"current_user"}, Match: "any", Unit: "message", Conditions: []LocalTextCondition{{Type: "contains", Value: "x"}}, Exceptions: []LocalTextCondition{{Type: "contains", Value: "safe x"}}}}
					if legacyProof {
						text += " REAL_RISK"
						cfg.BlockedKeywords = []string{"REAL_RISK"}
					}
					svc := localRulesService(t, cfg)
					if trusted {
						testRepo, ok := svc.settingRepo.(*contentModerationTestSettingRepo)
						require.True(t, ok)
						testRepo.values[SettingKeyCyberPolicyUserAllowlist] = "12"
					}
					input := faultLogInput(t, ContentModerationProtocolOpenAIChat, text)
					if !trusted {
						session := svc.KeywordSessionPolicy(context.Background(), input)
						require.NotNil(t, session.Scan)
						require.NotNil(t, session.Scan.LocalResult)
						require.True(t, session.Scan.LocalResult.ScanLimited, "fixture must really exercise local ActionError path, not Observe or confirmed positive")
						require.False(t, session.Scan.LocalResult.Blocked)
						input.KeywordScan = session.Scan
					}
					decision, err := svc.Check(context.Background(), input)
					require.NoError(t, err)
					wantBlocked := !trusted && (legacyProof || failure == "block")
					require.Equal(t, wantBlocked, decision.Blocked)
					require.Equal(t, !wantBlocked, decision.Allowed)
					require.Equal(t, legacyProof, decision.Flagged, "the existing trusted legacy response Flagged field is not changed by a technical logging fix")
					if legacyProof && !trusted {
						require.Equal(t, ContentModerationActionKeywordBlock, decision.Action)
					}
					tasks := assertSingleTechnicalFault(t, svc, true, !trusted && !legacyProof && failure == "block")
					if legacyProof && !trusted {
						riskLogs := 0
						for _, task := range tasks {
							if task.log != nil && task.log.Flagged {
								riskLogs++
								require.Empty(t, task.log.Error)
							}
						}
						require.Equal(t, 1, riskLogs, "real legacy proof keeps own log while fault is non-rejecting")
					}
				})
			}
		}
	}
}

func TestLocalRulesLexicalFaultEngineDoesNotChangeRemoteFailureTag(t *testing.T) {
	cfg := defaultContentModerationConfig()
	cfg.Enabled = true
	cfg.Protection.Enabled = true
	cfg.Protection.FailurePolicy = "allow"
	cfg.Engine = ContentModerationEngineTypeSafe
	svc := localRulesService(t, cfg)
	decision := svc.recordProtectionFailure(context.Background(), faultLogInput(t, ContentModerationProtocolOpenAIChat, "ordinary input"), cfg, "moderation_unavailable", "no_available_audit_keys")
	require.True(t, decision.Allowed)
	require.Len(t, svc.asyncQueue, 1)
	task := <-svc.asyncQueue
	require.Equal(t, ContentModerationEngineTypeSafe, task.log.EngineMeta.Engine, "the shared general helper keeps the configured remote audit engine")
	require.Equal(t, "allowed", task.log.EngineMeta.FailureDisposition)
	require.False(t, task.log.Flagged)
	require.False(t, task.recordHash)
	require.False(t, task.applySideEffects)
}
