package service

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	kiropkg "github.com/Wei-Shaw/sub2api/internal/pkg/kiro"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func resetCacheTracker() {
	globalCacheTracker = &cacheTracker{
		entries:  make(map[uint64]map[[32]byte]cacheEntry),
		controls: make(map[uint64]cacheControlState),
	}
}

func cacheRequestBody(label string, oneHour bool) []byte {
	ttl := ""
	if oneHour {
		ttl = `,"ttl":"1h"`
	}
	return []byte(fmt.Sprintf(
		`{"model":"claude-sonnet-4-6","metadata":{"session_id":"cache-session-%s","user_id":"session_12345678-1234-1234-1234-123456789abc"},"messages":[{"role":"user","content":[{"type":"text","text":%q,"cache_control":{"type":"ephemeral"%s}}]}]}`,
		label,
		strings.Repeat("cacheable prompt chunk "+label+" ", 512),
		ttl,
	))
}

type cacheStrategyRemoteStub struct {
	mu      sync.Mutex
	alive   map[uint64]map[[32]byte]KiroCacheRemoteValue
	lookups int
	stores  int
}

func (s *cacheStrategyRemoteStub) LookupAlive(_ context.Context, key uint64, fingerprints [][32]byte) (map[[32]byte]KiroCacheRemoteValue, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lookups++
	result := make(map[[32]byte]KiroCacheRemoteValue)
	for _, fingerprint := range fingerprints {
		if entry := s.alive[key][fingerprint]; entry.RemainingTTL > 0 {
			result[fingerprint] = entry
		}
	}
	return result, nil
}

func (s *cacheStrategyRemoteStub) RefreshEntry(_ context.Context, key uint64, fingerprint [32]byte, ttl time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.alive[key][fingerprint]
	if ok {
		entry.RemainingTTL = ttl
		s.alive[key][fingerprint] = entry
	}
	return nil
}

func (s *cacheStrategyRemoteStub) StoreEntries(_ context.Context, key uint64, entries []KiroCacheRemoteEntry) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stores++
	if s.alive == nil {
		s.alive = make(map[uint64]map[[32]byte]KiroCacheRemoteValue)
	}
	if s.alive[key] == nil {
		s.alive[key] = make(map[[32]byte]KiroCacheRemoteValue)
	}
	for _, entry := range entries {
		s.alive[key][entry.Fingerprint] = KiroCacheRemoteValue{Tokens: entry.Tokens, TTL: entry.TTL, RemainingTTL: entry.TTL}
	}
	return nil
}

func (s *cacheStrategyRemoteStub) counts() (int, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lookups, s.stores
}

func TestKiroGroupCacheStrategySharesPrefixesAcrossInstances(t *testing.T) {
	resetCacheTracker()
	previousDispatch := kiroCacheEmulationAsyncDispatch
	kiroCacheEmulationAsyncDispatch = func(fn func()) { fn() }
	t.Cleanup(func() { kiroCacheEmulationAsyncDispatch = previousDispatch })

	strategyID := int64(900001)
	cfg := smallPayloadCacheConfig(CacheStrategyKindPrefix)
	cfg.AllowDerivedSession = true
	GlobalCacheStrategyRegistry().Put(&CacheStrategy{ID: strategyID, Name: "shared prefix", Enabled: true, Revision: 4, Config: cfg})
	t.Cleanup(func() { GlobalCacheStrategyRegistry().Delete(strategyID) })
	group := &Group{ID: 9002, Platform: PlatformAnthropic, CacheStrategyID: &strategyID}
	account := &Account{ID: 9003, Platform: PlatformKiro}
	body := cacheRequestBody("remote shared prefix", false)
	remote := &cacheStrategyRemoteStub{}
	ctx := context.Background()

	first := (&GatewayService{kiroCacheEmulationRemote: remote}).prepareCacheEmulationUsage(ctx, account, group, body, "claude-sonnet-4-6", 2000)
	require.NotNil(t, first)
	require.Positive(t, first.result().CacheCreationInputTokens)
	firstUsage := ClaudeUsage{InputTokens: 2000, OutputTokens: 18}
	first.projectClaude(&firstUsage)
	first.commit()

	resetCacheTracker()
	second := (&GatewayService{kiroCacheEmulationRemote: remote}).prepareCacheEmulationUsage(ctx, account, group, body, "claude-sonnet-4-6", 2000)
	require.NotNil(t, second)
	require.Positive(t, second.result().CacheReadInputTokens)
	secondUsage := ClaudeUsage{InputTokens: 2000, OutputTokens: 18}
	second.projectClaude(&secondUsage)
	second.commit()

	otherGroup := &Group{ID: 9004, Platform: PlatformAnthropic, CacheStrategyID: &strategyID}
	resetCacheTracker()
	isolated := (&GatewayService{kiroCacheEmulationRemote: remote}).prepareCacheEmulationUsage(ctx, account, otherGroup, body, "claude-sonnet-4-6", 2000)
	require.NotNil(t, isolated)
	require.Zero(t, isolated.result().CacheReadInputTokens)

	lookups, stores := remote.counts()
	require.Equal(t, 3, lookups)
	require.Equal(t, 2, stores)
}

func TestNonKiroGroupCacheStrategyDoesNotUseKiroRemoteStore(t *testing.T) {
	resetCacheTracker()
	previousDispatch := kiroCacheEmulationAsyncDispatch
	kiroCacheEmulationAsyncDispatch = func(fn func()) { fn() }
	t.Cleanup(func() { kiroCacheEmulationAsyncDispatch = previousDispatch })

	strategyID := int64(900005)
	cfg := smallPayloadCacheConfig(CacheStrategyKindPrefix)
	cfg.AllowDerivedSession = true
	GlobalCacheStrategyRegistry().Put(&CacheStrategy{ID: strategyID, Name: "local prefix", Enabled: true, Revision: 1, Config: cfg})
	t.Cleanup(func() { GlobalCacheStrategyRegistry().Delete(strategyID) })
	group := &Group{ID: 9006, Platform: PlatformAnthropic, CacheStrategyID: &strategyID}
	account := &Account{ID: 9007, Platform: PlatformAnthropic}
	remote := &cacheStrategyRemoteStub{}
	plan := (&GatewayService{kiroCacheEmulationRemote: remote}).prepareCacheEmulationUsage(
		context.Background(), account, group, cacheRequestBody("non kiro", false), "claude-sonnet-4-6", 2000,
	)
	require.NotNil(t, plan)
	plan.commit()
	lookups, stores := remote.counts()
	require.Zero(t, lookups)
	require.Zero(t, stores)
}

type cacheStrategyRepoStub struct {
	listBoundGroups     []Group
	listBoundGroupsErr  error
	setGroupBindings    []int64
	setGroupBindingsErr error
	strategies          map[int64]*CacheStrategy
	boundGroupCount     int
	deleteCalls         int
	deleteErr           error
}

func (s *cacheStrategyRepoStub) Create(context.Context, *CacheStrategy) error {
	panic("unexpected Create call")
}

func (s *cacheStrategyRepoStub) GetByID(_ context.Context, id int64) (*CacheStrategy, error) {
	if s.strategies == nil {
		return &CacheStrategy{ID: id, Config: DefaultCacheStrategyConfig(CacheStrategyKindPrefix)}, nil
	}
	return s.strategies[id], nil
}

func (s *cacheStrategyRepoStub) List(context.Context, string) ([]CacheStrategy, error) {
	panic("unexpected List call")
}

func (s *cacheStrategyRepoStub) Update(context.Context, *CacheStrategy) error {
	panic("unexpected Update call")
}

func (s *cacheStrategyRepoStub) Delete(_ context.Context, _ int64) error {
	s.deleteCalls++
	return s.deleteErr
}

func (s *cacheStrategyRepoStub) CountBoundGroups(context.Context, int64) (int, error) {
	return s.boundGroupCount, nil
}

func (s *cacheStrategyRepoStub) ListBoundGroups(context.Context, int64) ([]Group, error) {
	if s.listBoundGroupsErr != nil {
		return nil, s.listBoundGroupsErr
	}
	out := make([]Group, len(s.listBoundGroups))
	copy(out, s.listBoundGroups)
	return out, nil
}

func (s *cacheStrategyRepoStub) GetGroupBindings(_ context.Context, groupIDs []int64) ([]Group, error) {
	byID := make(map[int64]Group, len(s.listBoundGroups))
	for _, group := range s.listBoundGroups {
		if group.Platform == "" {
			group.Platform = PlatformAnthropic
		}
		byID[group.ID] = group
	}
	out := make([]Group, 0, len(groupIDs))
	for _, groupID := range groupIDs {
		if group, ok := byID[groupID]; ok {
			out = append(out, group)
		}
	}
	return out, nil
}

func (s *cacheStrategyRepoStub) SetGroupBindings(_ context.Context, _ int64, groupIDs []int64) error {
	if s.setGroupBindingsErr != nil {
		return s.setGroupBindingsErr
	}
	s.setGroupBindings = append(s.setGroupBindings[:0], groupIDs...)
	return nil
}

func (s *cacheStrategyRepoStub) ReplaceGroupBindings(_ context.Context, _ int64, groupIDs []int64) error {
	s.setGroupBindings = append(s.setGroupBindings[:0], groupIDs...)
	return nil
}

