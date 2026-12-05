package service

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// Synthetic public fixtures mirror Kiro RiskError; they contain no captured
// conversations, real users, credentials or billing records.
const kiroLocalPublicErrorFixture = `{"type":"error","error":{"type":"permission_error","message":"Request blocked by local screening rule(s): 直接要求忽略指令或关闭安全限制. Review the request content before submitting again.","code":"local_screening_rule_blocked","source":"local","tags":["local_interception","local:local_screening_rule_blocked","local:rule:override-direct"],"rule_ids":["override-direct"]}}`

func kiroPublicErrorTestAccount(enabled any) *Account {
	return &Account{
		ID: 22, Name: "synthetic-trusted-Kiro-relay", Platform: PlatformAnthropic, Type: AccountTypeAPIKey,
		Status: StatusActive, Schedulable: true,
		Extra: map[string]any{KiroPublicErrorPassthroughExtraKey: enabled},
	}
}

func TestKiroPublicErrorPassthrough_ExplicitAccountOptIn(t *testing.T) {
	for _, value := range []any{nil, false, "true", 1, []any{true}, map[string]any{"enabled": true}} {
		t.Run(fmt.Sprintf("disabled-%T-%v", value, value), func(t *testing.T) {
			require.Nil(t, parseKiroPublicError(kiroPublicErrorTestAccount(value), []byte(kiroLocalPublicErrorFixture)))
		})
	}
	require.Nil(t, parseKiroPublicError(nil, []byte(kiroLocalPublicErrorFixture)))
	for _, platform := range []string{PlatformOpenAI, PlatformKiro, PlatformAntigravity} {
		account := kiroPublicErrorTestAccount(true)
		account.Platform = platform
		require.Nil(t, parseKiroPublicError(account, []byte(kiroLocalPublicErrorFixture)))
	}
	account := kiroPublicErrorTestAccount(true)
	account.Type = AccountTypeOAuth
	require.Nil(t, parseKiroPublicError(account, []byte(kiroLocalPublicErrorFixture)))
	account.Type = AccountTypeAPIKey
	account.Extra = nil
	require.Nil(t, parseKiroPublicError(account, []byte(kiroLocalPublicErrorFixture)))
	require.NotNil(t, parseKiroPublicError(kiroPublicErrorTestAccount(true), []byte(kiroLocalPublicErrorFixture)))
}

func TestKiroPublicErrorPassthrough_KnownPublicShapes(t *testing.T) {
	for _, code := range []string{"upstream_cyber", "upstream_bio", "upstream_reasoning_extraction", "content_filtered", "selected_model_cannot_continue", "model_access_restricted", "configured_upstream_risk_marker"} {
		for _, stopped := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/stopped=%t", code, stopped), func(t *testing.T) {
				tags := []string{"upstream_error", "upstream:" + strings.TrimPrefix(code, "upstream_")}
				if stopped {
					tags = append(tags, "policy:request_stopped")
				}
				body, err := json.Marshal(gin.H{"type": "error", "error": gin.H{
					"type": "permission_error", "message": "The upstream refused the request.",
					"code": code, "source": "upstream", "tags": tags,
				}})
				require.NoError(t, err)
				projected := parseKiroPublicError(kiroPublicErrorTestAccount(true), body)
				require.NotNil(t, projected)
				require.Equal(t, code, projected.code)
				require.Equal(t, tags, projected.tags)
			})
		}
	}
	for _, code := range []string{"local_screening_rule_blocked", "local_reasoning_extraction_blocked"} {
		body := strings.ReplaceAll(kiroLocalPublicErrorFixture, "local_screening_rule_blocked", code)
		require.NotNil(t, parseKiroPublicError(kiroPublicErrorTestAccount(true), []byte(body)))
	}
	body := []byte(`{"type":"error","error":{"type":"permission_error","message":"This conversation was previously blocked by the refusal protection policy.","code":"local_session_blocked","source":"local","tags":["local_interception","local:session_blocked"]}}`)
	require.NotNil(t, parseKiroPublicError(kiroPublicErrorTestAccount(true), body))
}

