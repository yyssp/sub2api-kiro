package service

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/require"
)

// Use the real Check path without starting background workers in the test clock.
func moderationReliabilityService(t *testing.T, transport aliyunGuardrailTestTransport) (*ContentModerationService, *ContentModerationConfig) {
	t.Helper()
	cfg := protectedTestConfig()
	cfg.Mode, cfg.AllGroups, cfg.SampleRate = ContentModerationModePreBlock, true, 100
	cfg.PreHashCheckEnabled = false
	cfg.Protection.InputScope, cfg.Protection.FailurePolicy = "current_user", "allow"
	cfg.Protection.DeadlineMS, cfg.Protection.QueueWaitMS = 500, 50
	cfg.Protection.CacheEnabled = true
	profile := moderationEngineDefaults(ContentModerationEngineAliyun)
	profile.APIKeys = []string{"TestAccess123:TestSecret123"}
	profile.Model, profile.TimeoutMS, profile.RetryCount = "query_security_check_cb", 1500, 0
	cfg.Routing = &ContentModerationRoutingConfig{Enabled: true, Channels: []ContentModerationChannel{{
		ContentModerationChannelSettings: ContentModerationChannelSettings{ID: "guard", Name: "guard", Engine: ContentModerationEngineAliyun, Enabled: true, Priority: 1, Weight: 1, MaxConcurrency: 1},
		Profile:                          profile,
	}}}
	raw, err := json.Marshal(cfg)
	require.NoError(t, err)
	svc := NewContentModerationService(&contentModerationTestSettingRepo{values: map[string]string{
		SettingKeyRiskControlEnabled: "true", SettingKeyContentModerationConfig: string(raw),
	}}, nil, nil, nil, nil, nil, nil, nil)
	svc.repo = &contentModerationTestRepo{}
	svc.httpClient = &http.Client{Transport: transport}
	snapshot, err := svc.loadRuntimeSnapshot(t.Context())
	require.NoError(t, err)
	require.Len(t, snapshot.config.moderationRoutes, 1)
	return svc, snapshot.config
}

