package service

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestKiroExplicitSessionHeader_AccountOptInAndPath(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, mode := range []string{"passthrough", "standard"} {
		for _, test := range []struct {
			name, path, platform, accountType string
			enabled                           any
			want                              bool
		}{
			{"trusted messages", "/v1/messages", PlatformAnthropic, AccountTypeAPIKey, true, true},
			{"default off", "/v1/messages", PlatformAnthropic, AccountTypeAPIKey, nil, false},
			{"explicitly off", "/v1/messages", PlatformAnthropic, AccountTypeAPIKey, false, false},
			{"malformed string", "/v1/messages", PlatformAnthropic, AccountTypeAPIKey, "true", false},
			{"count tokens", "/v1/messages/count_tokens", PlatformAnthropic, AccountTypeAPIKey, true, false},
			{"responses", "/v1/responses", PlatformAnthropic, AccountTypeAPIKey, true, false},
		} {
			t.Run(mode+"/"+test.name, func(t *testing.T) {
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest(http.MethodPost, test.path, nil)
				c.Request.Header[kiroExplicitSessionHeader] = []string{"62d15199-2853-4bd8-bc7d-9ec6c0042fa9"}
				account := newAnthropicAPIKeyAccountForTest()
				account.Platform, account.Type = test.platform, test.accountType
				account.Extra[KiroPublicErrorPassthroughExtraKey] = test.enabled
				body := []byte(`{"model":"claude-sonnet-5","max_tokens":64,"metadata":{"user_id":"unaltered-user"},"messages":[{"role":"user","content":"ordinary development"}]}`)
				svc := &GatewayService{cfg: &config.Config{}}
				var req *http.Request
				var wire []byte
				var err error
				if mode == "passthrough" {
					req, wire, err = svc.buildUpstreamRequestAnthropicAPIKeyPassthrough(context.Background(), c, account, body, "synthetic-upstream-key")
				} else {
					req, wire, err = svc.buildUpstreamRequest(context.Background(), c, account, body, "synthetic-upstream-key", "apikey", "claude-sonnet-5", false, false)
				}
				require.NoError(t, err)
				require.Equal(t, body, wire)
				if test.want {
					require.Equal(t, c.Request.Header.Values(kiroExplicitSessionHeader), req.Header.Values(kiroExplicitSessionHeader))
				} else {
					require.Empty(t, req.Header.Values(kiroExplicitSessionHeader))
				}
			})
		}
	}
}

func TestKiroExplicitSessionHeader_PreservesEveryValueWithoutRewritingBody(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, mode := range []string{"passthrough", "standard"} {
		for _, test := range []struct {
			name   string
			values []string
		}{
			{"valid UUID", []string{"62d15199-2853-4bd8-bc7d-9ec6c0042fa9"}},
			{"repeated same UUID", []string{"62d15199-2853-4bd8-bc7d-9ec6c0042fa9", "62d15199-2853-4bd8-bc7d-9ec6c0042fa9"}},
			{"conflicting UUIDs", []string{"62d15199-2853-4bd8-bc7d-9ec6c0042fa9", "d685eb42-dc76-4e87-a5dc-0ed1cf0f7788"}},
			{"invalid UUID", []string{"invalid-session-id"}},
			{"zero UUID", []string{"00000000-0000-0000-0000-000000000000"}},
			{"empty value", []string{""}},
			{"comma joined input stays invalid", []string{"62d15199-2853-4bd8-bc7d-9ec6c0042fa9,d685eb42-dc76-4e87-a5dc-0ed1cf0f7788"}},
		} {
			t.Run(mode+"/"+test.name, func(t *testing.T) {
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
				c.Request.Header[kiroExplicitSessionHeader] = append([]string(nil), test.values...)
				original := c.Request.Header.Clone()
				account := newAnthropicAPIKeyAccountForTest()
				account.Extra[KiroPublicErrorPassthroughExtraKey] = true
				account.Credentials[credKeyHeaderOverrideEnabled] = true
				account.Credentials[credKeyHeaderOverrides] = map[string]any{"x-kiro-session-id": "configured-value-must-not-hide-client-conflict"}
				body := []byte(`{"model":"claude-sonnet-5","max_tokens":64,"metadata":{"user_id":"user_session_d685eb42-dc76-4e87-a5dc-0ed1cf0f7788"},"messages":[{"role":"user","content":"normal"}]}`)
				svc := &GatewayService{cfg: &config.Config{}}
				var req *http.Request
				var wire []byte
				var err error
				if mode == "passthrough" {
					req, wire, err = svc.buildUpstreamRequestAnthropicAPIKeyPassthrough(context.Background(), c, account, body, "synthetic-upstream-key")
				} else {
					req, wire, err = svc.buildUpstreamRequest(context.Background(), c, account, body, "synthetic-upstream-key", "apikey", "claude-sonnet-5", false, false)
				}
				require.NoError(t, err)
				require.Equal(t, test.values, req.Header.Values(kiroExplicitSessionHeader))
				require.Equal(t, original, c.Request.Header)
				require.Equal(t, body, wire, "metadata disagreement must reach Kiro without identity rewriting")
				req.Header[kiroExplicitSessionHeader][0] = "changed-outbound-copy"
				require.Equal(t, original, c.Request.Header, "outbound header storage must not alias inbound values")
			})
		}
	}
}

