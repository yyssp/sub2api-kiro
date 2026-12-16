package service

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"regexp/syntax"
	"slices"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

const maxLocalRuleMatches = 4096
const maxLocalRuleHits = 128
const maxLocalRuleScanBytes = 256 * 1024 * 1024
const minLocalRuleScanBytes = 16 * 1024 * 1024

var localRuleIDPattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

type LocalTextCondition struct {
	Type          string `json:"type"`
	Value         string `json:"value"`
	CaseSensitive bool   `json:"case_sensitive"`
}
type LocalContentRule struct {
	ID                       string               `json:"id"`
	Name                     string               `json:"name"`
	Action                   string               `json:"action"`
	Scopes                   []string             `json:"scopes"`
	Match                    string               `json:"match"`
	Unit                     string               `json:"unit"`
	WindowChars              int                  `json:"window_chars"`
	Conditions               []LocalTextCondition `json:"conditions"`
	Not                      []LocalTextCondition `json:"not"`
	Exceptions               []LocalTextCondition `json:"exceptions"`
	RequireCurrentUser       []LocalTextCondition `json:"require_current_user,omitempty"`
	LatestUserHistoryOnly    bool                 `json:"latest_user_history_only,omitempty"`
	SourceSHA256             string               `json:"source_sha256,omitempty"`
	RequireCurrentUserSHA256 string               `json:"require_current_user_sha256,omitempty"`
	FingerprintProtocol      string               `json:"fingerprint_protocol,omitempty"`
}

func decodeLocalRuleJSON(data []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return fmt.Errorf("规则JSON只允许一个对象")
	}
	return nil
}
func (c *LocalTextCondition) UnmarshalJSON(data []byte) error {
	type plain LocalTextCondition
	var value plain
	if err := decodeLocalRuleJSON(data, &value); err != nil {
		return err
	}
	*c = LocalTextCondition(value)
	return nil
}
func (r *LocalContentRule) UnmarshalJSON(data []byte) error {
	type plain LocalContentRule
	var value plain
	if err := decodeLocalRuleJSON(data, &value); err != nil {
		return err
	}
	*r = LocalContentRule(value)
	return nil
}

type KeywordException struct {
	Keyword   string             `json:"keyword"`
	Condition LocalTextCondition `json:"condition"`
}

func (e *KeywordException) UnmarshalJSON(data []byte) error {
	type plain KeywordException
	var value plain
	if err := decodeLocalRuleJSON(data, &value); err != nil {
		return err
	}
	*e = KeywordException(value)
	return nil
}

type LocalRuleHit struct {
	RuleID       string `json:"rule_id"`
	Name         string `json:"name"`
	Action       string `json:"action"`
	Source       string `json:"source"`
	MessageIndex int    `json:"message_index"`
	Start        int    `json:"start"`
	End          int    `json:"end"`
	Matched      string `json:"matched"`
	Exempted     bool   `json:"exempted"`
}
type LocalRuleResult struct {
	Blocked     bool           `json:"blocked"`
	Hits        []LocalRuleHit `json:"hits"`
	Truncated   bool           `json:"truncated"`
	Note        string         `json:"note"`
	Error       string         `json:"error,omitempty"`
	ScanLimited bool           `json:"-"`
}
type LocalRulesPreviewInput struct {
	LocalRules        []LocalContentRule `json:"local_rules"`
	KeywordExceptions []KeywordException `json:"keyword_exceptions"`
	BlockedKeywords   []string           `json:"blocked_keywords"`
	Protocol          string             `json:"protocol"`
	Provider          string             `json:"provider"`
	Body              json.RawMessage    `json:"body"`
	Text              *string            `json:"text"`
}
type localCondition struct {
	definition      LocalTextCondition
	regex           *regexp.Regexp
	overlap         *regexp.Regexp
	overlapSearch   *regexp.Regexp
	maxBytes        int
	overlapMaxBytes int
	required        []string
	literalMatcher  *contentModerationKeywordMatcher
	absoluteStart   bool
	program         *syntax.Prog
	reverse         [][]uint32
	initialLiteral  []rune
	initialFold     bool
	fixedLiteral    string
	fixedFoldASCII  bool
}
type compiledLocalRule struct {
	definition                  LocalContentRule
	conditions, not, exceptions []localCondition
	anyRegex                    *regexp.Regexp
	requireCurrentUser          []localCondition
	latestHistoryIndex          int
	requiredMatcher             *contentModerationKeywordMatcher
	fingerprintGateSatisfied    bool
}
type localKeywordException struct {
	keyword   string
	condition localCondition
}
type localRuleEngine struct {
	rules            []compiledLocalRule
	exceptions       []localKeywordException
	legacyConditions map[string]localCondition
	legacyPlain      *contentModerationKeywordMatcher
	legacyAll        *contentModerationKeywordMatcher
	requiredMatchers map[string]*contentModerationKeywordMatcher
}
type localSpan struct{ start, end int }
type localEvent struct {
	localSpan
	group int
}

func compileLocalCondition(c LocalTextCondition) (localCondition, error) {
	if strings.TrimSpace(c.Value) == "" || len(c.Value) > 4096 {
		return localCondition{}, fmt.Errorf("匹配内容须为1至4096字节")
	}
	pattern := c.Value
	switch c.Type {
	case "contains", "word", "exact":
		pattern = regexp.QuoteMeta(pattern)
	case "regex":
	default:
		return localCondition{}, fmt.Errorf("未知匹配方式 %q", c.Type)
	}
	if !c.CaseSensitive {
		pattern = "(?i)" + pattern
	}
	tree, err := syntax.Parse(pattern, syntax.Perl)
	if err != nil {
		return localCondition{}, fmt.Errorf("正则无效: %w", err)
	}
	// Compile simplifies in place and expands bounded repeats. Keep the
	// original compact AST for width/anchor analysis and overlap serialization.
	programTree, err := syntax.Parse(pattern, syntax.Perl)
	if err != nil {
		return localCondition{}, fmt.Errorf("正则无效: %w", err)
	}
	program, err := syntax.Compile(programTree.Simplify())
	if err != nil || len(program.Inst) > 8192 {
		return localCondition{}, fmt.Errorf("正则编译复杂度超过上限")
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return localCondition{}, err
	}
	if localRegexNullable(tree) {
		return localCondition{}, fmt.Errorf("匹配条件不能命中空文本")
	}
	// Later starting positions cannot satisfy an absolute BeginText in any
	// branch. Remove only those impossible paths for the overlap probe; the
	// original regex and its normal branch priority remain unchanged.
	overlapTree, overlapPattern := tree, pattern
	// Printing a Unicode character class can walk the entire rune range.
	// Only serialize if an absolute anchor needs pruning or an open \Q
	// could quote the closing parenthesis of the surrounding group.
	if localRegexHasBeginText(tree) || strings.Contains(pattern, `\Q`) {
		overlapTree = localRegexWithoutBeginText(tree)
		overlapPattern = overlapTree.String()
	}
	overlap, err := regexp.Compile(`\A(?s:.)` + "(?:" + overlapPattern + ")")
	if err != nil {
		return localCondition{}, err
	}
	overlapSearch, err := regexp.Compile(`(?s:.)(?:` + overlapPattern + `)`)
	if err != nil {
		return localCondition{}, err
	}
	required := localRequiredLiterals(tree)
	initialLiteral, initialFold := localRegexInitialLiteral(program)
	// LiteralPrefix complete must also pass the assertion-free fixed AST
	// check. For default (?i), allow only a strictly fixed ASCII AST whose
	// letters are all folded; non-ASCII input will retain native RE2.
	fixedLiteral, completeLiteral := re.LiteralPrefix()
	fixedFoldASCII := false
	if !completeLiteral || !localRegexHasOnlyFixedLiteral(tree) {
		fixedLiteral = ""
		if literal, ok := localFixedASCIIFoldLiteral(tree); ok {
			fixedLiteral, fixedFoldASCII = literal, true
		}
	}
	return localCondition{definition: c, regex: re, overlap: overlap, overlapSearch: overlapSearch, maxBytes: localRegexpMaxBytes(tree), overlapMaxBytes: localRegexpMaxBytes(overlapTree), required: required, literalMatcher: newContentModerationKeywordMatcher(required), absoluteStart: localRegexRequiresBeginText(tree), program: program, reverse: localRegexReverseEdges(program), initialLiteral: initialLiteral, initialFold: initialFold, fixedLiteral: fixedLiteral, fixedFoldASCII: fixedFoldASCII}, nil
}

func localRegexHasBeginText(tree *syntax.Regexp) bool {
	return tree.Op == syntax.OpBeginText || slices.ContainsFunc(tree.Sub, localRegexHasBeginText)
}

func localRegexWithoutBeginText(tree *syntax.Regexp) *syntax.Regexp {
	if tree.Op == syntax.OpBeginText {
		return &syntax.Regexp{Op: syntax.OpNoMatch}
	}
	copy := *tree
	copy.Sub = make([]*syntax.Regexp, len(tree.Sub))
	for i, child := range tree.Sub {
		copy.Sub[i] = localRegexWithoutBeginText(child)
	}
	noMatch := func() *syntax.Regexp { return &syntax.Regexp{Op: syntax.OpNoMatch} }
	switch copy.Op {
	case syntax.OpConcat:
		for _, child := range copy.Sub {
			if child.Op == syntax.OpNoMatch {
				return noMatch()
			}
		}
	case syntax.OpAlternate:
		possible := copy.Sub[:0]
		for _, child := range copy.Sub {
			if child.Op != syntax.OpNoMatch {
				possible = append(possible, child)
			}
		}
		if len(possible) == 0 {
			return noMatch()
		}
		if len(possible) == 1 {
			return possible[0]
		}
		copy.Sub = possible
	case syntax.OpCapture, syntax.OpPlus:
		if copy.Sub[0].Op == syntax.OpNoMatch {
			return noMatch()
		}
	case syntax.OpQuest, syntax.OpStar:
		if copy.Sub[0].Op == syntax.OpNoMatch {
			return &syntax.Regexp{Op: syntax.OpEmptyMatch}
		}
	case syntax.OpRepeat:
		if copy.Sub[0].Op == syntax.OpNoMatch {
			if copy.Min == 0 {
				return &syntax.Regexp{Op: syntax.OpEmptyMatch}
			}
			return noMatch()
		}
	}
	return &copy
}

type localKeywordDecodeState struct {
	incomplete        bool
	stablePrefixBytes int
	decodedRanges     []localSpan
}

// A partial merged view is exclusion context, not a new positive source. In
// particular, skipping one decoded fragment must not join its neighbours into
// a keyword that never occurred in the original or any accepted fragment.
func (s localKeywordDecodeState) acceptsPositive(span localSpan) bool {
	if !s.incomplete {
		return true
	}
	if span.start >= 0 && span.end <= s.stablePrefixBytes {
		return true
	}
	for _, source := range s.decodedRanges {
		if span.start >= source.start && span.end <= source.end {
			return true
		}
	}
	return false
}

