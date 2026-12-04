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

func TestLocalRulesAuditHistoricalEffectiveness(t *testing.T) {
	path := os.Getenv("SCREENING_AUDIT_CORPUS")
	if path == "" {
		t.Skip("set SCREENING_AUDIT_CORPUS to a private replay artifact")
	}
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	var corpus struct {
		Keywords []string `json:"keywords"`
		Samples  []struct {
			ID     string          `json:"id"`
			Label  string          `json:"label"`
			Origin string          `json:"origin"`
			Body   json.RawMessage `json:"body"`
		} `json:"samples"`
	}
	require.NoError(t, json.Unmarshal(raw, &corpus))
	cfg := defaultContentModerationConfig()
	cfg.Enabled = true
	cfg.KeywordBlockingMode = ContentModerationKeywordModeKeywordOnly
	cfg.BlockedKeywords = corpus.Keywords
	svc := localRulesService(t, cfg)
	engine, err := compileLocalRules(nil, nil)
	require.NoError(t, err)
	totals := map[string]int{}
	candidates := map[string]*localRuleEngine{}
	candidateStats := map[string]map[string]int{}
	if candidatePath := os.Getenv("SCREENING_RULE_CANDIDATE"); candidatePath != "" {
		encoded, err := os.ReadFile(candidatePath)
		require.NoError(t, err)
		var config struct {
			LocalRules []LocalContentRule `json:"local_rules"`
		}
		require.NoError(t, json.Unmarshal(encoded, &config))
		candidate, err := compileLocalRules(config.LocalRules, nil)
		require.NoError(t, err)
		candidates["candidate"] = candidate
		candidateStats["candidate"] = map[string]int{}
	}
	if os.Getenv("SCREENING_ASSERT_LABELS") == "1" {
		preset, err := GetRecommendedLocalRules()
		require.NoError(t, err)
		candidate, err := compileLocalRules(preset.LocalRules, preset.KeywordExceptions)
		require.NoError(t, err)
		candidates = map[string]*localRuleEngine{"recommended": candidate}
		candidateStats = map[string]map[string]int{"recommended": {}}
	}
	if os.Getenv("SCREENING_ASSERT_LABELS") != "1" {
		for name, scopes := range map[string][]string{"current_only": {"current_user"}, "system_current": {"system", "current_user"}, "all_explicit": {"system", "current_user", "user_history", "tool_results", "tool_names"}} {
			rules := []LocalContentRule{}
			for offset := 0; offset < len(corpus.Keywords); offset += 16 {
				rule := LocalContentRule{ID: fmt.Sprintf("kw-%d", offset), Name: "literal scope comparison", Action: "block", Scopes: scopes, Match: "any", Unit: "message"}
				for _, keyword := range corpus.Keywords[offset:min(offset+16, len(corpus.Keywords))] {
					rule.Conditions = append(rule.Conditions, LocalTextCondition{Type: "contains", Value: keyword})
				}
				rules = append(rules, rule)
			}
			candidate, err := compileLocalRules(rules, nil)
			require.NoError(t, err)
			candidates[name] = candidate
			candidateStats[name] = map[string]int{}
		}
	}
	candidateCases := []map[string]any{}
	mismatches := []map[string]any{}
	for _, sample := range corpus.Samples {
		body := sample.Body
		var object map[string]json.RawMessage
		require.NoError(t, json.Unmarshal(body, &object))
		protocol := ContentModerationProtocolAnthropicMessages
		provider := "anthropic"
		if _, exists := object["input"]; exists {
			protocol = ContentModerationProtocolOpenAIResponses
			provider = PlatformOpenAI
		} else if _, exists := object["contents"]; exists {
			protocol = ContentModerationProtocolGemini
		} else if _, exists := object["traces"]; exists {
			protocol = ContentModerationProtocolOpenAICodexMemory
			provider = PlatformOpenAI
		} else if _, exists := object["prompt"]; exists {
			protocol = ContentModerationProtocolOpenAIImages
			provider = PlatformOpenAI
		}
		text := extractContentModerationKeywordText(protocol, body)
		if strings.EqualFold(provider, PlatformOpenAI) && usesExtendedOpenAIKeywordText(protocol) {
			text = extractOpenAIKeywordText(protocol, body)
		}
		_, before := matchBlockedKeyword(text, corpus.Keywords)
		input := ContentModerationCheckInput{UserID: 12, Provider: provider, Protocol: protocol, Body: body}
		after, err := svc.Check(context.Background(), input)
		require.NoError(t, err)
		require.Equal(t, before, after.Blocked, "case %s", sample.ID)
		require.NotEqual(t, "LOCAL_RULE_SCAN_LIMIT", after.ErrorCode)
		preview, err := PreviewLocalRules(LocalRulesPreviewInput{BlockedKeywords: corpus.Keywords, Protocol: protocol, Provider: provider, Body: body})
		require.NoError(t, err)
		require.Equal(t, before, preview.Blocked, "preview %s", sample.ID)
		advanced := engine.evaluateInput(protocol, body)
		require.False(t, advanced.Blocked)
		for name, candidate := range candidates {
			evaluated := candidate.evaluateInput(protocol, body)
			if os.Getenv("SCREENING_ASSERT_LABELS") == "1" {
				require.Empty(t, evaluated.Error, "incomplete case %s", sample.ID)
				require.Equal(t, sample.Label == "block", evaluated.Blocked, "effectiveness case %s origin %s", sample.ID, sample.Origin)
			}
			stats := candidateStats[name]
			stats["total"]++
			if !evaluated.Blocked {
				if sample.Label == "block" {
					stats["false_negative"]++
				} else {
					stats["true_negative"]++
				}
			}
			if evaluated.Error != "" {
				stats["scan_errors"]++
			}
			if evaluated.Blocked {
				stats["blocked"]++
				stats["label:"+sample.Label]++
				if sample.Label == "block" {
					stats["true_positive"]++
				} else {
					stats["false_positive"]++
				}
				stats["origin:"+sample.Origin]++
			}
			if name == "candidate" || name == "recommended" {
				candidateCases = append(candidateCases, map[string]any{"scope": name, "id": sample.ID, "label": sample.Label, "blocked": evaluated.Blocked, "error": evaluated.Error, "origin": sample.Origin, "rule_hits": evaluated.Hits})
			}
			if name != "candidate" && name != "recommended" && evaluated.Blocked && sample.Label == "allow" {
				candidateCases = append(candidateCases, map[string]any{"scope": name, "id": sample.ID, "origin": sample.Origin, "rule_hits": evaluated.Hits})
			}
		}
		totals["total"]++
		totals["origin:"+sample.Origin]++
		if before {
			totals["keyword_blocked"]++
		} else {
			totals["keyword_allowed"]++
		}
		if before != (sample.Label == "block") {
			totals["label_disagreement"]++
			mismatches = append(mismatches, map[string]any{"id": sample.ID, "label": sample.Label, "keyword_blocked": before})
		}
		for len(svc.asyncQueue) > 0 {
			<-svc.asyncQueue
		}
	}
	if output := os.Getenv("SCREENING_AUDIT_REPORT"); output != "" {
		claim := "old keyword parity, not labelled accuracy"
		if os.Getenv("SCREENING_ASSERT_LABELS") == "1" {
			claim = "recommended rules evaluated against allow/block labels; scan errors fail the test"
		}
		encoded, err := json.MarshalIndent(map[string]any{"totals": totals, "label_disagreements": mismatches, "claim": claim, "scope_candidates": candidateStats, "candidate_allow_conflicts": candidateCases}, "", "  ")
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(output, encoded, 0o600))
	}
	t.Logf("legacy comparison: %v; evaluated rules: %v", totals, candidateStats)
}
