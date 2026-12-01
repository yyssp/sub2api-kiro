//go:build unit

package service

import (
	"bufio"
	"context"
	"encoding/hex"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestNativeSplitProfilesMatchSourceCaptureGolden(t *testing.T) {
	input, golden, config := os.Getenv("K1_NATIVE_PROFILE_INPUT"), os.Getenv("K1_NATIVE_PROFILE_GOLDEN"), os.Getenv("K1_NATIVE_PROFILE_CONFIG")
	if golden == "" {
		golden = "testdata/k1-native-split-capture-profiles.json"
	}
	if input == "" || golden == "" || config == "" {
		t.Skip("set native profile source fixtures")
	}
	var dump []struct {
		ID      string `json:"id"`
		Request int    `json:"request"`
		Total   int    `json:"total"`
		Seed    uint64 `json:"seed"`
		Points  []struct {
			Tokens      int    `json:"tokens"`
			Fingerprint string `json:"fingerprint"`
		} `json:"points"`
		Blocks []struct {
			Tokens int     `json:"tokens"`
			TTL    *uint64 `json:"ttl"`
		} `json:"blocks"`
	}
	data, err := os.ReadFile(golden)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(data, &dump))
	byID := map[string]int{}
	for i, r := range dump {
		byID[r.ID] = i
	}
	var snapshot struct {
		Strategies []struct {
			Name   string
			Config CacheStrategyConfig
		}
	}
	data, err = os.ReadFile(config)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(data, &snapshot))
	routes := map[string]CacheStrategyConfig{}
	for _, s := range snapshot.Strategies {
		routes[s.Name[len("k1 "):]+"/v1/messages"] = s.Config
	}
	file, err := os.Open(input)
	require.NoError(t, err)
	defer func() { _ = file.Close() }()
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 1<<20), 64<<20)
	count := 0
	for scanner.Scan() {
		var row struct {
			ID           string
			Endpoint     string
			Model        string
			PricingModel string `json:"pricing_model"`
			Body         json.RawMessage
		}
		require.NoError(t, json.Unmarshal(scanner.Bytes(), &row))
		i, ok := byID[row.ID]
		if !ok {
			continue
		}
		expected := dump[i]
		model := row.PricingModel
		if model == "" {
			model = row.Model
		}
		profile, ok := buildNativeSplitProfile(row.Body, model, expected.Request, routes[row.Endpoint])
		require.True(t, ok, row.ID)
		require.Equal(t, expected.Total, profile.nativeSplitTotal(), row.ID+" total")
		require.Equal(t, expected.Seed, profile.nativeSplitSeed(), row.ID+" seed")
		require.Len(t, profile.pendingBlocks, len(expected.Blocks), row.ID+" blocks")
		for j, block := range profile.pendingBlocks {
			require.Equal(t, expected.Blocks[j].Tokens, block.tokens, row.ID+" block tokens")
			if expected.Blocks[j].TTL == nil {
				require.Nil(t, block.breakpointTTL)
			} else {
				require.NotNil(t, block.breakpointTTL)
				require.Equal(t, *expected.Blocks[j].TTL, uint64(block.breakpointTTL.Seconds()))
			}
		}
		points := profile.lookupPoints()
		require.Len(t, points, len(expected.Points))
		for j, point := range points {
			require.Equal(t, expected.Points[j].Tokens, point.cumulativeTokens)
			require.Equal(t, expected.Points[j].Fingerprint, hex.EncodeToString(profile.blocks[point.blockIndex].prefixFingerprint[:]), row.ID+" fingerprint")
		}
		count++
	}
	require.NoError(t, scanner.Err())
	require.Equal(t, len(dump), count)
	t.Logf("verified %d native profiles", count)
}

