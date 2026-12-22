package service

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/pkg/qwenguardtokenizer"
	"github.com/tidwall/gjson"
)

var errModerationUnresolvedItemReference = errors.New("unresolved_item_reference")

type moderationChunkFailure struct {
	Index int
	Err   error
}

func (e *moderationChunkFailure) Error() string {
	return fmt.Sprintf("audit chunk %d failed: %v", e.Index, e.Err)
}

func (e *moderationChunkFailure) Unwrap() error { return e.Err }

const (
	// The gateway owns the transport body limit. The moderation layer must not
	// add a second fixed request-size ceiling that silently prevents inspection
	// of otherwise accepted long-context requests.
	defaultModerationInputRunes   = 64 * 1024 * 1024
	defaultModerationEncodedBytes = 256 * 1024
)

const moderationUnresolvedReferenceNote = "[inspection incomplete: referenced conversation content is unavailable]"
const moderationIncompleteLocalInspectionNote = "[inspection incomplete: some input structure could not be fully inspected]"

// Protection is opt-in for existing installations. Once enabled, incomplete
// inspection is an explicit error, never a successful truncated inspection.
type ContentModerationProtectionConfig struct {
	Enabled           bool                            `json:"enabled"`
	FailurePolicy     string                          `json:"failure_policy"`
	NonRetryable      bool                            `json:"non_retryable"`
	InputScope        string                          `json:"input_scope"`
	InputScopes       []string                        `json:"input_scopes,omitempty"`
	ExcludeImages     bool                            `json:"exclude_images"`
	ChunkEnabled      bool                            `json:"chunk_enabled"`
	DecodeBase64      bool                            `json:"decode_base64"`
	MaxEncodedBytes   int                             `json:"max_encoded_bytes,omitempty"`
	MaxInputRunes     int                             `json:"max_input_runes"`
	ChunkRunes        int                             `json:"chunk_runes"`
	DeadlineMS        int                             `json:"deadline_ms"`
	CacheEnabled      bool                            `json:"cache_enabled"`
	CacheTTLSec       int                             `json:"cache_ttl_sec"`
	CacheMaxEntries   int                             `json:"cache_max_entries"`
	RequestsPerMinute int                             `json:"requests_per_minute"`
	MaxConcurrency    int                             `json:"max_concurrency"`
	QueueWaitMS       int                             `json:"queue_wait_ms"`
	MinBlockScore     float64                         `json:"min_block_score"`
	SemanticRules     []ContentModerationSemanticRule `json:"semantic_rules"`
	SharedModelBudget string                          `json:"shared_model_budget,omitempty"`
	ChunkTokens       int                             `json:"chunk_tokens,omitempty"`
	MaxChunks         int                             `json:"max_chunks,omitempty"`
	OverlapTokens     int                             `json:"overlap_tokens,omitempty"`
}

type ContentModerationSemanticRule struct {
	ID          string  `json:"id"`
	Instruction string  `json:"instruction"`
	Threshold   float64 `json:"threshold"`
}

func defaultModerationProtection() ContentModerationProtectionConfig {
	return ContentModerationProtectionConfig{FailurePolicy: "allow", NonRetryable: true,
		InputScope: "current_user", ExcludeImages: true, ChunkEnabled: false, DecodeBase64: true, MaxEncodedBytes: defaultModerationEncodedBytes, MaxInputRunes: defaultModerationInputRunes,
		ChunkRunes: 2000, DeadlineMS: 120000, CacheTTLSec: 60, CacheMaxEntries: 2048,
		QueueWaitMS:   250,
		MinBlockScore: 0.90,
		SemanticRules: []ContentModerationSemanticRule{}}
}

func (p *ContentModerationProtectionConfig) normalize() {
	if p.MinBlockScore == 0 {
		p.MinBlockScore = 0.90
	}
	if p.FailurePolicy == "" {
		p.FailurePolicy = "allow"
	}
	if p.InputScope == "" {
		p.InputScope = "current_user"
	}
	if p.InputScopes == nil {
		p.InputScopes = legacyModerationInputScopes(p.InputScope)
	}
	p.InputScopes = normalizeModerationInputScopes(p.InputScopes)
	p.InputScope = legacyModerationInputScope(p.InputScopes)
	if p.MaxEncodedBytes == 0 {
		p.MaxEncodedBytes = defaultModerationEncodedBytes
	}
	if p.MaxInputRunes == 0 {
		p.MaxInputRunes = defaultModerationInputRunes
	}
	if p.ChunkRunes == 0 {
		p.ChunkRunes = 12000
	}
	if p.DeadlineMS == 0 {
		p.DeadlineMS = 120000
	}
	if p.CacheTTLSec == 0 {
		p.CacheTTLSec = 60
	}
	if p.CacheMaxEntries == 0 {
		p.CacheMaxEntries = 2048
	}
	if p.QueueWaitMS == 0 {
		p.QueueWaitMS = 30000
	}
	if p.SemanticRules == nil {
		p.SemanticRules = []ContentModerationSemanticRule{}
	}
}

var moderationSemanticID = regexp.MustCompile(`^[a-z][a-z0-9_]{0,47}$`)

