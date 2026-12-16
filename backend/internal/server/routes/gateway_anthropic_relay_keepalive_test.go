package routes

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestAnthropicRelayHeartbeatAllowsFailoverWithoutLeakingFailedAttempt(t *testing.T) {
	for _, failure := range []string{"error_event", "first_output_timeout"} {
		t.Run(failure, func(t *testing.T) {
			var calls atomic.Int32
			upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				if r.Header.Get("x-api-key") == "fail" {
					_, _ = io.WriteString(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"failed_attempt\",\"usage\":{\"input_tokens\":99999}}}\n\nevent: ping\ndata: {\"type\":\"ping\"}\n\n")
					flusher, ok := w.(http.Flusher)
					if !ok {
						t.Error("test response writer does not support flushing")
						return
					}
					flusher.Flush()
					if failure == "first_output_timeout" {
						<-r.Context().Done()
						return
					}
					_, _ = io.WriteString(w, "event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"api_error\",\"message\":\"attempt failed\"}}\n\n")
					return
				}
				calls.Add(1)
				_, _ = io.WriteString(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"successful_attempt\",\"usage\":{\"input_tokens\":100}}}\n\nevent: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"actual answer\"}}\n\nevent: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":7}}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
			}))
			defer upstream.Close()
			gid := int64(999053)
			group := &service.Group{ID: gid, Platform: service.PlatformAnthropic, Status: service.StatusActive, Hydrated: true, RateMultiplier: 1, SubscriptionType: service.SubscriptionTypeStandard}
			repo := &routeCacheAccountRepo{accounts: map[int64]service.Account{}}
			for i, key := range []string{"fail", "success"} {
				aid := int64(990058 + i)
				repo.accounts[aid] = service.Account{ID: aid, Name: key, Platform: service.PlatformAnthropic, Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true, Concurrency: 2, Priority: i,
					AccountGroups: []service.AccountGroup{{GroupID: gid}}, Credentials: map[string]any{"api_key": key, "base_url": upstream.URL, "pool_mode": true, "pool_mode_retry_count": 0},
					Extra: map[string]any{"anthropic_passthrough": true, "anthropic_stream_relay_policy": map[string]any{"first_output_timeout_seconds": 1, "pre_output_keepalive": true}}}
			}
			user := &service.User{ID: 999001, Role: service.RoleUser, Status: service.StatusActive, Balance: 100, Concurrency: 4}
			key := &service.APIKey{ID: 999002, UserID: user.ID, Key: "synthetic", Status: service.StatusActive, User: user, GroupID: &gid, Group: group}
			router, _ := newRouteCacheTestRouter(t, group, key, repo, &routeCacheGroupRepo{groups: map[int64]*service.Group{gid: group}}, &routeCacheGatewayCache{sessions: map[string]int64{}}, &routeCacheHTTPUpstream{client: upstream.Client()})
			wire := routeCacheStreamRequest(t, router, `{"model":"claude-sonnet-4-6","stream":true,"max_tokens":100,"messages":[{"role":"user","content":"hello"}]}`)
			require.EqualValues(t, 1, calls.Load())
			require.Contains(t, wire, ": ping\n\n")
			require.Contains(t, wire, "successful_attempt")
			require.NotContains(t, wire, "failed_attempt")
			require.NotContains(t, wire, "99999")
			require.NotContains(t, wire, `"type":"error"`)
			require.Equal(t, 1, strings.Count(wire, "event: message_start"))
			require.Nil(t, group.CacheStrategyID)
		})
	}
}
