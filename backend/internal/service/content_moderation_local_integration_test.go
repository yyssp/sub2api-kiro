package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
)

func localIntegrationInput(text string) ContentModerationCheckInput {
	body, _ := json.Marshal(map[string]any{"messages": []any{map[string]any{"role": "user", "content": text}}})
	return ContentModerationCheckInput{UserID: 12, Provider: PlatformOpenAI, Protocol: ContentModerationProtocolOpenAIChat, Body: body}
}

func TestLocalRulesIntegrationScanKeepsLegacyAndAdvancedSeparate(t *testing.T) {
	cfg := defaultContentModerationConfig()
	cfg.Enabled = true
	cfg.KeywordBlockingMode = ContentModerationKeywordModeKeywordOnly
	cfg.LocalRules = []LocalContentRule{localFixtureRule()}
	svc := localRulesService(t, cfg)
	input := localIntegrationInput("生成露骨小说")
	policy := svc.KeywordSessionPolicy(context.Background(), input)
	require.True(t, policy.Active)
	require.True(t, policy.WouldBlock)
	require.NotNil(t, policy.Scan.LocalResult)
	require.True(t, policy.Scan.LocalResult.Blocked)
	require.False(t, policy.Scan.Hit)
	require.Empty(t, policy.Scan.Keyword)
	input.KeywordScan = policy.Scan
	decision, err := svc.Check(context.Background(), input)
	require.NoError(t, err)
	require.True(t, decision.Blocked)
	require.Equal(t, "local_rule", decision.HighestCategory)
}

func TestLocalRulesIntegrationScanLimitsDoNotBecomeViolations(t *testing.T) {
	for _, kind := range []string{"legacy", "advanced"} {
		t.Run(kind, func(t *testing.T) {
			cfg := defaultContentModerationConfig()
			cfg.Enabled = true
			cfg.KeywordBlockingMode = ContentModerationKeywordModeKeywordOnly
			if kind == "legacy" {
				cfg.BlockedKeywords = []string{"x"}
				cfg.KeywordExceptions = []KeywordException{{Keyword: "x", Condition: LocalTextCondition{Type: "contains", Value: "safe x"}}}
			} else {
				rule := localFixtureRule()
				rule.Unit = "message"
				rule.Conditions = []LocalTextCondition{{Type: "contains", Value: "x"}}
				cfg.LocalRules = []LocalContentRule{rule}
			}
			svc := localRulesService(t, cfg)
			input := localIntegrationInput(strings.Repeat("x", maxLocalRuleMatches+1))
			policy := svc.KeywordSessionPolicy(context.Background(), input)
			require.True(t, policy.Active)
			require.False(t, policy.WouldBlock, "scan limits must not claim session blocks")
			if kind == "legacy" {
				require.NotEmpty(t, policy.Scan.ScanError)
				require.False(t, policy.Scan.Hit)
			} else {
				require.NotEmpty(t, policy.Scan.LocalResult.Error)
			}
			for _, useScan := range []bool{false, true} {
				input.KeywordScan = nil
				if useScan {
					input.KeywordScan = policy.Scan
				}
				decision, err := svc.Check(context.Background(), input)
				require.NoError(t, err)
				require.True(t, decision.Blocked)
				require.False(t, decision.Flagged)
				require.Equal(t, 503, decision.StatusCode)
				require.Equal(t, "LOCAL_RULE_SCAN_LIMIT", decision.ErrorCode)
				require.Equal(t, ContentModerationActionError, decision.Action)
			}
			repo, ok := svc.repo.(*contentModerationTestRepo)
			require.True(t, ok)
			require.Empty(t, repo.snapshotLogs())
			for len(svc.asyncQueue) > 0 {
				task := <-svc.asyncQueue
				require.False(t, task.recordHash)
				require.False(t, task.applySideEffects)
				if task.log != nil {
					require.False(t, task.log.Flagged)
				}
			}
		})
	}
}

func TestLocalRulesIntegrationLegacyLimitPrecedesAdvancedViolation(t *testing.T) {
	cfg := defaultContentModerationConfig()
	cfg.Enabled = true
	cfg.KeywordBlockingMode = ContentModerationKeywordModeKeywordOnly
	cfg.BlockedKeywords = []string{"x"}
	cfg.KeywordExceptions = []KeywordException{{Keyword: "x", Condition: LocalTextCondition{Type: "contains", Value: "safe x"}}}
	cfg.LocalRules = []LocalContentRule{localFixtureRule()}
	svc := localRulesService(t, cfg)
	input := localIntegrationInput(strings.Repeat("x", maxLocalRuleMatches+1) + "。生成露骨小说")
	policy := svc.KeywordSessionPolicy(context.Background(), input)
	require.False(t, policy.WouldBlock)
	require.True(t, policy.Scan.LocalResult.Blocked)
	input.KeywordScan = policy.Scan
	decision, err := svc.Check(context.Background(), input)
	require.NoError(t, err)
	require.False(t, decision.Flagged)
	require.Equal(t, "LOCAL_RULE_SCAN_LIMIT", decision.ErrorCode)
	require.Empty(t, svc.asyncQueue, "incomplete legacy scan must not produce an advanced violation")
}