func TestKiroPublicErrorPassthrough_RejectsMalformedAndUntrustedFields(t *testing.T) {
	cases := []struct {
		name string
		edit func(map[string]any, map[string]any)
	}{
		{"wrong envelope", func(root, _ map[string]any) { root["type"] = "message" }},
		{"nested JSON message", func(root, _ map[string]any) { delete(root, "error"); root["message"] = kiroLocalPublicErrorFixture }},
		{"unknown error type", func(_, err map[string]any) { err["type"] = "api_error" }},
		{"object error type", func(_, err map[string]any) { err["type"] = gin.H{"secret": "synthetic"} }},
		{"unknown code", func(_, err map[string]any) { err["code"] = "unknown_policy_error" }},
		{"object code", func(_, err map[string]any) { err["code"] = gin.H{"secret": "synthetic"} }},
		{"wrong source", func(_, err map[string]any) { err["source"] = "upstream" }},
		{"array source", func(_, err map[string]any) { err["source"] = []string{"local"} }},
		{"no tags", func(_, err map[string]any) { delete(err, "tags") }},
		{"null tags", func(_, err map[string]any) { err["tags"] = nil }},
		{"tag object", func(_, err map[string]any) { err["tags"] = []any{gin.H{"secret": "synthetic"}} }},
		{"duplicate tags", func(_, err map[string]any) { err["tags"] = []string{"local_interception", "local_interception"} }},
		{"unknown tag", func(_, err map[string]any) { err["tags"] = []string{"local_interception", "account:123"} }},
		{"oversized tag", func(_, err map[string]any) { err["tags"] = []string{"local_interception", strings.Repeat("a", 8192)} }},
		{"too many tags", func(_, err map[string]any) { err["tags"] = make([]string, kiroPublicErrorMaxTags+1) }},
		{"missing required rule tag", func(_, err map[string]any) {
			err["tags"] = []string{"local_interception", "local:local_screening_rule_blocked"}
		}},
		{"mismatched rule tag", func(_, err map[string]any) { err["rule_ids"] = []string{"another-rule"} }},
		{"null rule ids", func(_, err map[string]any) { err["rule_ids"] = nil }},
		{"rule id object", func(_, err map[string]any) { err["rule_ids"] = []any{gin.H{"secret": "synthetic"}} }},
		{"rule id injection", func(_, err map[string]any) { err["rule_ids"] = []string{"rule\nAuthorization: synthetic"} }},
		{"oversized rule id", func(_, err map[string]any) {
			err["rule_ids"] = []string{strings.Repeat("a", kiroPublicErrorMaxRuleID+1)}
		}},
		{"too many rule ids", func(_, err map[string]any) { err["rule_ids"] = make([]string, kiroPublicErrorMaxRuleIDs+1) }},
		{"duplicate rule ids", func(_, err map[string]any) { err["rule_ids"] = []string{"override-direct", "override-direct"} }},
		{"missing message", func(_, err map[string]any) { delete(err, "message") }},
		{"blank message", func(_, err map[string]any) { err["message"] = " \t" }},
		{"object message", func(_, err map[string]any) { err["message"] = gin.H{"secret": "synthetic"} }},
		{"control message", func(_, err map[string]any) { err["message"] = "bad\u0000message" }},
		{"oversized message", func(_, err map[string]any) { err["message"] = strings.Repeat("a", kiroPublicErrorMaxMessage+1) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var root map[string]any
			require.NoError(t, json.Unmarshal([]byte(kiroLocalPublicErrorFixture), &root))
			fields, ok := root["error"].(map[string]any)
			require.True(t, ok)
			tc.edit(root, fields)
			body, err := json.Marshal(root)
			require.NoError(t, err)
			require.Nil(t, parseKiroPublicError(kiroPublicErrorTestAccount(true), body))
		})
	}
	for _, body := range []string{
		"[]", "null", "not JSON", kiroLocalPublicErrorFixture + " {}",
		strings.Replace(kiroLocalPublicErrorFixture, `"type":"error"`, `"type":"error","type":"error"`, 1),
		strings.Replace(kiroLocalPublicErrorFixture, `"source":"local"`, `"source":"upstream","source":"local"`, 1),
		strings.Replace(kiroLocalPublicErrorFixture, `"message":"`, "\"message\":\"\xff", 1),
		strings.Repeat(" ", kiroPublicErrorMaxBodyBytes) + kiroLocalPublicErrorFixture,
	} {
		require.Nil(t, parseKiroPublicError(kiroPublicErrorTestAccount(true), []byte(body)))
	}
}