func (s localKeywordDecodeState) match(matcher *contentModerationKeywordMatcher, text string) (string, bool) {
	if !s.incomplete {
		return matcher.Match(text)
	}
	if matcher == nil {
		return "", false
	}
	best := len(matcher.keywords)
	inspect := func(start, end int) {
		if start < 0 || end < start || end > len(text) {
			return
		}
		if keyword, found := matcher.Match(text[start:end]); found {
			for i, candidate := range matcher.keywords {
				if candidate == keyword {
					best = min(best, i)
					break
				}
			}
		}
	}
	inspect(0, s.stablePrefixBytes)
	for _, source := range s.decodedRanges {
		inspect(source.start, source.end)
	}
	if best == len(matcher.keywords) {
		return "", false
	}
	return matcher.keywords[best], true
}

// Only original-prefix spans are stable when skipped decoded fragments might
// later insert before accepted fragments. Existing exclusions must be complete.
func (e *localRuleEngine) legacyRawProofIndependent(keyword, text string, span localSpan, state localKeywordDecodeState, budget, prefixBudget *int) bool {
	if span.start < 0 || span.end > state.stablePrefixBytes || span.end < span.start || state.stablePrefixBytes > len(text) {
		return false
	}
	for _, exception := range e.exceptions {
		if !strings.EqualFold(exception.keyword, keyword) {
			continue
		}
		c := exception.condition
		if c.maxBytes < maxLocalRuleTextBytes && span.start+c.maxBytes+utf8.UTFMax < state.stablePrefixBytes {
			continue
		}
		if c.mayExtendOriginalPrefixWithFilter(text[:state.stablePrefixBytes], span.start, budget, prefixBudget) {
			return false
		}
	}
	return true
}

func localRegexReverseEdges(program *syntax.Prog) [][]uint32 {
	reverse := make([][]uint32, len(program.Inst))
	for pc, instruction := range program.Inst {
		targets := []uint32{}
		switch instruction.Op {
		case syntax.InstAlt, syntax.InstAltMatch:
			targets = append(targets, instruction.Out, instruction.Arg)
		case syntax.InstCapture, syntax.InstNop, syntax.InstEmptyWidth, syntax.InstRune, syntax.InstRune1, syntax.InstRuneAny, syntax.InstRuneAnyNotNL:
			targets = append(targets, instruction.Out)
		}
		for _, target := range targets {
			if int(target) < len(reverse) {
				reverse[target] = append(reverse[target], uint32(pc))
			}
		}
	}
	return reverse
}

// Every successful path consumes these initial literals before reaching its
// first choice. Ignoring zero-width guards and folding an entire mixed-case
// prefix only enlarges the candidate set; neither can manufacture independence.
func localRegexInitialLiteral(program *syntax.Prog) ([]rune, bool) {
	pc := uint32(program.Start)
	seen := make([]bool, len(program.Inst))
	prefix, folded := []rune{}, false
	for int(pc) < len(program.Inst) && !seen[pc] && len(prefix) < len(program.Inst) {
		seen[pc] = true
		instruction := &program.Inst[pc]
		switch instruction.Op {
		case syntax.InstCapture, syntax.InstNop, syntax.InstEmptyWidth:
		case syntax.InstRune, syntax.InstRune1:
			if len(instruction.Rune) != 1 {
				return prefix, folded
			}
			prefix = append(prefix, instruction.Rune[0])
			folded = folded || instruction.Arg&uint32(syntax.FoldCase) != 0
		default:
			return prefix, folded
		}
		pc = instruction.Out
	}
	return prefix, folded
}

// Search the complete necessary initial literal with KMP. A future suffix can
// complete only a suffix of raw that is already a prefix of this literal. Full
// occurrences and unfinished EOF prefixes are relevant only before latestStart.
// A positive filter is inconclusive and never changes the reverse allowance.
func (c localCondition) initialPrefixImpossible(raw string, latestStart int, budget *int) bool {
	if len(c.initialLiteral) == 0 || budget == nil || *budget < utf8.UTFMax || latestStart == len(raw) {
		return false
	}
	prefix := c.initialLiteral
	if c.initialFold {
		prefix = []rune(localFoldText(string(prefix)))
	}
	failure := make([]int, len(prefix))
	spend := func() bool {
		if *budget < utf8.UTFMax {
			return false
		}
		*budget -= utf8.UTFMax
		return true
	}
	for i, q := 1, 0; i < len(prefix); i++ {
		if !spend() {
			return false
		}
		for q > 0 && prefix[i] != prefix[q] {
			if !spend() {
				return false
			}
			q = failure[q-1]
		}
		if prefix[i] == prefix[q] {
			q++
		}
		failure[i] = q
	}
	starts := make([]int, len(prefix))
	q, n := 0, 0
	for position, r := range raw {
		if !spend() {
			return false
		}
		if c.initialFold {
			r = localFoldRune(r)
		}
		starts[n%len(starts)] = position
		for q > 0 && r != prefix[q] {
			if !spend() {
				return false
			}
			q = failure[q-1]
		}
		if r == prefix[q] {
			q++
		}
		n++
		if q == len(prefix) {
			if starts[(n-q)%len(starts)] <= latestStart {
				return false
			}
			q = failure[q-1]
		}
	}
	return q == 0 || starts[(n-q)%len(starts)] > latestStart
}

// Optional forward proof complements the reverse frontier: an early known
// mismatch can eliminate paths before a long unconstrained tail. Its work is
// charged to the shared auxiliary allowance, never the existing reverse one.
func (c localCondition) forwardPrefixPossible(raw string, latestStart int, budget *int) bool {
	if budget == nil || *budget < utf8.UTFMax {
		return true
	}
	program := c.program
	active, next, work := []uint32{}, []uint32{}, []uint32{}
	visited := make([]uint32, len(program.Inst))
	generation := uint32(0)
	previous := rune(-1)
	position := 0
	for {
		following, width := rune(-1), 0
		if position < len(raw) {
			following, width = utf8.DecodeRuneInString(raw[position:])
		}
		work = append(work[:0], active...)
		validStart := c.definition.Type != "word" || position == 0 || !localWordRune(previous)
		if position <= latestStart && validStart && (c.definition.Type != "exact" || position == 0) {
			work = append(work, uint32(program.Start))
		}
		next = next[:0]
		generation++
		context := syntax.EmptyOpContext(previous, following)
		for len(work) > 0 {
			pc := work[len(work)-1]
			work = work[:len(work)-1]
			if int(pc) >= len(program.Inst) {
				return true
			}
			if visited[pc] == generation {
				continue
			}
			if budget == nil || *budget < utf8.UTFMax {
				return true
			}
			*budget -= utf8.UTFMax
			visited[pc] = generation
			instruction := &program.Inst[pc]
			switch instruction.Op {
			case syntax.InstFail:
			case syntax.InstAlt, syntax.InstAltMatch:
				work = append(work, instruction.Out, instruction.Arg)
			case syntax.InstCapture, syntax.InstNop:
				work = append(work, instruction.Out)
			case syntax.InstEmptyWidth:
				required := syntax.EmptyOp(instruction.Arg)
				if position == len(raw) || required&context == required {
					work = append(work, instruction.Out)
				}
			case syntax.InstMatch:
				if position == len(raw) {
					return true
				}
			case syntax.InstRune, syntax.InstRune1, syntax.InstRuneAny, syntax.InstRuneAnyNotNL:
				if position == len(raw) {
					return true
				}
				matches := false
				switch instruction.Op {
				case syntax.InstRune, syntax.InstRune1:
					matches = instruction.MatchRune(following)
				case syntax.InstRuneAny:
					matches = true
				case syntax.InstRuneAnyNotNL:
					matches = following != '\n'
				}
				if matches {
					next = append(next, instruction.Out)
				}
			default:
				return true
			}
		}
		if position == len(raw) {
			return false
		}
		if len(next) == 0 && position >= latestStart {
			return false
		}
		active, next = next, active[:0]
		previous = following
		position += width
	}
}

// Work backwards from the unknown suffix frontier. Every program counter is
// initially possible, including Match (an empty suffix); this over-approximates
// every future suffix. No new frontier is introduced inside the known text.
// Reaching Start before the proof means future coverage may exist. Only an
// exhausted set of paths proves independence; uncertain work stays unknown.
func (c localCondition) mayExtendOriginalPrefix(raw string, latestStart int, budget *int) bool {
	prefixBudget := maxLocalRuleTextBytes * 8
	return c.mayExtendOriginalPrefixWithFilter(raw, latestStart, budget, &prefixBudget)
}

func (c localCondition) mayExtendOriginalPrefixWithFilter(raw string, latestStart int, budget, prefixBudget *int) bool {
	if c.program == nil || len(c.reverse) != len(c.program.Inst) || len(raw) > maxLocalRuleTextBytes || latestStart < 0 || latestStart > len(raw) || !utf8.ValidString(raw) || (latestStart < len(raw) && !utf8.RuneStart(raw[latestStart])) {
		return true
	}
	// An unavailable original proof allowance remains unknown even if the
	// optional filter could have ruled out a prefix with its own allowance.
	if budget == nil || *budget < utf8.UTFMax {
		return true
	}
	if c.initialPrefixImpossible(raw, latestStart, prefixBudget) || !c.forwardPrefixPossible(raw, latestStart, prefixBudget) {
		return false
	}
	program := c.program
	lower := 0
	if c.maxBytes < maxLocalRuleTextBytes {
		lower = max(0, latestStart-c.maxBytes)
		for lower > 0 && !utf8.RuneStart(raw[lower]) {
			lower--
		}
	}
	active := make([]uint32, len(program.Inst))
	for i := range active {
		active[i] = uint32(i)
	}
	next, work, closure := []uint32{}, []uint32{}, []uint32{}
	visited := make([]uint32, len(program.Inst))
	generation := uint32(0)
	for position := len(raw); ; {
		previous, following := rune(-1), rune(-1)
		previousWidth := 0
		if position > 0 {
			previous, previousWidth = utf8.DecodeLastRuneInString(raw[:position])
		}
		if position < len(raw) {
			following, _ = utf8.DecodeRuneInString(raw[position:])
		}
		context := syntax.EmptyOpContext(previous, following)
		work = append(work[:0], active...)
		closure = closure[:0]
		generation++
		for len(work) > 0 {
			pc := work[len(work)-1]
			work = work[:len(work)-1]
			if int(pc) >= len(program.Inst) || budget == nil || *budget < utf8.UTFMax {
				return true
			}
			if visited[pc] == generation {
				continue
			}
			visited[pc] = generation
			*budget -= utf8.UTFMax
			closure = append(closure, pc)
			for _, predecessor := range c.reverse[pc] {
				instruction := &program.Inst[predecessor]
				switch instruction.Op {
				case syntax.InstAlt, syntax.InstAltMatch, syntax.InstCapture, syntax.InstNop:
					work = append(work, predecessor)
				case syntax.InstEmptyWidth:
					required := syntax.EmptyOp(instruction.Arg)
					if position == len(raw) || required&context == required {
						work = append(work, predecessor)
					}
				case syntax.InstRune, syntax.InstRune1, syntax.InstRuneAny, syntax.InstRuneAnyNotNL:
				default:
					return true
				}
			}
		}
		validStart := c.definition.Type != "word" || position == 0 || !localWordRune(previous)
		if position <= latestStart && validStart && (c.definition.Type != "exact" || position == 0) && visited[program.Start] == generation {
			return true
		}
		if position <= lower {
			return false
		}
		next = next[:0]
		for _, pc := range closure {
			for _, predecessor := range c.reverse[pc] {
				if *budget < utf8.UTFMax {
					return true
				}
				*budget -= utf8.UTFMax
				instruction := &program.Inst[predecessor]
				matches := false
				switch instruction.Op {
				case syntax.InstRune, syntax.InstRune1:
					matches = instruction.MatchRune(previous)
				case syntax.InstRuneAny:
					matches = true
				case syntax.InstRuneAnyNotNL:
					matches = previous != '\n'
				}
				if matches {
					next = append(next, predecessor)
				}
			}
		}
		if len(next) == 0 {
			return false
		}
		active, next = next, active[:0]
		position -= previousWidth
	}
}