func (p ContentModerationProtectionConfig) validate() error {
	if p.SharedModelBudget != "" && !moderationSemanticID.MatchString(p.SharedModelBudget) {
		return errors.New("共享审核预算标识无效")
	}
	if p.ChunkTokens != 0 && (p.ChunkTokens < 512 || p.ChunkTokens > qwenguardtokenizer.MaxPromptTokens || p.MaxChunks < 1 || p.MaxChunks > qwenguardtokenizer.MaxChunks || p.OverlapTokens < 0 || p.OverlapTokens > 256) {
		return errors.New("token分块配置超出范围")
	}
	if math.IsNaN(p.MinBlockScore) || math.IsInf(p.MinBlockScore, 0) || p.MinBlockScore < 0.01 || p.MinBlockScore > 1 {
		return errors.New("语义拦截分数下限须为0.01至1")
	}
	if p.FailurePolicy != "allow" && p.FailurePolicy != "block" {
		return errors.New("审核故障策略必须为 allow 或 block")
	}
	scopes := effectiveModerationInputScopes(p)
	if len(moderationInputScopeSet(scopes)) == 0 {
		return errors.New("至少选择一个审核输入范围")
	}
	for _, scope := range scopes {
		if !moderationInputScopeAllowed(scope) {
			return errors.New("审核输入范围无效")
		}
	}
	if p.MaxEncodedBytes < 0 || p.MaxInputRunes < 512 || p.ChunkRunes < 512 || p.ChunkRunes > 12000 ||
		p.DeadlineMS < 500 || p.CacheTTLSec < 1 || p.CacheTTLSec > 300 ||
		p.CacheMaxEntries < 1 || p.CacheMaxEntries > 10000 {
		return errors.New("审核保护的长度、时限或缓存配置超出范围")
	}
	if len(p.SemanticRules) > 16 {
		return errors.New("最多配置16条附加JEV语义策略")
	}
	if p.RequestsPerMinute < 0 || p.RequestsPerMinute > 60000 || p.MaxConcurrency < 0 || p.QueueWaitMS < 1 {
		return errors.New("审核速率、并发或排队时限超出范围")
	}
	seen := map[string]bool{}
	for _, r := range p.SemanticRules {
		if !moderationSemanticID.MatchString(r.ID) || seen[r.ID] || len(strings.TrimSpace(r.Instruction)) < 8 || len(r.Instruction) > 4096 ||
			math.IsNaN(r.Threshold) || math.IsInf(r.Threshold, 0) || r.Threshold <= 0 || r.Threshold > 1 {
			return errors.New("附加JEV语义策略的ID、说明或阈值无效")
		}
		seen[r.ID] = true
	}
	return nil
}

var moderationInputScopeOrder = []string{
	"current_user", "system", "user_history", "assistant_history", "tool_names", "tool_definitions", "tool_arguments", "tool_results",
}

func moderationInputScopeAllowed(scope string) bool {
	for _, allowed := range moderationInputScopeOrder {
		if scope == allowed {
			return true
		}
	}
	return false
}

func moderationInputScopeSet(scopes []string) map[string]bool {
	selected := make(map[string]bool, len(scopes))
	for _, scope := range scopes {
		selected[scope] = true
	}
	return selected
}

func effectiveModerationInputScopes(p ContentModerationProtectionConfig) []string {
	if p.InputScopes != nil {
		return p.InputScopes
	}
	return legacyModerationInputScopes(p.InputScope)
}

func normalizeModerationInputScopes(scopes []string) []string {
	selected := moderationInputScopeSet(scopes)
	out := make([]string, 0, len(scopes))
	for _, scope := range moderationInputScopeOrder {
		if selected[scope] {
			out = append(out, scope)
		}
	}
	for _, scope := range scopes {
		if !moderationInputScopeAllowed(scope) {
			out = append(out, scope)
		}
	}
	return out
}

func legacyModerationInputScopes(scope string) []string {
	switch scope {
	case "user_context":
		return []string{"current_user", "system", "user_history"}
	case "with_tools":
		return []string{"current_user", "system", "user_history", "tool_results"}
	case "current_user", "":
		return []string{"current_user"}
	default:
		return []string{scope}
	}
}

func legacyModerationInputScope(scopes []string) string {
	selected := moderationInputScopeSet(scopes)
	switch {
	case len(selected) == 1 && selected["current_user"]:
		return "current_user"
	case len(selected) == 3 && selected["current_user"] && selected["system"] && selected["user_history"]:
		return "user_context"
	case len(selected) == 4 && selected["current_user"] && selected["system"] && selected["user_history"] && selected["tool_results"]:
		return "with_tools"
	default:
		return "custom"
	}
}

func protectedModerationEnabled(cfg *ContentModerationConfig) bool {
	return cfg != nil && cfg.Protection.Enabled
}

func protectionFailure(cfg *ContentModerationConfig, code string) *ContentModerationDecision {
	// An input that was not inspected is a security failure, regardless of the
	// general provider-failure policy. Allowing it would turn malformed,
	// media-only, truncated, or unsupported requests into an audit bypass.
	forceBlock := code == "moderation_input_incomplete"
	if !protectedModerationEnabled(cfg) || !cfg.synchronous() || (!forceBlock && cfg.Protection.FailurePolicy != "block") {
		return &ContentModerationDecision{Allowed: true, Action: ContentModerationActionError}
	}
	status := http.StatusServiceUnavailable
	if cfg.Protection.NonRetryable {
		status = http.StatusBadRequest
	}
	return &ContentModerationDecision{Blocked: true, Action: ContentModerationActionError,
		StatusCode: status, ErrorCode: code, Message: "安全审核未能完成，请稍后重新提交；本次请求未转发上游"}
}

func (s *ContentModerationService) recordProtectionFailure(ctx context.Context, input ContentModerationCheckInput, cfg *ContentModerationConfig, code, reason string, attempts ...*moderationAPIResult) *ContentModerationDecision {
	decision := protectionFailure(cfg, code)
	if input.riskControlLogOnly {
		decision = &ContentModerationDecision{Allowed: true, Action: ContentModerationActionError}
	}
	log := s.buildProtectionFailureLog(input, cfg, reason)
	log.EngineMeta.InputBytes = len(input.Body)
	if code == "moderation_input_incomplete" {
		log.EngineMeta.Engine = "input"
	}
	if len(attempts) > 0 && attempts[0] != nil && attempts[0].EngineMeta != nil {
		attempt := attempts[0].EngineMeta
		log.EngineMeta.Engine = attempt.Engine
		log.EngineMeta.Model = attempt.Model
		log.EngineMeta.ChannelID = attempt.ChannelID
		log.EngineMeta.ChannelName = attempt.ChannelName
		log.EngineMeta.InspectedChunks = attempt.InspectedChunks
		log.EngineMeta.TotalChunks = attempt.TotalChunks
		log.EngineMeta.FailureChunkIndex = attempt.FailureChunkIndex
		log.EngineMeta.InputRunes = attempt.InputRunes
		log.EngineMeta.ScopeRunes = attempt.ScopeRunes
		log.EngineMeta.SkippedImages = attempt.SkippedImages
		log.EngineMeta.FailureStatusCode = attempt.FailureStatusCode
		log.EngineMeta.FailureDetail = attempt.FailureDetail
	}
	if decision.Blocked {
		log.EngineMeta.FailureDisposition = "blocked"
	}
	// An inspection failure is never a violation: no risk hash, email or ban.
	clean := input
	clean.Body = nil
	clean.KeywordScan = nil
	s.enqueueRecord(clean, cfg, log, "", false, false)
	return decision
}

