//go:build unit

package service

import (
	"encoding/binary"
	"encoding/json"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestK1HighCacheAmplificationMatchesSourceRust compares the shared
// amplification (cacheAmplifiedTotal), the effective target ratio and the
// high-cache target split against kiro.rs 5b5bfaf4 compiled verbatim by
// scripts/k1-generate-amplification-golden.py: CacheAmplification::new/apply,
// effective_cache_read_ratio and CacheSimulation::to_target_ratio_usage.
func TestK1HighCacheAmplificationMatchesSourceRust(t *testing.T) {
	data, err := os.ReadFile("testdata/k1-amplification-source-golden.json")
	require.NoError(t, err)
	var cases []struct {
		Raw             int     `json:"raw"`
		Scale           float64 `json:"scale"`
		MaxSimulated    int     `json:"max_simulated"`
		JitterMin       int     `json:"jitter_min"`
		JitterMax       int     `json:"jitter_max"`
		ScaleMin        int     `json:"scale_min"`
		Seed            uint64  `json:"seed"`
		Basis           int     `json:"basis"`
		Read            int     `json:"read"`
		Write           int     `json:"write"`
		Hour            bool    `json:"hour"`
		TargetRatio     float64 `json:"target_ratio"`
		FingerprintSeed uint64  `json:"fingerprint_seed"`
		EffectiveRatio  float64 `json:"effective_ratio"`
		OutInput        int     `json:"out_input"`
		OutRead         int     `json:"out_read"`
		OutWrite        int     `json:"out_write"`
		Out5m           int     `json:"out_5m"`
		Out1h           int     `json:"out_1h"`
		OutTotal        int     `json:"out_total"`
	}
	require.NoError(t, json.Unmarshal(data, &cases))
	require.Len(t, cases, 4950)
	for _, tc := range cases {
		cfg := CacheStrategyConfig{Kind: CacheStrategyKindPrefix, TokenScale: tc.Scale, MaxSimulatedInputTokens: tc.MaxSimulated,
			CapJitterMinTokens: tc.JitterMin, CapJitterMaxTokens: tc.JitterMax, ScaleMinInputTokens: tc.ScaleMin}
		basis := cacheAmplifiedTotal(cfg, tc.Raw, tc.Seed)
		require.Equal(t, tc.Basis, basis, "apply %+v", tc)

		var fp [32]byte
		binary.BigEndian.PutUint64(fp[:8], tc.FingerprintSeed)
		profile := &cacheProfile{blocks: []cacheBlock{{prefixFingerprint: fp}}}
		seed, ok := cacheProfileSourceSeed(profile)
		require.True(t, ok)
		require.Equal(t, tc.FingerprintSeed, seed)
		ratio := cacheEffectiveTargetRatio(tc.TargetRatio, profile)
		require.Equal(t, tc.EffectiveRatio, ratio, "ratio %+v", tc)

		u := &cacheEmulationUsage{CacheReadInputTokens: tc.Read, CacheCreationInputTokens: tc.Write}
		if tc.Hour {
			u.CacheCreation1hInputTokens = tc.Write
		} else {
			u.CacheCreation5mInputTokens = tc.Write
		}
		applyHighCacheTarget(u, tc.Raw, basis, ratio)
		require.Equal(t, []int{tc.OutRead, tc.OutWrite, tc.Out5m, tc.Out1h}, []int{u.CacheReadInputTokens, u.CacheCreationInputTokens, u.CacheCreation5mInputTokens, u.CacheCreation1hInputTokens}, "target %+v", tc)
		// to_target_ratio_usage keeps the real input uncached on top of the cached buckets.
		require.Equal(t, tc.Raw, tc.OutInput)
		require.Equal(t, tc.OutTotal, max(tc.Raw, 0)+u.CacheReadInputTokens+u.CacheCreationInputTokens, "total %+v", tc)
	}
}

// TestCacheAmplificationIgnoresReportedInputBand pins that sk's
// reported_input_min/max band is not part of the source amplification: the
// basis is computed from the raw total alone.
func TestCacheAmplificationIgnoresReportedInputBand(t *testing.T) {
	cfg := CacheStrategyConfig{Kind: CacheStrategyKindPrefix, TokenScale: 2, ReportedInputMinTokens: 50000, ReportedInputMaxTokens: 60000}
	require.Equal(t, 80000, cacheAmplifiedTotal(cfg, 40000, 0))
	require.Equal(t, 10, cacheAmplifiedTotal(cfg, 5, 0))
}