type cacheStrategyAuthInvalidatorStub struct {
	groupIDs []int64
}

func (s *cacheStrategyAuthInvalidatorStub) InvalidateAuthCacheByKey(context.Context, string) {}

func (s *cacheStrategyAuthInvalidatorStub) InvalidateAuthCacheByUserID(context.Context, int64) {}

func (s *cacheStrategyAuthInvalidatorStub) InvalidateAuthCacheByGroupID(_ context.Context, groupID int64) {
	s.groupIDs = append(s.groupIDs, groupID)
}

func TestCacheStrategyBindingAppliesToAnthropicMessagesProfile(t *testing.T) {
	resetCacheTracker()
	strategyID := int64(900001)
	GlobalCacheStrategyRegistry().Put(&CacheStrategy{
		ID:       strategyID,
		Name:     "anthropic-prefix",
		Enabled:  true,
		Revision: 1,
		Config: func() CacheStrategyConfig {
			cfg := smallPayloadCacheConfig(CacheStrategyKindPrefix)
			cfg.CoverageRatio = 0.5
			cfg.UsageRatio = 1
			// kiro.rs prompt_cache.rs: target_cache_tokens, compute/update_with_bounds.
			cfg.MinCacheableTokens = 1
			return cfg
		}(),
	})
	group := &Group{ID: 9001, Platform: PlatformAnthropic, CacheStrategyID: &strategyID}
	account := &Account{ID: 9002, Platform: PlatformAnthropic}
	body := []byte(`{"model":"claude-sonnet-4-6","metadata":{"session_id":"bound-session","user_id":"session_12345678-1234-1234-1234-123456789abc"},"messages":[{"role":"user","content":[{"type":"text","text":"` + strings.Repeat("bound strategy ", 512) + `","cache_control":{"type":"ephemeral"}}]}]}`)

	first := (&GatewayService{}).buildCacheEmulationUsage(context.Background(), account, group, body, "claude-sonnet-4-6", 2000)
	require.NotNil(t, first)
	// kiro.rs prompt_cache.rs: target_cache_tokens, compute/update_with_bounds.
	require.InDelta(t, 1000, first.CacheCreationInputTokens, 60)
	// k1 to_target_ratio_usage keeps raw request input in addition to the cached target.
	require.Equal(t, 2000, first.InputTokens)

	second := (&GatewayService{}).buildCacheEmulationUsage(context.Background(), account, group, body, "claude-sonnet-4-6", 2000)
	require.NotNil(t, second)
	require.Equal(t, first.CacheCreationInputTokens, second.CacheReadInputTokens)
	require.Zero(t, second.CacheCreationInputTokens)
}

// kiro.rs prompt_cache.rs: target_cache_tokens, compute/update_with_bounds.
func TestPrefixCoverageRatioAppliesOnceAcrossWriteAndRead(t *testing.T) {
	resetCacheTracker()
	strategyID := int64(900002)
	GlobalCacheStrategyRegistry().Put(&CacheStrategy{
		ID:       strategyID,
		Name:     "prefix-coverage-ratio-once",
		Enabled:  true,
		Revision: 1,
		Config: func() CacheStrategyConfig {
			cfg := smallPayloadCacheConfig(CacheStrategyKindPrefix)
			cfg.CoverageRatio = 0.5
			cfg.UsageRatio = 1
			cfg.MinCacheableTokens = 100
			return cfg
		}(),
	})
	defer GlobalCacheStrategyRegistry().Delete(strategyID)
	group := &Group{ID: 9003, Platform: PlatformAnthropic, CacheStrategyID: &strategyID}
	account := &Account{ID: 9004, Platform: PlatformAnthropic}
	body := []byte(`{"model":"claude-sonnet-4-6","metadata":{"session_id":"ratio-once-session","user_id":"session_12345678-1234-1234-1234-123456789abc"},"messages":[{"role":"user","content":[{"type":"text","text":"` + strings.Repeat("ratio once ", 1024) + `","cache_control":{"type":"ephemeral"}}]}]}`)

	first := (&GatewayService{}).buildCacheEmulationUsage(context.Background(), account, group, body, "claude-sonnet-4-6", 4000)
	require.NotNil(t, first)
	require.Positive(t, first.CacheCreationInputTokens)
	firstCreated := first.CacheCreationInputTokens

	// kiro.rs prompt_cache.rs: target_cache_tokens, compute/update_with_bounds.
	second := (&GatewayService{}).buildCacheEmulationUsage(context.Background(), account, group, body, "claude-sonnet-4-6", 4000)
	require.NotNil(t, second)
	require.Equal(t, firstCreated, second.CacheReadInputTokens)
	require.Zero(t, second.CacheCreationInputTokens)
}

func TestCacheStrategyDeleteRejectsBoundGroupsBeforeRepositoryDelete(t *testing.T) {
	repo := &cacheStrategyRepoStub{boundGroupCount: 2}
	svc := NewCacheStrategyService(repo)

	err := svc.Delete(context.Background(), 7001)

	require.Error(t, err)
	require.Equal(t, 409, infraerrors.Code(err))
	require.Equal(t, "CACHE_STRATEGY_BOUND_TO_GROUPS", infraerrors.Reason(err))
	require.Equal(t, "2", infraerrors.FromError(err).Metadata["bound_group_count"])
	require.Zero(t, repo.deleteCalls)
}

func TestCacheSessionKeyReadsClaudeCodeJSONMetadataUserID(t *testing.T) {
	body := []byte(`{"model":"claude-sonnet-4-5-20250929","metadata":{"user_id":"{\"device_id\":\"device-a\",\"session_id\":\"claude-code-session-42\"}"},"messages":[{"role":"user","content":"follow-up"}]}`)
	require.Equal(t, "claude-code-session-42", cacheSessionKey(body, false))
}

func TestCacheStrategyBindGroupsInvalidatesOldAndNewGroupAuthSnapshots(t *testing.T) {
	repo := &cacheStrategyRepoStub{
		listBoundGroups: []Group{
			{ID: 11},
			{ID: 12},
			{ID: 13},
		},
	}
	invalidator := &cacheStrategyAuthInvalidatorStub{}
	svc := NewCacheStrategyService(repo, invalidator)

	err := svc.BindGroups(context.Background(), 42, []int64{12, 13})
	require.NoError(t, err)
	require.Equal(t, []int64{12, 13}, repo.setGroupBindings)
	require.ElementsMatch(t, []int64{11, 12, 13}, invalidator.groupIDs)
}

func TestCacheStrategyBindGroupsRejectsAlreadyBoundGroup(t *testing.T) {
	repo := &cacheStrategyRepoStub{
		listBoundGroups: []Group{
			{ID: 21, Name: "alpha", CacheStrategyID: cacheStrategyPtrInt64(1001)},
		},
	}
	svc := NewCacheStrategyService(repo)

	err := svc.BindGroups(context.Background(), 1002, []int64{21})
	require.Error(t, err)
	require.Equal(t, 409, infraerrors.Code(err))
	require.Equal(t, "CACHE_STRATEGY_GROUP_CONFLICT", infraerrors.Reason(err))
	require.Contains(t, infraerrors.Message(err), "group is already bound to a cache strategy")
	md := infraerrors.FromError(err).Metadata
	require.Equal(t, "21", md["group_id"])
	require.Equal(t, "alpha", md["group_name"])
	require.Equal(t, "1001", md["current_strategy_id"])
	require.Equal(t, "1002", md["requested_strategy_id"])
	require.Contains(t, md["reason"], "unbind")
	require.Empty(t, repo.setGroupBindings)
}

func TestCacheStrategyBindGroupsRejectsRepeatedBindingToSameStrategy(t *testing.T) {
	repo := &cacheStrategyRepoStub{
		listBoundGroups: []Group{
			{ID: 31, Name: "beta", CacheStrategyID: cacheStrategyPtrInt64(1003)},
		},
	}
	svc := NewCacheStrategyService(repo)

	err := svc.BindGroups(context.Background(), 1003, []int64{31})
	require.Error(t, err)
	require.Equal(t, 409, infraerrors.Code(err))
	require.Equal(t, "CACHE_STRATEGY_GROUP_CONFLICT", infraerrors.Reason(err))
	md := infraerrors.FromError(err).Metadata
	require.Equal(t, "31", md["group_id"])
	require.Equal(t, "beta", md["group_name"])
	require.Equal(t, "1003", md["current_strategy_id"])
	require.Equal(t, "1003", md["requested_strategy_id"])
	require.Contains(t, md["reason"], "repeated binding")
	require.Empty(t, repo.setGroupBindings)
}

func TestCacheStrategyReplaceGroupsAllowsExistingOwnerAndPreservesConflictChecks(t *testing.T) {
	repo := &cacheStrategyRepoStub{
		listBoundGroups: []Group{
			{ID: 31, Name: "owned", CacheStrategyID: cacheStrategyPtrInt64(1003)},
			{ID: 32, Name: "other", CacheStrategyID: cacheStrategyPtrInt64(1004)},
		},
	}
	svc := NewCacheStrategyService(repo)

	require.NoError(t, svc.ReplaceGroups(context.Background(), 1003, []int64{31}))
	require.Equal(t, []int64{31}, repo.setGroupBindings)

	err := svc.ReplaceGroups(context.Background(), 1003, []int64{31, 32})
	require.Error(t, err)
	require.Equal(t, 409, infraerrors.Code(err))
	md := infraerrors.FromError(err).Metadata
	require.Equal(t, "32", md["group_id"])
	require.Equal(t, "1004", md["current_strategy_id"])
	require.Equal(t, "1003", md["requested_strategy_id"])
}

