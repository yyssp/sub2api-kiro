package service

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func relayPolicyTestAccount(policy map[string]any) *Account {
	return &Account{ID: 58, Platform: PlatformAnthropic, Type: AccountTypeAPIKey,
		Extra: map[string]any{"anthropic_passthrough": true, "anthropic_stream_relay_policy": policy}}
}

func TestAnthropicStreamRelayPolicyIsAccountLocalWithoutCachePlan(t *testing.T) {
	var plan *cacheEmulationPlan
	account := relayPolicyTestAccount(map[string]any{"first_output_timeout_seconds": 600})
	retry, timeout := plan.streamGuardSettingsForAccount(account)
	require.True(t, retry)
	require.Equal(t, 600, timeout)
	require.Nil(t, plan)
	_, timeout = plan.streamGuardSettingsForAccount(&Account{ID: 22})
	require.Equal(t, 120, timeout)
	for _, invalid := range []any{0, -1, 1801, 1.5, "600", true} {
		account.Extra["anthropic_stream_relay_policy"] = map[string]any{"first_output_timeout_seconds": invalid, "pre_output_keepalive": true}
		_, timeout = plan.streamGuardSettingsForAccount(account)
		require.Equal(t, 120, timeout, "%v", invalid)
		require.False(t, account.anthropicStreamRelayPolicy().PreOutputKeepalive)
	}
	account = relayPolicyTestAccount(map[string]any{"first_output_timeout_seconds": 600})
	account.Platform = PlatformOpenAI
	_, timeout = plan.streamGuardSettingsForAccount(account)
	require.Equal(t, 120, timeout)
	account.Platform = PlatformAnthropic
	account.Type = AccountTypeOAuth
	_, timeout = plan.streamGuardSettingsForAccount(account)
	require.Equal(t, 120, timeout)
}

type relayPolicyUnscheduleRepo struct {
	AccountRepository
	calls int
}

func (r *relayPolicyUnscheduleRepo) SetTempUnschedulable(context.Context, int64, time.Time, string) error {
	r.calls++
	return nil
}

func TestAnthropicStreamRelayRequestFailureDoesNotCooldownAccount(t *testing.T) {
	for _, optedIn := range []bool{false, true} {
		repo := &relayPolicyUnscheduleRepo{}
		svc := &GatewayService{accountRepo: repo}
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		account := relayPolicyTestAccount(map[string]any{"request_scoped_failures": optedIn, "pre_output_keepalive": optedIn})
		err := svc.anthropicPassthroughStreamFailure(context.Background(), c, account, &http.Response{Header: http.Header{}}, "model", anthropicStreamDisconnectBody("stream first output timeout"), false)
		var failover *UpstreamFailoverError
		require.ErrorAs(t, err, &failover)
		require.True(t, failover.RetryableOnSameAccount)
		require.Equal(t, optedIn, failover.RequestScopedTransient)
		svc.TempUnscheduleRetryableError(context.Background(), account.ID, failover)
		if optedIn {
			require.Zero(t, repo.calls)
		} else {
			require.Equal(t, 1, repo.calls)
		}
		_, afterOutput := svc.anthropicPassthroughStreamFailure(context.Background(), c, account, &http.Response{Header: http.Header{}}, "model", "", true).(*UpstreamFailoverError)
		require.False(t, afterOutput, "semantic output must still forbid replay")
	}
}

func TestAnthropicStreamRelayPingsKeepAliveWithoutResettingDeadline(t *testing.T) {
	gin.SetMode(gin.TestMode)
	reader, writer := io.Pipe()
	defer reader.Close()
	defer writer.Close()
	done := make(chan struct{})
	defer close(done)
	go func() {
		_, _ = io.WriteString(writer, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"private_attempt\",\"usage\":{\"input_tokens\":9000}}}\n\n")
		ticker := time.NewTicker(30 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				if _, err := io.WriteString(writer, "event: ping\ndata: {\"type\":\"ping\"}\n\n"); err != nil {
					return
				}
			}
		}
	}()
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	svc := &GatewayService{cfg: &config.Config{}}
	account := relayPolicyTestAccount(map[string]any{"first_output_timeout_seconds": 1, "pre_output_keepalive": true, "request_scoped_failures": true})
	start := time.Now()
	_, err := svc.handleStreamingResponseAnthropicAPIKeyPassthrough(context.Background(), &http.Response{Header: http.Header{}, Body: reader}, c, account, start, "model")
	require.Error(t, err)
	var failover *UpstreamFailoverError
	require.ErrorAs(t, err, &failover)
	require.True(t, failover.RequestScopedTransient)
	require.True(t, failover.SafeToFailoverAfterWrite)
	require.Less(t, time.Since(start), 3*time.Second)
	require.Contains(t, rec.Body.String(), ": ping\n\n")
	require.NotContains(t, rec.Body.String(), "private_attempt")
	require.NotContains(t, rec.Body.String(), "9000")
	require.Nil(t, cachePlanFromContext(c))
	for _, line := range strings.Split(rec.Body.String(), "\n") {
		require.True(t, line == "" || strings.HasPrefix(line, ":"))
	}
}
