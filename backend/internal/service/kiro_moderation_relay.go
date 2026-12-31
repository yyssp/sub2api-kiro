package service

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
)

const (
	kiroUserHeader                          = "X-Kiro-User-Id"
	kiroGroupHeader                         = "X-Kiro-Group-Id"
	kiroModerationStop GatewayFailureReason = "kiro_moderation_stop"
)

// The outbound account, never the client, selects a trusted relay.
func kiroModerationMode(account *Account) string {
	if account == nil || account.Platform != PlatformAnthropic || account.Type != AccountTypeAPIKey {
		return ""
	}
	mode, _ := account.Extra["kiro_moderation_mode"].(string)
	if mode == "origin" || mode == "relay" {
		return mode
	}
	return ""
}

func singleKiroHeader(header http.Header, name string) string {
	found := false
	var value string
	for k, values := range header {
		if !strings.EqualFold(k, name) {
			continue
		}
		if found || len(values) != 1 {
			return ""
		}
		value = strings.TrimSpace(values[0])
		found = true
	}
	return value
}

func canonicalKiroID(value string) bool {
	id, err := strconv.ParseInt(value, 10, 64)
	return err == nil && id > 0 && strconv.FormatInt(id, 10) == value
}

// Origin binds the authenticated B principal. Relay accepts that pair only on
// its dedicated B ingress key. Never substitute the shared relay user's ID.
func setKiroModerationIdentity(c *gin.Context, account *Account, dst http.Header) {
	mode := kiroModerationMode(account)
	if mode == "" || dst == nil {
		return
	}
	for name := range dst {
		if strings.EqualFold(name, kiroUserHeader) || strings.EqualFold(name, kiroGroupHeader) {
			delete(dst, name)
		}
	}
	if c == nil || c.Request == nil {
		return
	}
	value, _ := c.Get("api_key")
	key, ok := value.(*APIKey)
	if !ok || key == nil || key.ID <= 0 {
		return
	}
	var user, group string
	if mode == "origin" {
		if key.UserID <= 0 || key.GroupID == nil || *key.GroupID <= 0 {
			return
		}
		user, group = strconv.FormatInt(key.UserID, 10), strconv.FormatInt(*key.GroupID, 10)
	} else {
		trusted, _ := account.Extra["kiro_moderation_ingress_key_id"].(string)
		if trusted != strconv.FormatInt(key.ID, 10) {
			return
		}
		user = singleKiroHeader(c.Request.Header, kiroUserHeader)
		group = singleKiroHeader(c.Request.Header, kiroGroupHeader)
		if !canonicalKiroID(user) || !canonicalKiroID(group) {
			return
		}
	}
	dst.Set(kiroUserHeader, user)
	dst.Set(kiroGroupHeader, group)
}

// Only terminal, request-scoped policy decisions on configured relays can
// suppress failover. Never classify capacity errors by their message text.
func kiroModerationRefusal(account *Account, resp *http.Response) *UpstreamFailoverError {
	if resp == nil || (resp.StatusCode != 400 && resp.StatusCode != 403) || kiroModerationMode(account) == "" ||
		singleKiroHeader(resp.Header, "X-Should-Retry") != "false" {
		return nil
	}
	source := singleKiroHeader(resp.Header, "X-Error-Source")
	code := singleKiroHeader(resp.Header, "X-Error-Code")
	switch source {
	case "local":
		switch code {
		case "local_screening_rule_blocked", "local_reasoning_extraction_blocked", "local_session_blocked", "content_policy_violation":
		default:
			return nil
		}
	case "upstream":
		switch code {
		case "content_filtered", "selected_model_cannot_continue", "configured_upstream_risk_marker", "model_access_restricted", "upstream_cyber", "upstream_cyber_policy":
		default:
			return nil
		}
	default:
		return nil
	}
	header := make(http.Header)
	header.Set("X-Should-Retry", "false")
	header.Set("X-Error-Source", source)
	header.Set("X-Error-Code", code)
	return &UpstreamFailoverError{StatusCode: resp.StatusCode, ResponseHeaders: header, NextAccountAction: NextAccountStop,
		Stage: GatewayFailureStageRequestCompatibility, Scope: GatewayFailureScopeRequest, Reason: kiroModerationStop}
}

// Only relay the allowlisted contract. Private upstream response bodies and
// rule IDs are deliberately omitted.
func (e *UpstreamFailoverError) IsKiroModerationStop() bool {
	return e != nil && e.Reason == kiroModerationStop && e.NextAccountAction == NextAccountStop && (e.StatusCode == 400 || e.StatusCode == 403)
}
