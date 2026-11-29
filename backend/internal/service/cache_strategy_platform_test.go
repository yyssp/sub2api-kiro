//go:build unit

package service

import (
	"context"
	"net/http"
	"testing"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/stretchr/testify/require"
)

func TestCacheStrategyPlatformBindings(t *testing.T) {
	for _, protocol := range []string{PlatformAnthropic, PlatformGemini} {
		for _, platform := range []string{PlatformAnthropic, PlatformGemini, PlatformOpenAI, PlatformKiro, PlatformAntigravity, PlatformComposite, ""} {
			t.Run(protocol+"/"+platform, func(t *testing.T) {
				strategy := &CacheStrategy{ID: 77, Config: DefaultCacheStrategyConfigForProtocol(CacheStrategyKindPrefix, protocol)}
				require.Equal(t, protocol == platform, CacheStrategyMatchesGroupPlatform(strategy.Config, platform))
				if platform == "" {
					return
				}
				repo := &cacheStrategyRepoStub{strategies: map[int64]*CacheStrategy{77: strategy}, listBoundGroups: []Group{{ID: 21, Platform: platform}}}
				for _, replace := range []bool{false, true} {
					svc := NewCacheStrategyService(repo)
					var err error
					if replace {
						err = svc.ReplaceGroups(context.Background(), 77, []int64{21})
					} else {
						err = svc.BindGroups(context.Background(), 77, []int64{21})
					}
					if protocol == platform {
						require.NoError(t, err)
					} else {
						require.Equal(t, http.StatusBadRequest, infraerrors.Code(err))
						require.Equal(t, "CACHE_STRATEGY_PLATFORM_MISMATCH", infraerrors.Reason(err))
						require.Empty(t, repo.setGroupBindings)
					}
				}
			})
		}
	}
}

func TestAdminGroupCacheStrategyRejectsPlatformMismatch(t *testing.T) {
	for _, protocol := range []string{PlatformAnthropic, PlatformGemini} {
		for _, platform := range []string{PlatformAnthropic, PlatformGemini, PlatformOpenAI, PlatformKiro, PlatformAntigravity, PlatformComposite} {
			if protocol == platform {
				continue
			}
			t.Run(protocol+"/"+platform, func(t *testing.T) {
				id := int64(77)
				strategy := &CacheStrategy{ID: id, Config: DefaultCacheStrategyConfigForProtocol(CacheStrategyKindPrefix, protocol)}
				repo := &groupRepoStubForAdmin{getByID: &Group{ID: 21, Platform: platform, Status: StatusActive}}
				svc := &adminServiceImpl{groupRepo: repo, cacheStrategyLookup: &cacheStrategyRepoStub{strategies: map[int64]*CacheStrategy{id: strategy}}}
				_, err := svc.CreateGroup(context.Background(), &CreateGroupInput{Name: "invalid", Platform: platform, RateMultiplier: 1, CacheStrategyID: &id})
				require.Equal(t, "CACHE_STRATEGY_PLATFORM_MISMATCH", infraerrors.Reason(err))
				require.Nil(t, repo.created)
				_, err = svc.UpdateGroup(context.Background(), 21, &UpdateGroupInput{CacheStrategyIDSet: true, CacheStrategyID: &id})
				require.Equal(t, "CACHE_STRATEGY_PLATFORM_MISMATCH", infraerrors.Reason(err))
				require.Nil(t, repo.updated)
			})
		}
	}
}

func TestGroupPlatformChangeRequiresUnbindingCacheStrategy(t *testing.T) {
	id := int64(77)
	repo := &groupRepoStubForAdmin{getByID: &Group{ID: 21, Platform: PlatformAnthropic, Status: StatusActive, CacheStrategyID: &id}}
	svc := &adminServiceImpl{groupRepo: repo, cacheStrategyLookup: &cacheStrategyRepoStub{strategies: map[int64]*CacheStrategy{id: {ID: id, Config: DefaultCacheStrategyConfig(CacheStrategyKindPrefix)}}}}
	_, err := svc.UpdateGroup(context.Background(), 21, &UpdateGroupInput{Platform: PlatformGemini})
	require.Equal(t, "CACHE_STRATEGY_PLATFORM_MISMATCH", infraerrors.Reason(err))
	require.Nil(t, repo.updated)
	repo.getByID.Platform = PlatformAnthropic
	group, err := svc.UpdateGroup(context.Background(), 21, &UpdateGroupInput{Platform: PlatformGemini, CacheStrategyIDSet: true})
	require.NoError(t, err)
	require.Nil(t, group.CacheStrategyID)
}

