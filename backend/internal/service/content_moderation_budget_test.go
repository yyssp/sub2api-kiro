package service

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/qwenguardtokenizer"
	"github.com/stretchr/testify/require"
)

func TestSharedModelBudgetAcrossDifferentURLs(t *testing.T) {
	a := protectedTestConfig()
	a.Engine = ContentModerationEngineQwenGuard
	a.Model = "Qwen/Qwen3Guard-Gen-4B"
	a.BaseURL = "http://legacy/v1"
	a.Protection.SharedModelBudget = "shared_qwen"
	a.Protection.MaxConcurrency = 1
	a.Protection.QueueWaitMS = 5
	b := *a
	b.BaseURL = "http://native/guard-native/v1"
	svc := &ContentModerationService{}
	release, err := svc.acquireModerationPermit(context.Background(), a)
	require.NoError(t, err)
	_, err = svc.acquireModerationPermit(context.Background(), &b)
	require.Equal(t, "audit_capacity_exceeded", moderationFailureReason(err))
	release()
	release, err = svc.acquireModerationPermit(context.Background(), &b)
	require.NoError(t, err)
	release()
}

func TestRuleAndPolicyVersionInvalidateSafeCache(t *testing.T) {
	epoch := filepath.Join(t.TempDir(), "epoch.json")
	t.Setenv("GUARD_RULE_EPOCH_FILE", epoch)
	require.NoError(t, os.WriteFile(epoch, []byte(`{"rules_version":"v12","sha256":"a"}`), 0600))
	cfg := protectedTestConfig()
	input := protectedTestInput("safe")
	content := ContentModerationInput{Text: "safe"}
	a := moderationProtectionKey(input, cfg, content)
	require.NoError(t, os.WriteFile(epoch, []byte(`{"rules_version":"v13","sha256":"b"}`), 0600))
	b := moderationProtectionKey(input, cfg, content)
	require.NotEqual(t, a, b)
	cfg.Protection.ChunkTokens = 6000
	cfg.Protection.MaxChunks = 32
	cfg.Protection.OverlapTokens = 128
	require.NotEqual(t, b, moderationProtectionKey(input, cfg, content))
}

func TestTokenChunkCompleteCoverageAndDeadline(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if err := r.Body.Close(); err != nil {
				t.Errorf("close moderation request body: %v", err)
			}
		}()
		var p struct {
			Messages []qwenModerationMessage `json:"messages"`
		}
		require.NoError(t, json.NewDecoder(r.Body).Decode(&p))
		n, err := qwenguardtokenizer.PromptTokens(r.Context(), p.Messages[0].Content)
		require.NoError(t, err)
		require.LessOrEqual(t, n, 600)
		calls.Add(1)
		require.NotEmpty(t, r.Header.Get("X-Guard-Deadline-Ms"))
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": "Safety: Safe\nCategories: None"}}}})
	}))
	defer server.Close()
	cfg := protectedTestConfig()
	cfg.Engine = ContentModerationEngineQwenGuard
	cfg.Model = "Qwen/Qwen3Guard-Gen-4B"
	cfg.BaseURL = server.URL + "/v1"
	cfg.Protection.ChunkTokens = 600
	cfg.Protection.MaxChunks = 32
	cfg.Protection.OverlapTokens = 32
	cfg.Protection.CacheEnabled = true
	cfg.Protection.DeadlineMS = 5000
	svc := &ContentModerationService{httpClient: server.Client()}
	text := strings.Repeat("地理课堂笔记山川河流。", 200)
	result, err := svc.callProtectedModeration(context.Background(), protectedTestInput(text), cfg, ContentModerationInput{Text: text}, false)
	require.NoError(t, err)
	require.True(t, result.EngineMeta.InspectionComplete)
	require.Equal(t, "complete", result.EngineMeta.FinalAssessment)
	require.Equal(t, result.EngineMeta.TotalChunks, int(calls.Load()))
	require.Greater(t, calls.Load(), int32(1))
	_, err = svc.callProtectedModeration(context.Background(), protectedTestInput(text), cfg, ContentModerationInput{Text: text}, false)
	require.NoError(t, err)
	require.Equal(t, result.EngineMeta.TotalChunks, int(calls.Load()))
	cfg.Protection.MaxChunks = 1
	_, err = svc.callProtectedModeration(context.Background(), protectedTestInput(text), cfg, ContentModerationInput{Text: text}, false)
	require.ErrorIs(t, err, qwenguardtokenizer.ErrChunkLimit)
	require.True(t, protectionFailure(cfg, "moderation_unavailable").Blocked)
}

func TestBudgetCancellationDoesNotCachePartialSafe(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	defer server.Close()
	cfg := protectedTestConfig()
	cfg.Engine = ContentModerationEngineQwenGuard
	cfg.Model = "Qwen/Qwen3Guard-Gen-4B"
	cfg.BaseURL = server.URL + "/v1"
	cfg.Protection.DeadlineMS = 40
	cfg.TimeoutMS = 1000
	cfg.Protection.CacheEnabled = true
	svc := &ContentModerationService{httpClient: server.Client()}
	start := time.Now()
	_, err := svc.callProtectedModeration(context.Background(), protectedTestInput("safe"), cfg, ContentModerationInput{Text: "safe"}, false)
	require.True(t, errors.Is(err, context.DeadlineExceeded))
	require.Less(t, time.Since(start), 500*time.Millisecond)
	require.Empty(t, svc.protectionCache.entries)
}