func TestBoundCacheStrategyIsolatesCacheByAccount(t *testing.T) {
	resetCacheTracker()
	strategyID := int64(900003)
	cfg := smallPayloadCacheConfig(CacheStrategyKindPrefix)
	cfg.MinCacheableTokens = 1
	// 默认作用域已改成「分组 + 会话」（换账号仍命中）。按账号隔离是可选行为，
	// 这条测试验证的正是它，所以要显式声明，不能依赖默认值。
	cfg.ScopeMode = CacheScopeModeGroupAccountSession
	GlobalCacheStrategyRegistry().Put(&CacheStrategy{
		ID:       strategyID,
		Name:     "account isolation",
		Enabled:  true,
		Revision: 1,
		Config:   cfg,
	})
	defer GlobalCacheStrategyRegistry().Delete(strategyID)

	group := &Group{ID: 9005, Platform: PlatformAnthropic, CacheStrategyID: &strategyID}
	body := cacheRequestBody("bound account isolation", false)
	svc := &GatewayService{}

	first := svc.buildCacheEmulationUsage(
		context.Background(),
		&Account{ID: 9006, Platform: PlatformAnthropic},
		group,
		body,
		"claude-sonnet-4-6",
		2000,
	)
	require.NotNil(t, first)
	require.Greater(t, first.CacheCreationInputTokens, 0)
	require.Zero(t, first.CacheReadInputTokens)

	switchedAccount := svc.buildCacheEmulationUsage(
		context.Background(),
		&Account{ID: 9007, Platform: PlatformAnthropic},
		group,
		body,
		"claude-sonnet-4-6",
		2000,
	)
	require.NotNil(t, switchedAccount)
	require.Greater(t, switchedAccount.CacheCreationInputTokens, 0)
	require.Zero(t, switchedAccount.CacheReadInputTokens)
}

// 默认作用域「分组 + 会话」：同一会话换账号必须命中已有前缀。
// 带上账号会让每次账号切换都重建缓存，白白重写一遍前缀。
func TestDefaultScopeSharesCacheAcrossAccounts(t *testing.T) {
	resetCacheTracker()
	strategyID := int64(900009)
	cfg := smallPayloadCacheConfig(CacheStrategyKindPrefix)
	cfg.MinCacheableTokens = 1
	require.Equal(t, CacheScopeModeGroupSession, cfg.ScopeMode, "默认作用域应为分组 + 会话")
	GlobalCacheStrategyRegistry().Put(&CacheStrategy{
		ID: strategyID, Name: "default scope", Enabled: true, Revision: 1, Config: cfg,
	})
	defer GlobalCacheStrategyRegistry().Delete(strategyID)

	group := &Group{ID: 9009, Platform: PlatformAnthropic, CacheStrategyID: &strategyID}
	body := cacheRequestBody("default scope sharing", false)
	svc := &GatewayService{}

	first := svc.buildCacheEmulationUsage(context.Background(),
		&Account{ID: 9010, Platform: PlatformAnthropic}, group, body, "claude-sonnet-4-6", 2000)
	require.NotNil(t, first)
	require.Greater(t, first.CacheCreationInputTokens, 0)
	require.Zero(t, first.CacheReadInputTokens)

	switched := svc.buildCacheEmulationUsage(context.Background(),
		&Account{ID: 9011, Platform: PlatformAnthropic}, group, body, "claude-sonnet-4-6", 2000)
	require.NotNil(t, switched)
	require.Greater(t, switched.CacheReadInputTokens, 0, "换账号后应命中同一会话的前缀")
}

func TestCacheTrackerFallsBackToOlderBreakpointWhenCreationIsCapped(t *testing.T) {
	resetCacheTracker()
	strategyID := int64(900004)
	cfg := smallPayloadCacheConfig(CacheStrategyKindPrefix)
	cfg.MinCacheableTokens = 1
	cfg.CoverageRatio = 1
	cfg.MaxNewCreationTokensPerRequest = 1500
	cfg.IncrementalCreateEnabled = false
	GlobalCacheStrategyRegistry().Put(&CacheStrategy{
		ID:       strategyID,
		Name:     "bounded older breakpoint",
		Enabled:  true,
		Revision: 1,
		Config:   cfg,
	})
	defer GlobalCacheStrategyRegistry().Delete(strategyID)

	group := &Group{ID: 9007, Platform: PlatformAnthropic, CacheStrategyID: &strategyID}
	account := &Account{ID: 9008, Platform: PlatformOpenAI}
	body := []byte(`{"model":"claude-sonnet-4-6","metadata":{"session_id":"bounded-older-breakpoint"},"messages":[]}`)

	// Build more than cachePrefixLookbackLimit complete historical boundaries.
	// The creation cap permits only the first boundary to be committed. The
	// second identical request must still find that older cached prefix.
	blocks := make([]pendingCacheBlock, 0, cachePrefixLookbackLimit+3)
	ttl := cacheDefaultTTL
	for i := 0; i < cachePrefixLookbackLimit+3; i++ {
		messageIndex := i
		blocks = append(blocks, pendingCacheBlock{
			value:         map[string]any{"kind": "message", "message_index": i, "text": fmt.Sprintf("stable-%d", i)},
			tokens:        1000,
			breakpointTTL: &ttl,
			messageIndex:  &messageIndex,
			isMessageEnd:  true,
		})
	}
	profile, ok := buildCacheProfileFromBlocksWithMin(
		"claude-sonnet-4-6",
		(cachePrefixLookbackLimit+3)*1000+1000,
		map[string]any{"protocol": "chat_completions", "model": "claude-sonnet-4-6"},
		blocks,
		1,
	)
	require.True(t, ok)
	profile.rawBody = append([]byte(nil), body...)
	profile.protocolFamily = "openai_chat_completions"

	svc := &GatewayService{}
	first := svc.prepareCacheEmulationPlanFromProfile(context.Background(), account, group, profile, profile.totalInputTokens)
	require.NotNil(t, first)
	require.NotNil(t, first.result())
	require.Zero(t, first.result().CacheReadInputTokens)
	// Source target ratio is jittered before scaling each stored point.
	require.Positive(t, first.result().CacheCreationInputTokens)
	require.LessOrEqual(t, first.result().CacheCreationInputTokens, cfg.MaxNewCreationTokensPerRequest)
	first.commit()
	globalCacheTracker.mu.Lock()
	firstFingerprint := first.profile.blocks[0].prefixFingerprint
	written := globalCacheTracker.entries[first.cacheKey][firstFingerprint].tokens
	for fingerprint := range globalCacheTracker.entries[first.cacheKey] {
		if fingerprint != firstFingerprint {
			delete(globalCacheTracker.entries[first.cacheKey], fingerprint)
		}
	}
	globalCacheTracker.mu.Unlock()
	require.Positive(t, written)

	secondProfile, ok := buildCacheProfileFromBlocksWithMin(
		"claude-sonnet-4-6",
		(cachePrefixLookbackLimit+3)*1000+1000,
		map[string]any{"protocol": "chat_completions", "model": "claude-sonnet-4-6"},
		blocks,
		1,
	)
	require.True(t, ok)
	secondProfile.rawBody = append([]byte(nil), body...)
	secondProfile.protocolFamily = "openai_chat_completions"
	second := svc.prepareCacheEmulationPlanFromProfile(context.Background(), account, group, secondProfile, secondProfile.totalInputTokens)
	require.NotNil(t, second)
	require.NotNil(t, second.result())
	require.Equal(t, written, second.result().CacheReadInputTokens)
	require.Zero(t, second.result().CacheCreationInputTokens)
}

func TestCacheStrategyDisabledBindingSkipsReadAndWrite(t *testing.T) {
	resetCacheTracker()
	strategyID := int64(900002)
	cfg := smallPayloadCacheConfig(CacheStrategyKindDisabled)
	GlobalCacheStrategyRegistry().Put(&CacheStrategy{ID: strategyID, Name: "disabled", Enabled: true, Revision: 1, Config: cfg})
	group := &Group{ID: 9003, Platform: PlatformAnthropic, CacheStrategyID: &strategyID}
	account := &Account{ID: 9004, Platform: PlatformKiro}
	require.Nil(t, (&GatewayService{}).buildCacheEmulationUsage(context.Background(), account, group, cacheRequestBody("disabled binding", false), "claude-sonnet-4-6", 2000))
}

func TestCacheStrategySnapshotKeepsExplicitDisabledBinding(t *testing.T) {
	strategyID := int64(900003)
	cfg := smallPayloadCacheConfig(CacheStrategyKindDisabled)
	GlobalCacheStrategyRegistry().Put(&CacheStrategy{
		ID:       strategyID,
		Name:     "显式关闭缓存",
		Enabled:  true,
		Revision: 1,
		Config:   cfg,
	})
	group := &Group{ID: 9004, Platform: PlatformAnthropic, CacheStrategyID: &strategyID}
	apiKey := &APIKey{ID: 9005, Group: group}

	id, name := cacheStrategySnapshotForAPIKey(apiKey)
	require.NotNil(t, id)
	require.NotNil(t, name)
	require.Equal(t, strategyID, *id)
	require.Equal(t, "显式关闭缓存", *name)
}