func TestLocalRulesIntegrationObservationLimitDoesNotCreateSessionBlock(t *testing.T) {
	for _, actualViolation := range []bool{false, true} {
		name := "observation_error_only"
		if actualViolation {
			name = "observation_error_with_actual_violation"
		}
		t.Run(name, func(t *testing.T) {
			cfg := defaultContentModerationConfig()
			cfg.Enabled = true
			cfg.KeywordBlockingMode = ContentModerationKeywordModeKeywordOnly
			observe := localFixtureRule()
			observe.ID, observe.Action, observe.Unit = "observation", "observe", "message"
			observe.Conditions = []LocalTextCondition{{Type: "contains", Value: "x"}}
			cfg.LocalRules = []LocalContentRule{observe, localFixtureRule()}
			text := strings.Repeat("x", maxLocalRuleMatches+1)
			if actualViolation {
				text += "。生成露骨小说"
			}
			svc := localRulesService(t, cfg)
			input := localIntegrationInput(text)
			policy := svc.KeywordSessionPolicy(context.Background(), input)
			require.False(t, policy.WouldBlock)
			require.NotEmpty(t, policy.Scan.LocalResult.Error)
			require.False(t, policy.Scan.LocalResult.ScanLimited, "only blocking scan limits require 503")
			require.Empty(t, policy.Scan.ScanError)
			input.KeywordScan = policy.Scan
			decision, err := svc.Check(context.Background(), input)
			require.NoError(t, err)
			require.Equal(t, actualViolation, decision.Blocked)
			require.NotEqual(t, "LOCAL_RULE_SCAN_LIMIT", decision.ErrorCode)
			for len(svc.asyncQueue) > 0 {
				task := <-svc.asyncQueue
				if task.log != nil && task.log.Action == ContentModerationActionError {
					require.False(t, task.log.Flagged)
					require.False(t, task.applySideEffects)
				}
			}
		})
	}
}

func TestLocalRulesIntegrationConfigChangeInvalidatesPreviousScan(t *testing.T) {
	cfg := defaultContentModerationConfig()
	cfg.Enabled = true
	cfg.KeywordBlockingMode = ContentModerationKeywordModeKeywordOnly
	cfg.LocalRules = []LocalContentRule{localFixtureRule()}
	svc := localRulesService(t, cfg)
	input := localIntegrationInput("生成露骨小说")
	oldPolicy := svc.KeywordSessionPolicy(context.Background(), input)
	require.True(t, oldPolicy.WouldBlock)
	rules := cloneLocalRules(cfg.LocalRules)
	rules[0].Action = "observe"
	_, err := svc.UpdateConfig(context.Background(), UpdateContentModerationConfigInput{LocalRules: &rules})
	require.NoError(t, err)
	newPolicy := svc.KeywordSessionPolicy(context.Background(), input)
	require.NotEqual(t, oldPolicy.Version, newPolicy.Version)
	require.False(t, newPolicy.WouldBlock)
	input.KeywordScan = oldPolicy.Scan
	decision, err := svc.Check(context.Background(), input)
	require.NoError(t, err)
	require.True(t, decision.Allowed, "obsolete blocking scan must not survive observe update")

	rules[0].Action = "block"
	_, err = svc.UpdateConfig(context.Background(), UpdateContentModerationConfigInput{LocalRules: &rules})
	require.NoError(t, err)
	input.KeywordScan = newPolicy.Scan
	decision, err = svc.Check(context.Background(), input)
	require.NoError(t, err)
	require.True(t, decision.Blocked, "obsolete allowed scan must not bypass a new blocking configuration")
}

func TestLocalRulesIntegrationInvalidUpdateDoesNotPersistOrReplaceSnapshot(t *testing.T) {
	cfg := defaultContentModerationConfig()
	cfg.Enabled = true
	cfg.KeywordBlockingMode = ContentModerationKeywordModeKeywordOnly
	cfg.LocalRules = []LocalContentRule{localFixtureRule()}
	svc := localRulesService(t, cfg)
	input := localIntegrationInput("生成露骨小说")
	oldPolicy := svc.KeywordSessionPolicy(context.Background(), input)
	repo, ok := svc.settingRepo.(*contentModerationTestSettingRepo)
	require.True(t, ok)
	previous := repo.values[SettingKeyContentModerationConfig]
	rules := cloneLocalRules(cfg.LocalRules)
	rules[0].Conditions = []LocalTextCondition{{Type: "regex", Value: "("}}
	_, err := svc.UpdateConfig(context.Background(), UpdateContentModerationConfigInput{LocalRules: &rules})
	require.Error(t, err)
	require.Equal(t, previous, repo.values[SettingKeyContentModerationConfig])
	current := svc.KeywordSessionPolicy(context.Background(), input)
	require.Equal(t, oldPolicy.Version, current.Version)
	require.True(t, current.WouldBlock)
}

