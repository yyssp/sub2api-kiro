package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/securityaudit"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestKiroModerationTerminalNoFailover(t *testing.T) {
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest("POST", "/v1/messages", nil)
	stop := &service.UpstreamFailoverError{
		NextAccountAction: service.NextAccountStop, Reason: "kiro_moderation_stop", StatusCode: 400,
		ResponseHeaders: http.Header{"X-Should-Retry": {"false"}, "X-Error-Code": {"local_screening_rule_blocked"}, "X-Error-Source": {"local"}},
	}
	fs := NewFailoverState(3, false)
	require.Equal(t, FailoverExhausted, fs.HandleFailoverError(context.Background(), nil, 8, service.PlatformAnthropic, 4, stop))
	require.Zero(t, fs.SwitchCount)
	require.Empty(t, fs.SameAccountRetryCount)
	h := &GatewayHandler{}
	h.handleFailoverExhausted(c, stop, service.PlatformAnthropic, false)
	require.Equal(t, 400, rec.Code)
	require.Equal(t, "false", rec.Header().Get("X-Should-Retry"))
	require.Equal(t, "local_screening_rule_blocked", rec.Header().Get("X-Error-Code"))
}

func TestKiroModerationLocalRefusalOnly(t *testing.T) {
	for _, write := range []func(*gin.Context, *securityaudit.Decision){
		(&GatewayHandler{}).anthropicSecurityAuditError,
		(&OpenAIGatewayHandler{}).anthropicSecurityAuditError,
	} {
		for _, tc := range []struct {
			kind   securityaudit.DecisionKind
			status int
			stop   bool
		}{
			{securityaudit.DecisionBlock, 400, true},
			{securityaudit.DecisionBlock, 403, true},
			{securityaudit.DecisionBlock, 429, false},
			{securityaudit.DecisionInvalid, 400, false},
			{securityaudit.DecisionUnavailable, 503, false},
		} {
			c, recorder := securityAuditErrorTestContext(t)
			write(c, &securityaudit.Decision{Kind: tc.kind, HTTPStatus: tc.status})
			require.Equal(t, tc.status, recorder.Code)
			if tc.stop {
				require.Equal(t, "false", recorder.Header().Get("X-Should-Retry"))
				require.Equal(t, "local", recorder.Header().Get("X-Error-Source"))
				require.Equal(t, "content_policy_violation", recorder.Header().Get("X-Error-Code"))
			} else {
				require.Empty(t, recorder.Header().Get("X-Should-Retry"))
				require.Empty(t, recorder.Header().Get("X-Error-Code"))
			}
		}
	}
}