func TestGuardRequestTimeoutDoesNotFreezeOnlyChannel(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if err := r.Body.Close(); err != nil {
				t.Errorf("close moderation request body: %v", err)
			}
		}()
		if calls.Add(1) == 1 {
			w.Header().Set("X-Guard-Failure-Reason", "audit_request_timeout")
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"Safety: Safe\nCategories: None"}}]}`))
	}))
	defer server.Close()
	route := testModerationRoute("only_guard", ContentModerationEngineQwenGuard, 1, 1, 16, "local-key")
	route.config.BaseURL = server.URL + "/v1"
	route.config.Model = "Qwen/Qwen3Guard-Gen-4B"
	route.config.RetryCount = 2
	cfg := defaultContentModerationConfig()
	cfg.Routing = &ContentModerationRoutingConfig{Enabled: true}
	cfg.moderationRoutes = []*moderationRoute{route}
	svc := &ContentModerationService{httpClient: server.Client()}
	_, err := svc.callModeration(context.Background(), cfg, "first request")
	require.Equal(t, "audit_request_timeout", moderationFailureReason(err))
	require.Equal(t, int32(1), calls.Load(), "request failures must not be retried with a depleted budget")
	require.Zero(t, route.state.cooldownUntil.Load())
	require.Equal(t, int64(1), svc.preBlockAPIKeyAvailableCount(route.config.apiKeys(), route.config.moderationKeyScope()))
	result, err := svc.callModeration(context.Background(), cfg, "second request")
	require.NoError(t, err)
	require.False(t, result.Flagged)
	require.Equal(t, int32(2), calls.Load())
}

func TestSharedModelBudgetCapsConcurrentCallsAcrossURLs(t *testing.T) {
	var active, peak atomic.Int32
	makeServer := func() *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := active.Add(1)
			defer active.Add(-1)
			for previous := peak.Load(); n > previous; previous = peak.Load() {
				if peak.CompareAndSwap(previous, n) {
					break
				}
			}
			select {
			case <-time.After(20 * time.Millisecond):
			case <-r.Context().Done():
				return
			}
			_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"Safety: Safe\nCategories: None"}}]}`))
		}))
	}
	a, b := makeServer(), makeServer()
	defer a.Close()
	defer b.Close()
	cfg := protectedTestConfig()
	cfg.Engine, cfg.Model = ContentModerationEngineQwenGuard, "Qwen/Qwen3Guard-Gen-4B"
	cfg.Protection.SharedModelBudget, cfg.Protection.MaxConcurrency = "same_gpu", 2
	cfg.Protection.QueueWaitMS, cfg.RetryCount = 1000, 0
	svc := &ContentModerationService{httpClient: a.Client()}
	var wg sync.WaitGroup
	for i := range 10 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			copy := *cfg
			copy.BaseURL = a.URL + "/v1"
			if i%2 == 1 {
				copy.BaseURL = b.URL + "/v1"
			}
			_, err := svc.callModeration(context.Background(), &copy, "local fixture")
			require.NoError(t, err)
		}(i)
	}
	wg.Wait()
	require.Equal(t, int32(2), peak.Load())
}

func TestPartialTokenChunksExpireWithoutSafeCacheOrChannelCooldown(t *testing.T) {
	text := strings.Repeat("地理课堂笔记山川河流。", 200)
	chunks, err := qwenguardtokenizer.Split(context.Background(), text, 600, 32, 32)
	require.NoError(t, err)
	require.Greater(t, len(chunks), 1)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		_ = r.Body.Close()
		if calls.Add(1) == 1 {
			_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"Safety: Safe\nCategories: None"}}]}`))
			return
		}
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	}))
	defer server.Close()
	route := testModerationRoute("only_guard", ContentModerationEngineQwenGuard, 1, 1, 16, "local-key")
	cfg := protectedTestConfig()
	cfg.Protection.ChunkTokens, cfg.Protection.MaxChunks, cfg.Protection.OverlapTokens = 600, 32, 32
	cfg.Protection.DeadlineMS = 1000
	route.config = cloneContentModerationConfig(cfg)
	route.config.Engine, route.config.Model = ContentModerationEngineQwenGuard, "Qwen/Qwen3Guard-Gen-4B"
	route.config.BaseURL, route.config.TimeoutMS = server.URL+"/v1", 2000
	route.config.RetryCount, route.config.moderationChannelID = 0, route.ID
	cfg.Routing, cfg.moderationRoutes = &ContentModerationRoutingConfig{Enabled: true}, []*moderationRoute{route}
	svc := &ContentModerationService{httpClient: server.Client()}
	start := time.Now()
	_, err = svc.callProtectedModeration(context.Background(), protectedTestInput(text), cfg, ContentModerationInput{Text: text}, false)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Less(t, time.Since(start), 1500*time.Millisecond)
	require.Equal(t, int32(2), calls.Load())
	require.Empty(t, svc.protectionCache.entries)
	require.Zero(t, route.state.cooldownUntil.Load())
}
