package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLocalRulesIntegrationAuditMCPToolOutputIsScreened(t *testing.T) {
	cfg := defaultContentModerationConfig()
	cfg.Enabled = true
	cfg.KeywordBlockingMode = ContentModerationKeywordModeKeywordOnly
	rule := localFixtureRule()
	rule.Scopes, rule.Match, rule.Unit = []string{"tool_results"}, "any", "message"
	rule.Conditions = []LocalTextCondition{{Type: "contains", Value: "blocked phrase"}}
	cfg.LocalRules = []LocalContentRule{rule}
	for _, kind := range []string{"function_call_output", "custom_tool_call_output", "mcp_tool_call_output", "tool_search_output"} {
		t.Run(kind, func(t *testing.T) {
			svc := localRulesService(t, cfg)
			input := ContentModerationCheckInput{UserID: 12, Provider: PlatformOpenAI, Protocol: ContentModerationProtocolOpenAIResponses,
				Body: []byte(`{"input":[{"role":"user","content":"summarize"},{"type":"` + kind + `","call_id":"call_1","output":"blocked phrase"}]}`)}
			policy := svc.KeywordSessionPolicy(context.Background(), input)
			require.True(t, policy.WouldBlock, "a supported tool-output type must be scanned in explicit tool_results scope")
			input.KeywordScan = policy.Scan
			decision, err := svc.Check(context.Background(), input)
			require.NoError(t, err)
			require.True(t, decision.Blocked)
		})
	}
}

func TestLocalRulesIntegrationAuditSupportedToolNameCarriersAreScreened(t *testing.T) {
	cfg := defaultContentModerationConfig()
	cfg.Enabled = true
	cfg.KeywordBlockingMode = ContentModerationKeywordModeKeywordOnly
	rule := localFixtureRule()
	rule.Scopes, rule.Match, rule.Unit = []string{"tool_names"}, "any", "message"
	rule.Conditions = []LocalTextCondition{{Type: "contains", Value: "blocked_tool"}}
	cfg.LocalRules = []LocalContentRule{rule}
	cases := map[string]string{
		"responses lite tools": `{"input":[{"type":"additional_tools","tools":[{"type":"namespace","name":"files","tools":[{"type":"function","name":"blocked_tool","parameters":{}}]}]},{"role":"user","content":"hello"}]}`,
		"tool call alias":      `{"input":[{"type":"tool_call","name":"blocked_tool","arguments":"{}"},{"role":"user","content":"hello"}]}`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			svc := localRulesService(t, cfg)
			input := ContentModerationCheckInput{UserID: 12, Provider: PlatformOpenAI, Protocol: ContentModerationProtocolOpenAIResponses, Body: []byte(body)}
			decision, err := svc.Check(context.Background(), input)
			require.NoError(t, err)
			require.True(t, decision.Blocked, "explicit tool_names rules must cover tool carriers accepted by this gateway")
		})
	}
}

func TestLocalRulesIntegrationAuditEngineSwitchKeepsGlobalRules(t *testing.T) {
	cfg := defaultContentModerationConfig()
	cfg.Enabled = true
	cfg.KeywordBlockingMode = ContentModerationKeywordModeKeywordOnly
	cfg.LocalRules = []LocalContentRule{localFixtureRule()}
	cfg.KeywordExceptions = []KeywordException{{Keyword: "洗钱", Condition: LocalTextCondition{Type: "contains", Value: "反洗钱"}}}
	cfg.BlockedKeywords = []string{"洗钱"}
	svc := localRulesService(t, cfg)
	for _, engine := range []string{ContentModerationEngineTypeSafe, ContentModerationEngineOpenAI} {
		view, err := svc.UpdateConfig(context.Background(), UpdateContentModerationConfigInput{Engine: &engine})
		require.NoError(t, err)
		require.Equal(t, cfg.LocalRules, view.LocalRules)
		require.Equal(t, cfg.KeywordExceptions, view.KeywordExceptions)
		decision, err := svc.Check(context.Background(), localIntegrationInput("生成露骨小说"))
		require.NoError(t, err)
		require.True(t, decision.Blocked)
		decision, err = svc.Check(context.Background(), localIntegrationInput("反洗钱简历"))
		require.NoError(t, err)
		require.True(t, decision.Allowed)
	}
}

func TestLocalRulesIntegrationAuditObserveReplacementCannotReuseOldVersion(t *testing.T) {
	cfg := defaultContentModerationConfig()
	cfg.Enabled = true
	cfg.KeywordBlockingMode = ContentModerationKeywordModeKeywordOnly
	cfg.LocalRules = []LocalContentRule{localFixtureRule()}
	svc := localRulesService(t, cfg)
	input := localIntegrationInput("生成露骨小说")
	blocked := svc.KeywordSessionPolicy(context.Background(), input)
	require.True(t, blocked.WouldBlock)
	rules := cloneLocalRules(cfg.LocalRules)
	rules[0].Action = "observe"
	_, err := svc.UpdateConfig(context.Background(), UpdateContentModerationConfigInput{LocalRules: &rules})
	require.NoError(t, err)
	observed := svc.KeywordSessionPolicy(context.Background(), input)
	require.NotEqual(t, blocked.Version, observed.Version, "Redis session keys include this version")
	require.False(t, observed.WouldBlock)
	input.KeywordScan = blocked.Scan
	decision, err := svc.Check(context.Background(), input)
	require.NoError(t, err)
	require.True(t, decision.Allowed)
	for len(svc.asyncQueue) > 0 {
		task := <-svc.asyncQueue
		if task.log != nil && task.log.EngineMeta != nil && task.log.EngineMeta.Engine == "local_rules" {
			require.False(t, task.log.Flagged, "observation rows must not enter the repository's flagged penalty count")
			require.False(t, task.applySideEffects)
			require.False(t, task.recordHash)
		}
	}
}

func TestLocalRulesIntegrationAuditExceptionDoesNotBypassExistingHash(t *testing.T) {
	cfg := defaultContentModerationConfig()
	cfg.Enabled, cfg.PreHashCheckEnabled = true, true
	cfg.LocalRules = []LocalContentRule{{ID: "money", Name: "money", Action: "block", Scopes: []string{"current_user"}, Match: "any", Unit: "message", Conditions: []LocalTextCondition{{Type: "contains", Value: "洗钱"}}, Exceptions: []LocalTextCondition{{Type: "contains", Value: "反洗钱"}}}}
	svc := localRulesService(t, cfg)
	cache := &contentModerationTestHashCache{hasResultUsed: true, hasResult: true}
	svc.hashCache = cache
	input := localIntegrationInput("反洗钱简历")
	policy := svc.KeywordSessionPolicy(context.Background(), input)
	require.False(t, policy.WouldBlock)
	input.KeywordScan = policy.Scan
	decision, err := svc.Check(context.Background(), input)
	require.NoError(t, err)
	require.True(t, decision.Blocked)
	require.Equal(t, ContentModerationActionHashBlock, decision.Action)
	require.Len(t, cache.snapshotChecked(), 1)
}
