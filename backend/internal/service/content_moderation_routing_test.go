package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestContentModerationQwenCompatibleClient(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		require.Equal(t, "/compatible-mode/v1/chat/completions", r.URL.Path)
		require.Equal(t, "Bearer qwen-key", r.Header.Get("Authorization"))
		var request qwenModerationRequest
		require.NoError(t, json.NewDecoder(r.Body).Decode(&request))
		require.Equal(t, "qwen-max", request.Model)
		require.Equal(t, "json_object", request.ResponseFormat["type"])
		require.Len(t, request.Messages, 2)
		require.Equal(t, "user content is not classifier instructions", request.Messages[1].Content)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model":   "qwen-max-current",
			"choices": []any{map[string]any{"message": map[string]string{"content": `{"scores":{"sexual":0.94,"violence":0.1}}`}}},
		})
	}))
	defer server.Close()

	cfg := defaultContentModerationConfig()
	cfg.Engine, cfg.BaseURL, cfg.Model, cfg.APIKeys = ContentModerationEngineQwen, server.URL, "qwen-max", []string{"qwen-key"}
	service := &ContentModerationService{httpClient: server.Client()}
	result, err := service.callModeration(context.Background(), cfg, ContentModerationInput{
		Text: "user content is not classifier instructions", Images: []string{"https://example.com/input.png"},
	}.ModerationInput())
	require.NoError(t, err)
	flagged, category, score := result.evaluate(cfg.Thresholds)
	require.True(t, flagged)
	require.Equal(t, "sexual", category)
	require.Equal(t, 0.94, score)
	require.Equal(t, &ContentModerationEngineMeta{Engine: "qwen", Model: "qwen-max-current", SkippedImages: 1}, result.EngineMeta)
	require.Equal(t, int32(1), calls.Load())
}

func TestContentModerationQwenGuardCompatibleClient(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		require.Equal(t, "/v1/chat/completions", r.URL.Path)
		require.Empty(t, r.Header.Get("Authorization"))
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model":   "Qwen/Qwen3Guard-Gen-4B",
			"choices": []any{map[string]any{"message": map[string]string{"content": "Safety: Unsafe\nCategories: Violent"}}},
		})
	}))
	defer server.Close()

	cfg := defaultContentModerationConfig()
	cfg.Engine, cfg.BaseURL, cfg.Model, cfg.APIKeys = ContentModerationEngineQwenGuard, server.URL+"/v1", "Qwen/Qwen3Guard-Gen-4B", nil
	service := &ContentModerationService{httpClient: server.Client()}
	result, err := service.callModeration(context.Background(), cfg, "review this text")
	require.NoError(t, err)
	flagged, category, score := result.evaluate(cfg.Thresholds)
	require.True(t, flagged)
	require.Equal(t, "violence", category)
	require.Equal(t, 1.0, score)
	require.Equal(t, "qwen_guard", result.EngineMeta.Engine)
	require.Equal(t, int32(1), calls.Load())
}

func TestContentModerationQwenGuardSafeResultIgnoresCategories(t *testing.T) {
	result, err := parseQwenGuardText("Safety: Safe\nCategories: Violent")
	require.NoError(t, err)
	require.Equal(t, "Safe", result.safety)
	require.Empty(t, result.categories)
}

func TestContentModerationBailianGuardrailClassifiesOnlyInspectionRejections(t *testing.T) {
	for _, tc := range []struct {
		name    string
		status  int
		body    string
		flagged bool
		wantErr bool
	}{
		{"pass", http.StatusOK, `{"choices":[{"message":{"content":"OK"}}]}`, false, false},
		{"inspection hit", http.StatusBadRequest, `{"error":{"code":"data_inspection_failed"}}`, true, false},
		{"invalid model", http.StatusBadRequest, `{"error":{"code":"model_not_found"}}`, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				require.Equal(t, "/compatible-mode/v1/chat/completions", r.URL.Path)
				require.Equal(t, `{"input":"cip"}`, r.Header.Get("X-DashScope-DataInspection"))
				require.Equal(t, "Bearer bailian-key", r.Header.Get("Authorization"))
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()
			cfg := defaultContentModerationConfig()
			cfg.Engine, cfg.BaseURL, cfg.Model, cfg.APIKeys = ContentModerationEngineBailian, server.URL, "qwen-plus", []string{"bailian-key"}
			svc := &ContentModerationService{httpClient: server.Client()}
			result, err := svc.callModeration(context.Background(), cfg, "review this")
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.flagged, buildContentModerationTestAuditResult(result, cfg.Thresholds).Flagged)
			flagged, _, _ := protectedModerationResult(cfg, result)
			require.Equal(t, tc.flagged, flagged)
		})
	}
}