func TestNativeSplitProfileBoundariesMatchSource(t *testing.T) {
	data, err := os.ReadFile("testdata/k1-native-split-profile-boundaries.json")
	require.NoError(t, err)
	var cases []struct {
		ID      string
		Request int
		Total   int
		Seed    uint64
		Body    json.RawMessage
		Blocks  []struct {
			Tokens int
			TTL    *uint64
		}
		Points []struct {
			Tokens      int
			Fingerprint string
		}
	}
	require.NoError(t, json.Unmarshal(data, &cases))
	for _, tc := range cases {
		t.Run(tc.ID, func(t *testing.T) {
			kind := CacheStrategyKindToolPlus
			if tc.ID == "profile-stable-boundary" {
				kind = CacheStrategyKindStableSegment
			}
			cfg := DefaultCacheStrategyConfig(kind)
			cfg.CacheSystem = true
			cfg.CacheTools = true
			cfg.CacheHistory = true
			cfg.CacheCurrentUserStablePrefix = false
			cfg.StableSegment.HonorExplicitCacheControl = false
			cfg.DefaultTTLSeconds = 600
			cfg.HourTTLSeconds = 7200
			cfg.StableSegment.AutoCacheSystem = true
			cfg.StableSegment.AutoCacheTools = true
			cfg.StableSegment.AutoCacheHistoryMessageEnds = true
			cfg.StableSegment.HistoryMessageLimit = 0
			cfg.StableSegment.MinTotalInputTokens = 1
			cfg.StableSegment.MinSegmentTokens = 1
			p, ok := buildNativeSplitProfile(tc.Body, "claude-sonnet-5-5", tc.Request, cfg)
			require.True(t, ok)
			require.Equal(t, tc.Total, p.totalInputTokens)
			require.Equal(t, tc.Seed, p.nativeSplitSeed())
			require.Len(t, p.pendingBlocks, len(tc.Blocks))
			for i, b := range p.pendingBlocks {
				require.Equal(t, tc.Blocks[i].Tokens, b.tokens)
				if tc.Blocks[i].TTL == nil {
					require.Nil(t, b.breakpointTTL)
				} else {
					require.NotNil(t, b.breakpointTTL)
					require.Equal(t, *tc.Blocks[i].TTL, uint64(b.breakpointTTL.Seconds()))
				}
			}
			points := p.lookupPoints()
			require.Len(t, points, len(tc.Points))
			for i, point := range points {
				require.Equal(t, tc.Points[i].Tokens, point.cumulativeTokens)
				require.Equal(t, tc.Points[i].Fingerprint, hex.EncodeToString(p.blocks[point.blockIndex].prefixFingerprint[:]))
			}
		})
	}
}

func TestExternalPlusUsesSourceProfileAndSplitCoverage(t *testing.T) {
	resetCacheTracker()
	t.Cleanup(resetCacheTracker)
	cfg := DefaultCacheStrategyConfig(CacheStrategyKindToolPlus)
	cfg.CoverageRatio = .95
	cfg.Usage.StrictCacheEligibilityStream = false
	cfg.Usage.StrictCacheEligibilityNonStream = false
	cfg.Usage.SkipNonStreamUsageProjection = false
	cfg.CreationControl.Enabled = false
	cfg.ToolPlus.Shaping.Input = CacheFieldShaping{Multiplier: 1}
	cfg.ToolPlus.Shaping.CacheRead = CacheFieldShaping{Multiplier: 1}
	cfg.ToolPlus.Shaping.CacheCreation = CacheFieldShaping{Multiplier: 1}
	id := int64(908199)
	GlobalCacheStrategyRegistry().Put(&CacheStrategy{ID: id, Enabled: true, Revision: 1, Config: cfg})
	t.Cleanup(func() { GlobalCacheStrategyRegistry().Delete(id) })
	body := eligibilitySourceBody(t, "claude-sonnet-5-5", strings.Repeat("persistent source canonical prefix ", 500), "assistant history", true, true)
	request := 119208
	expectedProfile, ok := buildNativeSplitProfile(body, "claude-sonnet-5-5", request, cfg)
	require.True(t, ok)
	plan := (&GatewayService{}).prepareCacheEmulationUsage(context.Background(), &Account{ID: id, Platform: PlatformAnthropic}, &Group{ID: id, Platform: PlatformAnthropic, CacheStrategyID: &id}, body, "claude-sonnet-5-5", request)
	require.NotNil(t, plan)
	require.True(t, plan.profile.nativeSourceProfile)
	require.False(t, plan.nativeLocalSplitCache)
	require.Equal(t, expectedProfile.nativeSplitTotal(), plan.profile.nativeSplitTotal())
	points := expectedProfile.lookupPoints()
	covered := expectedProfile.nativeCoveredTokens(points[len(points)-1].cumulativeTokens)
	ratio := expectedProfile.nativeSplitCoveredRatio()
	expected := sourceSplitCacheUsage(cacheEmulationUsage{CacheCreationInputTokens: covered, CacheCreation5mInputTokens: covered}, request, &ratio, request)
	require.Equal(t, expected.InputTokens, plan.result().InputTokens)
	require.Equal(t, expected.CacheCreationInputTokens, plan.result().CacheCreationInputTokens)
	usage := ClaudeUsage{InputTokens: 17, OutputTokens: 19, CacheReadInputTokens: 23}
	plan.projectClaude(&usage)
	require.Equal(t, expected.InputTokens, usage.InputTokens)
	require.Equal(t, expected.CacheCreationInputTokens, usage.CacheCreationInputTokens)
	plan.commit()
	require.True(t, plan.committed.Load())
	require.NotEmpty(t, globalCacheTracker.entries[plan.cacheKey])
}