func TestCacheUsagePolicyProjectsInputOutputAndCacheBuckets(t *testing.T) {
	policy := DefaultCacheUsagePolicy()
	policy.Input = CacheUsageFieldPolicy{
		Mode:                 CacheUsageFieldSampleMax,
		MaxTokens:            100,
		MoveDeltaToCacheRead: true,
		NormalMaxMultiplier:  1.1,
	}
	policy.Output = CacheUsageFieldPolicy{
		Mode:                CacheUsageFieldSampleMax,
		MaxTokens:           20,
		NormalMaxMultiplier: 1.1,
	}
	policy.CacheRead = CacheUsageFieldPolicy{
		Mode:                CacheUsageFieldSampleMax,
		MaxTokens:           50,
		NormalMaxMultiplier: 1.1,
	}
	policy.CacheCreation = CacheUsageFieldPolicy{
		Mode:                CacheUsageFieldSampleMax,
		MaxTokens:           70,
		NormalMaxMultiplier: 1.1,
	}
	usage := &ClaudeUsage{
		InputTokens:              200,
		OutputTokens:             40,
		CacheReadInputTokens:     20,
		CacheCreationInputTokens: 80,
		CacheCreation5mTokens:    50,
		CacheCreation1hTokens:    30,
	}
	projectClaudeUsage(usage, nil, policy, 42)
	require.Greater(t, usage.InputTokens, 0)
	require.LessOrEqual(t, usage.InputTokens, 100)
	require.Greater(t, usage.OutputTokens, 0)
	require.LessOrEqual(t, usage.OutputTokens, 20)
	require.Greater(t, usage.CacheReadInputTokens, 0)
	// The source samples existing reads first, then adds the reduced input.
	inputDelta := 200 - usage.InputTokens
	require.Greater(t, usage.CacheReadInputTokens-inputDelta, 0)
	require.LessOrEqual(t, usage.CacheReadInputTokens-inputDelta, 20)
	require.GreaterOrEqual(t, usage.CacheCreationInputTokens, 0)
	require.LessOrEqual(t, usage.CacheCreationInputTokens, 70)
	require.Equal(t, usage.CacheCreationInputTokens, usage.CacheCreation5mTokens+usage.CacheCreation1hTokens)
}

func TestCacheUsagePolicySampleTargetIsDeterministic(t *testing.T) {
	policy := DefaultCacheUsagePolicy()
	policy.Output = CacheUsageFieldPolicy{
		Mode:                CacheUsageFieldSampleTarget,
		TargetTokens:        100,
		NormalMaxMultiplier: 1.2,
	}
	a := &ClaudeUsage{InputTokens: 1, OutputTokens: 1000}
	b := &ClaudeUsage{InputTokens: 1, OutputTokens: 1000}
	projectClaudeUsage(a, nil, policy, 99)
	projectClaudeUsage(b, nil, policy, 99)
	require.Equal(t, a.OutputTokens, b.OutputTokens)
	require.GreaterOrEqual(t, a.OutputTokens, 1)
	require.LessOrEqual(t, a.OutputTokens, 1000)
}

func TestNormalizeCacheStrategyConfigUsageDefaultsAndValidation(t *testing.T) {
	cfg := smallPayloadCacheConfig(CacheStrategyKindPrefix)
	cfg.Usage.Input = CacheUsageFieldPolicy{Mode: CacheUsageFieldSampleMax}
	_, err := NormalizeCacheStrategyConfig(cfg)
	require.Error(t, err)

	cfg.Usage.Input = CacheUsageFieldPolicy{
		Mode:                CacheUsageFieldSampleTarget,
		TargetTokens:        96,
		NormalMaxMultiplier: 1.1,
	}
	normalized, err := NormalizeCacheStrategyConfig(cfg)
	require.NoError(t, err)
	require.Equal(t, CacheUsageFieldSampleTarget, normalized.Usage.Input.Mode)
	require.Equal(t, 96, normalized.Usage.Input.TargetTokens)
}

func TestBoundCacheStrategySeparatesModelAndSessionScopes(t *testing.T) {
	resetCacheTracker()
	strategyID := int64(900004)
	cfg := smallPayloadCacheConfig(CacheStrategyKindPrefix)
	cfg.MinCacheableTokens = 1
	GlobalCacheStrategyRegistry().Put(&CacheStrategy{
		ID: strategyID, Name: "scope isolation", Enabled: true, Revision: 1, Config: cfg,
	})
	defer GlobalCacheStrategyRegistry().Delete(strategyID)

	group := &Group{ID: 9008, Platform: PlatformAnthropic, CacheStrategyID: &strategyID}
	account := &Account{ID: 9009, Platform: PlatformAnthropic}
	svc := &GatewayService{}
	body := []byte(`{"model":"claude-sonnet-4-6","metadata":{"session_id":"session-a","user_id":"session_12345678-1234-1234-1234-123456789abc"},"system":"` + strings.Repeat("stable system instructions ", 240) + `","messages":[{"role":"user","content":"long stable prompt"}]}`)

	first := svc.buildCacheEmulationUsage(context.Background(), account, group, body, "claude-sonnet-4-6", 2000)
	require.NotNil(t, first)
	require.Zero(t, first.CacheReadInputTokens)
	require.Greater(t, first.CacheCreationInputTokens, 0)

	sameSession := svc.buildCacheEmulationUsage(context.Background(), account, group, body, "claude-sonnet-4-6", 2000)
	require.NotNil(t, sameSession)
	require.Greater(t, sameSession.CacheReadInputTokens, 0)

	otherSessionBody := bytes.ReplaceAll(body, []byte("session-a"), []byte("session-b"))
	otherSessionBody = bytes.ReplaceAll(otherSessionBody, []byte("session_12345678"), []byte("session_22345678"))
	otherSession := svc.buildCacheEmulationUsage(context.Background(), account, group, otherSessionBody, "claude-sonnet-4-6", 2000)
	require.NotNil(t, otherSession)
	require.Zero(t, otherSession.CacheReadInputTokens)
	require.Greater(t, otherSession.CacheCreationInputTokens, 0)

	otherModel := svc.buildCacheEmulationUsage(context.Background(), account, group, body, "claude-sonnet-4-5", 2000)
	require.NotNil(t, otherModel)
	// k1 PromptCacheScope shares prefix state across models; only creation control is model-scoped.
	require.Positive(t, otherModel.CacheReadInputTokens)
	require.Zero(t, otherModel.CacheCreationInputTokens)
}

func TestBoundCacheStrategyGroupSessionSharesCacheAcrossAccounts(t *testing.T) {
	resetCacheTracker()
	strategyID := int64(900006)
	cfg := smallPayloadCacheConfig(CacheStrategyKindPrefix)
	cfg.MinCacheableTokens = 1
	cfg.ScopeMode = CacheScopeModeGroupSession
	GlobalCacheStrategyRegistry().Put(&CacheStrategy{
		ID: strategyID, Name: "group session scope", Enabled: true, Revision: 1, Config: cfg,
	})
	defer GlobalCacheStrategyRegistry().Delete(strategyID)

	group := &Group{ID: 9012, Platform: PlatformAnthropic, CacheStrategyID: &strategyID}
	body := cacheRequestBody("group session shared cache", false)
	svc := &GatewayService{}

	first := svc.buildCacheEmulationUsage(
		context.Background(),
		&Account{ID: 9013, Platform: PlatformAnthropic},
		group,
		body,
		"claude-sonnet-4-6",
		2000,
	)
	require.NotNil(t, first)
	require.Zero(t, first.CacheReadInputTokens)
	require.Greater(t, first.CacheCreationInputTokens, 0)

	sharedAcrossAccount := svc.buildCacheEmulationUsage(
		context.Background(),
		&Account{ID: 9014, Platform: PlatformAnthropic},
		group,
		body,
		"claude-sonnet-4-6",
		2000,
	)
	require.NotNil(t, sharedAcrossAccount)
	require.Greater(t, sharedAcrossAccount.CacheReadInputTokens, 0)
	require.Zero(t, sharedAcrossAccount.CacheCreationInputTokens)
}