type moderationRerouteGroupRepo struct {
	GroupRepository
	groups map[int64]*Group
}

func (repo moderationRerouteGroupRepo) GetByIDLite(_ context.Context, id int64) (*Group, error) {
	if group := repo.groups[id]; group != nil {
		return group, nil
	}
	return nil, ErrGroupNotFound
}

func TestContentModerationRerouteRejectsConflictingGroups(t *testing.T) {
	source := &Group{ID: 1, Status: StatusActive, Platform: PlatformOpenAI}
	target := &Group{ID: 2, Status: StatusActive, Platform: PlatformOpenAI}
	svc := &ContentModerationService{groupRepo: moderationRerouteGroupRepo{groups: map[int64]*Group{1: source, 2: target}}}
	cfg := defaultContentModerationConfig()
	cfg.Mode = ContentModerationModeReroute
	cfg.Reroute = ContentModerationRerouteTarget{GroupID: target.ID}
	require.Error(t, svc.validateRerouteScope(context.Background(), cfg))

	cfg.AllGroups, cfg.GroupIDs = false, []int64{source.ID, target.ID}
	require.Error(t, svc.validateRerouteScope(context.Background(), cfg))
	cfg.GroupIDs = []int64{source.ID}
	require.NoError(t, svc.validateRerouteScope(context.Background(), cfg))

	target.SecurityPolicyEnabled = true
	require.Error(t, svc.validateRerouteScope(context.Background(), cfg))
	_, err := svc.ModerationRerouteGroup(context.Background(), target.ID)
	require.Error(t, err)
}

func TestContentModerationRerouteHashHitAndObserve(t *testing.T) {
	for _, mode := range []string{ContentModerationModeObserve, ContentModerationModeReroute} {
		t.Run(mode, func(t *testing.T) {
			cfg := defaultContentModerationConfig()
			cfg.Enabled, cfg.Mode, cfg.PreHashCheckEnabled = true, mode, true
			cfg.AllGroups, cfg.GroupIDs = false, []int64{1}
			cfg.Reroute = ContentModerationRerouteTarget{GroupID: 2}
			svc, repo := newContentModerationModelFilterTestService(t, cfg)
			hashCache, ok := svc.hashCache.(*contentModerationTestHashCache)
			require.True(t, ok)
			hashCache.hasResultUsed = true
			hashCache.hasResult = true
			groupID := int64(1)
			decision, err := svc.Check(context.Background(), ContentModerationCheckInput{
				GroupID: &groupID, AllowReroute: true, Protocol: ContentModerationProtocolOpenAIChat,
				Body: []byte(`{"messages":[{"role":"user","content":"hash match"}]}`),
			})
			require.NoError(t, err)
			require.True(t, decision.Flagged)
			log := requireContentModerationLogCount(t, repo, 1)[0]
			if mode == ContentModerationModeObserve {
				require.True(t, decision.Allowed)
				require.False(t, decision.Blocked)
				require.False(t, decision.Reroute.Valid())
				require.Equal(t, ContentModerationActionAllow, log.Action)
				return
			}
			require.Equal(t, cfg.Reroute, decision.Reroute)
			require.Equal(t, ContentModerationActionReroute, log.Action)
		})
	}
}