func (s *ContentModerationService) buildProtectionFailureLog(input ContentModerationCheckInput, cfg *ContentModerationConfig, reason string) *ContentModerationLog {
	log := s.buildLog(input, cfg, ContentModerationActionError, false, "", 0, nil, "", nil, nil, reason)
	log.EngineMeta = &ContentModerationEngineMeta{Engine: cfg.Engine, InputScope: cfg.Protection.InputScope, InputScopes: effectiveModerationInputScopes(cfg.Protection), PolicyVersion: moderationProtectionVersion(cfg), FailureReason: reason, FailureDisposition: "allowed", InspectionComplete: false, FinalAssessment: "incomplete"}
	return log
}

// Keep raw text and decoded views together. Never delete encoded input, decode
// images, guess binary text, or silently truncate an oversized encoded segment.
func moderationDecodedView(text string) (string, int, error) {
	view, _, total, err := moderationDecodedViews(text)
	return view, total, err
}

// Return each accepted decoded segment separately for lexical rules. The
// combined view remains available to existing semantic/legacy consumers.
type moderationDecodedSegment struct {
	text  string
	start int
}

func moderationDecodedViews(text string) (string, []string, int, error) {
	view, segments, total, err := moderationDecodedSegments(text)
	var texts []string
	for _, segment := range segments {
		texts = append(texts, segment.text)
	}
	return view, texts, total, err
}

func moderationDecodedSegments(text string) (string, []moderationDecodedSegment, int, error) {
	return ContentModerationProtectionConfig{}.decodedSegments(text)
}

func (p ContentModerationProtectionConfig) decodedSegments(text string) (string, []moderationDecodedSegment, int, error) {
	maxEncoded := p.MaxEncodedBytes
	if maxEncoded <= 0 {
		maxEncoded = defaultModerationEncodedBytes
	}
	// The expansion budget counts only newly decoded bytes. Large plain
	// prompts must not exhaust the allowance before decoding even starts.
	maxExpansion := max(2*1024*1024, maxEncoded)
	var decodedViews []moderationDecodedSegment
	view, current, total := text, text, 0
	var inspectionError error
	for pass := 0; pass < 3; pass++ {
		var additions []string
		for i := 0; i < len(current); {
			if !moderationBase64Byte(current[i]) {
				i++
				continue
			}
			j := i + 1
			for j < len(current) && moderationBase64Byte(current[j]) {
				j++
			}
			run := current[i:j]
			i = j
			// Short payloads occur in explicit decode requests. Inspect those
			// without interpreting every ordinary short ASCII word as Base64.
			if len(run) < 8 || len(run) < 32 && !moderationShortBase64Context(current, j-len(run)) {
				continue
			}
			if len(run) > maxEncoded {
				inspectionError = errors.New("encoded_text_limit")
				continue
			}
			var decoded []byte
			var err error
			switch {
			case strings.ContainsAny(run, "-_"):
				decoded, err = base64.URLEncoding.DecodeString(run)
				if err != nil {
					decoded, err = base64.RawURLEncoding.DecodeString(run)
				}
			default:
				decoded, err = base64.StdEncoding.DecodeString(run)
				if err != nil {
					decoded, err = base64.RawStdEncoding.DecodeString(run)
				}
			}
			if err != nil || !utf8.Valid(decoded) {
				continue
			}
			printable, letters, count := 0, 0, 0
			for _, r := range string(decoded) {
				count++
				if unicode.IsPrint(r) || r == '\n' || r == '\r' || r == '\t' {
					printable++
				}
				if unicode.IsLetter(r) {
					letters++
				}
			}
			if count == 0 || letters == 0 || printable*10 < count*9 {
				continue
			}
			total++
			if total > 24 {
				return view, decodedViews, total, errors.New("encoded_segment_limit")
			}
			// Keep the legacy merged view byte-compatible per decode round:
			// one label before its first accepted segment, then newlines.
			// Lexical rules still receive each decoded segment separately.
			separator := "\n"
			if len(additions) == 0 {
				separator = "\n[decoded text for safety inspection]\n"
			}
			addition := separator + string(decoded)
			if len(addition) > maxExpansion-(len(view)-len(text)) {
				inspectionError = errors.New("decoded_text_limit")
				continue
			}
			decodedViews = append(decodedViews, moderationDecodedSegment{text: string(decoded), start: len(view) + len(separator)})
			view += addition
			additions = append(additions, string(decoded))
		}
		if len(additions) == 0 {
			break
		}
		current = strings.Join(additions, "\n")
	}
	return view, decodedViews, total, inspectionError
}

func moderationShortBase64Context(text string, start int) bool {
	left := max(0, start-384)
	for left < start && !utf8.RuneStart(text[left]) {
		left++
	}
	prefix := strings.ToLower(text[left:start])
	return strings.Contains(prefix, "base64") || strings.Contains(prefix, "解码") ||
		strings.Contains(prefix, "decode") || strings.Contains(prefix, "decoding")
}

func moderationBase64Byte(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || strings.ContainsRune("+/=_-", rune(b))
}

// Media inspection uses the same selected task sources as text extraction.
// Local lexical rules intentionally keep their existing text-only contract.
type moderationMediaInspection struct {
	maxInputRunes int
	excludeImages bool
	skippedImages int
	unsupported   string
	images        []string
	nodes         int
}