func TestCreationCapAlsoLimitsCommittedBreakpoints(t *testing.T) {
	resetCacheTracker()
	strategyID := int64(900005)
	cfg := smallPayloadCacheConfig(CacheStrategyKindPrefix)
	cfg.MinCacheableTokens = 1
	cfg.MaxNewCreationTokensPerRequest = 2500
	GlobalCacheStrategyRegistry().Put(&CacheStrategy{
		ID: strategyID, Name: "creation cap", Enabled: true, Revision: 1, Config: cfg,
	})
	defer GlobalCacheStrategyRegistry().Delete(strategyID)

	group := &Group{ID: 9010, Platform: PlatformAnthropic, CacheStrategyID: &strategyID}
	account := &Account{ID: 9011, Platform: PlatformAnthropic}
	svc := &GatewayService{}
	body := []byte(`{"model":"claude-sonnet-4-6","metadata":{"session_id":"creation-cap-session"},"system":"stable system","messages":[{"role":"user","content":[{"type":"text","text":"` + strings.Repeat("first historical turn ", 240) + `","cache_control":{"type":"ephemeral"}}]},{"role":"user","content":[{"type":"text","text":"` + strings.Repeat("second historical turn ", 240) + `","cache_control":{"type":"ephemeral"}}]}]}`)

	first := svc.prepareCacheEmulationUsage(context.Background(), account, group, body, "claude-sonnet-4-6", 4000)
	require.NotNil(t, first)
	require.NotNil(t, first.result())
	require.LessOrEqual(t, first.result().CacheCreationInputTokens, 2500)
	first.commit()

	second := svc.prepareCacheEmulationUsage(context.Background(), account, group, body, "claude-sonnet-4-6", 4000)
	require.NotNil(t, second)
	require.NotNil(t, second.result())
	require.LessOrEqual(t, second.result().CacheReadInputTokens, 2500)
}

func TestCreationCapBelowCompleteBreakpointKeepsReportedDeltaOutOfState(t *testing.T) {
	resetCacheTracker()
	strategyID := int64(900007)
	cfg := smallPayloadCacheConfig(CacheStrategyKindToolAware)
	cfg.MinCacheableTokens = 1
	cfg.MaxNewCreationTokensPerRequest = 90
	cfg.Usage.Input = CacheUsageFieldPolicy{
		Mode:                 CacheUsageFieldSampleMax,
		MaxTokens:            96,
		NormalMaxMultiplier:  1.1,
		MoveDeltaToCacheRead: true,
	}
	GlobalCacheStrategyRegistry().Put(&CacheStrategy{
		ID: strategyID, Name: "creation cap below breakpoint", Enabled: true, Revision: 1, Config: cfg,
	})
	defer GlobalCacheStrategyRegistry().Delete(strategyID)

	group := &Group{ID: 9015, Platform: PlatformAnthropic, CacheStrategyID: &strategyID}
	account := &Account{ID: 9016, Platform: PlatformAnthropic}
	body := []byte(`{"model":"claude-sonnet-4-6","metadata":{"session_id":"creation-cap-below-breakpoint"},"system":[{"type":"text","text":"` + strings.Repeat("Stable tool instructions ", 240) + `","cache_control":{"type":"ephemeral"}}],"tools":[{"name":"lookup","description":"Stable lookup tool","input_schema":{"type":"object","properties":{"q":{"type":"string"}}}}],"messages":[{"role":"user","content":[{"type":"text","text":"Use lookup tool","cache_control":{"type":"ephemeral"}}]},{"role":"assistant","content":[{"type":"tool_use","id":"tool-1","name":"lookup","input":{"q":"stable"}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"tool-1","content":"stable tool result"}]}]}`)

	plan := (&GatewayService{}).prepareCacheEmulationUsage(context.Background(), account, group, body, "claude-sonnet-4-6", 310)
	require.NotNil(t, plan)
	require.Nil(t, plan.result(), "a cap below the first complete breakpoint must suppress creation")

	rec := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(rec)
	ctx.Request = httptest.NewRequest("POST", "/v1/messages", bytes.NewReader(body))
	setCachePlanContext(ctx, plan)
	usage := &ClaudeUsage{InputTokens: 310, OutputTokens: 18}
	mergeAndCommitCachePlan(ctx, usage, true)
	require.Equal(t, 96, usage.InputTokens, "uncached usage still obeys the configured input cap")
	require.Zero(t, usage.CacheReadInputTokens)
	// Reporting may move sampled input into creation without committing a
	// prefix that the tracker rejected. The next request must stay cold.
	require.Positive(t, usage.CacheCreationInputTokens)
	require.LessOrEqual(t, usage.CacheCreationInputTokens, cfg.MaxNewCreationTokensPerRequest)

	next := (&GatewayService{}).prepareCacheEmulationUsage(context.Background(), account, group, body, "claude-sonnet-4-6", 310)
	require.NotNil(t, next)
	require.Nil(t, next.result(), "suppressed creation must not leave a hidden readable entry")
}

func TestAutoBreakpointsExcludeCurrentUserWithoutExplicitClientBreakpoint(t *testing.T) {
	resetCacheTracker()
	strategyID := int64(900010)
	// Generic breakpoint policy: k1 high-cache prefix intentionally looks up every block.
	cfg := smallPayloadCacheConfig(CacheStrategyKindToolAware)
	cfg.MinCacheableTokens = 1
	cfg.BreakpointMode = CacheBreakpointAuto
	cfg.CacheCurrentUserStablePrefix = false
	GlobalCacheStrategyRegistry().Put(&CacheStrategy{
		ID: strategyID, Name: "auto excludes current user", Enabled: true, Revision: 1, Config: cfg,
	})
	defer GlobalCacheStrategyRegistry().Delete(strategyID)

	group := &Group{ID: 9021, Platform: PlatformAnthropic, CacheStrategyID: &strategyID}
	account := &Account{ID: 9022, Platform: PlatformAnthropic}
	svc := &GatewayService{}
	body := []byte(`{"model":"claude-sonnet-4-6","metadata":{"session_id":"auto-current-user"},"system":"` + strings.Repeat("stable system instructions ", 240) + `","messages":[{"role":"user","content":"stable history"},{"role":"assistant","content":"stable answer"},{"role":"user","content":"current dynamic request"}]}`)

	first := svc.prepareCacheEmulationUsage(context.Background(), account, group, body, "claude-sonnet-4-6", 2400)
	require.NotNil(t, first)
	require.NotNil(t, first.result())
	require.Greater(t, first.result().CacheCreationInputTokens, 0)
	for _, breakpoint := range first.profile.breakpoints {
		block := first.profile.pendingBlocks[breakpoint.blockIndex]
		if block.messageIndex != nil {
			require.Less(t, *block.messageIndex, 2, "automatic breakpoints stop before the current user")
		}
	}
	first.commit()

	second := svc.prepareCacheEmulationUsage(context.Background(), account, group, body, "claude-sonnet-4-6", 2400)
	require.NotNil(t, second)
	require.NotNil(t, second.result())
	require.Greater(t, second.result().CacheReadInputTokens, 0)
	changedCurrentUser := bytes.Replace(body, []byte("current dynamic request"), []byte("a different dynamic request"), 1)
	changed := svc.prepareCacheEmulationUsage(context.Background(), account, group, changedCurrentUser, "claude-sonnet-4-6", 2400)
	require.NotNil(t, changed)
	require.NotNil(t, changed.result())
	require.Equal(t, second.result().CacheReadInputTokens, changed.result().CacheReadInputTokens,
		"changing the current user turn must preserve the automatically cached stable prefix")
}

func TestExplicitClientBreakpointCanIncludeCurrentUser(t *testing.T) {
	resetCacheTracker()
	strategyID := int64(900011)
	// Generic breakpoint policy: k1 high-cache prefix intentionally looks up every block.
	cfg := smallPayloadCacheConfig(CacheStrategyKindToolAware)
	cfg.MinCacheableTokens = 1
	cfg.BreakpointMode = CacheBreakpointHybrid
	cfg.CacheCurrentUserStablePrefix = false
	GlobalCacheStrategyRegistry().Put(&CacheStrategy{
		ID: strategyID, Name: "explicit current user breakpoint", Enabled: true, Revision: 1, Config: cfg,
	})
	defer GlobalCacheStrategyRegistry().Delete(strategyID)

	group := &Group{ID: 9023, Platform: PlatformAnthropic, CacheStrategyID: &strategyID}
	account := &Account{ID: 9024, Platform: PlatformAnthropic}
	svc := &GatewayService{}
	body := []byte(`{"model":"claude-sonnet-4-6","metadata":{"session_id":"explicit-current-user","user_id":"session_32345678-1234-1234-1234-123456789abc"},"system":"stable system","messages":[{"role":"user","content":[{"type":"text","text":"` + strings.Repeat("explicitly cache this request ", 240) + `","cache_control":{"type":"ephemeral"}}]}]}`)

	first := svc.prepareCacheEmulationUsage(context.Background(), account, group, body, "claude-sonnet-4-6", 1200)
	require.NotNil(t, first)
	require.NotNil(t, first.result())
	require.Greater(t, first.result().CacheCreationInputTokens, 0)
	last := first.profile.lastCacheableBreakpoint()
	require.NotNil(t, last)
	current := first.profile.pendingBlocks[last.blockIndex].messageIndex
	require.NotNil(t, current)
	require.Equal(t, 0, *current, "the explicit current-user marker must remain cacheable")
	first.commit()

	second := svc.prepareCacheEmulationUsage(context.Background(), account, group, body, "claude-sonnet-4-6", 1200)
	require.NotNil(t, second)
	require.NotNil(t, second.result())
	require.Greater(t, second.result().CacheReadInputTokens, 0)
}

