package service

import (
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/require"
)

// Frozen pre-optimization native span enumeration, kept as a differential oracle.
func fixedLiteralFrozenNativeSpans(c localCondition, text string, budgets ...*int) ([]localSpan, error) {
	remaining := maxLocalRuleScanBytes
	if len(budgets) > 0 && budgets[0] != nil {
		remaining = *budgets[0]
		defer func() { *budgets[0] = remaining }()
	}
	if c.definition.Type == "exact" {
		loc := c.regex.FindStringIndex(text)
		if loc == nil || loc[0] != 0 || loc[1] != len(text) {
			return nil, nil
		}
		return []localSpan{{0, len(text)}}, nil
	}
	if c.definition.Type == "contains" || c.definition.Type == "word" {
		matches := []localSpan{}
		attempts := 0
		for offset := 0; offset < len(text); {
			location := c.regex.FindStringIndex(text[offset:])
			if location == nil {
				break
			}
			attempts++
			if attempts > maxLocalRuleMatches {
				return matches, localSpanIncomplete(fmt.Errorf("单个条件的候选命中超过%d处", maxLocalRuleMatches), offset+location[0], nil)
			}
			span := localSpan{offset + location[0], offset + location[1]}
			valid := true
			if c.definition.Type == "word" {
				left, _ := utf8.DecodeLastRuneInString(text[:span.start])
				right, _ := utf8.DecodeRuneInString(text[span.end:])
				valid = (span.start == 0 || !localWordRune(left)) && (span.end == len(text) || !localWordRune(right))
			}
			if valid {
				matches = append(matches, span)
				if len(matches) > maxLocalRuleMatches {
					return nil, fmt.Errorf("单个条件的命中超过%d处", maxLocalRuleMatches)
				}
			}
			_, size := utf8.DecodeRuneInString(text[span.start:])
			offset = span.start + size
		}
		return matches, nil
	}
	matches := c.regex.FindAllStringIndex(text, maxLocalRuleMatches+1)
	var inspectionError error
	if len(matches) > maxLocalRuleMatches {
		inspectionError = localSpanIncomplete(fmt.Errorf("单个条件的命中超过%d处", maxLocalRuleMatches), matches[maxLocalRuleMatches][0], nil)
		matches = matches[:maxLocalRuleMatches]
	}
	// Keep every complete non-overlapping proof before attempting the optional
	// overlap expansion. An early expansion failure must not erase a later
	// seed (the earlier seed may be exempted or outside an ALL window).
	out := make([]localSpan, 0, len(matches))
	seen := make(map[int]bool, len(matches))
	for _, match := range matches {
		if match[0] != match[1] {
			out = append(out, localSpan{match[0], match[1]})
			seen[match[0]] = true
		}
	}
	if c.absoluteStart {
		// No later starting position can match. Preserve the regex's default
		// branch/greediness semantics; do not switch to Longest matching.
		return sortLocalSpans(out), inspectionError
	}
	// Search skips impossible start positions while consuming their real
	// previous rune. Each cached candidate is reused until reached, so gaps
	// between seeds are not searched repeatedly. The original complete seeds
	// and any seed-count error remain independent of expansion.
	if c.overlapSearch == nil {
		return sortLocalSpans(out), localSpanIncomplete(fmt.Errorf("正则重叠检查器不可用"), 0, inspectionError)
	}
	probeNext := 0
	pending := localSpan{}
	pendingValid := false
	gapBudget, gapHighWater := len(text), 0
	for _, match := range matches {
		if match[0] == match[1] {
			continue
		}
		scanEnd := match[1]
		_, size := utf8.DecodeRuneInString(text[match[0]:])
		for start := max(match[0]+size, probeNext); start < scanEnd; {
			if !pendingValid || pending.start < start {
				_, previousSize := utf8.DecodeLastRuneInString(text[:start])
				previous := start - previousSize
				// Reserve the same bounded width as the old probe at this
				// position before executing native RE2 work. Cached candidates
				// never reserve or execute the same search twice.
				cost := min(len(text)-previous, c.overlapMaxBytes+utf8.UTFMax)
				if cost > remaining {
					return sortLocalSpans(out), localSpanIncomplete(fmt.Errorf("正则重叠检查超过本次处理预算"), start, inspectionError)
				}
				remaining -= cost
				found := c.overlapSearch.FindStringIndex(text[previous:])
				gapEnd := len(text)
				if found != nil {
					gapEnd = previous + found[0]
				}
				// Unlike an anchored probe, search can cross an unmatched gap.
				// Monotonic frontiers and pending reuse make these gap ranges
				// disjoint. Meter their finite extra work separately rather
				// than take capacity away from the original overlap allowance.
				gapCost := max(0, gapEnd-max(previous, gapHighWater))
				if gapCost > gapBudget {
					return sortLocalSpans(out), localSpanIncomplete(fmt.Errorf("正则重叠间隙检查超过来源处理预算"), start, inspectionError)
				}
				gapBudget -= gapCost
				gapHighWater = max(gapHighWater, gapEnd)
				// No match after this monotonic frontier can add an overlap to any
				// later seed. Keep an existing overflow error rather than clear it.
				if found == nil {
					return sortLocalSpans(out), inspectionError
				}
				prefix := previous + found[0]
				_, prefixSize := utf8.DecodeRuneInString(text[prefix:])
				pending = localSpan{prefix + prefixSize, previous + found[1]}
				pendingValid = true
			}
			if pending.start >= scanEnd {
				probeNext = max(probeNext, pending.start)
				break
			}
			if pending.end > pending.start {
				if !seen[pending.start] {
					if len(out) >= maxLocalRuleMatches {
						return sortLocalSpans(out), localSpanIncomplete(fmt.Errorf("正则重叠命中超过%d处", maxLocalRuleMatches), pending.start, inspectionError)
					}
					out = append(out, pending)
					seen[pending.start] = true
				}
				scanEnd = max(scanEnd, pending.end)
			}
			_, width := utf8.DecodeRuneInString(text[pending.start:])
			start = pending.start + width
			probeNext = max(probeNext, start)
			pendingValid = false
		}
	}

	return sortLocalSpans(out), inspectionError
}