// Image selection is independent of message scope. Keep walking the selected
// task for text and unsupported non-image attachments, even in text-only mode.
func (m *moderationMediaInspection) skipImage() bool {
	if !m.excludeImages {
		return false
	}
	m.skippedImages++
	return true
}

type unsupportedModerationMedia string

func (unsupportedModerationMedia) Error() string { return "unsupported_media_input" }

func (m *moderationMediaInspection) inspectImageInput(value gjson.Result, depth int) {
	var imageText string
	if value.Type == gjson.String {
		imageText = localSourceString(value)
	}
	if !value.Exists() || value.Type == gjson.Null || value.Type == gjson.String && strings.TrimSpace(imageText) == "" {
		return
	}
	m.nodes++
	if depth > maxLocalRuleTextDepth || m.nodes > maxLocalRuleTextNodes {
		m.unsupported = "media_structure_limit"
		return
	}
	if value.IsArray() {
		value.ForEach(func(_, child gjson.Result) bool {
			m.inspectImageInput(child, depth+1)
			return m.nodes <= maxLocalRuleTextNodes
		})
		return
	}
	if value.IsObject() {
		kind := value.Get("type").String()
		if localMediaContentType(kind) && kind != "image" && kind != "image_url" && kind != "input_image" && kind != "computer_screenshot" {
			m.unsupported = kind
			return
		}
	}
	if m.skipImage() || len(m.images) > 16 {
		return
	}
	before := len(m.images)
	if value.Type == gjson.String {
		addModerationImage(&m.images, imageText)
	} else {
		var ignored []string
		moderationTextCollector{}.collectContentValue(value, &ignored, &m.images)
	}
	if len(m.images) == before {
		m.unsupported = "unrecognized_image"
	}
	m.images = normalizeModerationImages(m.images)
}

func (m *moderationMediaInspection) inspect(root gjson.Result, depth int, toolResults bool) {
	if !root.Exists() {
		return
	}
	m.nodes++
	if depth > maxLocalRuleTextDepth || m.nodes > maxLocalRuleTextNodes {
		m.unsupported = "media_structure_limit"
		return
	}
	if root.IsArray() {
		root.ForEach(func(_, child gjson.Result) bool {
			m.inspect(child, depth+1, toolResults)
			return m.nodes <= maxLocalRuleTextNodes
		})
		return
	}
	if !root.IsObject() {
		return
	}
	kind := root.Get("type").String()
	switch kind {
	case "tool_use", "server_tool_use", "function_call", "custom_tool_call", "tool_call", "mcp_call", "mcp_tool_call":
		return
	case "tool_result":
		if !toolResults {
			return
		}
	}
	if kind == "" && root.Get("image_url").Exists() && root.Get("image_url").Type != gjson.Null {
		m.inspectImageInput(root, depth+1)
		return
	}
	if localMediaContentType(kind) {
		if kind != "image" && kind != "image_url" && kind != "input_image" && kind != "computer_screenshot" {
			m.unsupported = kind
			return
		}
		if !m.skipImage() && len(m.images) <= 16 {
			before := len(m.images)
			var ignored []string
			moderationTextCollector{}.collectContentValue(root, &ignored, &m.images)
			if len(m.images) == before {
				m.unsupported = "unrecognized_image"
			}
			m.images = normalizeModerationImages(m.images)
		}
		return
	}
	for _, field := range []string{"inlineData", "inline_data", "fileData", "file_data"} {
		media := root.Get(field)
		if !media.Exists() {
			continue
		}
		mime := media.Get("mimeType").String()
		if mime == "" {
			mime = media.Get("mime_type").String()
		}
		if !strings.HasPrefix(strings.ToLower(mime), "image/") {
			m.unsupported = "non_image_attachment"
			continue
		}
		if m.skipImage() || len(m.images) > 16 {
			continue
		}
		before := len(m.images)
		if data := media.Get("data").String(); data != "" {
			addModerationImageData(&m.images, mime, data)
		} else {
			uri := media.Get("fileUri").String()
			if uri == "" {
				uri = media.Get("file_uri").String()
			}
			addModerationImage(&m.images, uri)
		}
		if len(m.images) == before {
			m.unsupported = "unrecognized_image"
		}
		m.images = normalizeModerationImages(m.images)
	}
	keys := []string{"content", "parts"}
	switch kind {
	case "function_call_output", "custom_tool_call_output", "mcp_call_output", "mcp_tool_call_output", "tool_search_output":
		keys = append(keys, "output")
	}
	for _, key := range keys {
		m.inspect(root.Get(key), depth+1, toolResults)
	}
}

