package service

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLocalRulesFixedLiteralAnchorsMatchNativeAssertions(t *testing.T) {
	patterns := []string{`\ARISK\z`, `^RISK$`, `\A(?:RI)(SK)\z`, `\A(?:RI){2}SK\z`, `\A123\z`, `^123$`, `\A中文\z`, `^中文$`, `\A😀😀\z`, `(?m)^RISK$`, `\ARISK$`, `^RISK\z`, `\ARISK(?:)\z`, `\bRISK\b`, `\BRISK\B`, `\A(?:A{3})\z`, `\A(?i:K)\z`, `(?-i:\AABC\z)`}
	texts := []string{"", "RISK", "xRISK", "RISKx", "xRISKx", "RISK\n", "\nRISK", "\nRISK\n", "a\nRISK\nb", "RIRISK", "xRIRISKx", "123", "x123", "123x", "中文", "前中文", "中文后", "😀😀", "x😀😀", "AAA", "xAAA", "K", "K", "xK", "ABC", "xABC"}
	checks := 0
	for _, pattern := range patterns {
		for _, sensitive := range []bool{false, true} {
			c, err := compileLocalCondition(LocalTextCondition{Type: "regex", Value: pattern, CaseSensitive: sensitive})
			require.NoError(t, err)
			for _, text := range texts {
				for _, budget := range []int{-1, 0, 4, 16, 128} {
					t.Run(fmt.Sprintf("%s/%v/%q/%d", pattern, sensitive, text, budget), func(t *testing.T) { assertFixedLiteralNativeSpanEquality(t, c, text, budget) })
					checks++
				}
			}
		}
	}
	t.Logf("ANCHORED_NATIVE_SPAN_BUDGET_COMPARISONS=%d", checks)
}

func TestLocalRulesFixedLiteralAnchorsKeepCheckPreviewAndSession(t *testing.T) {
	fixtures := []struct{ pattern, keyword, text string }{
		{`\ALEGACY_RISK\z`, "LEGACY_RISK", "prefix LEGACY_RISK suffix"},
		{`^LEGACY_RISK$`, "LEGACY_RISK", "prefix LEGACY_RISK"},
		{`\A(?:LEGACY_)(RISK)\z`, "LEGACY_RISK", "LEGACY_RISK suffix"},
		{`\A(?:RI){2}SK\z`, "RIRISK", "prefix RIRISK suffix"},
		{`\A123\z`, "123", "prefix 123 suffix"},
		{`^123$`, "123", "123 suffix"},
		{`\A中文\z`, "中文", "前中文后"},
		{`^中文$`, "中文", "前中文"},
		{`\ALEGACY_RISK\z`, "LEGACY_RISK", "LEGACY_RISK"},
		{`\A中文\z`, "中文", "中文"},
	}
	for _, fixture := range fixtures {
		for _, sensitive := range []bool{false, true} {
			for _, protection := range []bool{false, true} {
				for _, failure := range []string{"allow", "block"} {
					for _, mode := range []string{"positive", "match-all", "local-exception", "legacy-exception"} {
						t.Run(fmt.Sprintf("%s/%v/%v/%s/%s/%s", fixture.pattern, sensitive, protection, failure, mode, fixture.text), func(t *testing.T) {
							condition := LocalTextCondition{Type: "regex", Value: fixture.pattern, CaseSensitive: sensitive}
							compiled, err := compileLocalCondition(condition)
							require.NoError(t, err)
							matched := compiled.regex.MatchString(fixture.text)
							expectedBlock := matched
							cfg := defaultContentModerationConfig()
							cfg.Enabled = true
							cfg.Mode = ContentModerationModePreBlock
							cfg.KeywordBlockingMode = ContentModerationKeywordModeKeywordOnly
							cfg.Protection.Enabled = protection
							cfg.Protection.DecodeBase64 = false
							cfg.Protection.FailurePolicy = failure
							rule := LocalContentRule{ID: "anchor-regression", Name: "anchor-regression", Action: "block", Scopes: []string{"current_user"}, Match: "any", Unit: "message", WindowChars: 0, Conditions: []LocalTextCondition{condition}}
							switch mode {
							case "positive":
								cfg.LocalRules = []LocalContentRule{rule}
							case "match-all":
								rule.Match = "all"
								rule.Conditions = append(rule.Conditions, LocalTextCondition{Type: "contains", Value: fixture.keyword, CaseSensitive: true})
								cfg.LocalRules = []LocalContentRule{rule}
							case "local-exception":
								expectedBlock = !matched
								rule.Conditions = []LocalTextCondition{{Type: "contains", Value: fixture.keyword, CaseSensitive: true}}
								rule.Exceptions = []LocalTextCondition{condition}
								cfg.LocalRules = []LocalContentRule{rule}
							case "legacy-exception":
								expectedBlock = !matched
								cfg.BlockedKeywords = []string{fixture.keyword}
								cfg.KeywordExceptions = []KeywordException{{Keyword: fixture.keyword, Condition: condition}}
							}
							svc := localRulesService(t, cfg)
							input := localIntegrationInput(fixture.text)
							session := svc.KeywordSessionPolicy(context.Background(), input)
							assert.Equal(t, expectedBlock, session.WouldBlock, "session must preserve native assertion result")
							for _, cached := range []bool{false, true} {
								if cached {
									input.KeywordScan = session.Scan
								}
								decision, err := svc.Check(context.Background(), input)
								require.NoError(t, err)
								assert.Equal(t, expectedBlock, decision.Blocked, "Check native assertions")
								assert.Equal(t, !expectedBlock, decision.Allowed)
								assert.Equal(t, expectedBlock, decision.Flagged, "no false guilt or lost real risk")
							}
							preview, err := PreviewLocalRules(LocalRulesPreviewInput{Text: &fixture.text, BlockedKeywords: cfg.BlockedKeywords, KeywordExceptions: cfg.KeywordExceptions, LocalRules: cfg.LocalRules})
							require.NoError(t, err)
							assert.Equal(t, expectedBlock, preview.Blocked, "Preview native assertions")
							require.Empty(t, preview.Error)
						})
					}
				}
			}
		}
	}
}
