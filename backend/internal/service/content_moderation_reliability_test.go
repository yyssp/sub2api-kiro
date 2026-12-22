package service

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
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
		require.Equal(t, 2, meta.FailureChunkIndex)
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
		result, err := svc.callProtectedModeration(t.Context(), protectedTestInput("test"), cfg, ContentModerationInput{Text: strings.Repeat("文", 1500)}, true)
		require.NoError(t, err)
		require.True(t, result.Flagged)
		require.Equal(t, []int{1500, 1500}, sizes)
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

func TestModerationReliabilityAliyunChunksInputBeyondLocalRuleSize(t *testing.T) {
	const size = maxLocalRuleTextBytes + 4096
	text := strings.Repeat("ordinary audit text. ", size/20)
	text += "TAIL_AUDITED"
	var expected []string
	expectedChunks := map[string]int{}
	var expectedMu sync.Mutex
	var calls atomic.Int32
	svc, cfg := moderationReliabilityService(t, func(req *http.Request) (*http.Response, error) {
		require.NoError(t, req.ParseForm())
		var params struct{ Content string }
		require.NoError(t, json.Unmarshal([]byte(req.PostForm.Get("ServiceParameters")), &params))
		require.LessOrEqual(t, utf8.RuneCountInString(params.Content), aliyunGuardrailMaxRunes)
		expectedMu.Lock()
		defer expectedMu.Unlock()
		require.Greater(t, expectedChunks[params.Content], 0, "unexpected audit chunk")
		expectedChunks[params.Content]--
		calls.Add(1)
		return moderationTestSuggestion("pass")
	})
	content, _, err := protectedModerationInput(protectedTestInput(text), cfg)
	require.NoError(t, err)
	require.Contains(t, content.Text, "TAIL_AUDITED")
	expected = mustModerationChunks(t, content.Text, aliyunGuardrailMaxRunes)
	for _, chunk := range expected {
		expectedChunks[chunk]++
	}
	cfg.Protection.MaxInputRunes = len([]rune(text)) + 128
	cfg.moderationRoutes[0].config.Protection.MaxInputRunes = cfg.Protection.MaxInputRunes
	// Serial chunk delivery keeps Aliyun requests within the shared provider
	// limiter. This fixture intentionally audits more than the local scan budget,
	// so give its complete set of mocked chunks enough time to finish.
	cfg.Protection.DeadlineMS = 10000
	result, err := svc.callProtectedModeration(t.Context(), protectedTestInput(text), cfg, content, true)
	require.NoError(t, err)
	require.NotNil(t, result)
	require.True(t, result.EngineMeta.InspectionComplete)
	require.Equal(t, len(expected), result.EngineMeta.TotalChunks)
	require.Equal(t, len(expected), result.EngineMeta.InspectedChunks)
	require.Equal(t, len(expected), int(calls.Load()))
	for _, remaining := range expectedChunks {
		require.Zero(t, remaining)
	}
}

func TestModerationReliabilityAliyunRequestConcurrencyUsesConfiguration(t *testing.T) {
	var active, maximum atomic.Int32
	svc, cfg := moderationReliabilityService(t, func(req *http.Request) (*http.Response, error) {
		current := active.Add(1)
		for previous := maximum.Load(); current > previous; previous = maximum.Load() {
			if maximum.CompareAndSwap(previous, current) {
				break
			}
		}
		defer active.Add(-1)
		time.Sleep(10 * time.Millisecond)
		return moderationTestSuggestion("pass")
	})
	cfg.Routing = nil
	cfg.Engine = ContentModerationEngineAliyun
	cfg.BaseURL = "https://green-cip.cn-beijing.aliyuncs.com"
	cfg.Model = "query_security_check_cb"
	cfg.APIKeys = []string{"TestAccess123:TestSecret123"}
	cfg.Protection.MaxConcurrency = 4
	cfg.Protection.DeadlineMS, cfg.Protection.QueueWaitMS = 2000, 500
	cfg.Protection.CacheEnabled = false
	input := protectedTestInput(strings.Repeat("long input ", 3000))
	content, _, err := protectedModerationInput(input, cfg)
	require.NoError(t, err)
	var wg sync.WaitGroup
	errors := make(chan error, 4)
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			result, err := svc.callProtectedModeration(context.Background(), input, cfg, content, true)
			if err == nil && (result == nil || !result.EngineMeta.InspectionComplete) {
				err = fmt.Errorf("Aliyun moderation did not finish all chunks")
			}
			errors <- err
		}()
	}
	wg.Wait()
	close(errors)
	for err := range errors {
		require.NoError(t, err)
	}
	require.Greater(t, maximum.Load(), int32(1))
	require.LessOrEqual(t, maximum.Load(), int32(4))
}

func mustModerationChunks(t *testing.T, text string, size int) []string {
	t.Helper()
	chunks, err := moderationChunks(text, size)
	require.NoError(t, err)
	return chunks
}

func TestModerationReliabilityUnavailableRoutePersistsDiagnosis(t *testing.T) {
	svc, cfg := moderationReliabilityService(t, func(*http.Request) (*http.Response, error) {
		t.Fatal("text-only route cannot handle an image")
		return nil, nil
	})
	cfg.Protection.FailurePolicy = "block"
	input := protectedTestInput("sample")
	decision := svc.checkSync(t.Context(), input, cfg, ContentModerationInput{Images: []string{"https://example.com/test.png"}}, "", nil, true)
	require.True(t, decision.Blocked)
	require.False(t, decision.Flagged)
	require.Len(t, svc.asyncQueueOf(), 1)
	meta := (<-svc.asyncQueueOf()).log.EngineMeta
	require.Equal(t, "routing", meta.Engine)
	require.Equal(t, "no_available_audit_channel", meta.FailureReason)
	require.Contains(t, meta.FailureDetail, "compatible=0")
	require.Contains(t, meta.FailureDetail, "images=1")
	svcRoute := cfg.moderationRoutes[0]
	svcRoute.state.cooldownUntil.Store(time.Now().Add(time.Minute).UnixNano())
	require.Contains(t, moderationRouteUnavailableDetail(svc, cfg.moderationRoutes, nil), "cooldown=1")
}