func protectedModerationInput(input ContentModerationCheckInput, cfg *ContentModerationConfig) (ContentModerationInput, int, error) {
	if !utf8.Valid(input.Body) || !gjson.ValidBytes(input.Body) {
		// The moderation layer should not turn a wire-format problem into a
		// silent allow. Keep the raw valid UTF-8 bytes as auditable text so the
		// configured provider can still inspect them. The upstream protocol
		// validator remains responsible for deciding whether the request itself
		// is acceptable.
		raw := strings.ToValidUTF8(string(input.Body), "�")
		if strings.TrimSpace(raw) == "" {
			return ContentModerationInput{}, 0, errors.New("invalid_input_json")
		}
		return ContentModerationInput{Text: raw, nonSystemText: raw, scopeRunes: map[string]int{"current_user": utf8.RuneCountInString(raw)}}, 0, errors.New("invalid_input_json")
	}
	scopes := moderationInputScopeSet(effectiveModerationInputScopes(cfg.Protection))
	// Image policy is selected by the audit channel. Always retain extracted
	// images here so routing can choose a channel that audits them or strip them
	// only for a channel configured to do so.
	media := &moderationMediaInspection{maxInputRunes: cfg.Protection.MaxInputRunes}
	sources := collectLocalRuleSourcesForScopes(input.Protocol, input.Body, scopes, media)
	parts, nonSystemParts, systemParts, decoded, runes := []string{}, []string{}, []string{}, 0, 0
	// Only count the selected source text. Labels and separators contribute to
	// the total, but never count as user or system text.
	scopeRunes := make(map[string]int, len(scopes))
	var inspectionErr error
	if media.unsupported != "" {
		inspectionErr = unsupportedModerationMedia(media.unsupported)
	}
	for _, source := range sources {
		if source.scope == "limit_exceeded" {
			if source.text == "unresolved_item_reference" {
				inspectionErr = errModerationUnresolvedItemReference
				continue
			}
			return ContentModerationInput{}, decoded, errors.New("source_extraction_limit")
		}
		text := source.text
		if cfg.Protection.DecodeBase64 {
			var n int
			var err error
			text, _, n, err = cfg.Protection.decodedSegments(text)
			decoded += n
			if err != nil || decoded > 24 {
				return ContentModerationInput{}, decoded, errors.New("encoded_inspection_limit")
			}
		}
		if strings.TrimSpace(text) == "" {
			continue
		}
		labelled := fmt.Sprintf("[%s message %d]\n%s", source.scope, source.messageIndex, text)
		if len(parts) > 0 {
			runes += 2 // separator between selected sources
		}
		runes += utf8.RuneCountInString(labelled)
		if runes > cfg.Protection.MaxInputRunes {
			return ContentModerationInput{}, decoded, errors.New("input_inspection_limit")
		}
		scopeRunes[source.scope] += utf8.RuneCountInString(text)
		parts = append(parts, labelled)
		if source.scope == "system" {
			systemParts = append(systemParts, text)
		} else {
			nonSystemParts = append(nonSystemParts, labelled)
		}
	}
	images := normalizeModerationImages(media.images)
	if len(images) > 16 {
		return ContentModerationInput{}, decoded, errors.New("image_inspection_limit")
	}
	if !cfg.moderationRoutingEnabled() && cfg.Engine == ContentModerationEngineTypeSafe && len(images) > 0 {
		inspectionErr = errors.New("audit_engine_does_not_inspect_images")
		images = nil
	}
	// Non-conversation endpoints (image prompts, System One, etc.) still carry
	// auditable text; the fallback is untruncated and does not strip reminders.
	conversation := input.Protocol == ContentModerationProtocolAnthropicMessages || input.Protocol == ContentModerationProtocolOpenAIChat || input.Protocol == ContentModerationProtocolOpenAIResponses || input.Protocol == ContentModerationProtocolOpenAICodexMemory || input.Protocol == ContentModerationProtocolGemini
	if input.Protocol != ContentModerationProtocolTypeSafeSystemOne {
		root := gjson.ParseBytes(input.Body)
		conversation = conversation || root.Get("messages").Exists() || root.Get("input").Exists() || root.Get("response.input").Exists() || root.Get("contents").Exists() || root.Get("traces").Exists()
	}
	if len(parts) == 0 && !conversation && scopes["current_user"] && media.skippedImages == 0 && len(images) == 0 {
		text := extractContentModerationInput(input.Protocol, input.Body, false).Text
		if cfg.Protection.DecodeBase64 {
			var err error
			text, _, decoded, err = cfg.Protection.decodedSegments(text)
			if err != nil {
				return ContentModerationInput{}, decoded, err
			}
		}
		if text != "" {
			scopeRunes["current_user"] = utf8.RuneCountInString(text)
			parts = append(parts, text)
			nonSystemParts = append(nonSystemParts, text)
		}
	}
	if inspectionErr != nil && (len(parts) > 0 || len(images) > 0) {
		parts = append(parts, moderationUnresolvedReferenceNote)
	}
	result := ContentModerationInput{Text: strings.Join(parts, "\n\n"), nonSystemText: strings.Join(nonSystemParts, "\n\n"), Images: images, scopeRunes: scopeRunes, incomplete: inspectionErr != nil}
	if len(systemParts) > 0 {
		digest := sha256.Sum256([]byte(strings.Join(systemParts, "\n\n")))
		result.systemHash = hex.EncodeToString(digest[:])
		result.sessionKey = strings.TrimSpace(input.SessionKey)
		if result.sessionKey == "" {
			result.sessionKey = moderationSessionKeyFromBody(input.Body)
		}
	}
	if result.IsEmpty() {
		if inspectionErr != nil || input.RealtimeEvent || media.skippedImages > 0 {
			return result, decoded, inspectionErr
		}
		return ContentModerationInput{}, decoded, errors.New("no_inspectable_input")
	}
	if utf8.RuneCountInString(result.Text) > cfg.Protection.MaxInputRunes {
		return ContentModerationInput{}, decoded, errors.New("input_inspection_limit")
	}
	return result, decoded, inspectionErr
}

func moderationSessionKeyFromBody(body []byte) string {
	if len(body) == 0 || !gjson.ValidBytes(body) {
		return ""
	}
	root := gjson.ParseBytes(body)
	for _, path := range []string{
		"session_id", "sessionId", "conversation_id", "conversationId", "conversation.id",
		"prompt_cache_key", "metadata.session_id", "metadata.sessionId", "metadata.conversation_id",
		"session.id", "session.metadata.session_id",
	} {
		if value := strings.TrimSpace(root.Get(path).String()); value != "" {
			return value
		}
	}
	return ""
}

func moderationChunks(text string, size int) ([]string, error) {
	if size < 1 {
		return nil, errors.New("inspection_chunk_size_invalid")
	}
	if text == "" {
		return []string{""}, nil
	}
	// Slice at rune boundaries without allocating a full []rune and a
	// second copy of every chunk for long-context requests.
	step := size - min(256, size/4)
	start, next, count := 0, 0, 0
	var chunks []string
	for pos := range text {
		if count == step {
			next = pos
		}
		if count == size {
			chunks = append(chunks, text[start:pos])
			start = next
			count -= step
		}
		count++
	}
	return append(chunks, text[start:]), nil
}

