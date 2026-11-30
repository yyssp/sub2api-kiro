package routes

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestK1HTTPGatewayPreOutputFailureRecoversWithCompensation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, prefix := range []string{"", "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"failed_message\",\"usage\":{\"input_tokens\":99999,\"output_tokens\":1}}}\n\nevent: ping\ndata: {\"type\":\"ping\"}\n\n"} {
		t.Run(fmt.Sprintf("prefix_%d", len(prefix)), func(t *testing.T) {
			var firstCalls, secondCalls atomic.Int32
			t.Cleanup(func() { t.Logf("attempts first=%d second=%d", firstCalls.Load(), secondCalls.Load()) })
			upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				if strings.Contains(r.Header.Get("x-api-key"), "fail") {
					firstCalls.Add(1)
					_, _ = io.WriteString(w, prefix+"event: error\ndata: {\"type\":\"error\",\"status\":429,\"error\":{\"type\":\"rate_limit_error\",\"message\":\"retry\"}}\n\n")
					return
				}
				secondCalls.Add(1)
				_, _ = io.WriteString(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"successful_message\",\"usage\":{\"input_tokens\":100,\"output_tokens\":0}}}\n\nevent: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"actual answer\"}}\n\nevent: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":2000}}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
			}))
			defer upstream.Close()
			id := int64(998710 + len(prefix))
			cfg := service.DefaultCacheStrategyConfig(service.CacheStrategyKindUsageMultiplier)
			cfg.Compensation = &service.CacheCompensationPolicy{Enabled: true, CacheReadMultiplier: 1.5, CacheCreationMultiplier: 1.5, OutputThresholdTokens: 2000, OutputMultiplier: 1.7}
			newRouteCacheStrategyWithConfig(id, "k1 recovery", cfg)
			defer service.GlobalCacheStrategyRegistry().Delete(id)
			gid := id + 1
			group := &service.Group{ID: gid, Platform: service.PlatformAnthropic, Status: service.StatusActive, Hydrated: true, RateMultiplier: 1, SubscriptionType: service.SubscriptionTypeStandard, CacheStrategyID: &id}
			repo := &routeCacheAccountRepo{accounts: map[int64]service.Account{}}
			for i, key := range []string{"fail", "success"} {
				aid := id + int64(i) + 10
				repo.accounts[aid] = service.Account{ID: aid, Name: key, Platform: service.PlatformAnthropic, Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true, Concurrency: 2, Priority: i, AccountGroups: []service.AccountGroup{{GroupID: gid}}, Credentials: map[string]any{"api_key": key, "base_url": upstream.URL}, Extra: map[string]any{"anthropic_passthrough": true}}
			}
			user := &service.User{ID: id + 20, Role: service.RoleUser, Status: service.StatusActive, Balance: 100, Concurrency: 4}
			apiKey := &service.APIKey{ID: id + 21, UserID: user.ID, Key: "k1-http-mock", Status: service.StatusActive, User: user, GroupID: &gid, Group: group}
			router, _ := newRouteCacheTestRouter(t, group, apiKey, repo, &routeCacheGroupRepo{groups: map[int64]*service.Group{gid: group}}, &routeCacheGatewayCache{sessions: map[string]int64{}}, &routeCacheHTTPUpstream{client: upstream.Client()})
			wire := routeCacheStreamRequest(t, router, `{"model":"claude-sonnet-4-6","stream":true,"max_tokens":10000,"messages":[{"role":"user","content":"hello"}]}`)
			require.Positive(t, firstCalls.Load())
			require.EqualValues(t, 1, secondCalls.Load())
			require.NotContains(t, wire, "failed_message")
			require.NotContains(t, wire, `"type":"error"`)
			require.Equal(t, 1, strings.Count(wire, "event: message_start"))
			require.Contains(t, wire, "successful_message")
			var output int64
			for _, line := range strings.Split(wire, "\n") {
				if strings.HasPrefix(line, "data:") {
					data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
					if gjson.Get(data, "type").String() == "message_delta" {
						output = gjson.Get(data, "usage.output_tokens").Int()
					}
				}
			}
			require.EqualValues(t, 3400, output)
		})
	}
}