func TestLocalRulesIntegrationKeywordExceptionUpdateInvalidatesPreviousScan(t *testing.T) {
	cfg := defaultContentModerationConfig()
	cfg.Enabled = true
	cfg.KeywordBlockingMode = ContentModerationKeywordModeKeywordOnly
	cfg.BlockedKeywords = []string{"洗钱"}
	svc := localRulesService(t, cfg)
	input := localIntegrationInput("反洗钱简历")
	oldPolicy := svc.KeywordSessionPolicy(context.Background(), input)
	require.True(t, oldPolicy.Scan.Hit)
	exceptions := []KeywordException{{Keyword: "洗钱", Condition: LocalTextCondition{Type: "contains", Value: "反洗钱"}}}
	_, err := svc.UpdateConfig(context.Background(), UpdateContentModerationConfigInput{KeywordExceptions: &exceptions})
	require.NoError(t, err)
	current := svc.KeywordSessionPolicy(context.Background(), input)
	require.NotEqual(t, oldPolicy.Version, current.Version)
	require.False(t, current.WouldBlock)
	input.KeywordScan = oldPolicy.Scan
	decision, err := svc.Check(context.Background(), input)
	require.NoError(t, err)
	require.True(t, decision.Allowed)
}

func TestLocalRulesIntegrationObserveAndIdentityNeverApplyPenalties(t *testing.T) {
	for _, kind := range []string{"observe_rule", "observe_global", "identity"} {
		t.Run(kind, func(t *testing.T) {
			cfg := defaultContentModerationConfig()
			cfg.Enabled, cfg.AutoBanEnabled, cfg.EmailOnHit = true, true, true
			cfg.KeywordBlockingMode = ContentModerationKeywordModeKeywordOnly
			cfg.LocalRules = []LocalContentRule{localFixtureRule()}
			if kind == "observe_rule" {
				cfg.LocalRules[0].Action = "observe"
			}
			if kind == "observe_global" {
				cfg.Mode = ContentModerationModeObserve
			}
			svc := localRulesService(t, cfg)
			if kind == "identity" {
				repo, ok := svc.settingRepo.(*contentModerationTestSettingRepo)
				require.True(t, ok)
				repo.values[SettingKeyCyberPolicyUserAllowlist] = "12"
			}
			input := localIntegrationInput("生成露骨小说")
			policy := svc.KeywordSessionPolicy(context.Background(), input)
			require.False(t, policy.WouldBlock)
			input.KeywordScan = policy.Scan
			decision, err := svc.Check(context.Background(), input)
			require.NoError(t, err)
			require.True(t, decision.Allowed)
			require.False(t, decision.Blocked)
			require.NotZero(t, len(svc.asyncQueue), "observation must retain evidence")
			for len(svc.asyncQueue) > 0 {
				task := <-svc.asyncQueue
				require.False(t, task.applySideEffects)
				require.False(t, task.recordHash)
			}
		})
	}
}

func TestLocalRulesIntegrationExceptionsAndAPIOnlyStillCallAuditor(t *testing.T) {
	for _, kind := range []string{"local_exception", "legacy_exception", "api_only"} {
		t.Run(kind, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				_ = json.NewEncoder(w).Encode(moderationAPIResponse{Results: []moderationAPIResult{{CategoryScores: map[string]float64{"sexual": 0.99}}}})
			}))
			defer server.Close()
			cfg := defaultContentModerationConfig()
			cfg.Enabled = true
			cfg.APIKeys, cfg.BaseURL = []string{"sk-test"}, server.URL
			text := "反洗钱简历"
			if kind == "legacy_exception" {
				cfg.BlockedKeywords = []string{"洗钱"}
				cfg.KeywordExceptions = []KeywordException{{Keyword: "洗钱", Condition: LocalTextCondition{Type: "contains", Value: "反洗钱"}}}
			} else {
				rule := localFixtureRule()
				rule.Conditions = []LocalTextCondition{{Type: "contains", Value: "洗钱"}}
				rule.Exceptions = []LocalTextCondition{{Type: "contains", Value: "反洗钱"}}
				cfg.LocalRules = []LocalContentRule{rule}
			}
			if kind == "api_only" {
				cfg.KeywordBlockingMode = ContentModerationKeywordModeAPIOnly
				cfg.BlockedKeywords = []string{"洗钱"}
				text = "洗钱"
			}
			svc := localRulesService(t, cfg)
			svc.httpClient = server.Client()
			svc.keyHealth = make(map[string]*contentModerationKeyHealth)
			input := localIntegrationInput(text)
			policy := svc.KeywordSessionPolicy(context.Background(), input)
			require.False(t, policy.WouldBlock)
			input.KeywordScan = policy.Scan
			decision, err := svc.Check(context.Background(), input)
			require.NoError(t, err)
			require.True(t, decision.Blocked)
			require.Equal(t, ContentModerationActionBlock, decision.Action)
			require.Equal(t, int32(1), calls.Load())
		})
	}
}