func TestKiroExplicitSessionHeader_WirePreservesRepeatedAndInvalidValues(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, values := range [][]string{
		{"invalid-session-id"},
		{"62d15199-2853-4bd8-bc7d-9ec6c0042fa9", "d685eb42-dc76-4e87-a5dc-0ed1cf0f7788"},
		{""},
	} {
		t.Run(strings.Join(values, "/"), func(t *testing.T) {
			received := make(chan []string, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				received <- r.Header.Values(kiroExplicitSessionHeader)
				w.WriteHeader(http.StatusBadRequest)
				_, err := io.WriteString(w, `{"type":"error","error":{"type":"invalid_request_error","message":"invalid or repeated explicit session"}}`)
				if err != nil {
					t.Errorf("write synthetic rejection: %v", err)
				}
			}))
			defer server.Close()
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
			c.Request.Header[kiroExplicitSessionHeader] = append([]string(nil), values...)
			account := newAnthropicAPIKeyAccountForTest()
			account.Extra[KiroPublicErrorPassthroughExtraKey] = true
			req, _, err := (&GatewayService{cfg: &config.Config{}}).buildUpstreamRequestAnthropicAPIKeyPassthrough(context.Background(), c, account, []byte(`{"model":"claude-sonnet-5","messages":[{"role":"user","content":"normal"}]}`), "synthetic-upstream-key")
			require.NoError(t, err)
			req.URL, err = url.Parse(server.URL)
			require.NoError(t, err)
			transport := &http.Transport{}
			defer transport.CloseIdleConnections()
			response, err := (&http.Client{Transport: transport}).Do(req)
			require.NoError(t, err)
			require.NoError(t, response.Body.Close())
			require.Equal(t, http.StatusBadRequest, response.StatusCode)
			require.Equal(t, values, <-received)
		})
	}
}

func TestKiroExplicitSessionHeader_UntrustedAndMissingInputsDoNotInventIdentity(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, account := range []*Account{nil, {Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Extra: map[string]any{KiroPublicErrorPassthroughExtraKey: true}}, {Platform: PlatformAnthropic, Type: AccountTypeOAuth, Extra: map[string]any{KiroPublicErrorPassthroughExtraKey: true}}} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		c.Request.Header.Set(kiroExplicitSessionHeader, "explicit-value")
		output := http.Header{}
		preserveKiroExplicitSessionHeader(c, account, output)
		require.Empty(t, output)
	}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	output := http.Header{}
	preserveKiroExplicitSessionHeader(c, kiroPublicErrorTestAccount(true), output)
	require.Empty(t, output)
	preserveKiroExplicitSessionHeader(nil, kiroPublicErrorTestAccount(true), output)
	require.Empty(t, output)
}

func TestKiroExplicitSessionHeader_MixedHeaderCasingRetainsConflict(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	c.Request.Header["x-kiro-session-id"] = []string{"62d15199-2853-4bd8-bc7d-9ec6c0042fa9"}
	c.Request.Header["X-KIRO-SESSION-ID"] = []string{"d685eb42-dc76-4e87-a5dc-0ed1cf0f7788"}
	output := http.Header{"x-kiro-session-id": []string{"must-be-replaced"}}
	preserveKiroExplicitSessionHeader(c, kiroPublicErrorTestAccount(true), output)
	require.Len(t, output, 1)
	require.ElementsMatch(t, []string{"62d15199-2853-4bd8-bc7d-9ec6c0042fa9", "d685eb42-dc76-4e87-a5dc-0ed1cf0f7788"}, output.Values(kiroExplicitSessionHeader))
}
