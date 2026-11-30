package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// Metadata is held until content or a terminal event, so failed attempts never
// splice message_start from one account onto the successful account's response.
type anthropicStreamGuard struct {
	pending bytes.Buffer
	limit   int
	started bool
}

func (g *anthropicStreamGuard) stage(event string, commit bool) (string, error) {
	if g.started {
		return event, nil
	}
	if len(event) > g.limit-g.pending.Len() {
		return "", fmt.Errorf("%w: pre-output buffer exceeded %d bytes", errSSETransportLimit, g.limit)
	}
	_, _ = g.pending.WriteString(event)
	if !commit {
		return "", nil
	}
	g.started = true
	out := g.pending.String()
	g.pending = bytes.Buffer{}
	return out, nil
}

func anthropicStreamSemanticOutput(data string) bool {
	r := gjson.Parse(data)
	switch r.Get("type").String() {
	case "content_block_delta":
		for _, key := range []string{"text", "thinking", "partial_json"} {
			if r.Get("delta."+key).String() != "" {
				return true
			}
		}
	case "content_block_start":
		b := r.Get("content_block")
		switch b.Get("type").String() {
		case "tool_use", "server_tool_use", "redacted_thinking":
			return true
		}
		return b.Get("text").String() != "" || b.Get("thinking").String() != ""
	}
	return false
}

func anthropicSSEErrorStatus(data string) int {
	for _, key := range []string{"status", "status_code", "error.status", "error.status_code", "error.code"} {
		if status := int(gjson.Get(data, key).Int()); status >= 400 && status <= 599 {
			return status
		}
	}
	switch gjson.Get(data, "error.type").String() {
	case "rate_limit_error":
		return http.StatusTooManyRequests
	case "overloaded_error":
		return 529
	case "authentication_error":
		return http.StatusUnauthorized
	case "permission_error":
		return http.StatusForbidden
	case "invalid_request_error":
		return http.StatusBadRequest
	case "not_found_error":
		return http.StatusNotFound
	}
	return http.StatusBadGateway
}

func (s *GatewayService) anthropicPassthroughStreamFailure(ctx context.Context, c *gin.Context, account *Account, resp *http.Response, model, data string, started bool) error {
	status := anthropicSSEErrorStatus(data)
	if data == "" {
		data = `{"type":"error","error":{"type":"upstream_disconnected","message":"upstream stream ended before output"}}`
	}
	if !started && s.rateLimitService != nil {
		s.rateLimitService.HandleUpstreamError(ctx, account, status, resp.Header, []byte(data), model)
	}
	appendOpsUpstreamError(c, OpsUpstreamErrorEvent{ProxyID: opsUpstreamProxyID(account), ProxyName: opsUpstreamProxyName(account), Platform: account.Platform, AccountID: account.ID, AccountName: account.Name, UpstreamStatusCode: status, UpstreamRequestID: resp.Header.Get("x-request-id"), Kind: "stream_error", Message: sanitizeUpstreamErrorMessage(extractUpstreamErrorMessage([]byte(data)))})
	if !started {
		return &UpstreamFailoverError{StatusCode: status, ResponseBody: []byte(data), RetryableOnSameAccount: status == http.StatusBadGateway}
	}
	// The handler writes one public error. Never forward the upstream error and
	// append another fallback, or retry after content has reached the client.
	return fmt.Errorf("upstream SSE error after output (status %d)", status)
}

func anthropicStreamDisconnectBody(reason string) string {
	data, _ := json.Marshal(map[string]any{"type": "error", "error": map[string]string{"type": "upstream_disconnected", "message": reason}})
	return strings.TrimSpace(string(data))
}

// Per-strategy overrides keep retry policy distinct from usage arithmetic.
type CacheStreamPolicy struct {
	PreOutputRetryEnabled     *bool `json:"pre_output_retry_enabled,omitempty"`
	FirstOutputTimeoutSeconds *int  `json:"first_output_timeout_seconds,omitempty"`
}

func (p *cacheEmulationPlan) streamGuardSettings() (bool, int) {
	retry, timeout := true, 120
	if p != nil && p.policyConfig().Stream != nil {
		cfg := p.policyConfig().Stream
		if cfg.PreOutputRetryEnabled != nil {
			retry = *cfg.PreOutputRetryEnabled
		}
		if cfg.FirstOutputTimeoutSeconds != nil {
			timeout = *cfg.FirstOutputTimeoutSeconds
		}
	}
	return retry, timeout
}