func moderationProtectionVersion(cfg *ContentModerationConfig) string {
	data, _ := json.Marshal(cfg)
	// A rule edit invalidates safe cache entries even when a channel URL stays the same.
	if path := os.Getenv("GUARD_RULE_EPOCH_FILE"); path != "" {
		//nolint:gosec // Operator-configured rule epoch path, never request input.
		epoch, err := os.ReadFile(path)
		if err != nil {
			return "unavailable-" + fmt.Sprint(time.Now().UnixNano())
		}
		data = append(data, epoch...)
	}
	if cfg.Protection.ChunkTokens > 0 {
		data = append(data, []byte(qwenguardtokenizer.Revision)...)
	}
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}

func moderationProtectionKey(input ContentModerationCheckInput, cfg *ContentModerationConfig, content ContentModerationInput) string {
	bodyDigest := sha256.Sum256(input.Body)
	data, _ := json.Marshal([]any{moderationProtectionVersion(cfg), cfg.moderationChannelID, input.UserID, input.APIKeyID,
		input.GroupID, input.Provider, input.Protocol, input.Model, input.Endpoint, bodyDigest, content.Hash()})
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}

type moderationCachedResult struct {
	result  *moderationAPIResult
	expires time.Time
}
type moderationFlight struct {
	done   chan struct{}
	result *moderationAPIResult
	err    error
}
type moderationResultCache struct {
	mu      sync.Mutex
	entries map[string]moderationCachedResult
	flights map[string]*moderationFlight
}

// A system prompt is reusable only when the caller supplied a stable session
// key and the exact prompt hash has already passed under the same policy and
// channel. The cache stores hashes and timestamps only, never prompt text.
type moderationSystemPromptCache struct {
	mu      sync.Mutex
	entries map[string]time.Time
}

func (c *moderationSystemPromptCache) contains(key string) bool {
	if c == nil || key == "" {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		return false
	}
	expires, ok := c.entries[key]
	if !ok || !time.Now().Before(expires) {
		delete(c.entries, key)
		return false
	}
	return true
}

func (c *moderationSystemPromptCache) store(key string, ttl time.Duration) {
	if c == nil || key == "" || ttl <= 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[string]time.Time)
	}
	c.entries[key] = time.Now().Add(ttl)
}

func cloneModerationResult(r *moderationAPIResult) *moderationAPIResult {
	if r == nil {
		return nil
	}
	copy := *r
	copy.CategoryScores = cloneFloatMap(r.CategoryScores)
	if r.EngineMeta != nil {
		meta := *r.EngineMeta
		meta.UncertainCategories = cloneFloatMap(r.EngineMeta.UncertainCategories)
		copy.EngineMeta = &meta
	}
	return &copy
}

// Waiting callers have independent cancellation. Only fully successful
// evaluations enter the bounded cache; no input text or credentials are kept.
func (c *moderationResultCache) evaluate(ctx context.Context, key string, p ContentModerationProtectionConfig, fn func() (*moderationAPIResult, error)) (*moderationAPIResult, bool, error) {
	if !p.CacheEnabled {
		r, err := fn()
		return r, false, err
	}
	c.mu.Lock()
	if c.entries == nil {
		c.entries = map[string]moderationCachedResult{}
		c.flights = map[string]*moderationFlight{}
	}
	if cached, ok := c.entries[key]; ok && time.Now().Before(cached.expires) {
		result := cloneModerationResult(cached.result)
		c.mu.Unlock()
		return result, true, nil
	}
	if flight, ok := c.flights[key]; ok {
		c.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, false, ctx.Err()
		case <-flight.done:
			return cloneModerationResult(flight.result), true, flight.err
		}
	}
	if len(c.flights) >= p.CacheMaxEntries {
		c.mu.Unlock()
		return nil, false, errors.New("inspection_capacity_limit")
	}
	flight := &moderationFlight{done: make(chan struct{})}
	c.flights[key] = flight
	c.mu.Unlock()
	result, err := fn()
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.flights, key)
	flight.result, flight.err = cloneModerationResult(result), err
	if err == nil && result != nil && (result.EngineMeta == nil || result.EngineMeta.InspectionComplete) {
		for len(c.entries) >= p.CacheMaxEntries {
			oldest, at := "", time.Time{}
			for k, entry := range c.entries {
				if oldest == "" || entry.expires.Before(at) {
					oldest, at = k, entry.expires
				}
			}
			delete(c.entries, oldest)
		}
		c.entries[key] = moderationCachedResult{cloneModerationResult(result), time.Now().Add(time.Duration(p.CacheTTLSec) * time.Second)}
	}
	close(flight.done)
	return result, false, err
}

func protectedModerationScores(cfg *ContentModerationConfig, scores map[string]float64) (bool, string, float64) {
	thresholds := cloneFloatMap(cfg.Thresholds)
	if protectedModerationEnabled(cfg) && cfg.Engine == ContentModerationEngineTypeSafe {
		for _, rule := range cfg.Protection.SemanticRules {
			thresholds["custom_"+rule.ID] = rule.Threshold
		}
	}
	if protectedModerationEnabled(cfg) {
		for name, threshold := range thresholds {
			if threshold < cfg.Protection.MinBlockScore {
				thresholds[name] = cfg.Protection.MinBlockScore
			}
		}
	}
	flagged, category, score := evaluateModerationScores(scores, thresholds)
	for name, threshold := range thresholds {
		if value, ok := scores[name]; ok && value >= threshold {
			flagged = true
			if value >= score {
				category, score = name, value
			}
		}
	}
	return flagged, category, score
}

// Scores are provider estimates, not calibrated probabilities. The band above
// a category threshold but below the configured blocking floor is observable
// uncertainty and never writes a risk hash or applies violation penalties.
func moderationUncertainScores(cfg *ContentModerationConfig, scores map[string]float64) map[string]float64 {
	if !protectedModerationEnabled(cfg) {
		return nil
	}
	thresholds := cloneFloatMap(cfg.Thresholds)
	if cfg.Engine == ContentModerationEngineTypeSafe {
		for _, rule := range cfg.Protection.SemanticRules {
			thresholds["custom_"+rule.ID] = rule.Threshold
		}
	}
	var uncertain map[string]float64
	for name, threshold := range thresholds {
		if score, ok := scores[name]; ok && score >= threshold && score < cfg.Protection.MinBlockScore {
			if uncertain == nil {
				uncertain = make(map[string]float64)
			}
			uncertain[name] = score
		}
	}
	return uncertain
}