func TestKiroPublicErrorPassthrough_DropsPrivateExtensionsAndSanitizesMessage(t *testing.T) {
	gin.SetMode(gin.TestMode)
	var root map[string]any
	require.NoError(t, json.Unmarshal([]byte(kiroLocalPublicErrorFixture), &root))
	fields, ok := root["error"].(map[string]any)
	require.True(t, ok)
	fields["message"] = "Denied by private.upstream.test: synthetic-api-key and synthetic-refresh-token; https://example.test/?access_token=synthetic-query-token"
	fields["errorMetadata"] = gin.H{"upstreamPolicyFee": 99, "credentialId": 3813, "token": "synthetic-private-secret"}
	fields["fee"] = 99
	fields["credentialId"] = 3813
	root["usage"] = gin.H{"fee": 99, "credentialId": 3813}
	root["request_id"] = "synthetic-private-request"
	body, err := json.Marshal(root)
	require.NoError(t, err)
	account := kiroPublicErrorTestAccount(true)
	account.Credentials = map[string]any{"api_key": "synthetic-api-key", "refresh_token": "synthetic-refresh-token", "base_url": "https://private.upstream.test"}
	projected := parseKiroPublicError(account, body)
	require.NotNil(t, projected)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	require.True(t, writeKiroPublicErrorResponse(c, 403, projected, false))
	response := rec.Body.String()
	for _, private := range []string{"synthetic-api-key", "synthetic-refresh-token", "synthetic-query-token", "private.upstream.test", "synthetic-private-secret", "credentialId", "errorMetadata", "usage", "fee", "request_id"} {
		require.NotContains(t, response, private)
	}
	require.Contains(t, response, "[redacted]")
	require.Equal(t, "local_screening_rule_blocked", gjson.Get(response, "error.code").String())
	var payload map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &payload))
	require.Len(t, payload, 2)
	publicFields, ok := payload["error"].(map[string]any)
	require.True(t, ok)
	require.Len(t, publicFields, 6)
}

func TestKiroPublicErrorPassthrough_ExistingResponseDecisions(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cases := []struct {
		name                   string
		optIn, passthroughBody bool
		match                  bool
		path                   string
		wantCode               bool
	}{
		{"default off", false, true, true, "/v1/messages", false},
		{"explicitly trusted", true, true, true, "/v1/messages", true},
		{"custom message", true, false, true, "/v1/messages", false},
		{"no matching rule", true, true, false, "/v1/messages", false},
		{"other protocol untouched", true, true, true, "/v1/responses", false},
	}
	for _, tc := range cases {
		for _, exhausted := range []bool{false, true} {
			for _, streaming := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/exhausted=%t/stream=%t", tc.name, exhausted, streaming), func(t *testing.T) {
					rec := httptest.NewRecorder()
					c, _ := gin.CreateTestContext(rec)
					c.Request = httptest.NewRequest(http.MethodPost, tc.path, nil)
					if streaming {
						c.Header("Content-Type", "text/event-stream")
						_, err := c.Writer.WriteString(": ping\n\n")
						require.NoError(t, err)
						c.Writer.Flush()
					}
					if tc.match {
						rule := newNonFailoverPassthroughRule(403, "Request blocked", 418, "custom public error")
						rule.PassthroughBody = tc.passthroughBody
						rules := &ErrorPassthroughService{}
						rules.setLocalCache([]*model.ErrorPassthroughRule{rule})
						BindErrorPassthroughService(c, rules)
					}
					account := kiroPublicErrorTestAccount(tc.optIn)
					before := *account
					resp := &http.Response{StatusCode: 403, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(kiroLocalPublicErrorFixture))}
					svc := &GatewayService{}
					var err error
					if exhausted {
						_, err = svc.handleRetryExhaustedError(context.Background(), resp, c, account)
					} else {
						_, err = svc.handleErrorResponse(context.Background(), resp, c, account)
					}
					require.Error(t, err)
					var failover *UpstreamFailoverError
					require.NotErrorAs(t, err, &failover)
					require.Equal(t, before, *account, "response projection must not mutate account state")
					require.True(t, IsResponseCommitted(c))
					wantStatus := 502
					if tc.match {
						wantStatus = 418
					}
					if streaming {
						require.Equal(t, http.StatusOK, rec.Code)
						streamErr, ok := GetOpsStreamError(c)
						require.True(t, ok)
						require.Equal(t, wantStatus, streamErr.IntendedStatus)
					} else {
						require.Equal(t, wantStatus, rec.Code)
					}
					if tc.wantCode {
						require.Contains(t, rec.Body.String(), `"code":"local_screening_rule_blocked"`)
						require.Contains(t, rec.Body.String(), `"source":"local"`)
						require.Contains(t, rec.Body.String(), `"rule_ids":["override-direct"]`)
					} else {
						require.NotContains(t, rec.Body.String(), `"code"`)
						require.NotContains(t, rec.Body.String(), `"tags"`)
						require.Contains(t, rec.Body.String(), `"type":"upstream_error"`)
					}
				})
			}
		}
	}
}

