package service

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
)

// KiroPublicErrorPassthroughExtraKey is an administrator trust decision for one
// Anthropic API-key relay account, not a request-controlled passthrough switch.
const KiroPublicErrorPassthroughExtraKey = "kiro_public_error_passthrough"

const kiroExplicitSessionHeader = "X-Kiro-Session-Id"

const (
	kiroPublicErrorMaxBodyBytes = 64 * 1024
	kiroPublicErrorMaxMessage   = 8192
	kiroPublicErrorMaxTags      = 128
	kiroPublicErrorMaxRuleIDs   = 126
	kiroPublicErrorMaxRuleID    = 64
)

// IsKiroPublicErrorPassthroughEnabled defaults off, including malformed values.
// Native Kiro providers and other platforms do not use this relay-only setting.
func (a *Account) IsKiroPublicErrorPassthroughEnabled() bool {
	return a != nil && a.Platform == PlatformAnthropic && a.Type == AccountTypeAPIKey &&
		a.getExtraBool(KiroPublicErrorPassthroughExtraKey)
}

// Preserve the caller's explicit identity for the same trusted Kiro relay that
// opts into public errors. Do not parse, join, filter or invent IDs here: Kiro
// rejects repeated/invalid values and header/metadata disagreement itself.
// Run after account header overrides so an explicit caller value cannot be
// replaced by a configured value that would hide those conflicts.
func preserveKiroExplicitSessionHeader(c *gin.Context, account *Account, destination http.Header) {
	if !account.IsKiroPublicErrorPassthroughEnabled() || destination == nil ||
		c == nil || c.Request == nil || c.Request.URL == nil || c.Request.URL.Path != "/v1/messages" {
		return
	}
	var values []string
	found := false
	for key, incoming := range c.Request.Header {
		if strings.EqualFold(key, kiroExplicitSessionHeader) {
			found = true
			values = append(values, incoming...)
		}
	}
	if !found {
		return
	}
	for key := range destination {
		if strings.EqualFold(key, kiroExplicitSessionHeader) {
			delete(destination, key)
		}
	}
	destination[kiroExplicitSessionHeader] = values
}

// Only this validated public projection is retained across failover. It never
// contains an account pointer, credentials, raw response JSON or usage metadata.
type kiroPublicErrorFields struct {
	code, source, message string
	tags, ruleIDs         []string
}

func captureKiroPublicError(account *Account, err error) {
	var failover *UpstreamFailoverError
	if errors.As(err, &failover) && failover != nil {
		// Always overwrite: an error reused by another attempt must not inherit
		// the previous account's trust decision or public fields.
		failover.kiroPublicError = parseKiroPublicError(account, failover.ResponseBody)
	}
}

func parseKiroPublicError(account *Account, body []byte) *kiroPublicErrorFields {
	if !account.IsKiroPublicErrorPassthroughEnabled() || len(body) > kiroPublicErrorMaxBodyBytes || !utf8.Valid(body) {
		return nil
	}
	root, ok := kiroPublicErrorObject(body)
	if !ok || !kiroPublicErrorStringEquals(root["type"], "error") {
		return nil
	}
	fields, ok := kiroPublicErrorObject(root["error"])
	if !ok || !kiroPublicErrorStringEquals(fields["type"], "permission_error") {
		return nil
	}
	var projected kiroPublicErrorFields
	if json.Unmarshal(fields["code"], &projected.code) != nil ||
		json.Unmarshal(fields["source"], &projected.source) != nil ||
		json.Unmarshal(fields["message"], &projected.message) != nil ||
		json.Unmarshal(fields["tags"], &projected.tags) != nil ||
		len(projected.tags) < 2 || len(projected.tags) > kiroPublicErrorMaxTags ||
		!kiroPublicErrorMessageValid(projected.message) {
		return nil
	}
	if raw, exists := fields["rule_ids"]; exists {
		if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) || json.Unmarshal(raw, &projected.ruleIDs) != nil ||
			len(projected.ruleIDs) > kiroPublicErrorMaxRuleIDs {
			return nil
		}
	}
	allowedTags := make(map[string]bool, 2+len(projected.ruleIDs))
	switch projected.source {
	case "local":
		allowedTags["local_interception"] = true
		switch projected.code {
		case "local_session_blocked":
			if len(projected.ruleIDs) != 0 {
				return nil
			}
			allowedTags["local:session_blocked"] = true
		case "local_screening_rule_blocked", "local_reasoning_extraction_blocked":
			allowedTags["local:"+projected.code] = true
			for _, id := range projected.ruleIDs {
				if !kiroPublicErrorRuleIDValid(id) || sanitizeOpenAIPassthroughClientErrorText(account, id) != id ||
					allowedTags["local:rule:"+id] {
					return nil
				}
				allowedTags["local:rule:"+id] = true
			}
		default:
			return nil
		}
	case "upstream":
		if len(projected.ruleIDs) != 0 {
			return nil
		}
		switch projected.code {
		case "upstream_cyber", "upstream_bio", "upstream_reasoning_extraction", "content_filtered", "selected_model_cannot_continue",
			"model_access_restricted", "configured_upstream_risk_marker":
		default:
			return nil
		}
		allowedTags["upstream_error"] = true
		allowedTags["upstream:"+strings.TrimPrefix(projected.code, "upstream_")] = true
		// This optional public tag describes only the Kiro request policy.
		allowedTags["policy:request_stopped"] = false
	default:
		return nil
	}
	seen := make(map[string]bool, len(projected.tags))
	for _, tag := range projected.tags {
		if _, allowed := allowedTags[tag]; !allowed || seen[tag] {
			return nil
		}
		seen[tag] = true
	}
	for tag, required := range allowedTags {
		if required && !seen[tag] {
			return nil
		}
	}
	projected.message = sanitizeOpenAIPassthroughClientErrorText(account, projected.message)
	if !kiroPublicErrorMessageValid(projected.message) {
		return nil
	}
	return &projected
}