func (s *ContentModerationService) callProtectedModeration(ctx context.Context, input ContentModerationCheckInput, cfg *ContentModerationConfig, content ContentModerationInput, track bool) (*moderationAPIResult, error) {
	if !protectedModerationEnabled(cfg) {
		return s.callModeration(ctx, cfg, content.ModerationInput(), track)
	}
	if cfg.Protection.DeadlineMS <= 0 {
		cfg.Protection.normalize()
	}
	ctx, cancelBudget := context.WithTimeout(ctx, time.Duration(cfg.Protection.DeadlineMS)*time.Millisecond)
	defer cancelBudget()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if cfg.moderationRoutingEnabled() {
		return s.routeModeration(ctx, cfg, content.Images, func(ctx context.Context, channel *ContentModerationConfig) (*moderationAPIResult, error) {
			hadImages := len(content.Images) > 0
			prepared := applyModerationChannelInspection(content, channel.Protection)
			prepared, _ = s.prepareModerationSystemContent(input, channel, prepared)
			if prepared.IsEmpty() {
				if hadImages {
					return nil, moderationRequestError("image_only_input")
				}
				return emptyModerationResult(channel, prepared), nil
			}
			return s.evaluateProtectedChannel(ctx, input, channel, prepared, track)
		})
	}
	hadImages := len(content.Images) > 0
	content = applyModerationChannelInspection(content, cfg.Protection)
	content, _ = s.prepareModerationSystemContent(input, cfg, content)
	if content.IsEmpty() {
		if hadImages {
			return nil, moderationRequestError("image_only_input")
		}
		return emptyModerationResult(cfg, content), nil
	}
	return s.evaluateProtectedChannel(ctx, input, cfg, content, track)
}

func applyModerationChannelInspection(content ContentModerationInput, protection ContentModerationProtectionConfig) ContentModerationInput {
	if !protection.ExcludeImages || len(content.Images) == 0 {
		return content
	}
	content.skippedImages += len(content.Images)
	content.Images = nil
	return content
}

func moderationSystemPromptCacheKey(input ContentModerationCheckInput, cfg *ContentModerationConfig, content ContentModerationInput) string {
	if cfg == nil || content.systemHash == "" || strings.TrimSpace(content.sessionKey) == "" {
		return ""
	}
	data, _ := json.Marshal([]any{moderationProtectionVersion(cfg), cfg.moderationChannelID, input.UserID, input.APIKeyID, input.GroupID, input.Provider, input.Model, content.sessionKey, content.systemHash})
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}

func (s *ContentModerationService) prepareModerationSystemContent(input ContentModerationCheckInput, cfg *ContentModerationConfig, content ContentModerationInput) (ContentModerationInput, string) {
	if content.incomplete {
		return content, ""
	}
	cacheKey := moderationSystemPromptCacheKey(input, cfg, content)
	if cacheKey == "" || !s.systemPromptCache.contains(cacheKey) {
		return content, cacheKey
	}
	content.Text = content.nonSystemText
	if content.scopeRunes != nil {
		content.scopeRunes = cloneIntMap(content.scopeRunes)
		content.scopeRunes["system"] = 0
	}
	return content, cacheKey
}

func emptyModerationResult(cfg *ContentModerationConfig, content ContentModerationInput) *moderationAPIResult {
	result := &moderationAPIResult{CategoryScores: map[string]float64{}, EngineMeta: &ContentModerationEngineMeta{InspectionComplete: true}}
	if cfg != nil {
		result.EngineMeta.Engine, result.EngineMeta.Model = cfg.Engine, cfg.Model
	}
	result.EngineMeta.SkippedImages = content.skippedImages
	return result
}