func fixedLiteralError(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func assertFixedLiteralNativeSpanEquality(t *testing.T, c localCondition, text string, budget int) {
	t.Helper()
	var expected, actual []localSpan
	var oldErr, newErr error
	oldBudget, newBudget := budget, budget
	if budget < 0 {
		expected, oldErr = fixedLiteralFrozenNativeSpans(c, text)
		actual, newErr = c.spans(text)
	} else {
		expected, oldErr = fixedLiteralFrozenNativeSpans(c, text, &oldBudget)
		actual, newErr = c.spans(text, &newBudget)
	}
	label := fmt.Sprintf("pattern=%s, text=%q, budget=%d", c.regex.String(), text, budget)
	require.Equal(t, expected, actual, label)
	require.Equal(t, fixedLiteralError(oldErr), fixedLiteralError(newErr), label)
	require.Equal(t, oldBudget, newBudget, label)
	oldFrontier, newFrontier := -1, -1
	if partial, ok := oldErr.(*localSpanInspectionError); ok {
		oldFrontier = partial.completeBefore
	}
	if partial, ok := newErr.(*localSpanInspectionError); ok {
		newFrontier = partial.completeBefore
	}
	require.Equal(t, oldFrontier, newFrontier, label)
}

func TestLocalRulesFixedLiteralMatchesFrozenNativeSpans(t *testing.T) {
	patterns := []string{`AAA`, `A{3}`, `(?:AA)(A)`, `(?:A{2}){2}`, `(SAFE){2} LEGACY_RISK`, `A\.B`, `\Q[A](B)+\E`, `甲{2}`, `éé`, `\x{FFFD}X`, `K`, `S`, `Σ`, `(?i:AA)A`, `A(?-i:AA)`, `\AAAA`, `AAA\z`, `\bAAA\b`, `A+`, `A{2,4}`, `AAA|BBB`, `A?AA`, `A.*A`, `(?m)^AAA$`, `(?s:A.A)`, `A\nA`, `AA`, `(?:A){0}AAA`, `(?i:A)(?-i:A)A`, `1{3}A`, `[Aa]{3}`}
	texts := []string{"", "AAA", "AAAAA", "AAAAAA", "aAaAa", "BAAAAAB", "AAA\nAAA", "甲AAA", "éAAA\néAAA", "甲甲甲\n甲甲", "ééé", "A.B", "[A](B)+", "SAFE SAFESAFE LEGACY_RISK", "SAFESAFE LEGACY_RISK", "ſAFEſAFE LEGACY_RISK", "KkK", "Ssſ", "Σσς", "AAABBB", "111A", string([]byte{0xff, 'X'}), "AAA" + string([]byte{0xfe}) + "AAA"}
	frontier := []string{""}
	for depth := 0; depth < 3; depth++ {
		next := []string{}
		for _, p := range frontier {
			for _, part := range []string{"A", "a", "B", "\n", "é"} {
				next = append(next, p+part)
			}
		}
		texts = append(texts, next...)
		frontier = next
	}
	checks, fast := 0, 0
	for _, pattern := range patterns {
		for _, sensitive := range []bool{false, true} {
			c, err := compileLocalCondition(LocalTextCondition{Type: "regex", Value: pattern, CaseSensitive: sensitive})
			require.NoError(t, err)
			for _, text := range texts {
				if _, ok := c.fixedLiteralView(text); ok {
					fast++
				}
				for _, budget := range []int{-1, 0, 4, 8, 16, 64, 256} {
					assertFixedLiteralNativeSpanEquality(t, c, text, budget)
					checks++
				}
			}
		}
	}
	require.Greater(t, fast, 100)
	t.Logf("FROZEN_NATIVE_SPAN_DIFFERENTIALS=%d FAST_ELIGIBLE_TEXTS=%d", checks, fast)
}

func TestLocalRulesFixedLiteralOverlapHelperNativeCoordinates(t *testing.T) {
	checks := 0
	for _, pattern := range []string{`AAA`, `AA`, `甲甲`, `éé`, `A\nA`, `\.`} {
		for _, sensitive := range []bool{false, true} {
			c, err := compileLocalCondition(LocalTextCondition{Type: "regex", Value: pattern, CaseSensitive: sensitive})
			require.NoError(t, err)
			for _, text := range []string{"", "AAA", "AAAAA", "aAaAa", "甲AAA", "甲甲甲", "ééé", "\nAAA", "甲\nAAA", "A\nA\nA", "...", "é.\n."} {
				view, ok := c.fixedLiteralView(text)
				if !ok {
					continue
				}
				for from := 0; from <= len(text); {
					require.Equal(t, c.overlapSearch.FindStringIndex(text[from:]), localFixedLiteralOverlapIndex(view, c.fixedLiteral, from), "pattern=%s text=%q from=%d", c.regex.String(), text, from)
					checks++
					if from == len(text) {
						break
					}
					_, width := utf8.DecodeRuneInString(text[from:])
					from += width
				}
			}
		}
	}
	t.Logf("OVERLAP_COORDINATE_NATIVE_COMPARISONS=%d", checks)
}

func TestLocalRulesFixedLiteralSeedAndBudgetFrontiers(t *testing.T) {
	cases := []struct{ pattern, text string }{
		{`X`, strings.Repeat("X", 4096)}, {`X`, strings.Repeat("X", 4097)},
		{`AA`, strings.Repeat("A", 8192)}, {`AA`, strings.Repeat("A", 8194)},
		{`AAA`, `AAAAA Z AAA`}, {`AAA`, `AAAAAA\nAAA`},
		{`甲甲`, `甲甲甲-----甲甲`}, {`(?:A{2}){2}`, strings.Repeat("A", 24) + " Z AAAA"},
	}
	checks := 0
	for _, fixture := range cases {
		for _, sensitive := range []bool{false, true} {
			c, err := compileLocalCondition(LocalTextCondition{Type: "regex", Value: fixture.pattern, CaseSensitive: sensitive})
			require.NoError(t, err)
			for _, budget := range []int{-1, 0, 4, 16, 256, 2 * 1024 * 1024, maxLocalRuleScanBytes} {
				assertFixedLiteralNativeSpanEquality(t, c, fixture.text, budget)
				checks++
			}
		}
	}
	t.Logf("SEED_OVERFLOW_AND_BUDGET_COMPARISONS=%d", checks)
}

// Official complete includes Unicode with no case variants; real folds still fall back.
func TestLocalRulesFixedLiteralUnicodeInvalidAndMixedFlagsFallback(t *testing.T) {
	cases := []struct {
		pattern, text       string
		caseSensitive, fast bool
	}{
		{`SAFE`, `ſAFE`, false, false}, {`K`, `K`, false, false}, {`Σ`, `σ`, false, false},
		{`甲{2}`, `甲甲甲`, false, true}, {`甲{2}`, `甲甲甲`, true, true},
		{`(?i:AA)A`, `AaA`, true, false}, {`A(?-i:AA)`, `AAA`, false, false},
		{`\x{FFFD}X`, string([]byte{0xff, 'X'}), true, false},
		{`AAA`, "AAA" + string([]byte{0xfe}), true, false},
		{`A+`, `AAA`, false, false}, {`A{2,4}`, `AAA`, false, false},
		{`AAA|BBB`, `AAA`, false, false}, {`\bAAA`, `AAA`, true, false},
	}
	for _, fixture := range cases {
		c, err := compileLocalCondition(LocalTextCondition{Type: "regex", Value: fixture.pattern, CaseSensitive: fixture.caseSensitive})
		require.NoError(t, err)
		_, fast := c.fixedLiteralView(fixture.text)
		require.Equal(t, fixture.fast, fast, fixture.pattern)
		for _, budget := range []int{-1, 0, 8, 256} {
			assertFixedLiteralNativeSpanEquality(t, c, fixture.text, budget)
		}
	}
}

func TestLocalRulesFixedLiteralHotPathVariants(t *testing.T) {
	for _, sensitive := range []bool{false, true} {
		for _, parts := range []int{5, 8} {
			for _, variant := range []struct {
				name, suffix string
				exempt       bool
			}{
				{"necessary-absent", " LEGACY_RISK", false},
				{"necessary-present-wrong-position", " SAFE LEGACY_RISK", false},
				{"real-complete-exception", "SAFE LEGACY_RISK", true},
			} {
				pattern := strings.Repeat("A{1000}", parts) + "SAFE LEGACY_RISK"
				text := strings.Repeat("A", 300*1024) + variant.suffix
				exceptions := []KeywordException{{Keyword: "LEGACY_RISK", Condition: LocalTextCondition{Type: "regex", Value: pattern, CaseSensitive: sensitive}}}
				engine, err := compileLocalRules(nil, exceptions)
				require.NoError(t, err)
				engine.prepareLegacy([]string{"LEGACY_RISK"})
				_, fast := engine.exceptions[0].condition.fixedLiteralView(text)
				require.True(t, fast)
				started := time.Now()
				keyword, hits, err := engine.legacy(text, []string{"LEGACY_RISK"})
				legacyTime := time.Since(started)
				require.NoError(t, err)
				require.Equal(t, !variant.exempt, keyword != "")
				require.NotEmpty(t, hits)
				for _, hit := range hits {
					require.Equal(t, variant.exempt, hit.Exempted)
				}
				require.Less(t, legacyTime, 2*time.Second)
				started = time.Now()
				preview, err := PreviewLocalRules(LocalRulesPreviewInput{Text: &text, BlockedKeywords: []string{"LEGACY_RISK"}, KeywordExceptions: exceptions})
				previewTime := time.Since(started)
				require.NoError(t, err)
				require.Equal(t, !variant.exempt, preview.Blocked)
				require.Less(t, previewTime, 2*time.Second)
				t.Logf("FIXED_LITERAL parts=%d sensitive=%v variant=%s legacy=%s preview=%s", parts, sensitive, variant.name, legacyTime, previewTime)
			}
		}
	}
}