func TestZeroProjectedCacheUsageDoesNotCommitHiddenProfile(t *testing.T) {
	resetCacheTracker()
	strategyID := int64(900008)
	cfg := smallPayloadCacheConfig(CacheStrategyKindPrefix)
	cfg.MinCacheableTokens = 1
	cfg.RatioMode = CacheRatioModeIndependent
	cfg.ReadRatio = 0
	cfg.CreationRatio = 0
	GlobalCacheStrategyRegistry().Put(&CacheStrategy{
		ID: strategyID, Name: "zero projected cache", Enabled: true, Revision: 1, Config: cfg,
	})
	defer GlobalCacheStrategyRegistry().Delete(strategyID)

	group := &Group{ID: 9017, Platform: PlatformAnthropic, CacheStrategyID: &strategyID}
	account := &Account{ID: 9018, Platform: PlatformAnthropic}
	body := cacheRequestBody("zero-projected-cache", false)
	svc := &GatewayService{}

	first := svc.prepareCacheEmulationUsage(context.Background(), account, group, body, "claude-sonnet-4-6", 2000)
	require.NotNil(t, first)
	require.Nil(t, first.result(), "zero read/create ratios must produce no reportable cache usage")
	first.commit()

	second := svc.prepareCacheEmulationUsage(context.Background(), account, group, body, "claude-sonnet-4-6", 2000)
	require.NotNil(t, second)
	require.Nil(t, second.result(), "a zero-usage plan must not become readable on the next request")
}

func TestReportedInputCapJitterIsDeterministicAndBounded(t *testing.T) {
	first := applyReportedInputJitter(100, 3, 7, 42, 10)
	retry := applyReportedInputJitter(100, 3, 7, 42, 10)
	require.Equal(t, first, retry, "same normalized profile must produce stable jitter")
	require.GreaterOrEqual(t, first, 90)
	require.LessOrEqual(t, first, 97)

	differentProfile := applyReportedInputJitter(100, 3, 7, 43, 10)
	require.NotEqual(t, first, differentProfile, "different profiles should be allowed to vary")
	require.GreaterOrEqual(t, differentProfile, 90)
	require.LessOrEqual(t, differentProfile, 97)

	require.Equal(t, 100, applyReportedInputJitter(100, 3, 7, 42, 100), "lower bound prevents underflow")
}

func TestReportedInputMinimumRemainsUncachedWhenFeasible(t *testing.T) {
	resetCacheTracker()
	strategyID := int64(900009)
	cfg := smallPayloadCacheConfig(CacheStrategyKindPrefix)
	cfg.MinCacheableTokens = 1
	cfg.ReportedInputMinTokens = 64
	cfg.ReportedInputMaxTokens = 120
	cfg.TokenScale = 1.5
	cfg.ScaleMinInputTokens = 1
	cfg.MaxSimulatedInputTokens = 128
	cfg.CapJitterMinTokens = 5
	cfg.CapJitterMaxTokens = 9
	cfg.Usage.Input = CacheUsageFieldPolicy{
		Mode:                 CacheUsageFieldSampleMax,
		MaxTokens:            70,
		NormalMaxMultiplier:  1.1,
		MoveDeltaToCacheRead: true,
	}
	cfg.Usage.CacheCreation = CacheUsageFieldPolicy{
		Mode:                CacheUsageFieldSampleTarget,
		TargetTokens:        24,
		NormalMaxMultiplier: 1.25,
	}
	cfg.Usage.CacheRead = CacheUsageFieldPolicy{
		Mode:                CacheUsageFieldSampleTarget,
		TargetTokens:        30,
		NormalMaxMultiplier: 1.2,
	}
	GlobalCacheStrategyRegistry().Put(&CacheStrategy{
		ID: strategyID, Name: "reported input minimum", Enabled: true, Revision: 1, Config: cfg,
	})
	defer GlobalCacheStrategyRegistry().Delete(strategyID)

	group := &Group{ID: 9019, Platform: PlatformAnthropic, CacheStrategyID: &strategyID}
	account := &Account{ID: 9020, Platform: PlatformAnthropic}
	body := []byte(`{"model":"claude-sonnet-4-6","metadata":{"session_id":"reported-input-minimum"},"system":[{"type":"text","text":"stable system","cache_control":{"type":"ephemeral"}}],"messages":[{"role":"user","content":[{"type":"text","text":"` + strings.Repeat("stable prompt ", 500) + `","cache_control":{"type":"ephemeral"}}]}]}`)
	plan := (&GatewayService{}).prepareCacheEmulationUsage(context.Background(), account, group, body, "claude-sonnet-4-6", 400)
	require.NotNil(t, plan)
	require.NotNil(t, plan.result())
	t.Logf("reported minimum plan: input=%d read=%d creation=%d", plan.result().InputTokens, plan.result().CacheReadInputTokens, plan.result().CacheCreationInputTokens)
	// k1 to_target_ratio_usage keeps the request input on top of cached buckets;
	// reported_input_max is not the amplification basis or a candidate-total cap.
	require.Equal(t, 400, plan.result().InputTokens)
	require.Equal(t, plan.profile.reportedInputTokens, plan.result().InputTokens+plan.result().CacheReadInputTokens+plan.result().CacheCreationInputTokens)
	require.LessOrEqual(t, plan.result().CacheReadInputTokens+plan.result().CacheCreationInputTokens, cfg.MaxSimulatedInputTokens)
}

func TestReportedInputCapAppliesWhenNoCacheBucketIsReportable(t *testing.T) {
	resetCacheTracker()
	strategyID := int64(900010)
	cfg := smallPayloadCacheConfig(CacheStrategyKindPrefix)
	cfg.MinCacheableTokens = 1
	cfg.RatioMode = CacheRatioModeIndependent
	cfg.ReadRatio = 0
	cfg.CreationRatio = 0
	cfg.ReportedInputMinTokens = 120
	cfg.ReportedInputMaxTokens = 180
	GlobalCacheStrategyRegistry().Put(&CacheStrategy{
		ID: strategyID, Name: "raw input cap without cache", Enabled: true, Revision: 1, Config: cfg,
	})
	defer GlobalCacheStrategyRegistry().Delete(strategyID)

	group := &Group{ID: 9024, Platform: PlatformAnthropic, CacheStrategyID: &strategyID}
	account := &Account{ID: 9025, Platform: PlatformAnthropic}
	body := cacheRequestBody("raw-input-cap-without-cache", false)
	plan := (&GatewayService{}).prepareCacheEmulationUsage(context.Background(), account, group, body, "claude-sonnet-4-6", 2000)
	require.NotNil(t, plan)
	require.Nil(t, plan.result())

	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	setCachePlanContext(ctx, plan)
	usage := &ClaudeUsage{InputTokens: 2000, OutputTokens: 10}
	mergeAndCommitCachePlan(ctx, usage, true)
	require.GreaterOrEqual(t, usage.InputTokens, cfg.ReportedInputMinTokens)
	require.LessOrEqual(t, usage.InputTokens, cfg.ReportedInputMaxTokens)
	require.Zero(t, usage.CacheReadInputTokens)
	require.Zero(t, usage.CacheCreationInputTokens)
}

func TestNormalizeCacheStrategyConfigAcceptsToolAwareKind(t *testing.T) {
	cfg := smallPayloadCacheConfig(CacheStrategyKindToolAware)
	normalized, err := NormalizeCacheStrategyConfig(cfg)
	require.NoError(t, err)
	require.Equal(t, CacheStrategyKindToolAware, normalized.Kind)
}

func cacheStrategyPtrInt64(v int64) *int64 { return &v }

// kiro.rs prompt_cache.rs: target_cache_tokens, compute/update_with_bounds.
func TestKiroMinimumCacheableTokens(t *testing.T) {
	t.Parallel()

	// GPT-5.6 是本用例的核心诉求：1024 是显式契约，不是「恰好等于默认档」。
	for _, model := range []string{"gpt-5.6-sol", "gpt-5.6-terra", "gpt-5.6-luna"} {
		require.Equal(t, 1024, minimumCacheableTokens(model), model)
	}

	// opus 系走 4096，含 -thinking 变体与带日期后缀的 4.5。
	for _, model := range []string{
		"claude-opus-5", "claude-opus-5-thinking",
		"claude-opus-5-5", "claude-opus-5-5-thinking",
		"claude-opus-4-8", "claude-opus-4-8-thinking",
		"claude-opus-4-5-20251101", "claude-opus-4-5-20251101-thinking",
	} {
		require.Equal(t, 4096, minimumCacheableTokens(model), model)
	}

	// 非 opus 的 Claude 走默认档。断言常量而非字面量：默认档本身允许调整，
	// 但调整时必须同步 GPT 的显式 case（GPT 那侧断言的是字面量 1024）。
	for _, model := range []string{
		"claude-sonnet-5", "claude-sonnet-4-6", "claude-haiku-4-5-20251001",
	} {
		require.Equal(t, cacheMinTokensDefault, minimumCacheableTokens(model), model)
	}

	// 遍历 Kiro 实际暴露的全量模型，确保没有未归类的漏网之鱼。上游新增模型时，
	// 这里会立刻因缺少 expected 条目而失败，迫使新模型被显式归类。
	expected := map[string]int{
		"gpt-5.6-sol":                         1024,
		"gpt-5.6-terra":                       1024,
		"gpt-5.6-luna":                        1024,
		"grok-4.7":                            1024,
		"kimi-k3":                             1024,
		"claude-opus-4-8":                     4096,
		"claude-opus-4-8-thinking":            4096,
		"claude-opus-4-7":                     4096,
		"claude-opus-4-7-thinking":            4096,
		"claude-opus-4-6":                     4096,
		"claude-opus-4-6-thinking":            4096,
		"claude-opus-5":                       4096,
		"claude-opus-5-thinking":              4096,
		"claude-opus-5-5":                     4096,
		"claude-opus-5-5-thinking":            4096,
		"claude-opus-4-5-20251101":            4096,
		"claude-opus-4-5-20251101-thinking":   4096,
		"claude-sonnet-5":                     1024,
		"claude-sonnet-5-thinking":            1024,
		"claude-sonnet-5-5":                   1024,
		"claude-sonnet-5-5-thinking":          1024,
		"claude-sonnet-4-6":                   1024,
		"claude-sonnet-4-6-thinking":          1024,
		"claude-sonnet-4-5-20250929":          1024,
		"claude-sonnet-4-5-20250929-thinking": 1024,
		"claude-haiku-4-5-20251001":           1024,
		"claude-haiku-4-5-20251001-thinking":  1024,
		"claude-haiku-5-5":                    1024,
		"claude-haiku-5-5-thinking":           1024,
	}
	for _, model := range kiropkg.DefaultModels {
		want, ok := expected[model.ID]
		require.Truef(t, ok, "model %q 未在本测试中归类，请为其显式指定最小可缓存 token 数", model.ID)
		require.Equal(t, want, minimumCacheableTokens(model.ID), model.ID)
	}
}