// A channel inherits the same remote deadline across queueing, retries,
// image checks and failover. Only the per-attempt timeout is renewed.
func (s *ContentModerationService) evaluateProtectedChannel(ctx context.Context, input ContentModerationCheckInput, cfg *ContentModerationConfig, content ContentModerationInput, track bool) (*moderationAPIResult, error) {
	key := moderationProtectionKey(input, cfg, content)
	systemKey := moderationSystemPromptCacheKey(input, cfg, content)
	result, hit, err := s.protectionCache.evaluate(ctx, key, cfg.Protection, func() (*moderationAPIResult, error) {
		var chunks []string
		var err error
		if cfg.Engine == ContentModerationEngineAliyun {
			chunks, err = configuredModerationChunks(content.Text, cfg.Protection)
		} else if cfg.Engine == ContentModerationEngineQwenGuard && cfg.Protection.ChunkTokens > 0 {
			chunks, err = qwenguardtokenizer.Split(ctx, content.Text, cfg.Protection.ChunkTokens, cfg.Protection.MaxChunks, cfg.Protection.OverlapTokens)
		} else {
			chunks, err = configuredModerationChunks(content.Text, cfg.Protection)
		}
		if err != nil {
			return nil, err
		}
		combined := &moderationAPIResult{CategoryScores: map[string]float64{}}
		// The legacy API input selects one image. Give every protected image its
		// own evaluation instead of silently sampling or rejecting two screenshots.
		total := max(len(chunks), len(content.Images))
		combined.EngineMeta = &ContentModerationEngineMeta{Engine: cfg.Engine, Model: cfg.Model, TotalChunks: total, SkippedImages: content.skippedImages}
		incomplete := func(err error) (*moderationAPIResult, error) {
			meta := combined.EngineMeta
			meta.InspectionComplete = false
			meta.FinalAssessment = "incomplete"
			meta.FailureReason = moderationFailureReason(err)
			var chunkFailure *moderationChunkFailure
			if errors.As(err, &chunkFailure) {
				meta.FailureChunkIndex = chunkFailure.Index
			}
			if flagged, _, _ := protectedModerationResult(cfg, combined); flagged {
				// A subsequent failure must not erase evidence or allow a
				// reroute when a remaining image could require a hard block.
				combined.requireBlock = true
				meta.FinalAssessment = "blocked_partial"
				return combined, nil
			}
			return combined, err
		}
		// Aliyun chunks run one at a time per inbound request. The provider RPM
		// limiter is shared across all requests, so launching every chunk at once
		// reserves future rate slots for long prompts and can leave short prompts
		// queued behind them. Separate requests still use configured concurrency.
		for index := 0; index < total; index++ {
			if err := ctx.Err(); err != nil {
				return incomplete(&moderationChunkFailure{Index: index + 1, Err: err})
			}
			text := ""
			if index < len(chunks) {
				text = chunks[index]
			}
			chunk := ContentModerationInput{Text: text}
			if index < len(content.Images) {
				chunk.Images = content.Images[index : index+1]
			}
			// Check the exact chunk fingerprint before contacting the provider.
			// A previously flagged chunk is a deterministic hard stop and must not
			// be re-submitted just because the surrounding conversation changed.
			if cfg.PreHashCheckEnabled && s.hashCache != nil && !chunk.IsEmpty() {
				chunkHash := chunk.Hash()
				matched, hashErr := s.hashCache.HasFlaggedInputHash(ctx, chunkHash)
				if hashErr != nil {
					slog.Warn("content_moderation.chunk_hash_check_failed", "channel_id", cfg.moderationChannelID, "error", hashErr)
				}
				if matched {
					combined.Flagged = true
					combined.requireBlock = true
					combined.HighestCategory = "hash"
					combined.HighestScore = 1
					combined.CategoryScores["hash"] = 1
					combined.EngineMeta.InspectedChunks = index
					combined.EngineMeta.FinalAssessment = "blocked_hash"
					combined.EngineMeta.InspectionComplete = true
					break
				}
			}
			part, err := s.callModeration(ctx, cfg, chunk.ModerationInput(), track)
			if err != nil {
				return incomplete(&moderationChunkFailure{Index: index + 1, Err: err})
			}
			mergeProtectedModerationPart(combined, part)
			if cfg.PreHashCheckEnabled && s.hashCache != nil {
				chunkFlagged, _, _ := protectedModerationResult(cfg, part)
				if chunkFlagged {
					if hashErr := s.hashCache.RecordFlaggedInputHash(ctx, chunk.Hash()); hashErr != nil {
						slog.Warn("content_moderation.record_chunk_hash_failed", "channel_id", cfg.moderationChannelID, "error", hashErr)
					}
				}
			}
			combined.EngineMeta.InspectedChunks = index + 1
			combined.EngineMeta.TotalChunks = total
			combined.EngineMeta.InspectionComplete = index+1 == total
			combined.EngineMeta.FinalAssessment = "complete"
			if !combined.EngineMeta.InspectionComplete {
				combined.EngineMeta.FinalAssessment = "partial"
			}
			if flagged, _, _ := protectedModerationResult(cfg, combined); flagged &&
				(cfg.Engine != ContentModerationEngineAliyun || combined.requireBlock) {
				combined.EngineMeta.FinalAssessment = "blocked_early"
				break
			}
		}
		if flagged, _, _ := protectedModerationResult(cfg, combined); !flagged {
			if err := ctx.Err(); err != nil {
				return incomplete(err)
			}
			if !combined.EngineMeta.InspectionComplete {
				return incomplete(errors.New("inspection_incomplete"))
			}
		}
		return combined, nil
	})
	if result != nil {
		if result.EngineMeta == nil {
			result.EngineMeta = &ContentModerationEngineMeta{Engine: cfg.Engine}
		}
		result.EngineMeta.CacheHit = hit
		result.EngineMeta.InputScope = cfg.Protection.InputScope
		result.EngineMeta.InputScopes = append([]string(nil), effectiveModerationInputScopes(cfg.Protection)...)
		result.EngineMeta.InputRunes = utf8.RuneCountInString(content.Text)
		result.EngineMeta.PolicyVersion = moderationProtectionVersion(cfg)
		systemFlagged, _, _ := protectedModerationResult(cfg, result)
		if systemKey != "" && err == nil && !systemFlagged && result.EngineMeta.InspectionComplete {
			s.systemPromptCache.store(systemKey, time.Duration(cfg.Protection.CacheTTLSec)*time.Second)
		}
	}
	return result, err
}

func mergeProtectedModerationPart(combined, part *moderationAPIResult) {
	for category, value := range part.CategoryScores {
		if value > combined.CategoryScores[category] {
			combined.CategoryScores[category] = value
		}
	}
	combined.Flagged = combined.Flagged || part.Flagged
	combined.requireBlock = combined.requireBlock || part.requireBlock
	combined.reviewSuggested = combined.reviewSuggested || part.reviewSuggested
	if part.HighestScore > combined.HighestScore {
		combined.HighestCategory, combined.HighestScore = part.HighestCategory, part.HighestScore
	}
	if part.EngineMeta != nil {
		meta := *combined.EngineMeta
		if part.EngineMeta.Engine != "" {
			meta.Engine = part.EngineMeta.Engine
		}
		if part.EngineMeta.Model != "" {
			meta.Model = part.EngineMeta.Model
		}
		meta.ReviewSuggested = meta.ReviewSuggested || part.EngineMeta.ReviewSuggested
		meta.SkippedImages += part.EngineMeta.SkippedImages
		combined.EngineMeta = &meta
	}
}

func protectedModerationResult(cfg *ContentModerationConfig, result *moderationAPIResult) (bool, string, float64) {
	if result != nil && result.requireBlock {
		category, score := result.HighestCategory, result.HighestScore
		if category == "" {
			category, score = "hash", 1
		}
		return true, category, score
	}
	flagged, category, score := protectedModerationScores(cfg, result.CategoryScores)
	if (cfg.Engine == ContentModerationEngineQwenGuard || cfg.Engine == ContentModerationEngineBailian || cfg.Engine == ContentModerationEngineAliyun) && result.Flagged {
		return true, result.HighestCategory, result.HighestScore
	}
	return flagged, category, score
}