func moderationTestSuggestion(s string) (*http.Response, error) {
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"Code":200,"Data":{"Suggestion":"` + s + `"}}`))}, nil
}

type slowModerationHash struct{ ContentModerationHashCache }

func (slowModerationHash) HasFlaggedInputHash(ctx context.Context, _ string) (bool, error) {
	select {
	case <-time.After(300 * time.Millisecond):
		return false, nil
	case <-ctx.Done():
		return false, ctx.Err()
	}
}

func TestModerationReliabilityLocalTime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		svc, cfg := moderationReliabilityService(t, func(req *http.Request) (*http.Response, error) {
			select {
			case <-time.After(300 * time.Millisecond):
				return moderationTestSuggestion("block")
			case <-req.Context().Done():
				return nil, req.Context().Err()
			}
		})
		svc.hashCache = slowModerationHash{}
		cfg.PreHashCheckEnabled = true
		d, err := svc.Check(t.Context(), protectedTestInput("ordinary text"))
		require.NoError(t, err)
		require.True(t, d.Blocked && d.Flagged)
	})
}

func TestModerationReliabilityPreserveBlock(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		calls := 0
		svc, cfg := moderationReliabilityService(t, func(req *http.Request) (*http.Response, error) {
			calls++
			if calls == 1 {
				return moderationTestSuggestion("block")
			}
			<-req.Context().Done()
			return nil, req.Context().Err()
		})
		cfg.moderationRoutes[0].config.Model = aliyunGuardrailImageService
		input := ContentModerationCheckInput{Protocol: ContentModerationProtocolOpenAIChat,
			Body: []byte(`{"messages":[{"role":"user","content":[{"type":"text","text":"example"},{"type":"image_url","image_url":{"url":"https://example.com/1.png"}},{"type":"image_url","image_url":{"url":"https://example.com/2.png"}}]}]}`)}
		d, err := svc.Check(t.Context(), input)
		require.NoError(t, err)
		require.True(t, d.Blocked && d.Flagged && d.requireBlock)
		require.Equal(t, 2, calls)
		require.Empty(t, svc.protectionCache.entries)
		require.Zero(t, cfg.moderationRoutes[0].state.cooldownUntil.Load())
		require.Len(t, svc.asyncQueueOf(), 1)
		task := <-svc.asyncQueueOf()
		require.False(t, task.recordHash)
		meta := task.log.EngineMeta
		require.Equal(t, "audit_timeout", meta.FailureReason)
		require.False(t, meta.InspectionComplete)
		require.Equal(t, 1, meta.InspectedChunks)
		require.Equal(t, 2, meta.TotalChunks)
	})
}

func TestModerationReliabilityRetryAttemptTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var sizes []int
		svc, cfg := moderationReliabilityService(t, func(req *http.Request) (*http.Response, error) {
			require.NoError(t, req.ParseForm())
			var p struct{ Content string }
			require.NoError(t, json.Unmarshal([]byte(req.PostForm.Get("ServiceParameters")), &p))
			sizes = append(sizes, utf8.RuneCountInString(p.Content))
			switch len(sizes) {
			case 1:
				<-req.Context().Done()
				return nil, req.Context().Err()
			default:
				return moderationTestSuggestion("block")
			}
		})
		route := cfg.moderationRoutes[0]
		route.config.TimeoutMS, route.config.RetryCount = 100, 1
		result, err := svc.callProtectedModeration(t.Context(), protectedTestInput("test"), cfg, ContentModerationInput{Text: strings.Repeat("文", 2500)}, true)
		require.NoError(t, err)
		require.True(t, result.Flagged)
		require.Equal(t, []int{2500, 2500}, sizes)
		require.True(t, result.EngineMeta.InspectionComplete)
		require.Equal(t, 1, result.EngineMeta.InspectedChunks)
		require.Zero(t, route.state.cooldownUntil.Load())
	})
}

func TestModerationReliabilityBusyRoute(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		svc, cfg := moderationReliabilityService(t, func(req *http.Request) (*http.Response, error) { return moderationTestSuggestion("mask") })
		route := cfg.moderationRoutes[0]
		entered := make(chan struct{})
		done := make(chan struct{})
		go func() {
			defer close(done)
			_, _ = svc.routeModeration(t.Context(), cfg, nil, func(context.Context, *ContentModerationConfig) (*moderationAPIResult, error) {
				close(entered)
				time.Sleep(20 * time.Millisecond)
				return &moderationAPIResult{}, nil
			})
		}()
		<-entered
		d, err := svc.Check(t.Context(), protectedTestInput("ordinary text"))
		<-done
		require.NoError(t, err)
		require.True(t, d.Blocked && d.Flagged)
		require.Zero(t, route.state.active.Load())
	})
}

func TestModerationReliabilityAliyunWholeTextLimit(t *testing.T) {
	const size = maxLocalRuleTextBytes + 4096
	text := strings.Repeat("ordinary audit text. ", size/20)
	calls := 0
	svc, cfg := moderationReliabilityService(t, func(req *http.Request) (*http.Response, error) {
		require.NoError(t, req.ParseForm())
		var params struct{ Content string }
		require.NoError(t, json.Unmarshal([]byte(req.PostForm.Get("ServiceParameters")), &params))
		require.Contains(t, params.Content, "TAIL_AUDITED")
		require.Greater(t, len([]rune(params.Content)), maxLocalRuleTextBytes)
		calls++
		return moderationTestSuggestion("pass")
	})
	text += "TAIL_AUDITED"
	cfg.Protection.MaxInputRunes = len([]rune(text)) + 128
	cfg.moderationRoutes[0].config.Protection.MaxInputRunes = cfg.Protection.MaxInputRunes
	d, err := svc.Check(t.Context(), protectedTestInput(text))
	require.NoError(t, err)
	require.True(t, d.Allowed)
	require.Equal(t, 1, calls)
}