// Every successful path must require the absolute start of the original text.
// A multiline BeginLine is deliberately not sufficient.
func localRegexRequiresBeginText(tree *syntax.Regexp) bool {
	switch tree.Op {
	case syntax.OpBeginText:
		return true
	case syntax.OpCapture, syntax.OpPlus:
		return localRegexRequiresBeginText(tree.Sub[0])
	case syntax.OpRepeat:
		return tree.Min > 0 && localRegexRequiresBeginText(tree.Sub[0])
	case syntax.OpConcat:
		for _, child := range tree.Sub {
			if localRegexRequiresBeginText(child) {
				return true
			}
			if !localRegexNullable(child) {
				return false
			}
		}
	case syntax.OpAlternate:
		for _, child := range tree.Sub {
			if !localRegexRequiresBeginText(child) {
				return false
			}
		}
		return len(tree.Sub) > 0
	}
	return false
}
func localFoldRune(r rune) rune {
	best := r
	for next := unicode.SimpleFold(r); next != r; next = unicode.SimpleFold(next) {
		if next < best {
			best = next
		}
	}
	return unicode.ToLower(best)
}
func localFoldText(text string) string {
	return strings.Map(localFoldRune, text)
}

// LiteralPrefix complete can also describe an optimized one-pass regexp
// with zero-width assertions. Only an assertion-free fixed AST permits the
// direct seed/overlap queries to replace native matching semantics.
func localRegexHasOnlyFixedLiteral(tree *syntax.Regexp) bool {
	switch tree.Op {
	case syntax.OpLiteral:
		return true
	case syntax.OpCapture:
		return localRegexHasOnlyFixedLiteral(tree.Sub[0])
	case syntax.OpConcat:
		for _, child := range tree.Sub {
			if !localRegexHasOnlyFixedLiteral(child) {
				return false
			}
		}
		return true
	case syntax.OpRepeat:
		return tree.Min == tree.Max && localRegexHasOnlyFixedLiteral(tree.Sub[0])
	default:
		return false
	}
}