// fingerprintWithFirst8Bytes 构造一个 32 字节指纹，前 8 字节为给定的大端 u64，
// 便于直接控制 deterministicRatioUnit 的输出而不依赖真实哈希。
func fingerprintWithFirst8Bytes(v uint64) [32]byte {
	var fp [32]byte
	binary.BigEndian.PutUint64(fp[:8], v)
	return fp
}

// kiro.rs prompt_cache.rs: target_cache_tokens, compute/update_with_bounds.
func TestCacheEffectiveReadRatioMatchesKiroRsSpreadAndDeterminism(t *testing.T) {
	t.Run("boundary and determinism with lookup points", func(t *testing.T) {
		profile := &cacheProfile{
			policy:                        DefaultCacheStrategyConfig(CacheStrategyKindPrefix),
			scaleBreakpointsToInputTokens: true,
			blocks: []cacheBlock{
				{cumulativeTokens: 500, prefixFingerprint: fingerprintWithFirst8Bytes(0)},
				// 最高位全 1：unit -> 接近 1.0，应把结果推到区间上沿。
				{cumulativeTokens: 1000, prefixFingerprint: fingerprintWithFirst8Bytes(math.MaxUint64)},
			},
		}
		target := 0.5
		unit := deterministicRatioUnit(profile)
		require.InDelta(t, 1.0, unit, 1e-9, "last block's all-ones fingerprint must map unit to 1.0")

		ratio := effectiveCacheReadRatio(profile, target)
		require.InDelta(t, target+cacheTargetReadRatioSpread, ratio, 1e-9)
		require.Greater(t, math.Abs(ratio-target), 1e-6, "ratio must not be pinned to the exact configured target")

		// 确定性：同一 profile 反复调用必须得到位级相同的结果。
		for i := 0; i < 5; i++ {
			require.Equal(t, ratio, effectiveCacheReadRatio(profile, target))
		}
	})

	t.Run("low end of the range via zero fingerprint", func(t *testing.T) {
		profile := &cacheProfile{
			policy:                        DefaultCacheStrategyConfig(CacheStrategyKindBounded),
			scaleBreakpointsToInputTokens: true,
			blocks: []cacheBlock{
				{cumulativeTokens: 500, prefixFingerprint: fingerprintWithFirst8Bytes(0)},
			},
		}
		target := 0.5
		require.InDelta(t, 0.0, deterministicRatioUnit(profile), 1e-9)
		ratio := effectiveCacheReadRatio(profile, target)
		require.InDelta(t, target-cacheTargetReadRatioSpread, ratio, 1e-9)
	})

	t.Run("no lookup points falls back to the 0.5 midpoint", func(t *testing.T) {
		profile := &cacheProfile{policy: DefaultCacheStrategyConfig(CacheStrategyKindPrefix)}
		require.InDelta(t, 0.5, deterministicRatioUnit(profile), 1e-9)
		target := 0.6
		ratio := effectiveCacheReadRatio(profile, target)
		require.InDelta(t, target, ratio, 1e-9, "unit=0.5 must land exactly on the midpoint of the spread")
	})

	t.Run("clamping at the configuration edges", func(t *testing.T) {
		profile := &cacheProfile{policy: DefaultCacheStrategyConfig(CacheStrategyKindPrefix)}
		require.Zero(t, effectiveCacheReadRatio(profile, 0), "target<=0 must short-circuit to 0, matching target_cache_tokens")
		require.Zero(t, effectiveCacheReadRatio(profile, -1))
		ratio := effectiveCacheReadRatio(profile, 1.0)
		require.LessOrEqual(t, ratio, 0.99, "target must clamp to 0.99 before widening, so high never exceeds 0.99")
	})
}

// TestCacheTokensForBreakpointJitterOnlyAffectsPrefixAndBounded 确认抖动只接入
// usesPerBlockLookupPoints()==true 的 Prefix/Bounded 路径：ToolAware/ToolPlus/
// StableSegment 在 cacheTokensForBreakpoint 里仍然直接吃配置里的 CoverageRatio，
// 不经过 effectiveCacheReadRatio 的展宽——本任务范围明确排除了这三种策略。
func TestCacheTokensForBreakpointJitterOnlyAffectsPrefixAndBounded(t *testing.T) {
	for _, kind := range []string{CacheStrategyKindToolAware, CacheStrategyKindToolPlus} {
		cfg := DefaultCacheStrategyConfig(kind)
		cfg.CoverageRatio = 0.5
		profile := &cacheProfile{
			policy:                        cfg,
			policyEnabled:                 true,
			scaleBreakpointsToInputTokens: true,
			runtimeInputTokens:            1000,
			breakpoints:                   []cacheBreakpoint{{blockIndex: 0}},
			blocks: []cacheBlock{
				{cumulativeTokens: 1000, prefixFingerprint: fingerprintWithFirst8Bytes(math.MaxUint64)},
			},
		}
		require.False(t, profile.usesPerBlockLookupPoints(), kind)
		got := profile.cacheTokensForBreakpoint(1000)
		want := scaleCacheTokens(1000, 0.5)
		require.Equal(t, want, got, "%s must use the raw configured ratio, not the prefix/bounded jitter", kind)
	}
}

func TestPrefixTargetDoesNotRequireBreakpointToClearMinimum(t *testing.T) {
	resetCacheTracker()
	id := int64(900012)
	cfg := smallPayloadCacheConfig(CacheStrategyKindPrefix)
	cfg.MinCacheableTokens = 1000
	cfg.CoverageRatio = 0.8
	cfg.BreakpointMode = CacheBreakpointClientOnly
	GlobalCacheStrategyRegistry().Put(&CacheStrategy{ID: id, Enabled: true, Revision: 1, Config: cfg})
	t.Cleanup(func() { GlobalCacheStrategyRegistry().Delete(id); resetCacheTracker() })
	group := &Group{ID: 90013, Platform: PlatformAnthropic, CacheStrategyID: &id}
	body := []byte(`{"model":"claude-sonnet-4-6","metadata":{"session_id":"early-breakpoint"},"system":[{"type":"text","text":"short prefix","cache_control":{"type":"ephemeral"}}],"messages":[{"role":"user","content":"` + strings.Repeat("long request ", 500) + `"}]}`)
	p := (&GatewayService{}).prepareCacheEmulationUsage(context.Background(), &Account{ID: 90014, Platform: PlatformAnthropic}, group, body, "claude-sonnet-4-6", 4000)
	require.NotNil(t, p)
	require.NotNil(t, p.result())
	require.Greater(t, p.result().CacheCreationInputTokens, cfg.MinCacheableTokens)
	require.InDelta(t, 3200, p.result().CacheCreationInputTokens, 120)
}

func TestPrefixTargetFloorAndOneUncachedToken(t *testing.T) {
	for _, kind := range []string{CacheStrategyKindPrefix, CacheStrategyKindBounded} {
		t.Run(kind, func(t *testing.T) {
			cfg := DefaultCacheStrategyConfig(kind)
			cfg.CoverageRatio = .5
			p := &cacheProfile{policy: cfg, policyEnabled: true, minCacheable: 600, runtimeInputTokens: 1000,
				blocks:      []cacheBlock{{cumulativeTokens: 1000, prefixFingerprint: fingerprintWithFirst8Bytes(0)}},
				breakpoints: []cacheBreakpoint{{blockIndex: 0, ttl: time.Minute}}}
			tracker := &cacheTracker{entries: map[uint64]map[[32]byte]cacheEntry{}}
			u := tracker.compute(context.Background(), nil, 1, p)
			require.Zero(t, u.CacheCreationInputTokens)
			tracker.update(1, p, nil)
			require.Empty(t, tracker.entries[1])
			p.minCacheable, p.runtimeInputTokens, p.policy.CoverageRatio = 0, 1, .99
			require.Zero(t, p.cacheTargetTokens())
			p.runtimeInputTokens = 2
			require.Equal(t, 1, p.cacheTargetTokens())
		})
	}
}