// Reject duplicate keys instead of interpreting them differently from the
// existing gjson-based classification and rule matching code.
func kiroPublicErrorObject(body []byte) (map[string]json.RawMessage, bool) {
	decoder := json.NewDecoder(bytes.NewReader(body))
	opening, err := decoder.Token()
	if err != nil || opening != json.Delim('{') {
		return nil, false
	}
	object := make(map[string]json.RawMessage)
	for decoder.More() {
		key, err := decoder.Token()
		name, ok := key.(string)
		if err != nil || !ok {
			return nil, false
		}
		if _, duplicate := object[name]; duplicate {
			return nil, false
		}
		var value json.RawMessage
		if decoder.Decode(&value) != nil {
			return nil, false
		}
		object[name] = value
	}
	closing, err := decoder.Token()
	if err != nil || closing != json.Delim('}') {
		return nil, false
	}
	if _, err = decoder.Token(); err != io.EOF {
		return nil, false
	}
	return object, true
}

func kiroPublicErrorStringEquals(raw json.RawMessage, expected string) bool {
	var value string
	return json.Unmarshal(raw, &value) == nil && value == expected
}

func kiroPublicErrorMessageValid(message string) bool {
	if strings.TrimSpace(message) == "" || len(message) > kiroPublicErrorMaxMessage || !utf8.ValidString(message) {
		return false
	}
	for _, r := range message {
		if unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' {
			return false
		}
	}
	return true
}

func kiroPublicErrorRuleIDValid(id string) bool {
	if len(id) == 0 || len(id) > kiroPublicErrorMaxRuleID {
		return false
	}
	for _, b := range []byte(id) {
		if (b < 'a' || b > 'z') && (b < 'A' || b > 'Z') && (b < '0' || b > '9') && b != '_' && b != '-' {
			return false
		}
	}
	return true
}

// WriteKiroPublicErrorResponse is for an already-decided, passthrough_body=true
// terminal response. It makes no routing, retry, scheduling or billing decision.
func (e *UpstreamFailoverError) WriteKiroPublicErrorResponse(c *gin.Context, status int, streamStarted bool) bool {
	if e == nil {
		return false
	}
	return writeKiroPublicErrorResponse(c, status, e.kiroPublicError, streamStarted)
}

func writeKiroPublicErrorResponse(c *gin.Context, status int, fields *kiroPublicErrorFields, streamStarted bool) bool {
	// Other protocol adapters have different terminal schemas. Keep their old
	// behavior until they have their own separately reviewed field projection.
	if fields == nil || c == nil || c.Request == nil || c.Request.URL == nil || c.Request.URL.Path != "/v1/messages" {
		return false
	}
	errorPayload := gin.H{
		"type": "permission_error", "message": fields.message,
		"code": fields.code, "source": fields.source, "tags": fields.tags,
	}
	if len(fields.ruleIDs) > 0 {
		errorPayload["rule_ids"] = fields.ruleIDs
	}
	payload := gin.H{"type": "error", "error": errorPayload}
	if streamStarted || gatewaySSEStarted(c) {
		MarkOpsStreamError(c, "permission_error", fields.message, status)
		c.SSEvent("error", payload)
		c.Writer.Flush()
	} else {
		c.JSON(status, payload)
	}
	return true
}