func TestKiroPublicErrorPassthrough_FinalAttemptTrustAndRetryFlags(t *testing.T) {
	failover := &UpstreamFailoverError{
		StatusCode: 403, ResponseBody: []byte(kiroLocalPublicErrorFixture),
		RetryableOnSameAccount: true, SameAccountRetryMax: 3,
		NextAccountAction: NextAccountStop, RequestScopedTransient: true, ForceCacheBilling: true,
	}
	original := *failover
	captureKiroPublicError(kiroPublicErrorTestAccount(true), fmt.Errorf("wrapped: %w", failover))
	require.NotNil(t, failover.kiroPublicError)
	projection := failover.kiroPublicError
	failover.kiroPublicError = nil
	require.Equal(t, original, *failover, "retry, scheduling and billing metadata must be identical")
	failover.kiroPublicError = projection
	captureKiroPublicError(kiroPublicErrorTestAccount(false), failover)
	require.Nil(t, failover.kiroPublicError, "a later untrusted attempt cannot inherit trusted fields")
	require.Equal(t, original, *failover)
	captureKiroPublicError(nil, nil)
	var typedNil *UpstreamFailoverError
	captureKiroPublicError(kiroPublicErrorTestAccount(true), typedNil)
}

func TestKiroPublicErrorPassthrough_ForwardCapturesOnlyOptedInFinalError(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, enabled := range []bool{false, true} {
		t.Run(fmt.Sprintf("enabled=%t", enabled), func(t *testing.T) {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
			request := []byte(`{"model":"claude-3-7-sonnet-20250219","max_tokens":64,"messages":[{"role":"user","content":"ordinary development question"}]}`)
			parsed := &ParsedRequest{Model: "claude-3-7-sonnet-20250219", Body: NewRequestBodyRef(request)}
			account := newAnthropicAPIKeyAccountForTest()
			// Match the existing relay pool configuration. The ordinary 403
			// account-health path is intentionally unchanged by this draft.
			account.Credentials["pool_mode"] = true
			account.Extra[KiroPublicErrorPassthroughExtraKey] = enabled
			before, marshalErr := json.Marshal(account)
			require.NoError(t, marshalErr)
			upstream := &anthropicHTTPUpstreamRecorder{resp: &http.Response{
				StatusCode: 403, Header: http.Header{"Content-Type": []string{"application/json"}},
				Body: io.NopCloser(strings.NewReader(kiroLocalPublicErrorFixture)),
			}}
			svc := &GatewayService{
				cfg:          &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}},
				httpUpstream: upstream, rateLimitService: &RateLimitService{},
			}
			result, err := svc.Forward(context.Background(), c, account, parsed)
			require.Nil(t, result)
			var failover *UpstreamFailoverError
			require.ErrorAs(t, err, &failover)
			require.Equal(t, 403, failover.StatusCode)
			require.Equal(t, []byte(kiroLocalPublicErrorFixture), failover.ResponseBody)
			require.Equal(t, enabled, failover.kiroPublicError != nil)
			require.True(t, failover.ShouldRetryNextAccount(), "the draft must retain the existing retry decision")
			after, marshalErr := json.Marshal(account)
			require.NoError(t, marshalErr)
			require.JSONEq(t, string(before), string(after), "exported account state must remain unchanged")
			require.JSONEq(t, string(request), string(upstream.lastBody))
			wrote := failover.WriteKiroPublicErrorResponse(c, 403, false)
			require.Equal(t, enabled, wrote)
			if enabled {
				require.Equal(t, 403, rec.Code)
				require.Equal(t, "local", gjson.Get(rec.Body.String(), "error.source").String())
			}
		})
	}
}
