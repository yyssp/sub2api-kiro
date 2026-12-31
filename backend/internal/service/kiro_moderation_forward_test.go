//go:build unit

package service

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestKiroModerationForwardStopsBeforeRectificationAndFailover(t *testing.T) {
	const body = `{"model":"claude-sonnet-4-6","max_tokens":64,"messages":[{"role":"user","content":"hi"}]}`
	for _, tc := range []struct {
		name                   string
		passthrough, rectified bool
	}{
		{"normal", false, false}, {"passthrough", true, false}, {"corrected", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			terminal := &passthroughCloseTrackingReadCloser{Reader: strings.NewReader(`{"error":{"message":"invalid thinking signature"}}`)}
			upstream := &httpUpstreamRecorder{resp: &http.Response{
				StatusCode: 400, Body: terminal, Header: http.Header{"X-Should-Retry": {"false"}, "X-Error-Source": {"local"}, "X-Error-Code": {"local_screening_rule_blocked"}},
			}}
			expected := 1
			if tc.rectified {
				upstream.responses = []*http.Response{{StatusCode: 400, Body: io.NopCloser(strings.NewReader(`{"error":{"message":"invalid thinking signature"}}`))}}
				expected++
			}
			cfg := &config.Config{}
			svc := &GatewayService{cfg: cfg, httpUpstream: upstream, tlsFPProfileService: &TLSFingerprintProfileService{},
				settingService: NewSettingService(&gatewayTTLSettingRepo{data: map[string]string{SettingKeyRectifierSettings: `{"enabled":true,"apikey_signature_enabled":true}`}}, cfg)}
			a := newAnthropicAPIKeyAccountForTest()
			a.Extra["kiro_moderation_mode"] = "origin"
			a.Extra["anthropic_passthrough"] = tc.passthrough
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest("POST", "/v1/messages", strings.NewReader(body))
			c.Request.Header.Set(kiroUserHeader, "999")
			c.Request.Header.Set(kiroGroupHeader, "999")
			group := int64(22)
			c.Set("api_key", &APIKey{ID: 1, UserID: 7, GroupID: &group})
			_, err := svc.Forward(context.Background(), c, a, &ParsedRequest{Model: "claude-sonnet-4-6", Body: NewRequestBodyRef([]byte(body))})
			var stop *UpstreamFailoverError
			require.ErrorAs(t, err, &stop)
			require.True(t, stop.IsKiroModerationStop())
			require.True(t, terminal.closed)
			require.Len(t, upstream.requests, expected)
			for _, r := range upstream.requests {
				require.Equal(t, "7", r.Header.Get(kiroUserHeader))
				require.Equal(t, "22", r.Header.Get(kiroGroupHeader))
			}
		})
	}
}