func TestPrefixRemoteRetainsStoredTokenValuesAndScansOlderPoints(t *testing.T) {
	syncKiroCacheDispatchForTest(t)
	cfg := DefaultCacheStrategyConfig(CacheStrategyKindPrefix)
	cfg.CoverageRatio = .8
	cfg.EntryTTLSeconds = 300
	p := &cacheProfile{policy: cfg, policyEnabled: true, minCacheable: 1, runtimeInputTokens: 10000}
	for i := 0; i < cachePrefixLookbackLimit+3; i++ {
		p.blocks = append(p.blocks, cacheBlock{cumulativeTokens: (i + 1) * 1000, prefixFingerprint: fingerprintWithFirst8Bytes(uint64(i + 1))})
	}
	p.breakpoints = []cacheBreakpoint{{blockIndex: len(p.blocks) - 1, ttl: 5 * time.Minute}}
	first := p.blocks[0].prefixFingerprint
	remote := &cacheStrategyRemoteStub{alive: map[uint64]map[[32]byte]KiroCacheRemoteValue{
		1: {first: {Tokens: 321, TTL: 5 * time.Minute, RemainingTTL: time.Second}},
	}}
	node := &cacheTracker{entries: map[uint64]map[[32]byte]cacheEntry{}}
	u := node.compute(context.Background(), remote, 1, p)
	require.Equal(t, 321, u.CacheReadInputTokens)
	require.Equal(t, 321, node.entries[1][first].tokens)
	require.Greater(t, time.Until(node.entries[1][first].expiresAt), 4*time.Minute)
	require.Equal(t, 5*time.Minute, remote.alive[1][first].RemainingTTL)
	isolated := node.compute(context.Background(), remote, 2, p)
	require.Zero(t, isolated.CacheReadInputTokens)
}

func TestPrefixLookupWritesEveryPointAndOverwritesScaledValues(t *testing.T) {
	cfg := DefaultCacheStrategyConfig(CacheStrategyKindPrefix)
	cfg.CoverageRatio = .5
	p := &cacheProfile{policy: cfg, policyEnabled: true, minCacheable: 1, runtimeInputTokens: 1000,
		blocks:      []cacheBlock{{cumulativeTokens: 200, prefixFingerprint: fingerprintWithFirst8Bytes(1)}, {cumulativeTokens: 1000, prefixFingerprint: fingerprintWithFirst8Bytes(2)}},
		breakpoints: []cacheBreakpoint{{blockIndex: 0, ttl: time.Minute}}}
	tracker := &cacheTracker{entries: map[uint64]map[[32]byte]cacheEntry{}}
	tracker.update(1, p, nil)
	target := p.cacheTargetTokens()
	require.Len(t, tracker.entries[1], 2)
	require.Equal(t, target, tracker.entries[1][p.blocks[1].prefixFingerprint].tokens)
	require.Equal(t, int(math.Round(.2*float64(target))), tracker.entries[1][p.blocks[0].prefixFingerprint].tokens)
	p.runtimeInputTokens = 500
	tracker.update(1, p, nil)
	require.Equal(t, p.cacheTargetTokens(), tracker.entries[1][p.blocks[1].prefixFingerprint].tokens)
	require.Less(t, tracker.entries[1][p.blocks[1].prefixFingerprint].tokens, target)
}

func TestK1HighCacheProfileMatchesCanonicalWrapperAccounting(t *testing.T) {
	body := []byte(`{"model":"claude-sonnet-4-6","tool_choice":{"type":"auto"},"system":[{"text":" x-anthropic-billing-header: hidden"},{"text":"policy","cache_control":{"type":"ephemeral","ttl":"2h"}}],"tools":[{"name":"fetch","input_schema":{"type":"object"}}],"messages":[{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_volatile","content":"<ok>"}]}]}`)
	p, ok := buildK1HighCacheProfile(body, "claude-sonnet-4-6", 1)
	require.True(t, ok)
	require.Len(t, p.pendingBlocks, 4)
	canonical := []string{
		`{"kind":"request_prelude","tool_choice":{"type":"auto"}}`,
		`{"description":"","input_schema":{"type":"object"},"kind":"tool","max_uses":null,"name":"fetch","type":null}`,
		`{"block":{"text":"policy","type":"text"},"kind":"system"}`,
		`{"block":{"content":"<ok>","tool_use_id":null,"type":"tool_result"},"kind":"message","role":"user"}`,
	}
	total := 0
	for i, want := range canonical {
		encoded, err := k1CacheCanonicalJSON(p.pendingBlocks[i].value)
		require.NoError(t, err)
		require.Equal(t, want, string(encoded))
		// These short ASCII wrappers stay in count_tokens' first tier.
		wantTokens := int(float64(len(want)) / 4 * 1.5)
		require.Equal(t, wantTokens, p.pendingBlocks[i].tokens)
		total += wantTokens
	}
	require.Equal(t, total, p.totalInputTokens)
	require.Equal(t, 1, p.runtimeInputTokens)
	require.Equal(t, cacheOneHourTTL, p.breakpoints[len(p.breakpoints)-1].ttl)
	large, ok := buildK1HighCacheProfile(body, "claude-sonnet-4-6", 9999)
	require.True(t, ok)
	require.Equal(t, 9999, large.totalInputTokens)
}

func TestK1HighCacheProfileMatchesSourceRustGolden(t *testing.T) {
	data, err := os.ReadFile("testdata/k1-high-cache-profile-golden.json")
	require.NoError(t, err)
	var cases []struct {
		Body   json.RawMessage `json:"body"`
		Blocks []struct {
			Canonical   string `json:"canonical"`
			Tokens      int    `json:"tokens"`
			Cumulative  int    `json:"cumulative"`
			TTL         *int   `json:"ttl"`
			MessageEnd  bool   `json:"message_end"`
			Fingerprint string `json:"fingerprint"`
		} `json:"blocks"`
	}
	require.NoError(t, json.Unmarshal(data, &cases))
	require.GreaterOrEqual(t, len(cases), 4)
	for i, tc := range cases {
		p, ok := buildK1HighCacheProfile(tc.Body, "claude-sonnet-4-6", 1)
		require.True(t, ok, "case %d", i)
		require.Len(t, p.pendingBlocks, len(tc.Blocks), "case %d", i)
		for j, expected := range tc.Blocks {
			block := p.pendingBlocks[j]
			canonical, err := k1CacheCanonicalJSON(block.value)
			require.NoError(t, err)
			require.Equal(t, expected.Canonical, string(canonical), "case %d block %d", i, j)
			require.Equal(t, expected.Tokens, block.tokens, "case %d block %d", i, j)
			require.Equal(t, expected.Cumulative, p.blocks[j].cumulativeTokens, "case %d block %d", i, j)
			require.Equal(t, expected.MessageEnd, block.isMessageEnd)
			require.Equal(t, expected.Fingerprint, hex.EncodeToString(p.blocks[j].prefixFingerprint[:]), "case %d block %d", i, j)
			if expected.TTL != nil {
				require.Equal(t, time.Duration(*expected.TTL)*time.Second, *block.breakpointTTL)
			}
		}
	}
}

func TestK1HighCacheFirstTurnFallbackReadRequiresSourceSession(t *testing.T) {
	for _, tc := range []struct {
		userID    string
		assistant bool
		suppress  bool
	}{
		{"", false, true},
		{"session_not-a-uuid", false, true},
		{"session_12345678-1234-1234-1234-123456789abc", false, false},
		{`{"session_id":"12345678-1234-1234-1234-123456789abc"}`, false, false},
		{"", true, false},
	} {
		payload := map[string]any{"metadata": map[string]any{"user_id": tc.userID}, "messages": []any{map[string]any{"role": "user", "content": "first"}}}
		if tc.assistant {
			messages, ok := payload["messages"].([]any)
			require.True(t, ok)
			payload["messages"] = append(messages, map[string]any{"role": "assistant", "content": "reply"}, map[string]any{"role": "user", "content": "second"})
		}
		body, err := json.Marshal(payload)
		require.NoError(t, err)
		p, ok := buildK1HighCacheProfile(body, "claude-sonnet-4-6", 5000)
		require.True(t, ok)
		require.Equal(t, tc.suppress, p.suppressFirstTurnFallbackRead)
		p.policy = DefaultCacheStrategyConfig(CacheStrategyKindPrefix)
		p.policyEnabled, p.minCacheable = true, 1
		tracker := &cacheTracker{entries: map[uint64]map[[32]byte]cacheEntry{}}
		tracker.update(1, p, nil)
		u := tracker.compute(context.Background(), nil, 1, p)
		if tc.suppress {
			require.Zero(t, u.CacheReadInputTokens)
			require.Positive(t, u.CacheCreationInputTokens)
		} else {
			require.Positive(t, u.CacheReadInputTokens)
			require.Zero(t, u.CacheCreationInputTokens)
		}
	}
}

func syncKiroCacheDispatchForTest(t *testing.T) {
	t.Helper()
	prev := kiroCacheEmulationAsyncDispatch
	kiroCacheEmulationAsyncDispatch = func(fn func()) { fn() }
	t.Cleanup(func() { kiroCacheEmulationAsyncDispatch = prev })
}
