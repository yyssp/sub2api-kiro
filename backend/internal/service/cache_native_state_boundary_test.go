//go:build unit

package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func nativeSplitReviewProfile(kind string, committed int) *cacheProfile {
	cfg := DefaultCacheStrategyConfig(kind)
	cfg.CoverageRatio = 1
	cfg.StateTTLSeconds = 0
	cfg.EntryTTLSeconds = 0
	cfg.MaxEntriesPerScope, cfg.MaxEntriesGlobal, cfg.EstimatedBytesLimit = 0, 0, 0
	cfg.StableSegment.MinTotalInputTokens = 1
	cfg.StableSegment.MinSegmentTokens = 1
	return &cacheProfile{
		runtimeInputTokens: 1000, totalInputTokens: 1000,
		policy: cfg, policyEnabled: true, nativeLocalSplit: true, nativeSourceProfile: true,
		minCacheable: 1, committedCacheTokens: committed,
		blocks:      []cacheBlock{{prefixFingerprint: [32]byte{1}, cumulativeTokens: 1000}},
		breakpoints: []cacheBreakpoint{{blockIndex: 0, ttl: time.Minute}},
	}
}

func TestNativeSplitRemoteHonorsCommittedWriteSet(t *testing.T) {
	syncKiroCacheDispatchForTest(t)
	for _, committed := range []int{-1, 0, 100} {
		t.Run(time.Duration(committed).String(), func(t *testing.T) {
			remote := &fakeKiroCacheRemote{}
			first := &cacheTracker{entries: map[uint64]map[[32]byte]cacheEntry{}}
			profile := nativeSplitReviewProfile(CacheStrategyKindToolPlus, committed)
			first.update(7091, profile, remote)
			if committed <= 0 {
				require.Empty(t, first.entries[7091])
				require.Empty(t, remote.alive, "remote must not invent a cache entry omitted by the committing node")
				return
			}
			require.Equal(t, committed, first.entries[7091][[32]byte{1}].tokens)
			require.Equal(t, committed, remote.alive[[32]byte{1}].Tokens)
			second := &cacheTracker{entries: map[uint64]map[[32]byte]cacheEntry{}}
			usage := second.compute(context.Background(), remote, 7091, profile)
			require.Equal(t, committed, usage.CacheReadInputTokens, "another node cannot read beyond the committed write set")
			require.Equal(t, 1000-committed, usage.CacheCreationInputTokens)
		})
	}
}

func TestNativeSplitLookupRenewsHitBeforeCommit(t *testing.T) {
	for _, kind := range []string{CacheStrategyKindToolPlus, CacheStrategyKindStableSegment} {
		t.Run(kind, func(t *testing.T) {
			profile := nativeSplitReviewProfile(kind, 1000)
			before := time.Now()
			tracker := &cacheTracker{entries: map[uint64]map[[32]byte]cacheEntry{
				7092: {[32]byte{1}: {tokens: 1000, ttl: time.Minute,
					expiresAt: before.Add(time.Second), lastUsedAt: before.Add(-time.Minute)}},
			}}
			usage := tracker.compute(context.Background(), nil, 7092, profile)
			require.Equal(t, 1000, usage.CacheReadInputTokens)
			entry := tracker.entries[7092][[32]byte{1}]
			require.False(t, entry.lastUsedAt.Before(before), "source renews a read at prepare even when no successful commit follows")
			require.True(t, entry.expiresAt.After(before.Add(59*time.Second)))
		})
	}
}

func TestNativeStableMinimumTotalPreventsSimulationAndCommit(t *testing.T) {
	profile := nativeSplitReviewProfile(CacheStrategyKindStableSegment, 1000)
	profile.policy.StableSegment.MinTotalInputTokens = 10000
	tracker := &cacheTracker{entries: map[uint64]map[[32]byte]cacheEntry{}}
	usage := tracker.compute(context.Background(), nil, 7093, profile)
	require.Zero(t, usage.CacheReadInputTokens)
	require.Zero(t, usage.CacheCreationInputTokens, "source rejects stable profiles below min_total_input_tokens")
	tracker.update(7093, profile, nil)
	require.Empty(t, tracker.entries[7093])
}

func TestNativeSplitRemoteLookupRenewsHitBeforeCommit(t *testing.T) {
	syncKiroCacheDispatchForTest(t)
	profile := nativeSplitReviewProfile(CacheStrategyKindToolPlus, 1000)
	remote := &fakeKiroCacheRemote{alive: map[[32]byte]KiroCacheRemoteValue{
		[32]byte{1}: {Tokens: 100, TTL: time.Minute, RemainingTTL: time.Second},
	}}
	tracker := &cacheTracker{entries: map[uint64]map[[32]byte]cacheEntry{}}
	before := time.Now()
	usage := tracker.compute(context.Background(), remote, 7094, profile)
	require.Equal(t, 100, usage.CacheReadInputTokens)
	require.True(t, tracker.entries[7094][[32]byte{1}].expiresAt.After(before.Add(59*time.Second)), "a remote hit must get the same renewal as a local hit")
	require.Equal(t, time.Minute, remote.alive[[32]byte{1}].RemainingTTL, "renew the shared entry even if the request later fails")
}

func TestNativeStableMinimumSegmentAppliesAfterCoverage(t *testing.T) {
	profile := nativeSplitReviewProfile(CacheStrategyKindStableSegment, 100)
	profile.policy.CoverageRatio = .1
	profile.policy.StableSegment.MinSegmentTokens = 200
	tracker := &cacheTracker{entries: map[uint64]map[[32]byte]cacheEntry{}}
	usage := tracker.compute(context.Background(), nil, 7095, profile)
	require.Zero(t, usage.CacheReadInputTokens)
	require.Zero(t, usage.CacheCreationInputTokens, "covered 100 is below the minimum segment 200 despite raw cumulative 1000")
	tracker.update(7095, profile, nil)
	require.Empty(t, tracker.entries[7095])
}