// Only fixed concatenation/capture/exact-repeat expressions qualify here.
// A mixed sensitive/folded letter or any Unicode literal retains native RE2.
func localFixedASCIIFoldLiteral(tree *syntax.Regexp) (string, bool) {
	switch tree.Op {
	case syntax.OpLiteral:
		var result strings.Builder
		for _, r := range tree.Rune {
			if r >= utf8.RuneSelf || ((r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z')) && tree.Flags&syntax.FoldCase == 0 {
				return "", false
			}
			_, _ = result.WriteRune(unicode.ToLower(r))
		}
		return result.String(), true
	case syntax.OpCapture:
		return localFixedASCIIFoldLiteral(tree.Sub[0])
	case syntax.OpConcat:
		var result strings.Builder
		for _, child := range tree.Sub {
			part, ok := localFixedASCIIFoldLiteral(child)
			if !ok || len(part) > maxLocalRuleTextBytes-result.Len() {
				return "", false
			}
			_, _ = result.WriteString(part)
		}
		return result.String(), true
	case syntax.OpRepeat:
		if tree.Min != tree.Max {
			return "", false
		}
		part, ok := localFixedASCIIFoldLiteral(tree.Sub[0])
		if !ok || tree.Min > 0 && len(part) > maxLocalRuleTextBytes/tree.Min {
			return "", false
		}
		return strings.Repeat(part, tree.Min), true
	}
	return "", false
}

func (c localCondition) fixedLiteralView(text string) (string, bool) {
	if c.fixedLiteral == "" {
		return "", false
	}
	if c.fixedFoldASCII {
		for i := 0; i < len(text); i++ {
			if text[i] >= utf8.RuneSelf {
				return "", false
			}
		}
		return strings.ToLower(text), true
	}
	return text, utf8.ValidString(text)
}

func localFixedLiteralSeeds(text, literal string, limit int) [][]int {
	var matches [][]int
	for offset := 0; offset <= len(text)-len(literal) && len(matches) < limit; {
		found := strings.Index(text[offset:], literal)
		if found < 0 {
			break
		}
		start := offset + found
		matches = append(matches, []int{start, start + len(literal)})
		offset = start + len(literal)
	}
	return matches
}

// Model (?s:.)(?:LITERAL), including the actual preceding rune. A literal at
// the slice's index zero cannot satisfy the required preceding dot.
func localFixedLiteralOverlapIndex(text, literal string, from int) []int {
	_, firstWidth := utf8.DecodeRuneInString(text[from:])
	if firstWidth == 0 {
		return nil
	}
	found := strings.Index(text[from+firstWidth:], literal)
	if found < 0 {
		return nil
	}
	start := from + firstWidth + found
	_, previousWidth := utf8.DecodeLastRuneInString(text[:start])
	return []int{start - previousWidth - from, start + len(literal) - from}
}

func localRequiredLiterals(tree *syntax.Regexp) []string {
	switch tree.Op {
	case syntax.OpLiteral:
		if len(tree.Rune) > 0 {
			return []string{localFoldText(string(tree.Rune))}
		}
	case syntax.OpCapture, syntax.OpPlus:
		return localRequiredLiterals(tree.Sub[0])
	case syntax.OpRepeat:
		if tree.Min > 0 {
			return localRequiredLiterals(tree.Sub[0])
		}
	case syntax.OpConcat:
		var best []string
		score := 0
		for _, child := range tree.Sub {
			values := localRequiredLiterals(child)
			if len(values) == 0 {
				continue
			}
			length := len(values[0])
			for _, v := range values {
				length = min(length, len(v))
			}
			if length > score {
				best = values
				score = length
			}
		}
		return best
	case syntax.OpAlternate:
		values := []string{}
		for _, child := range tree.Sub {
			part := localRequiredLiterals(child)
			if len(part) == 0 || len(values)+len(part) > 128 {
				return nil
			}
			values = append(values, part...)
		}
		return values
	}
	return nil
}
func (c localCondition) possible(lower string) bool {
	if len(c.required) == 0 {
		return true
	}
	if len(c.required) > 1 && c.literalMatcher != nil {
		_, present := c.literalMatcher.Match(lower)
		return present
	}
	for _, literal := range c.required {
		if strings.Contains(lower, literal) {
			return true
		}
	}
	return false
}
func localRegexpMaxBytes(tree *syntax.Regexp) int {
	switch tree.Op {
	case syntax.OpLiteral:
		return min(maxLocalRuleTextBytes, len(tree.Rune)*utf8.UTFMax)
	case syntax.OpCharClass, syntax.OpAnyChar, syntax.OpAnyCharNotNL:
		return utf8.UTFMax
	case syntax.OpCapture, syntax.OpQuest:
		return localRegexpMaxBytes(tree.Sub[0])
	case syntax.OpStar, syntax.OpPlus:
		return maxLocalRuleTextBytes
	case syntax.OpRepeat:
		if tree.Max < 0 {
			return maxLocalRuleTextBytes
		}
		return min(maxLocalRuleTextBytes, tree.Max*localRegexpMaxBytes(tree.Sub[0]))
	case syntax.OpConcat:
		width := 0
		for _, child := range tree.Sub {
			width = min(maxLocalRuleTextBytes, width+localRegexpMaxBytes(child))
		}
		return width
	case syntax.OpAlternate:
		width := 0
		for _, child := range tree.Sub {
			width = max(width, localRegexpMaxBytes(child))
		}
		return width
	}
	return 0
}
func localRegexNullable(tree *syntax.Regexp) bool {
	switch tree.Op {
	case syntax.OpNoMatch, syntax.OpLiteral, syntax.OpCharClass, syntax.OpAnyCharNotNL, syntax.OpAnyChar:
		return false
	case syntax.OpEmptyMatch, syntax.OpBeginLine, syntax.OpEndLine, syntax.OpBeginText, syntax.OpEndText, syntax.OpWordBoundary, syntax.OpNoWordBoundary, syntax.OpStar, syntax.OpQuest:
		return true
	case syntax.OpCapture, syntax.OpPlus:
		return localRegexNullable(tree.Sub[0])
	case syntax.OpRepeat:
		return tree.Min == 0 || localRegexNullable(tree.Sub[0])
	case syntax.OpConcat:
		for _, child := range tree.Sub {
			if !localRegexNullable(child) {
				return false
			}
		}
		return true
	case syntax.OpAlternate:
		for _, child := range tree.Sub {
			if localRegexNullable(child) {
				return true
			}
		}
		return false
	}
	return true
}
func compileLocalRules(rules []LocalContentRule, exceptions []KeywordException) (*localRuleEngine, error) {
	if len(rules) > 64 || len(exceptions) > 256 {
		return nil, fmt.Errorf("最多64条规则和256条例外")
	}
	encoded, _ := json.Marshal(struct {
		R []LocalContentRule
		E []KeywordException
	}{rules, exceptions})
	if len(encoded) > 128*1024 {
		return nil, fmt.Errorf("本地规则总量超过128KiB")
	}
	engine := &localRuleEngine{}
	ids := map[string]bool{}
	// Share immutable matchers only within this ruleset. Each occurrence
	// still counts towards the limit and retains its own inspection budget.
	compiled := make(map[LocalTextCondition]localCondition)
	count := 0
	compileList := func(cs []LocalTextCondition) ([]localCondition, error) {
		out := make([]localCondition, 0, len(cs))
		for _, c := range cs {
			count++
			if count > 512 {
				return nil, fmt.Errorf("匹配条件总数超过512")
			}
			cc, ok := compiled[c]
			if !ok {
				var err error
				cc, err = compileLocalCondition(c)
				if err != nil {
					return nil, err
				}
				compiled[c] = cc
			}
			out = append(out, cc)
		}
		return out, nil
	}
	for _, r := range cloneLocalRules(rules) {
		if !localRuleIDPattern.MatchString(r.ID) || r.ID == "legacy-keywords" || ids[r.ID] {
			return nil, fmt.Errorf("规则ID须唯一且为1至64位字母数字、横线或下划线")
		}
		ids[r.ID] = true
		if strings.TrimSpace(r.Name) == "" || len(r.Name) > 240 {
			return nil, fmt.Errorf("规则 %s 名称无效", r.ID)
		}
		if r.Action != "off" && r.Action != "observe" && r.Action != "block" {
			return nil, fmt.Errorf("规则 %s 动作无效", r.ID)
		}
		if r.Match != "all" && r.Match != "any" {
			return nil, fmt.Errorf("规则 %s 组合方式无效", r.ID)
		}
		if r.Unit != "sentence" && r.Unit != "paragraph" && r.Unit != "message" {
			return nil, fmt.Errorf("规则 %s 匹配范围无效", r.ID)
		}
		fingerprintRule := r.SourceSHA256 != "" || r.RequireCurrentUserSHA256 != "" || r.FingerprintProtocol != ""
		if r.WindowChars < 0 || r.WindowChars > 4096 || !fingerprintRule && len(r.Conditions) == 0 || len(r.Conditions) > 16 || len(r.Not) > 16 || len(r.Exceptions) > 16 || len(r.RequireCurrentUser) > 16 || len(r.Scopes) == 0 || len(r.Scopes) > 6 {
			return nil, fmt.Errorf("规则 %s 条件/范围/窗口超出上限", r.ID)
		}
		if fingerprintRule && (!validLocalSourceSHA256(r.SourceSHA256) || !validLocalSourceSHA256(r.RequireCurrentUserSHA256) || r.FingerprintProtocol != ContentModerationProtocolAnthropicMessages || len(r.Scopes) != 1 || r.Scopes[0] != "system" || r.Unit != "message" || r.Match != "all" || r.WindowChars != 0 || len(r.Conditions)+len(r.Not)+len(r.Exceptions)+len(r.RequireCurrentUser) != 0 || r.LatestUserHistoryOnly) {
			return nil, fmt.Errorf("规则 %s 指纹规则须同时配置完整来源和当前用户的SHA256，并独立使用message/all匹配", r.ID)
		}
		if r.LatestUserHistoryOnly && (len(r.Scopes) != 1 || r.Scopes[0] != "user_history" || len(r.RequireCurrentUser) == 0) {
			return nil, fmt.Errorf("规则 %s 最近历史限制须仅用于用户历史并配置当前用户前置条件", r.ID)
		}
		seen := map[string]bool{}
		for _, scope := range r.Scopes {
			if scope != "system" && scope != "current_user" && scope != "user_history" && scope != "tool_results" && scope != localRuleToolActiveHintsScope && scope != "tool_names" || seen[scope] {
				return nil, fmt.Errorf("规则 %s 检测来源无效或重复", r.ID)
			}
			seen[scope] = true
		}
		cr := compiledLocalRule{definition: r}
		var err error
		cr.conditions, err = compileList(r.Conditions)
		if err != nil {
			return nil, fmt.Errorf("规则 %s: %w", r.ID, err)
		}
		cr.not, err = compileList(r.Not)
		if err != nil {
			return nil, fmt.Errorf("规则 %s 排除条件: %w", r.ID, err)
		}
		cr.exceptions, err = compileList(r.Exceptions)
		if err != nil {
			return nil, fmt.Errorf("规则 %s 局部例外: %w", r.ID, err)
		}
		cr.requireCurrentUser, err = compileList(r.RequireCurrentUser)
		if err != nil {
			return nil, fmt.Errorf("规则 %s 当前用户前置条件: %w", r.ID, err)
		}
		if !fingerprintRule && r.Match == "any" && r.WindowChars == 0 && len(cr.not) == 0 && len(cr.exceptions) == 0 {
			patterns := []string{}
			for _, c := range cr.conditions {
				if c.definition.Type == "word" {
					patterns = nil
					break
				}
				pattern := c.regex.String()
				if c.definition.Type == "exact" {
					pattern = `\A(?:` + pattern + `)\z`
				}
				patterns = append(patterns, "(?:"+pattern+")")
			}
			if len(patterns) > 0 {
				pattern := strings.Join(patterns, "|")
				// The optimization must not create a larger program than an
				// individually admitted condition. Fall back without changing semantics.
				if tree, err := syntax.Parse(pattern, syntax.Perl); err == nil {
					if program, err := syntax.Compile(tree.Simplify()); err == nil && len(program.Inst) <= 8192 {
						cr.anyRegex, _ = regexp.Compile(pattern)
					}
				}
			}
		}
		ruleLiterals := []string{}
		for _, condition := range cr.conditions {
			ruleLiterals = append(ruleLiterals, condition.required...)
		}
		cr.requiredMatcher = newContentModerationKeywordMatcher(ruleLiterals)
		engine.rules = append(engine.rules, cr)
	}
	for _, e := range exceptions {
		e.Keyword = strings.TrimSpace(e.Keyword)
		if strings.TrimSpace(e.Keyword) == "" || utf8.RuneCountInString(e.Keyword) > 200 {
			return nil, fmt.Errorf("关键词例外的目标词无效")
		}
		cs, err := compileList([]LocalTextCondition{e.Condition})
		if err != nil {
			return nil, fmt.Errorf("关键词 %s 的例外: %w", e.Keyword, err)
		}
		engine.exceptions = append(engine.exceptions, localKeywordException{e.Keyword, cs[0]})
	}
	engine.requiredMatchers = map[string]*contentModerationKeywordMatcher{}
	for _, action := range []string{"block", "observe"} {
		literals := []string{}
		seenLiterals := map[string]bool{}
		for _, rule := range engine.rules {
			if rule.definition.Action != action {
				continue
			}
			for _, condition := range rule.conditions {
				for _, literal := range condition.required {
					if !seenLiterals[literal] {
						seenLiterals[literal] = true
						literals = append(literals, literal)
					}
				}
			}
		}
		engine.requiredMatchers[action] = newContentModerationKeywordMatcher(literals)
	}
	return engine, nil
}
func cloneLocalRules(rules []LocalContentRule) []LocalContentRule {
	out := append([]LocalContentRule{}, rules...)
	for i := range out {
		out[i].Scopes = append([]string{}, out[i].Scopes...)
		out[i].Conditions = append([]LocalTextCondition{}, out[i].Conditions...)
		out[i].Not = append([]LocalTextCondition{}, out[i].Not...)
		out[i].Exceptions = append([]LocalTextCondition{}, out[i].Exceptions...)
		out[i].RequireCurrentUser = append([]LocalTextCondition(nil), out[i].RequireCurrentUser...)
	}
	return out
}

func validLocalSourceSHA256(value string) bool {
	if len(value) != sha256.Size*2 {
		return false
	}
	for _, r := range value {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

func localSourceSHA256(text string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(text)))
}
func (e *localRuleEngine) enabled() bool {
	if e == nil {
		return false
	}
	for _, r := range e.rules {
		if r.definition.Action != "off" {
			return true
		}
	}
	return false
}
func localWordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' }

// Every possible start strictly before completeBefore was inspected. The scan
// can be incomplete later without erasing a positive proof before that point.
type localSpanInspectionError struct {
	cause          error
	completeBefore int
}

func (e *localSpanInspectionError) Error() string { return e.cause.Error() }
func (e *localSpanInspectionError) Unwrap() error { return e.cause }
func localSpanIncomplete(cause error, start int, prior error) error {
	if old, ok := prior.(*localSpanInspectionError); ok {
		start = min(start, old.completeBefore)
	} else if prior != nil {
		start = 0
	}
	return &localSpanInspectionError{cause: cause, completeBefore: start}
}

func (c localCondition) spans(text string, budgets ...*int) ([]localSpan, error) {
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
	fixedText, useFixed := c.fixedLiteralView(text)
	var matches [][]int
	if useFixed {
		matches = localFixedLiteralSeeds(fixedText, c.fixedLiteral, maxLocalRuleMatches+1)
	} else {
		matches = c.regex.FindAllStringIndex(text, maxLocalRuleMatches+1)
	}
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
				var found []int
				if useFixed {
					found = localFixedLiteralOverlapIndex(fixedText, c.fixedLiteral, previous)
				} else {
					found = c.overlapSearch.FindStringIndex(text[previous:])
				}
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
func sortLocalSpans(spans []localSpan) []localSpan {
	sort.Slice(spans, func(i, j int) bool {
		if spans[i].start == spans[j].start {
			return spans[i].end < spans[j].end
		}
		return spans[i].start < spans[j].start
	})
	return spans
}
func indexLocalCoverage(spans []localSpan) []localSpan {
	sortLocalSpans(spans)
	for i := 1; i < len(spans); i++ {
		if spans[i].end < spans[i-1].end {
			spans[i].end = spans[i-1].end
		}
	}
	return spans
}
func localCovered(span localSpan, exceptions []localSpan) bool {
	index := sort.Search(len(exceptions), func(i int) bool { return exceptions[i].start > span.start }) - 1
	return index >= 0 && exceptions[index].end >= span.end
}

const localIndexStride = 64

type localTextIndex struct {
	text    string
	offsets []int
	runes   int
}

func indexLocalText(text string) localTextIndex {
	offsets := make([]int, 0, len(text)/localIndexStride+1)
	count := 0
	for offset := range text {
		if count%localIndexStride == 0 {
			offsets = append(offsets, offset)
		}
		count++
	}
	if len(offsets) == 0 {
		offsets = append(offsets, 0)
	}
	return localTextIndex{text: text, offsets: offsets, runes: count}
}
func (index localTextIndex) runeAt(offset int) int {
	block := sort.Search(len(index.offsets), func(i int) bool { return index.offsets[i] > offset }) - 1
	if block < 0 {
		return 0
	}
	return block*localIndexStride + utf8.RuneCountInString(index.text[index.offsets[block]:offset])
}
func (index localTextIndex) byteAt(position int) int {
	if position <= 0 {
		return 0
	}
	if position >= index.runes {
		return len(index.text)
	}
	block := position / localIndexStride
	offset := index.offsets[block]
	for count := block * localIndexStride; count < position; count++ {
		_, size := utf8.DecodeRuneInString(index.text[offset:])
		offset += size
	}
	return offset
}
func localUnits(text, unit string) []localSpan {
	if unit == "message" {
		return []localSpan{{0, len(text)}}
	}
	out := make([]localSpan, 0)
	start := 0
	for i, r := range text {
		split := r == '\n' || r == '\r'
		if unit == "sentence" {
			split = split || strings.ContainsRune("。！？；.!?;", r)
		}
		if split {
			if i > start {
				if len(out) >= maxLocalRuleMatches {
					return nil
				}
				out = append(out, localSpan{start, i})
			}
			start = i + utf8.RuneLen(r)
		}
	}
	if start < len(text) {
		if len(out) >= maxLocalRuleMatches {
			return nil
		}
		out = append(out, localSpan{start, len(text)})
	}
	return out
}
func (r *LocalRuleResult) add(hit LocalRuleHit) {
	if !hit.Exempted && hit.Action == "block" {
		r.Blocked = true
	}
	if len(r.Hits) < maxLocalRuleHits {
		r.Hits = append(r.Hits, hit)
	} else {
		r.Truncated = true
		if !hit.Exempted && hit.Action == "block" {
			found := false
			for _, retained := range r.Hits {
				if !retained.Exempted && retained.Action == "block" && retained.RuleID == hit.RuleID {
					found = true
					break
				}
			}
			if !found {
				r.Hits[len(r.Hits)-1] = hit
			}
		}
	}
}
func (r *LocalRuleResult) fail(err error) {
	r.Error = err.Error()
	r.Truncated = true
}
func localHit(ruleID, name, action string, source localRuleSource, span localSpan, index localTextIndex) LocalRuleHit {
	return LocalRuleHit{RuleID: ruleID, Name: name, Action: action, Source: source.scope, MessageIndex: source.messageIndex, Start: index.runeAt(span.start), End: index.runeAt(span.end), Matched: trimRunes(source.text[span.start:span.end], 120)}
}
func (e *localRuleEngine) evaluate(sources []localRuleSource) (result LocalRuleResult) {
	result = LocalRuleResult{Hits: []LocalRuleHit{}}
	blockingIncomplete := false
	defer func() { result.ScanLimited = blockingIncomplete && !result.Blocked }()
	if !e.enabled() {
		return result
	}
	rawScopeCounts := map[string]int{}
	sourcesComplete := true
	for _, source := range sources {
		if source.scope == "limit_exceeded" {
			sourcesComplete = false
		}
		if !source.taskBoundary && !source.decodedView && source.scope != "limit_exceeded" {
			rawScopeCounts[source.scope]++
		}
	}
	for _, src := range sources {
		if src.scope == "limit_exceeded" {
			if src.text == "unresolved_item_reference" {
				result.fail(fmt.Errorf("本地规则输入包含未解析引用，无法确认完整任务身份"))
			} else {
				result.fail(fmt.Errorf("本地规则输入超过4MiB、4096个来源或结构遍历上限"))
			}
			blockingIncomplete = blockingIncomplete || e.hasBlocking()
			continue
		}
		if src.taskBoundary {
			// Task identity is used by latest-history/current-user selection;
			// it is never ordinary empty text that a regex such as ^$ can convict.
			continue
		}
		index := indexLocalText(src.text)
		lower := localFoldText(src.text)
		// A shared linear scan proves that no required literal occurs. Avoid
		// charging/scanning a 4MiB benign message once per absent alternative.
		literalPresence := map[string]map[string]bool{}
		for action, matcher := range e.requiredMatchers {
			literalPresence[action] = matcher.presentFoldedLiterals(lower)
		}
		for _, cr := range e.rules {
			if cr.definition.LatestUserHistoryOnly && (src.scope != "user_history" || src.messageIndex != cr.latestHistoryIndex) {
				continue
			}
			if cr.definition.Action == "off" {
				continue
			}
			selected := false
			currentUserScope, userHistoryScope := false, false
			for _, scope := range cr.definition.Scopes {
				currentUserScope = currentUserScope || scope == "current_user"
				userHistoryScope = userHistoryScope || scope == "user_history"
				if scope == src.scope {
					selected = true
				}
			}
			if src.scope == localRuleUnknownUserScope {
				selected = currentUserScope && userHistoryScope
			}
			if !selected {
				continue
			}
			if cr.definition.SourceSHA256 != "" {
				// Fingerprints cover one complete raw extracted source. A decoded
				// derivative or a substring can never satisfy this proof.
				if cr.fingerprintGateSatisfied && sourcesComplete && rawScopeCounts[src.scope] == 1 && !src.decodedView && localSourceSHA256(src.text) == cr.definition.SourceSHA256 {
					hit := localHit(cr.definition.ID, cr.definition.Name, cr.definition.Action, src, localSpan{0, len(src.text)}, index)
					hit.Matched = "sha256:" + cr.definition.SourceSHA256
					result.add(hit)
				}
				continue
			}
			// Source-specific finite work allowance. A complex source cannot
			// consume the allowance for another source checked by this rule.
			remainingBudget := min(maxLocalRuleScanBytes, max(minLocalRuleScanBytes, 64*len(src.text)))
			remaining := map[string]int{cr.definition.Action: remainingBudget}
			possible := cr.definition.Match == "all"
			for _, condition := range cr.conditions {
				available := len(condition.required) == 0
				if e.requiredMatchers == nil {
					available = condition.possible(lower)
				}
				for _, literal := range condition.required {
					if literalPresence[cr.definition.Action][literal] {
						available = true
						break
					}
				}

				if cr.definition.Match == "all" && !available {
					possible = false
					break
				}
				if cr.definition.Match == "any" && available {
					possible = true
					break
				}
			}
			if !possible {
				continue
			}
			conditions := len(cr.conditions) + len(cr.not) + len(cr.exceptions)
			if cr.anyRegex != nil {
				conditions = 1
			}
			cost := len(src.text) * conditions
			if cost > remaining[cr.definition.Action] {
				result.Error = "本地规则超过本次处理预算"
				result.Truncated = true
				if cr.definition.Action == "block" {
					blockingIncomplete = true
				}
				continue
			}
			budget := remaining[cr.definition.Action] - cost
			partial := evaluateLocalRule(cr, src, index, &budget)
			remaining[cr.definition.Action] = budget
			for _, hit := range partial.Hits {
				result.add(hit)
			}
			// Only retained, non-exempted block evidence can set Blocked.
			result.Blocked = result.Blocked || partial.Blocked
			result.Truncated = result.Truncated || partial.Truncated
			if partial.Error != "" {
				result.Error = fmt.Sprintf("规则 %s: %s", cr.definition.ID, partial.Error)
				// An observation rule reaching its budget cannot turn another rule into a block.
				if cr.definition.Action == "block" {
					blockingIncomplete = true
				}
			}
		}
	}
	return result
}
func (e *localRuleEngine) evaluateInput(protocol string, body []byte, protection ...ContentModerationProtectionConfig) LocalRuleResult {
	result := LocalRuleResult{Hits: []LocalRuleHit{}}
	// The gate reads only the current real user task. History, tool results and
	// assistant text cannot satisfy it. Existing rules without a gate keep their
	// original extraction and evaluation paths.
	var currentUser []localRuleSource
	var fingerprintCurrentUser []localRuleSource
	gateLoaded := false
	fingerprintGateLoaded := false
	gateFailed := false
	for _, action := range []string{"block", "observe"} {
		scopes := map[string]bool{}
		selected := &localRuleEngine{requiredMatchers: e.requiredMatchers}
		for _, rule := range e.rules {
			if rule.definition.Action == action {
				if rule.definition.FingerprintProtocol != "" && rule.definition.FingerprintProtocol != protocol {
					continue
				}
				if rule.definition.SourceSHA256 != "" {
					// A complete, different system source cannot satisfy this
					// paired rule. Avoid loading an unrelated current-task gate,
					// especially when that task contains opaque references.
					strictSources := extractLocalRuleSourcesForScopes(protocol, body, map[string]bool{rule.definition.Scopes[0]: true, localRuleStrictFingerprint: true, localRuleTextFingerprintOnly: true})
					if localTextFingerprintInapplicable(strictSources) {
						continue
					}
					complete, count, matching := true, 0, false
					for _, source := range strictSources {
						if source.scope == "limit_exceeded" {
							complete = false
						} else if !source.taskBoundary && !source.decodedView && source.scope == rule.definition.Scopes[0] {
							count++
							matching = matching || localSourceSHA256(source.text) == rule.definition.SourceSHA256
						}
					}
					if complete && (count != 1 || !matching) {
						continue
					}
				}
				if len(rule.requireCurrentUser) > 0 || rule.definition.RequireCurrentUserSHA256 != "" {
					if len(rule.requireCurrentUser) > 0 && !gateLoaded {
						currentUser = extractLocalRuleSourcesForScopes(protocol, body, map[string]bool{"current_user": true})
						gateLoaded = true
					}
					gateBudget := maxLocalRuleScanBytes
					matched, err := localCurrentUserGate(rule.requireCurrentUser, currentUser, &gateBudget)
					if len(rule.requireCurrentUser) > 0 && slices.Contains(rule.definition.Scopes, localRuleToolActiveHintsScope) {
						// This new structural scope must not borrow an older
						// task across an opaque latest user message. Existing
						// lexical gates preserve their deployed extraction.
						strictTask := extractLocalRuleSourcesForScopes(protocol, body, map[string]bool{"current_user": true, localRuleStrictFingerprint: true})
						matched, err = localCurrentUserGate(rule.requireCurrentUser, strictTask, &gateBudget)
					}
					if rule.definition.RequireCurrentUserSHA256 != "" {
						if !fingerprintGateLoaded {
							fingerprintCurrentUser = extractLocalRuleSourcesForScopes(protocol, body, map[string]bool{"current_user": true, localRuleStrictFingerprint: true, localRuleTextFingerprintOnly: true})
							fingerprintGateLoaded = true
						}
						if localTextFingerprintInapplicable(fingerprintCurrentUser) {
							continue
						}
						var text string
						text, err = localCurrentUserTaskText(fingerprintCurrentUser)
						matched = err == nil && text != "" && localSourceSHA256(text) == rule.definition.RequireCurrentUserSHA256
					}
					if err != nil {
						result.Error = err.Error()
						result.Truncated = true
						if action == "block" {
							gateFailed = true
						}
						continue
					}
					if !matched {
						continue
					}
					rule.fingerprintGateSatisfied = rule.definition.RequireCurrentUserSHA256 != ""
				}
				selected.rules = append(selected.rules, rule)
				for _, scope := range rule.definition.Scopes {
					scopes[scope] = true
				}
			}
		}
		if len(selected.rules) == 0 {
			continue
		}
		// Extract scopes independently: an oversized history/system source cannot
		// hide a separately available current task (or vice versa). Each scope
		// retains the existing 4MiB/4096-source/depth limits; at most six scopes.
		var sources []localRuleSource
		unknownUsers := map[int]bool{}
		historyComplete := true
		for _, scope := range []string{"current_user", "system", "user_history", "tool_results", localRuleToolActiveHintsScope, "tool_names"} {
			if scopes[scope] {
				part := extractLocalRuleSourcesForScopes(protocol, body, map[string]bool{scope: true})
				if scope == "user_history" {
					for _, source := range part {
						if source.scope == "limit_exceeded" {
							historyComplete = false
						}
					}
				}
				for _, source := range part {
					if source.scope == localRuleUnknownUserScope {
						if unknownUsers[source.messageIndex] {
							continue
						}
						unknownUsers[source.messageIndex] = true
					}
					sources = append(sources, source)
				}
			}
		}
		if len(protection) > 0 && protection[0].Enabled && protection[0].DecodeBase64 {
			// Decode into independent text sources. Never replace or append to
			// the raw source: doing so invalidates exact/anchored positive and
			// exception matches, or combines unrelated ALL evidence.
			var decodedSources []localRuleSource
			for i := range sources {
				source := sources[i]
				if source.scope == "limit_exceeded" || source.taskBoundary {
					continue
				}
				merged, decoded, _, err := moderationDecodedSegments(source.text)
				context := &localDecodedContext{text: merged, incomplete: err != nil}
				if len(decoded) > 0 || err != nil {
					sources[i].decodeContext = context
				}
				for _, segment := range decoded {
					view := source
					view.text = segment.text
					view.decodedView = true
					view.decodeContext = context
					view.contextStart = segment.start
					decodedSources = append(decodedSources, view)
				}
				if err != nil {
					result.Error = err.Error()
					result.Truncated = true
					if action == "block" {
						gateFailed = true
					}
				}
			}
			sources = append(sources, decodedSources...)
		}
		// Restrict this opt-in rule to the immediately preceding real user
		// task. A completed older risky task must not taint a later safe story.
		// Use the same source extractor/index as the main rule path.
		latestHistory := -1
		for _, source := range sources {
			if historyComplete && source.scope == "user_history" && source.messageIndex > latestHistory {
				latestHistory = source.messageIndex
			}
		}
		for i := range selected.rules {
			if selected.rules[i].definition.LatestUserHistoryOnly {
				selected.rules[i].latestHistoryIndex = latestHistory
			}
		}
		// Fingerprints require a stricter projection than ordinary lexical
		// rules. Keep that extraction isolated so a document/unknown block
		// cannot change the behavior of an existing text rule.
		var ordinary []compiledLocalRule
		for _, rule := range selected.rules {
			if rule.definition.SourceSHA256 == "" {
				ordinary = append(ordinary, rule)
				continue
			}
			strictSources := extractLocalRuleSourcesForScopes(protocol, body, map[string]bool{rule.definition.Scopes[0]: true, localRuleStrictFingerprint: true, localRuleTextFingerprintOnly: true})
			if localTextFingerprintInapplicable(strictSources) {
				continue
			}
			fingerprintEngine := &localRuleEngine{rules: []compiledLocalRule{rule}}
			partial := fingerprintEngine.evaluate(strictSources)
			for _, hit := range partial.Hits {
				result.add(hit)
			}
			result.Truncated = result.Truncated || partial.Truncated
			if partial.Error != "" {
				result.Error = partial.Error
			}
			gateFailed = gateFailed || partial.ScanLimited
		}
		selected.rules = ordinary
		partial := selected.evaluate(sources)
		for _, hit := range partial.Hits {
			result.add(hit)
		}
		result.Blocked = result.Blocked || partial.Blocked
		result.Truncated = result.Truncated || partial.Truncated
		if partial.Error != "" {
			result.Error = partial.Error
		}
		if partial.ScanLimited {
			gateFailed = true
		}
	}
	if gateFailed && !result.Blocked {
		// An uncertain gate follows the configured inspection-failure policy,
		// but cannot mask a definite block found by an independent local rule.
		result.ScanLimited = true
	}
	return result
}

// A structurally complete media carrier disproves a text-only exact pair. It
// does not establish content safety. Ambiguous carriers or extraction limits
// retain the existing inspection-failure path even when media is also present.
func localTextFingerprintInapplicable(sources []localRuleSource) bool {
	nonText := false
	for _, source := range sources {
		if source.scope == "limit_exceeded" {
			return false
		}
		nonText = nonText || source.scope == localRuleNonTextFingerprint
	}
	return nonText
}

// A configured gate is an OR of bounded conditions. Operators can express a
// precise whole-message continuation with an anchored regex. A missing task
// never guesses intent from quoted history or a tool continuation payload.
func localCurrentUserGate(conditions []localCondition, sources []localRuleSource, budget *int) (bool, error) {
	text, err := localCurrentUserTaskText(sources)
	if err != nil {
		return false, err
	}
	if text == "" {
		return false, nil
	}
	var inspectionError error
	for _, condition := range conditions {
		if len(text) > *budget {
			inspectionError = fmt.Errorf("当前用户前置条件累计扫描超过256MiB处理预算")
			continue
		}
		*budget -= len(text)
		spans, err := condition.firstSpan(text)
		if err != nil {
			inspectionError = err
		}
		if len(spans) > 0 {
			return true, nil
		}
	}
	return false, inspectionError
}

func localCurrentUserTaskText(sources []localRuleSource) (string, error) {
	var task strings.Builder
	for _, source := range sources {
		if source.scope == "limit_exceeded" {
			if source.text == "unresolved_item_reference" {
				return "", fmt.Errorf("当前用户任务包含未解析引用")
			}
			return "", fmt.Errorf("当前用户前置条件输入超过处理上限")
		}
		if source.scope != "current_user" {
			continue
		}
		if task.Len() > 0 {
			_ = task.WriteByte('\n')
		}
		_, _ = task.WriteString(source.text)
	}
	return task.String(), nil
}
func (c localCondition) firstSpan(text string) ([]localSpan, error) {
	if c.definition.Type == "word" {
		return c.spans(text)
	}
	match := c.regex.FindStringIndex(text)
	if match == nil {
		return nil, nil
	}
	if c.definition.Type == "exact" && (match[0] != 0 || match[1] != len(text)) {
		return nil, nil
	}
	return []localSpan{{match[0], match[1]}}, nil
}
func evaluateLocalRule(cr compiledLocalRule, src localRuleSource, index localTextIndex, budget *int) (result LocalRuleResult) {
	rule := cr.definition
	// A positive proof stays inside its original/decoded view. Only exclusion
	// context may use the complete merged view of this one original source.
	// Coverage maps back to that exact proof; unrelated exceptions cannot wash it.
	var contextualExceptions, contextualNegative []localSpan
	hasExclusions := len(cr.exceptions) > 0 || len(cr.not) > 0
	decodedMessage := src.decodeContext != nil && src.contextStart > 0 && rule.Unit == "message"
	if src.decodeContext != nil && hasExclusions && rule.Unit == "message" {
		context := src.decodeContext
		exclusions, cached := context.exclusions[rule.ID]
		if !cached {
			// This context is private to one evaluateInput call and original
			// source. Its decoded fragments share a completed exclusion scan.
			remaining := maxLocalRuleScanBytes
			for _, c := range cr.exceptions {
				matches, err := c.spans(context.text, &remaining)
				if err != nil {
					exclusions.err = err
					break
				}
				exclusions.exceptions = append(exclusions.exceptions, matches...)
			}
			exclusions.exceptions = indexLocalCoverage(exclusions.exceptions)
			if exclusions.err == nil {
				for _, c := range cr.not {
					matches, err := c.spans(context.text, &remaining)
					if err != nil {
						exclusions.err = err
						break
					}
					exclusions.negative = append(exclusions.negative, matches...)
				}
			}
			if context.exclusions == nil {
				context.exclusions = make(map[string]localDecodedExclusions)
			}
			context.exclusions[rule.ID] = exclusions
		}
		if exclusions.err != nil {
			result.fail(exclusions.err)
			return
		}
		contextualExceptions, contextualNegative = exclusions.exceptions, exclusions.negative
	}
	units := localUnits(src.text, rule.Unit)
	if units == nil && src.text != "" {
		result.fail(fmt.Errorf("单个来源的语句或段落超过%d个", maxLocalRuleMatches))
		return
	}
unitsLoop:
	for _, unit := range units {
		// Preserve the deployed engine's full finite inspection allowance.
		// A short quoted match can still require inspecting the remaining
		// message for overlaps; scaling by input length lost valid evidence.
		unitBudget := maxLocalRuleScanBytes
		budget = &unitBudget
		text := src.text[unit.start:unit.end]
		// Reuse a folded view for every condition in this unit. In particular,
		// absent literal prefixes in exceptions must not force repeated RE2 scans.
		folded := localFoldText(text)
		spansFor := func(c localCondition) ([]localSpan, error) {
			cost := 0
			if len(c.required) > 0 {
				cost = len(text)
			}
			if cost > *budget {
				return nil, fmt.Errorf("规则预筛选超过256MiB处理预算")
			}
			*budget -= cost
			if !c.possible(folded) {
				return nil, nil
			}
			return c.spans(text, budget)
		}
		if rule.Match == "any" && rule.WindowChars == 0 && len(cr.not) == 0 && len(cr.exceptions) == 0 {
			if cr.anyRegex != nil {
				if match := cr.anyRegex.FindStringIndex(text); match != nil {
					result.add(localHit(rule.ID, rule.Name, rule.Action, src, localSpan{unit.start + match[0], unit.start + match[1]}, index))
				}
				continue
			}
			for _, condition := range cr.conditions {
				spans, err := condition.firstSpan(text)
				if err != nil {
					result.fail(err)
				}
				if len(spans) > 0 {
					span := spans[0]
					result.add(localHit(rule.ID, rule.Name, rule.Action, src, localSpan{unit.start + span.start, unit.start + span.end}, index))
				}
			}
			continue
		}
		exceptions, negative := []localSpan{}, []localSpan{}
		exceptionCompleteBefore := len(text) + 1
		var exceptionInspectionError error
		for _, c := range cr.exceptions {
			spans, err := spansFor(c)
			if err != nil {
				exceptionInspectionError = err
				frontier := 0
				if partial, ok := err.(*localSpanInspectionError); ok {
					frontier = partial.completeBefore
				}
				exceptionCompleteBefore = min(exceptionCompleteBefore, frontier)
			}
			exceptions = append(exceptions, spans...)
		}
		exceptions = indexLocalCoverage(exceptions)
		if !decodedMessage {
			for _, c := range cr.not {
				spans, err := spansFor(c)
				if err != nil {
					result.fail(err)
					continue unitsLoop
				}
				negative = append(negative, spans...)
			}
		}
		negative = sortLocalSpans(negative)
		negativeEnd := make([]int, len(negative))
		for i := len(negative) - 1; i >= 0; i-- {
			negativeEnd[i] = negative[i].end
			if i+1 < len(negative) && negativeEnd[i+1] < negativeEnd[i] {
				negativeEnd[i] = negativeEnd[i+1]
			}
		}
		events := []localEvent{}
		for group, c := range cr.conditions {
			savedBudget := budget
			branchBudget := *budget
			// Every positive group needs its own bounded proof opportunity.
			// A partial first group must not starve another ALL group either.
			budget = &branchBudget
			spans, err := spansFor(c)
			budget = savedBudget
			if err != nil {
				result.fail(err)
				// Positive matches already found are independent evidence.
				// Exceptions and NOT were completed above; their failures still
				// skip this unit and can never prove guilt from a partial scan.
			}
			for _, span := range spans {
				mapped := localSpan{src.contextStart + unit.start + span.start, src.contextStart + unit.start + span.end}
				if localCovered(span, exceptions) || localCovered(mapped, contextualExceptions) {
					if len(result.Hits) < maxLocalRuleHits {
						hit := localHit(rule.ID, rule.Name, rule.Action, src, localSpan{unit.start + span.start, unit.start + span.end}, index)
						hit.Exempted = true
						result.add(hit)
					} else {
						result.Truncated = true
					}
					continue
				}
				// An unenumerated exception starting after this proof cannot
				// cover it. Starts at or before it remain unknown and cannot
				// become guilt; complete authoritative context is still required.
				if span.start >= exceptionCompleteBefore {
					result.fail(exceptionInspectionError)
					continue
				}
				events = append(events, localEvent{span, group})
			}
			if rule.Match != "any" && len(events) > maxLocalRuleMatches {
				result.fail(fmt.Errorf("单条规则的命中超过%d处", maxLocalRuleMatches))
			}
		}
		sort.Slice(events, func(i, j int) bool {
			if events[i].end == events[j].end {
				return events[i].start < events[j].start
			}
			return events[i].end < events[j].end
		})
		latest := make([]localSpan, len(cr.conditions))
		seen := make([]bool, len(cr.conditions))
		covered := 0
		for _, event := range events {
			firstForGroup := !seen[event.group]
			if firstForGroup {
				seen[event.group] = true
				covered++
			}
			if firstForGroup || event.start > latest[event.group].start {
				latest[event.group] = event.localSpan
			}
			if rule.Match == "all" && covered < len(latest) {
				continue
			}
			span := event.localSpan
			if rule.Match == "all" {
				for group, candidate := range latest {
					if group == event.group {
						continue
					}
					if candidate.start < span.start {
						span.start = candidate.start
					}
					if candidate.end > span.end {
						span.end = candidate.end
					}
				}
			}
			startRune, endRune := index.runeAt(unit.start+span.start), index.runeAt(unit.start+span.end)
			if rule.WindowChars > 0 && endRune-startRune > rule.WindowChars {
				continue
			}
			contextSpan := localSpan{0, len(text)}
			if rule.WindowChars > 0 {
				contextStart := max(index.runeAt(unit.start), endRune-rule.WindowChars)
				contextEnd := min(index.runeAt(unit.end), contextStart+rule.WindowChars)
				contextSpan = localSpan{index.byteAt(contextStart) - unit.start, index.byteAt(contextEnd) - unit.start}
			}
			excluded := false
			position := sort.Search(len(negative), func(i int) bool { return negative[i].start >= contextSpan.start })
			// A decoded fragment starts later in the authoritative merged view.
			// Its clipped local window can include following text that the
			// original message window excludes. Use only the mapped NOT window
			// for those fragments; raw and sentence/paragraph semantics stay local.
			if !decodedMessage && position < len(negative) && negativeEnd[position] <= contextSpan.end {
				excluded = true
			}
			mappedContext := localSpan{src.contextStart + unit.start + contextSpan.start, src.contextStart + unit.start + contextSpan.end}
			if src.decodeContext != nil && rule.Unit == "message" {
				mappedContext = localSpan{0, len(src.decodeContext.text)}
				if rule.WindowChars > 0 {
					if src.decodeContext.index == nil {
						contextIndex := indexLocalText(src.decodeContext.text)
						src.decodeContext.index = &contextIndex
					}
					contextIndex := src.decodeContext.index
					endRune := contextIndex.runeAt(src.contextStart + unit.start + span.end)
					startRune := max(0, endRune-rule.WindowChars)
					mappedContext = localSpan{contextIndex.byteAt(startRune), contextIndex.byteAt(min(contextIndex.runes, startRune+rule.WindowChars))}
				}
			}
			for _, negative := range contextualNegative {
				if negative.start >= mappedContext.start && negative.end <= mappedContext.end {
					excluded = true
					break
				}
			}
			if !excluded && hasExclusions && src.decodeContext != nil && src.decodeContext.incomplete {
				result.fail(fmt.Errorf("解码例外语境未完整检查"))
				continue
			}
			if !excluded && rule.Action == "block" {
				result.Blocked = true
			}
			if len(result.Hits) < maxLocalRuleHits || !excluded && rule.Action == "block" {
				hit := localHit(rule.ID, rule.Name, rule.Action, src, localSpan{unit.start + span.start, unit.start + span.end}, index)
				hit.Exempted = excluded
				result.add(hit)
			} else {
				result.Truncated = true
			}
		}
	}
	return
}
func (e *localRuleEngine) legacy(text string, keywords []string, decodeState ...localKeywordDecodeState) (string, []LocalRuleHit, error) {
	state := localKeywordDecodeState{}
	if len(decodeState) > 0 {
		state = decodeState[0]
	}
	if e == nil || len(e.exceptions) == 0 {
		if state.incomplete {
			keyword, _ := state.match(newContentModerationKeywordMatcher(keywords), text)
			return keyword, nil, nil
		}
		kw, _ := matchBlockedKeyword(text, keywords)
		return kw, nil, nil
	}
	plainFirst, _ := state.match(e.legacyPlain, text)
	if len(text) > maxLocalRuleTextBytes {
		if plainFirst != "" {
			return plainFirst, nil, nil
		}
		return "", nil, fmt.Errorf("关键词例外检查输入超过4MiB")
	}
	if e.legacyAll != nil {
		if _, found := e.legacyAll.Match(text); !found {
			return "", nil, nil
		}
	}

	hits := []LocalRuleHit{}
	source := localRuleSource{scope: "legacy", messageIndex: -1, text: text}
	index := indexLocalText(text)
	lowered := strings.ToLower(text)
	loweredIndex := indexLocalText(lowered)
	var foldedText string
	foldedReady := false
	var inspectionError error
	for _, keyword := range keywords {
		scanned := 0
		if keyword == plainFirst {
			return keyword, hits, nil
		}
		condition, ok := e.legacyConditions[keyword]
		if !ok {
			continue
		}
		var spans []localSpan
		inspectErr := func() error {
			if len(text) > maxLocalRuleScanBytes-scanned {
				return fmt.Errorf("关键词例外累计扫描超过256MiB处理预算")
			}
			scanned += len(text)
			var err error
			// Preserve the deployed per-condition overlap allowance. The
			// cumulative base text scans remain bounded separately.
			spans, err = condition.spans(lowered)
			// Enumeration may be incomplete while its retained positive
			// spans are complete. Finish exceptions before deciding whether
			// any of those independent spans is a non-exempted proof.
			positiveError := err
			if len(spans) == 0 {
				return positiveError
			}
			for i, span := range spans {
				spans[i] = localSpan{index.byteAt(loweredIndex.runeAt(span.start)), index.byteAt(loweredIndex.runeAt(span.end))}
			}
			exceptions := []localSpan{}
			exceptionCompleteBefore := len(text) + 1
			var exceptionInspectionError error
			for _, exception := range e.exceptions {
				if !strings.EqualFold(exception.keyword, keyword) {
					continue
				}
				if len(text) > maxLocalRuleScanBytes-scanned {
					// An entirely unscanned exception may cover any proof.
					exceptionInspectionError = fmt.Errorf("关键词例外累计扫描超过256MiB处理预算")
					exceptionCompleteBefore = 0
					break
				}
				scanned += len(text)
				// Reuse the same conservative necessary-literal proof as
				// local rules before native RE2. Keep the existing scan charge
				// and future decoded-context guard; current absence alone
				// does not prove that an unfinished future context is safe.
				if len(exception.condition.required) > 0 {
					if !foldedReady {
						foldedText, foldedReady = localFoldText(text), true
					}
					if !exception.condition.possible(foldedText) {
						continue
					}
				}
				matches, err := exception.condition.spans(text)
				if err != nil {
					exceptionInspectionError = err
					frontier := 0
					if partial, ok := err.(*localSpanInspectionError); ok {
						frontier = partial.completeBefore
					}
					exceptionCompleteBefore = min(exceptionCompleteBefore, frontier)
				}
				exceptions = append(exceptions, matches...)
			}
			exceptions = indexLocalCoverage(exceptions)
			definite := false
			proofBudget := maxLocalRuleScanBytes
			// Optional linear filtering has a separate allowance shared across
			// every span and exception of this keyword. Inconclusive filtering
			// cannot take capacity away from the existing reverse proof.
			prefixBudget := maxLocalRuleTextBytes * 8
			for _, span := range spans {
				if !state.acceptsPositive(span) {
					inspectionError = fmt.Errorf("关键词跨越未完整解码的来源边界")
					continue
				}
				hit := localHit("legacy-keywords", keyword, "block", source, span, index)
				hit.Exempted = localCovered(span, exceptions)
				if !hit.Exempted && span.start >= exceptionCompleteBefore {
					inspectionError = exceptionInspectionError
					continue
				}
				if !hit.Exempted && len(decodeState) > 0 && decodeState[0].incomplete && !e.legacyRawProofIndependent(keyword, text, span, decodeState[0], &proofBudget, &prefixBudget) {
					inspectionError = fmt.Errorf("关键词解码例外语境未完整检查")
					continue
				}
				definite = definite || !hit.Exempted
				if len(hits) < maxLocalRuleHits {
					hits = append(hits, hit)
				} else if !hit.Exempted {
					hits[len(hits)-1] = hit
				}
			}
			if !definite {
				spans = nil
				return positiveError
			}
			return nil
		}()
		if inspectErr != nil {
			inspectionError = inspectErr
			continue
		}
		if len(spans) > 0 {
			return keyword, hits, nil
		}
	}
	if plainFirst != "" {
		return plainFirst, hits, nil
	}
	return "", hits, inspectionError
}

func previewLegacyRules(engine *localRuleEngine, text string, keywords []string) LocalRuleResult {
	result := LocalRuleResult{Hits: []LocalRuleHit{}}
	if text == "" || len(keywords) == 0 {
		return result
	}
	if engine.legacyAll != nil {
		if _, found := engine.legacyAll.Match(text); !found {
			return result
		}
	}
	// The old blacklist uses unicode.ToLower, rather than Unicode simple folding.
	lowered := strings.ToLower(text)
	originalIndex, loweredIndex := indexLocalText(text), indexLocalText(lowered)
	var foldedText string
	foldedReady := false
	source := localRuleSource{scope: "legacy", messageIndex: -1, text: text}
	scanned := 0
	for _, keyword := range keywords {
		cost := len(text)
		for _, x := range engine.exceptions {
			if strings.EqualFold(x.keyword, keyword) {
				cost += len(text)
			}
		}
		if cost > maxLocalRuleScanBytes-scanned {
			result.fail(fmt.Errorf("关键词试测累计扫描超过256MiB处理预算"))
			return result
		}
		scanned += cost
		target := strings.ToLower(keyword)
		exceptions := []localSpan{}
		for _, x := range engine.exceptions {
			if !strings.EqualFold(x.keyword, keyword) {
				continue
			}
			if len(x.condition.required) > 0 {
				if !foldedReady {
					foldedText, foldedReady = localFoldText(text), true
				}
				if !x.condition.possible(foldedText) {
					continue
				}
			}
			matches, err := x.condition.spans(text)
			if err != nil {
				result.fail(err)
				return result
			}
			exceptions = append(exceptions, matches...)
		}
		exceptions = indexLocalCoverage(exceptions)
		matches := 0
		for offset := 0; offset <= len(lowered)-len(target); {
			found := strings.Index(lowered[offset:], target)
			if found < 0 {
				break
			}
			start := offset + found
			end := start + len(target)
			span := localSpan{originalIndex.byteAt(loweredIndex.runeAt(start)), originalIndex.byteAt(loweredIndex.runeAt(end))}
			matches++
			if matches > maxLocalRuleMatches {
				result.fail(fmt.Errorf("单个关键词命中超过%d处", maxLocalRuleMatches))
				return result
			}
			exempted := localCovered(span, exceptions)
			if !exempted {
				result.Blocked = true
			}
			if len(result.Hits) < maxLocalRuleHits {
				hit := localHit("legacy-keywords", keyword, "block", source, span, originalIndex)
				hit.Exempted = exempted
				result.add(hit)
			} else {
				result.Truncated = true
			}
			_, size := utf8.DecodeRuneInString(lowered[start:])
			offset = start + size
		}
	}
	return result
}

//go:embed content_moderation_recommended_rules.json
var recommendedLocalRulesJSON []byte

type RecommendedLocalRules struct {
	Version           string             `json:"version"`
	Description       string             `json:"description"`
	LocalRules        []LocalContentRule `json:"local_rules"`
	KeywordExceptions []KeywordException `json:"keyword_exceptions"`
}

func GetRecommendedLocalRules() (*RecommendedLocalRules, error) {
	var rules RecommendedLocalRules
	if err := json.Unmarshal(recommendedLocalRulesJSON, &rules); err != nil {
		return nil, err
	}
	if _, err := compileLocalRules(rules.LocalRules, rules.KeywordExceptions); err != nil {
		return nil, err
	}
	return &rules, nil
}

func PreviewLocalRules(input LocalRulesPreviewInput) (*LocalRuleResult, error) {
	if len(input.BlockedKeywords) > maxContentModerationBlockedKeywords {
		return nil, fmt.Errorf("关键词数量超出上限")
	}
	for _, keyword := range input.BlockedKeywords {
		if strings.TrimSpace(keyword) == "" || utf8.RuneCountInString(keyword) > maxContentModerationBlockedKeywordRunes {
			return nil, fmt.Errorf("关键词须为1至%d个字符", maxContentModerationBlockedKeywordRunes)
		}
	}
	input.BlockedKeywords = normalizeBlockedKeywords(input.BlockedKeywords)
	engine, err := compileLocalRules(input.LocalRules, input.KeywordExceptions)
	if err != nil {
		return nil, err
	}
	// Raw multimodal JSON and extracted text are separate budgets. Image/file
	// payloads do not consume the local text allowance; the admin HTTP body
	// limit remains32MiB including this envelope.
	if len(input.Body) > 32*1024*1024 {
		return nil, fmt.Errorf("试测请求JSON最多32MiB")
	}
	if input.Text != nil && len(*input.Text) > maxLocalRuleTextBytes {
		return nil, fmt.Errorf("试测纯文本最多4MiB")
	}

	if input.Text != nil && len(input.Body) > 0 && string(input.Body) != "null" {
		return nil, fmt.Errorf("请只提交文本或请求JSON之一")
	}
	body := []byte(input.Body)
	if input.Text != nil {
		body, _ = json.Marshal(map[string]any{"messages": []any{map[string]any{"role": "user", "content": *input.Text}}})
		input.Protocol = ContentModerationProtocolAnthropicMessages
	}
	if !json.Valid(body) || len(strings.TrimSpace(string(body))) == 0 || strings.TrimSpace(string(body))[0] != '{' {
		return nil, fmt.Errorf("试测请求必须是JSON对象或文本")
	}
	switch input.Protocol {
	case ContentModerationProtocolAnthropicMessages, ContentModerationProtocolOpenAIChat, ContentModerationProtocolOpenAIResponses, ContentModerationProtocolOpenAICodexMemory, ContentModerationProtocolGemini, ContentModerationProtocolOpenAIImages:
	default:
		return nil, fmt.Errorf("请选择受支持的请求协议")
	}
	engine.prepareLegacy(input.BlockedKeywords)
	result := engine.evaluateInput(input.Protocol, body)
	legacyText := extractContentModerationKeywordText(input.Protocol, body)
	if strings.EqualFold(input.Provider, PlatformOpenAI) && usesExtendedOpenAIKeywordText(input.Protocol) {
		legacyText = extractOpenAIKeywordText(input.Protocol, body)
	}
	keyword, runtimeHits, legacyErr := engine.legacy(legacyText, input.BlockedKeywords)
	legacy := previewLegacyRules(engine, legacyText, input.BlockedKeywords)
	legacy.Blocked = keyword != ""
	if legacyErr != nil {
		legacy.Error = legacyErr.Error()
		legacy.Blocked = keyword != ""
		legacy.ScanLimited = keyword == ""
		legacy.Truncated = true
	} else if legacy.Error != "" {
		legacy.Error = "命中详情未完整列出：" + legacy.Error
		legacy.Truncated = true
	}
	if keyword != "" {
		retained := false
		for _, hit := range legacy.Hits {
			if hit.Name == keyword && !hit.Exempted {
				retained = true
				break
			}
		}
		if !retained {
			for _, hit := range runtimeHits {
				if hit.Name == keyword && !hit.Exempted {
					legacy.add(hit)
					retained = true
					break
				}
			}
		}
		if !retained {
			idx := indexLocalText(legacyText)
			lower := strings.ToLower(legacyText)
			lowerIdx := indexLocalText(lower)
			start := strings.Index(lower, strings.ToLower(keyword))
			if start >= 0 {
				span := localSpan{idx.byteAt(lowerIdx.runeAt(start)), idx.byteAt(lowerIdx.runeAt(start + len(strings.ToLower(keyword))))}
				legacy.add(localHit("legacy-keywords", keyword, "block", localRuleSource{scope: "legacy", messageIndex: -1, text: legacyText}, span, idx))
			}
		}
	}
	advancedBlocked := result.Blocked
	for _, hit := range legacy.Hits {
		result.add(hit)
	}
	// Detail enumeration may be partial; only runtime proof determines the
	// legacy disposition. Merging partial hits cannot turn failure into guilt.
	result.Blocked = advancedBlocked || keyword != ""
	result.ScanLimited = !result.Blocked && (result.ScanLimited || legacy.ScanLimited)
	result.Truncated = result.Truncated || legacy.Truncated
	if legacy.Error != "" {
		result.Error = legacy.Error
	}
	result.Note = "仅本地规则试测；不调用上游、不保存正文、不增加违规或封禁。局部例外不豁免审核API、历史哈希、既有会话封禁或下游规则。旧关键词的位置对应规范化文本。"
	return &result, nil
}

func (e *localRuleEngine) prepareLegacy(keywords []string) {
	if e == nil || len(e.exceptions) == 0 {
		return
	}
	e.legacyConditions = make(map[string]localCondition)
	plain := []string{}
	for _, keyword := range keywords {
		hasException := false
		for _, exception := range e.exceptions {
			if strings.EqualFold(exception.keyword, keyword) {
				hasException = true
				break
			}
		}
		if !hasException {
			plain = append(plain, keyword)
			continue
		}
		// Legacy matching keeps its original lowercase semantics, including Unicode edge cases.
		c, err := compileLocalCondition(LocalTextCondition{Type: "contains", Value: strings.ToLower(keyword), CaseSensitive: true})
		if err == nil {
			e.legacyConditions[keyword] = c
		}
	}
	e.legacyPlain = newContentModerationKeywordMatcher(plain)
	e.legacyAll = newContentModerationKeywordMatcher(keywords)
}
func (e *localRuleEngine) hasBlocking() bool {
	if e == nil {
		return false
	}
	for _, r := range e.rules {
		if r.definition.Action == "block" {
			return true
		}
	}
	return false
}
func (s *ContentModerationService) checkLocalRules(input ContentModerationCheckInput, snapshot *contentModerationRuntimeSnapshot, keywordText string) (*ContentModerationDecision, *ContentModerationLog) {
	cfg := snapshot.config
	engine := snapshot.localRules
	if cfg.KeywordBlockingMode == ContentModerationKeywordModeAPIOnly || !engine.enabled() {
		return nil, nil
	}
	var result LocalRuleResult
	if input.KeywordScan != nil && input.KeywordScan.Version == snapshot.keywordScanVersion(input.Provider, input.Protocol) && input.KeywordScan.LocalResult != nil {
		result = *input.KeywordScan.LocalResult
	} else {
		result = engine.evaluateInput(input.Protocol, input.Body, cfg.Protection)
	}
	if len(result.Hits) == 0 && result.Error == "" {
		return nil, nil
	}
	blocked := result.Blocked && cfg.synchronous() && !input.riskControlLogOnly
	hits := append([]LocalRuleHit(nil), result.Hits...)
	for i := range hits {
		hits[i].Matched = redactContentModerationSecrets(hits[i].Matched)
		hits[i].Name = redactContentModerationSecrets(hits[i].Name)
	}
	if len(hits) > 16 {
		for _, hit := range hits[16:] {
			if !hit.Exempted && hit.Action == "block" {
				hits[15] = hit
				break
			}
		}
		hits = hits[:16]
		result.Truncated = true
	}
	var fault *ContentModerationLog
	if result.Error != "" {
		errorLog := s.buildLog(input, cfg, ContentModerationActionError, false, "local_rule", 0, nil, trimRunes(keywordText, maxModerationExcerptRunes), nil, nil, result.Error)
		errorLog.EngineMeta = &ContentModerationEngineMeta{Engine: "local_rules", LocalRuleHits: hits, LocalRulesTruncated: true}
		fault = errorLog
		if result.ScanLimited && cfg.synchronous() && !input.riskControlLogOnly {
			return protectionFailure(cfg, "moderation_input_incomplete"), fault
		}
		if result.ScanLimited || len(result.Hits) == 0 {
			return nil, fault
		}
	}
	action := ContentModerationActionAllow
	category := "local_rule"
	keyword := ""
	flagged := false
	for _, hit := range result.Hits {
		if !hit.Exempted {
			flagged = hit.Action == "block"
			if keyword == "" {
				keyword = hit.RuleID
			}
			if hit.Action == "block" {
				keyword = hit.RuleID
				break
			}
		}
	}
	if blocked {
		action = ContentModerationActionKeywordBlock
	}
	log := s.buildLog(input, cfg, action, flagged && blocked, category, 1, map[string]float64{category: 1}, trimRunes(keywordText, maxModerationExcerptRunes), nil, nil, "")
	log.MatchedKeyword = keyword
	log.EngineMeta = &ContentModerationEngineMeta{Engine: "local_rules", LocalRuleHits: hits, LocalRulesTruncated: result.Truncated}
	if log.Action == ContentModerationActionReroute {
		target := cfg.Reroute
		log.EngineMeta.Reroute = &target
	}
	// Observation and exceptions preserve evidence without affecting user penalties or risk hashes.
	recordInput := input
	recordInput.Body = nil
	recordInput.KeywordScan = nil
	s.enqueueRecord(recordInput, cfg, log, "", false, blocked)
	if !blocked {
		return nil, fault
	}
	s.recordPreBlockSyncMetric(0, cfg.hitAction(input, action))
	return &ContentModerationDecision{Allowed: false, Blocked: true, Flagged: true, Action: action, StatusCode: cfg.BlockStatus, ErrorCode: cfg.BlockErrorCode, Message: cfg.BlockMessage, HighestCategory: category, HighestScore: 1}, fault
}