func TestStrategyPlatformChangeRejectsExistingBindings(t *testing.T) {
	id := int64(77)
	original := &CacheStrategy{ID: id, Revision: 1, Config: DefaultCacheStrategyConfig(CacheStrategyKindPrefix)}
	repo := &cacheStrategyRepoStub{strategies: map[int64]*CacheStrategy{id: original}, listBoundGroups: []Group{{ID: 21, Platform: PlatformAnthropic}}}
	candidate := *original
	candidate.Config = DefaultCacheStrategyConfigForProtocol(CacheStrategyKindPrefix, PlatformGemini)
	_, err := NewCacheStrategyService(repo).Update(context.Background(), &candidate, 1)
	require.Equal(t, "CACHE_STRATEGY_PLATFORM_MISMATCH", infraerrors.Reason(err))
	require.Equal(t, PlatformAnthropic, original.Config.Protocol)
	require.Equal(t, int64(1), candidate.Revision)
}

func TestLegacyMismatchedCacheStrategiesNeverCreatePlans(t *testing.T) {
	kinds := []string{CacheStrategyKindPrefix, CacheStrategyKindToolAware, CacheStrategyKindStableSegment, CacheStrategyKindToolPlus, CacheStrategyKindBounded, CacheStrategyKindUsageMultiplier, CacheStrategyKindDisabled}
	for _, protocol := range []string{PlatformAnthropic, PlatformGemini} {
		for _, kind := range kinds {
			for _, enabled := range []bool{true, false} {
				t.Run(protocol+"/"+kind+"/"+map[bool]string{true: "enabled", false: "disabled"}[enabled], func(t *testing.T) {
					resetCacheTracker()
					id := int64(998721)
					cfg := DefaultCacheStrategyConfigForProtocol(kind, protocol)
					GlobalCacheStrategyRegistry().Put(&CacheStrategy{ID: id, Name: "wrong platform", Config: cfg, Enabled: enabled})
					defer GlobalCacheStrategyRegistry().Delete(id)
					platform := PlatformAnthropic
					if protocol == PlatformAnthropic {
						platform = PlatformGemini
					}
					group := &Group{ID: 21, Platform: platform, CacheStrategyID: &id}
					c, _ := newGeminiNativeTestContext(t)
					for _, wire := range []string{"anthropic_messages", "gemini_generate_content", "openai_responses", "openai_chat_completions"} {
						plan := prepareCachePlanForContext(context.Background(), c, &Account{ID: 1, Platform: platform}, group, []byte(`{"messages":[{"role":"user","content":"hello"}],"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`), "test-model", wire, 100)
						require.Nil(t, plan)
						require.Nil(t, cachePlanFromContext(c))
					}
					_, ok := effectiveCacheStrategyConfig(group)
					require.False(t, ok)
					snapshotID, snapshotName := cacheStrategySnapshotForAPIKey(&APIKey{Group: group})
					require.Nil(t, snapshotID)
					require.Nil(t, snapshotName)
					require.True(t, hasBoundCacheStrategy(group), "invalid bindings must not activate legacy failover shaping")
					require.Empty(t, globalCacheTracker.entries)
					require.Empty(t, globalCacheTracker.controls)
				})
			}
		}
	}
}

func TestMismatchedGeminiStrategyPreservesUpstreamWireUsage(t *testing.T) {
	for _, stream := range []bool{false, true} {
		t.Run(map[bool]string{false: "json", true: "sse"}[stream], func(t *testing.T) {
			group, account := geminiCacheTestGroup(t, CacheStrategyKindUsageMultiplier)
			group.Platform = PlatformAnthropic
			cfg := DefaultCacheStrategyConfigForProtocol(CacheStrategyKindUsageMultiplier, PlatformGemini)
			cfg.UsageMultiplier.Input.Multiplier = 2
			cfg.UsageMultiplier.Output.Multiplier = 3
			cfg.UsageMultiplier.CacheRead.Multiplier = 4
			GlobalCacheStrategyRegistry().Put(&CacheStrategy{ID: *group.CacheStrategyID, Enabled: true, Config: cfg})
			reply := `{"candidates":[{"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":6000,"cachedContentTokenCount":4000,"candidatesTokenCount":1000,"thoughtsTokenCount":200,"totalTokenCount":7200}}`
			contentType, action := "application/json", "generateContent"
			if stream {
				reply = "data: " + reply + "\n\n"
				contentType = "text/event-stream"
				action = "streamGenerateContent"
			}
			c, rec := newGeminiNativeTestContext(t)
			SetCacheGroupContext(c, group)
			result, err := newGeminiSignalService(contentType, reply).ForwardNative(context.Background(), c, account, "gemini-2.5-pro", action, stream, []byte(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`))
			require.NoError(t, err)
			require.Equal(t, 2000, result.Usage.InputTokens)
			require.Equal(t, 4000, result.Usage.CacheReadInputTokens)
			require.Equal(t, 1200, result.Usage.OutputTokens)
			require.Nil(t, cachePlanFromContext(c))
			require.Contains(t, rec.Body.String(), `"promptTokenCount":6000`)
		})
	}
}