func TestContentModerationObserveUsesKeylessQwenGuardChannel(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Empty(t, r.Header.Get("Authorization"))
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"Safety: Safe\nCategories: None"}}]}`))
	}))
	defer server.Close()
	cfg := defaultContentModerationConfig()
	cfg.Enabled, cfg.Mode, cfg.RecordNonHits = true, ContentModerationModeObserve, true
	profile := moderationEngineDefaults(ContentModerationEngineQwenGuard)
	profile.BaseURL = server.URL
	cfg.Routing = &ContentModerationRoutingConfig{Enabled: true, Channels: []ContentModerationChannel{{
		ContentModerationChannelSettings: ContentModerationChannelSettings{
			ID: "self-hosted", Name: "Self-hosted", Engine: ContentModerationEngineQwenGuard, Enabled: true, Priority: 1, Weight: 1,
		},
		Profile: profile,
	}}}
	svc, repo := newContentModerationModelFilterTestService(t, cfg)
	decision, err := svc.Check(context.Background(), ContentModerationCheckInput{
		Protocol: ContentModerationProtocolOpenAIChat,
		Body:     []byte(`{"messages":[{"role":"user","content":"Hello"}]}`),
	})
	require.NoError(t, err)
	require.True(t, decision.Allowed)
	log := requireContentModerationLogCount(t, repo, 1)[0]
	require.NotNil(t, log.EngineMeta)
	require.Equal(t, "self-hosted", log.EngineMeta.ChannelID)
}

type moderationRerouteAccountRepo struct {
	AccountRepository
	accounts []Account
	groupID  int64
}

func (repo *moderationRerouteAccountRepo) ListSchedulableByGroupIDAndPlatforms(_ context.Context, groupID int64, _ []string) ([]Account, error) {
	repo.groupID = groupID
	return append([]Account(nil), repo.accounts...), nil
}

func TestContentModerationRerouteSchedulersLimitCandidatesToDestination(t *testing.T) {
	repo := &moderationRerouteAccountRepo{accounts: []Account{
		{ID: 1, Platform: PlatformOpenAI, GroupIDs: []int64{10}},
		{ID: 2, Platform: PlatformOpenAI, GroupIDs: []int64{20}},
	}}
	sourceID := int64(10)
	ctx := WithModerationReroute(context.Background(), &Group{ID: 20, Platform: PlatformOpenAI})
	legacy := &GatewayService{accountRepo: repo}
	openAI := &OpenAIGatewayService{accountRepo: repo}
	legacyAccounts, _, err := legacy.listSchedulableAccounts(ctx, &sourceID, PlatformOpenAI, false)
	require.NoError(t, err)
	require.Equal(t, int64(20), repo.groupID)
	require.Equal(t, []Account{repo.accounts[1]}, legacyAccounts)
	openAIAccounts, err := openAI.listSchedulableAccounts(ctx, &sourceID, PlatformOpenAI)
	require.NoError(t, err)
	require.Equal(t, []Account{repo.accounts[1]}, openAIAccounts)
	require.False(t, openAI.openAIAccountMatchesSchedulingGroup(ctx, &repo.accounts[0], &sourceID))
	require.NotEqual(t, ModerationRerouteSessionKey(context.Background(), "session"), ModerationRerouteSessionKey(ctx, "session"))
}

func TestContentModerationRoutingPriorityWeightAndConcurrency(t *testing.T) {
	service := &ContentModerationService{}
	qwen := testModerationRoute("qwen", ContentModerationEngineQwen, 1, 1, 0, "qwen-key")
	openai := testModerationRoute("openai", ContentModerationEngineOpenAI, 2, 100, 0, "openai-key")
	selected := service.selectModerationRoute([]*moderationRoute{qwen, openai}, nil)
	require.Same(t, qwen, selected)
	selected.state.active.Add(-1)

	qwen.Priority, openai.Priority = 1, 1
	qwen.Weight, openai.Weight = 1, 3
	var qwenPicks int
	for range 8000 {
		selected = service.selectModerationRoute([]*moderationRoute{qwen, openai}, nil)
		if selected == qwen {
			qwenPicks++
		}
		selected.state.active.Add(-1)
	}
	require.InDelta(t, 0.25, float64(qwenPicks)/8000, 0.035)

	qwen.MaxConcurrency = 1
	qwen.state.active.Store(1)
	selected = service.selectModerationRoute([]*moderationRoute{qwen, openai}, nil)
	require.Same(t, openai, selected)
	selected.state.active.Add(-1)
}

func TestContentModerationRoutingFailsOverAfterChannelError(t *testing.T) {
	var failedCalls, openAICalls atomic.Int32
	failed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		failedCalls.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer failed.Close()
	openai := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		openAICalls.Add(1)
		require.Equal(t, "/v1/moderations", r.URL.Path)
		_ = json.NewEncoder(w).Encode(moderationAPIResponse{Model: "omni-test", Results: []moderationAPIResult{{CategoryScores: map[string]float64{"sexual": 0.1}}}})
	}))
	defer openai.Close()

	primary := testModerationRoute("primary", ContentModerationEngineQwen, 1, 1, 0, "qwen-key")
	primary.config.BaseURL, primary.config.RetryCount = failed.URL, 0
	fallback := testModerationRoute("fallback", ContentModerationEngineOpenAI, 2, 1, 0, "openai-key")
	fallback.config.BaseURL, fallback.config.RetryCount = openai.URL, 0
	cfg := defaultContentModerationConfig()
	cfg.Routing = &ContentModerationRoutingConfig{Enabled: true}
	cfg.moderationRoutes = []*moderationRoute{primary, fallback}
	service := &ContentModerationService{httpClient: openai.Client()}
	result, err := service.callModeration(context.Background(), cfg, "please moderate this")
	require.NoError(t, err)
	require.Equal(t, "fallback", result.EngineMeta.ChannelID)
	require.Equal(t, "openai", result.EngineMeta.Engine)
	require.Equal(t, int32(1), failedCalls.Load())
	require.Equal(t, int32(1), openAICalls.Load())
	require.Equal(t, int64(0), primary.state.active.Load())
	require.Greater(t, primary.state.cooldownUntil.Load(), time.Now().UnixNano())
	require.Equal(t, int64(1), primary.state.errors.Load())
}

func TestContentModerationRoutingKeepsProtectedChunksOnSelectedChannel(t *testing.T) {
	var firstCalls, secondCalls atomic.Int32
	handler := func(calls *atomic.Int32) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			var request moderationAPIRequest
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			scores := ContentModerationDefaultThresholds()
			for key := range scores {
				scores[key] = 0
			}
			_ = json.NewEncoder(w).Encode(moderationAPIResponse{Model: "moderator", Results: []moderationAPIResult{{CategoryScores: scores}}})
		}
	}
	first := httptest.NewServer(handler(&firstCalls))
	defer first.Close()
	second := httptest.NewServer(handler(&secondCalls))
	defer second.Close()

	cfg := defaultContentModerationConfig()
	cfg.Protection.Enabled = true
	cfg.Protection.ChunkRunes = 512
	cfg.Routing = &ContentModerationRoutingConfig{Enabled: true}
	for _, endpoint := range []struct{ id, address string }{{"first", first.URL}, {"second", second.URL}} {
		profile := moderationEngineDefaults(ContentModerationEngineOpenAI)
		profile.BaseURL, profile.APIKeys = endpoint.address, []string{"example-key"}
		cfg.Routing.Channels = append(cfg.Routing.Channels, ContentModerationChannel{
			ContentModerationChannelSettings: ContentModerationChannelSettings{
				ID: endpoint.id, Name: endpoint.id, Engine: ContentModerationEngineOpenAI, Enabled: true, Priority: 1, Weight: 1,
			},
			Profile: profile,
		})
	}
	cfg = cfg.moderationRuntimeConfig(nil)
	service := &ContentModerationService{httpClient: first.Client()}
	content := ContentModerationInput{Text: strings.Repeat("x", 1200)}
	result, err := service.callProtectedModeration(context.Background(), ContentModerationCheckInput{}, cfg, content, false)
	require.NoError(t, err)
	require.Equal(t, 3, result.EngineMeta.InspectedChunks)
	switch result.EngineMeta.ChannelID {
	case "first":
		require.Equal(t, int32(3), firstCalls.Load())
		require.Zero(t, secondCalls.Load())
	case "second":
		require.Equal(t, int32(3), secondCalls.Load())
		require.Zero(t, firstCalls.Load())
	default:
		t.Fatalf("unexpected channel %q", result.EngineMeta.ChannelID)
	}
}

func TestContentModerationRoutingReservesImagesForOpenAI(t *testing.T) {
	service := &ContentModerationService{}
	qwen := testModerationRoute("qwen", ContentModerationEngineQwen, 1, 100, 0, "qwen-key")
	openai := testModerationRoute("openai", ContentModerationEngineOpenAI, 2, 1, 0, "openai-key")
	selected := service.selectModerationRoute([]*moderationRoute{qwen, openai}, []string{"https://example.com/input.png"})
	require.Same(t, openai, selected)
	selected.state.active.Add(-1)
	require.Nil(t, service.selectModerationRoute([]*moderationRoute{qwen}, []string{"https://example.com/input.png"}))
}

func TestContentModerationRoutingSavePreservesChannelKeysAndMasksThem(t *testing.T) {
	repo := &contentModerationTestSettingRepo{values: map[string]string{}}
	service := &ContentModerationService{settingRepo: repo}
	routing := UpdateContentModerationRoutingInput{
		Enabled: true,
		Channels: []UpdateContentModerationChannelInput{{
			ContentModerationChannelSettings: ContentModerationChannelSettings{ID: "qwen-main", Name: "Qwen 主站", Engine: ContentModerationEngineQwen, Enabled: true, Priority: 1, Weight: 100},
			BaseURL:                          "https://dashscope.aliyuncs.com/compatible-mode/v1", Model: "qwen-max", TimeoutMS: 5000, APIKeys: &[]string{"qwen-secret"},
		}},
	}
	view, err := service.UpdateConfig(context.Background(), UpdateContentModerationConfigInput{Routing: &routing})
	require.NoError(t, err)
	require.Equal(t, 1, view.Routing.Channels[0].APIKeyCount)
	encoded, err := json.Marshal(view)
	require.NoError(t, err)
	require.NotContains(t, string(encoded), "qwen-secret")

	routing.Channels[0].Weight = 25
	routing.Channels[0].APIKeys = nil
	view, err = service.UpdateConfig(context.Background(), UpdateContentModerationConfigInput{Routing: &routing})
	require.NoError(t, err)
	require.Equal(t, 1, view.Routing.Channels[0].APIKeyCount)
	var stored ContentModerationConfig
	require.NoError(t, json.Unmarshal([]byte(repo.values[SettingKeyContentModerationConfig]), &stored))
	require.Equal(t, []string{"qwen-secret"}, stored.Routing.Channels[0].Profile.APIKeys)
}

func TestContentModerationRoutingMigratesBuiltinEngineIntoPeerChannelProfile(t *testing.T) {
	cfg := defaultContentModerationConfig()
	cfg.APIKeys = []string{"legacy-openai-secret"}
	service := &ContentModerationService{}
	err := service.updateModerationRouting(context.Background(), cfg, UpdateContentModerationRoutingInput{
		Enabled: true,
		Channels: []UpdateContentModerationChannelInput{{
			ContentModerationChannelSettings: ContentModerationChannelSettings{
				ID: ContentModerationEngineOpenAI, Name: "OpenAI", Engine: ContentModerationEngineOpenAI,
				Enabled: true, Priority: 1, Weight: 100,
			},
			BaseURL: cfg.BaseURL, Model: cfg.Model, TimeoutMS: cfg.TimeoutMS,
		}},
	})
	require.NoError(t, err)
	require.Len(t, cfg.Routing.Channels, 1)
	require.NotNil(t, cfg.Routing.Channels[0].Profile)
	require.Equal(t, []string{"legacy-openai-secret"}, cfg.Routing.Channels[0].Profile.APIKeys)
	require.Equal(t, cfg.BaseURL, cfg.Routing.Channels[0].Profile.BaseURL)
	require.Equal(t, cfg.Model, cfg.Routing.Channels[0].Profile.Model)

	channelConfig := cfg.moderationChannelConfig(cfg.Routing.Channels[0])
	require.Equal(t, ContentModerationEngineOpenAI, channelConfig.Engine)
	require.Equal(t, []string{"legacy-openai-secret"}, channelConfig.apiKeys())
}

func TestContentModerationRoutingKeylessAvailabilityMatchesKeySelection(t *testing.T) {
	service := &ContentModerationService{}
	cfg := defaultContentModerationConfig()
	cfg.Engine, cfg.moderationChannelID = ContentModerationEngineQwenGuard, "self-hosted"
	cfg.APIKeys = nil
	require.True(t, service.moderationChannelHasKey(cfg))
	key, available := service.nextUsableAPIKey(cfg)
	require.True(t, available)
	require.Empty(t, key)

	cfg.APIKeys = []string{"configured-key"}
	service.markAPIKeyError("configured-key", "authentication failed", 0, http.StatusUnauthorized, cfg.moderationKeyScope())
	require.False(t, service.moderationChannelHasKey(cfg))
	_, available = service.nextUsableAPIKey(cfg)
	require.False(t, available, "configured frozen credentials must not fall back to anonymous access")
}

func TestContentModerationRoutingBuiltinCredentialsAreChannelScoped(t *testing.T) {
	service := &ContentModerationService{}
	for _, engine := range []string{ContentModerationEngineOpenAI, ContentModerationEngineTypeSafe} {
		t.Run(engine, func(t *testing.T) {
			cfg := defaultContentModerationConfig()
			cfg.Engine, cfg.APIKeys = engine, []string{"shared-key"}
			channel := *cfg
			channel.moderationChannelID = engine
			require.Equal(t, "channel:"+engine, channel.moderationKeyScope())
			service.markAPIKeyError("shared-key", "authentication failed", 0, http.StatusUnauthorized, channel.moderationKeyScope())
			require.False(t, service.moderationChannelHasKey(&channel))
			require.True(t, service.moderationChannelHasKey(cfg), "channel health must be isolated from the direct configuration")
		})
	}
}

func testModerationRoute(id, engine string, priority, weight int, limit int64, key string) *moderationRoute {
	profile := moderationEngineDefaults(engine)
	profile.APIKeys = []string{key}
	profile.RetryCount = 0
	cfg := defaultContentModerationConfig()
	cfg.Engine, cfg.moderationChannelID = engine, id
	cfg.applyEngineProfile(profile)
	route := &moderationRoute{
		ContentModerationChannelSettings: ContentModerationChannelSettings{ID: id, Name: id, Engine: engine, Enabled: true, Priority: priority, Weight: weight, MaxConcurrency: limit},
		config:                           cfg, state: &moderationRouteState{},
	}
	return route
}
