//go:build unit

package handler

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type terminalFailoverAccountRepo struct {
	openAIImagesFailoverAccountRepo
	mu             sync.Mutex
	tempUnschedSet int
}

func (r *terminalFailoverAccountRepo) SetTempUnschedulable(context.Context, int64, time.Time, string) error {
	r.mu.Lock()
	r.tempUnschedSet++
	r.mu.Unlock()
	return nil
}

func (r *terminalFailoverAccountRepo) tempUnschedCalls() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.tempUnschedSet
}

type terminalFailoverUpstream struct {
	service.HTTPUpstream
	mu        sync.Mutex
	accountID []int64
}

func (u *terminalFailoverUpstream) Do(_ *http.Request, _ string, accountID int64, _ int) (*http.Response, error) {
	u.mu.Lock()
	u.accountID = append(u.accountID, accountID)
	u.mu.Unlock()
	return &http.Response{
		StatusCode: http.StatusServiceUnavailable,
		Header: http.Header{
			"Content-Type":   {"application/json"},
			"X-Should-Retry": {"false"},
			"Retry-After":    {"23"},
		},
		Body: io.NopCloser(bytes.NewBufferString(`{"error":{"message":"shared upstream unavailable"}}`)),
	}, nil
}

func (u *terminalFailoverUpstream) calls() []int64 {
	u.mu.Lock()
	defer u.mu.Unlock()
	return append([]int64(nil), u.accountID...)
}

type terminalFailoverSettingsRepo struct{ service.SettingRepository }

func (terminalFailoverSettingsRepo) GetValue(_ context.Context, key string) (string, error) {
	if key == service.SettingKeyAccountSchedulingThresholds {
		return "{}", nil
	}
	return `{"enabled":true,"window_minutes":2,"failure_threshold":1,"cooldown_minutes":5}`, nil
}

func (terminalFailoverSettingsRepo) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	return make(map[string]string, len(keys)), nil
}

type terminalFailoverHealthCache struct {
	service.TempUnschedCache
	mu    sync.Mutex
	calls int
}

func (c *terminalFailoverHealthCache) RecordOpenAIAPIKeyHealthFailure(context.Context, int64, int, int) (int64, bool, error) {
	c.mu.Lock()
	c.calls++
	c.mu.Unlock()
	return 1, true, nil
}

func (c *terminalFailoverHealthCache) SetTempUnsched(context.Context, int64, *service.TempUnschedState) error {
	return nil
}

func (c *terminalFailoverHealthCache) GetTempUnsched(context.Context, int64) (*service.TempUnschedState, error) {
	return nil, nil
}

func (c *terminalFailoverHealthCache) DeleteTempUnsched(context.Context, int64) error {
	return nil
}

func (c *terminalFailoverHealthCache) recordCalls() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

func TestOpenAIIndependentHandlersStopOnTrustedNoRetry503(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, route := range []string{"images", "embeddings", "alpha search"} {
		t.Run(route, func(t *testing.T) {
			groupID := int64(7310)
			accounts := []service.Account{
				terminalFailoverAPIKeyAccount(1, 0),
				terminalFailoverAPIKeyAccount(2, 1),
			}
			repo := &terminalFailoverAccountRepo{openAIImagesFailoverAccountRepo: openAIImagesFailoverAccountRepo{accounts: accounts}}
			upstream := &terminalFailoverUpstream{}
			cfg := &config.Config{RunMode: config.RunModeSimple}
			cfg.Gateway.MaxAccountSwitches = 10
			healthCache := &terminalFailoverHealthCache{}
			rateLimits := service.NewRateLimitService(repo, nil, cfg, nil, healthCache)
			rateLimits.SetSettingService(service.NewSettingService(terminalFailoverSettingsRepo{}, cfg))
			billing := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg, nil)
			t.Cleanup(billing.Stop)
			gateway := service.NewOpenAIGatewayService(
				repo, nil, nil, nil, nil, nil, nil, cfg, nil, nil,
				service.NewBillingService(cfg, nil), rateLimits, billing, upstream,
				service.NewDeferredService(repo, nil, time.Minute), nil, nil, nil, nil, nil, nil, nil,
			)
			handler := NewOpenAIGatewayHandler(
				gateway, service.NewConcurrencyService(nil), billing,
				service.NewAPIKeyService(nil, nil, nil, nil, nil, nil, cfg),
				nil, nil, nil, nil, nil, cfg,
			)
			apiKey := &service.APIKey{
				ID: 7311, GroupID: &groupID,
				Group: &service.Group{ID: groupID, Platform: service.PlatformOpenAI, Status: service.StatusActive, AllowImageGeneration: true},
				User:  &service.User{ID: 7312, Status: service.StatusActive},
			}
			router := gin.New()
			router.Use(func(c *gin.Context) {
				c.Set(string(middleware2.ContextKeyAPIKey), apiKey)
				c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: apiKey.User.ID})
				c.Next()
			})
			switch route {
			case "images":
				router.POST("/v1/images/generations", handler.Images)
			case "embeddings":
				router.POST("/v1/embeddings", handler.Embeddings)
			case "alpha search":
				router.POST("/v1/alpha/search", handler.AlphaSearch)
			}
			path, body := terminalFailoverRequest(route)
			recorder := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
			request.Header.Set("Content-Type", "application/json")
			router.ServeHTTP(recorder, request)

			require.Equal(t, []int64{1}, upstream.calls(), "terminal response must not be retried or switched")
			require.Equal(t, "false", recorder.Header().Get("X-Should-Retry"))
			require.Equal(t, "23", recorder.Header().Get("Retry-After"))
			require.Equal(t, http.StatusServiceUnavailable, recorder.Code, recorder.Body.String())
			require.Equal(t, 0, gateway.SnapshotOpenAIAccountSchedulerMetrics().RuntimeStatsAccountCount, "request-scoped failure must not affect scheduler health")
			require.Equal(t, int64(0), gateway.SnapshotOpenAIAccountSchedulerMetrics().AccountSwitchTotal)
			require.Zero(t, healthCache.recordCalls(), "no account cooldown health failure should be recorded")
			require.Zero(t, repo.tempUnschedCalls(), "no account should be marked temporarily unavailable")
		})
	}
}

func terminalFailoverAPIKeyAccount(id int64, priority int) service.Account {
	return service.Account{
		ID: int64(id), Name: "terminal-api-key", Platform: service.PlatformOpenAI,
		Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true,
		Priority: priority, Concurrency: 0,
		Credentials: map[string]any{
			"api_key": "fixture-key", "base_url": "https://fixture.example/v1",
			"pool_mode": true, "pool_mode_retry_count": float64(1),
			"pool_mode_retry_status_codes": []any{float64(http.StatusServiceUnavailable)},
		},
	}
}

func terminalFailoverRequest(route string) (string, []byte) {
	switch route {
	case "images":
		return "/v1/images/generations", []byte(`{"model":"gpt-image-2","prompt":"fixture"}`)
	case "embeddings":
		return "/v1/embeddings", []byte(`{"model":"text-embedding-3-small","input":"fixture"}`)
	default:
		return "/v1/alpha/search", []byte(`{"id":"search-session","model":"gpt-5.2","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"fixture"}]}],"commands":{"search_query":[{"q":"fixture"}]}}`)
	}
}
