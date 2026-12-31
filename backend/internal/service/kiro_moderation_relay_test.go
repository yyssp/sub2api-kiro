package service

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestKiroModerationTrustedIdentity(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/messages", nil)
	c.Request.Header.Set(kiroUserHeader, "999")
	c.Request.Header.Set(kiroGroupHeader, "999")
	group := int64(23)
	c.Set("api_key", &APIKey{ID: 1, UserID: 17, GroupID: &group})
	account := &Account{Platform: PlatformAnthropic, Type: AccountTypeAPIKey, Extra: map[string]any{"kiro_moderation_mode": "origin"}}
	out := http.Header{"x-kiro-user-id": {"fake"}}
	setKiroModerationIdentity(c, account, out)
	require.Equal(t, []string{"17"}, out.Values(kiroUserHeader))
	require.Equal(t, "23", out.Get(kiroGroupHeader))
	require.Len(t, out, 2)
	c.Request.Header = out
	c.Set("api_key", &APIKey{ID: 2, UserID: 1})
	account.Extra = map[string]any{"kiro_moderation_mode": "relay", "kiro_moderation_ingress_key_id": "2"}
	wire := http.Header{}
	setKiroModerationIdentity(c, account, wire)
	require.Equal(t, out, wire)
	c.Request.Header.Add(kiroGroupHeader, "12")
	setKiroModerationIdentity(c, account, wire)
	require.Empty(t, wire)
	c.Request.Header.Set(kiroGroupHeader, "23")
	account.Extra["kiro_moderation_ingress_key_id"] = "1"
	setKiroModerationIdentity(c, account, wire)
	require.Empty(t, wire)
	account.Extra = nil
	setKiroModerationIdentity(c, account, wire)
	require.Empty(t, wire)
}

func TestKiroModerationTerminalContract(t *testing.T) {
	account := &Account{Platform: PlatformAnthropic, Type: AccountTypeAPIKey, Extra: map[string]any{"kiro_moderation_mode": "origin"}}
	for _, status := range []int{400, 403, 429, 503, 500} {
		resp := &http.Response{StatusCode: status, Header: http.Header{
			"X-Should-Retry": {"false"}, "X-Error-Code": {"local_screening_rule_blocked"}, "X-Error-Source": {"local"},
		}}
		stop := kiroModerationRefusal(account, resp)
		if status == 400 || status == 403 {
			require.True(t, stop.IsKiroModerationStop())
			require.False(t, stop.ShouldRetryNextAccount())
			require.False(t, stop.ShouldReportAccountScheduleFailure())
			resp.Header = stop.ResponseHeaders
			require.True(t, kiroModerationRefusal(account, resp).IsKiroModerationStop())
		} else {
			require.Nil(t, stop)
		}
		resp.Header.Add("X-Should-Retry", "false")
		require.Nil(t, kiroModerationRefusal(account, resp))
		resp.Header.Set("X-Should-Retry", "false")
		resp.Header.Set("X-Error-Code", "unrelated")
		require.Nil(t, kiroModerationRefusal(account, resp))
	}
}
