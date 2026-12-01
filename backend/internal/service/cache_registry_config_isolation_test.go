//go:build unit

package service

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCacheRegistryOwnsAllConfigReferencesOnPutAndGet(t *testing.T) {
	timeout := 120
	original := CacheStrategy{ID: 91, Enabled: true, Config: CacheStrategyConfig{
		Stream:                     &CacheStreamPolicy{PreOutputRetryEnabled: boolPtr(true), FirstOutputTimeoutSeconds: &timeout},
		Compensation:               &CacheCompensationPolicy{Enabled: true, OutputMultiplier: 1.7},
		ZeroUsageRepair:            &CacheZeroUsageRepairPolicy{Input: CacheZeroUsageSidePolicy{Enabled: true, MinTokens: 17}, Output: CacheZeroUsageSidePolicy{Enabled: true, MaxTokens: 200}},
		TrustUpstreamTTLTier:       boolPtr(true),
		Usage:                      CacheUsagePolicy{OutputUpliftEnabled: boolPtr(true), FinalOutputGuardEnabled: boolPtr(false)},
		ModelMinCacheableOverrides: map[string]int{"claude-opus-5-5": 4096},
	}}
	registry := NewCacheStrategyRegistry()
	registry.Put(&original)
	mutate := func(config *CacheStrategyConfig) {
		*config.Stream.PreOutputRetryEnabled = false
		*config.Stream.FirstOutputTimeoutSeconds = 9
		config.Compensation.Enabled = false
		config.Compensation.OutputMultiplier = 8
		config.ZeroUsageRepair.Input.MinTokens = 999
		config.ZeroUsageRepair.Output.MaxTokens = 999
		*config.TrustUpstreamTTLTier = false
		*config.Usage.OutputUpliftEnabled = false
		*config.Usage.FinalOutputGuardEnabled = true
		config.ModelMinCacheableOverrides["claude-opus-5-5"] = 1
	}
	assertStored := func(config CacheStrategyConfig) {
		t.Helper()
		require.True(t, *config.Stream.PreOutputRetryEnabled)
		require.Equal(t, 120, *config.Stream.FirstOutputTimeoutSeconds)
		require.True(t, config.Compensation.Enabled)
		require.Equal(t, 1.7, config.Compensation.OutputMultiplier)
		require.Equal(t, 17, config.ZeroUsageRepair.Input.MinTokens)
		require.Equal(t, 200, config.ZeroUsageRepair.Output.MaxTokens)
		require.True(t, *config.TrustUpstreamTTLTier)
		require.True(t, *config.Usage.OutputUpliftEnabled)
		require.False(t, *config.Usage.FinalOutputGuardEnabled)
		require.Equal(t, 4096, config.ModelMinCacheableOverrides["claude-opus-5-5"])
	}
	mutate(&original.Config)
	first := registry.Get(91)
	require.NotNil(t, first)
	assertStored(first.Config)
	mutate(&first.Config)
	second := registry.Get(91)
	require.NotNil(t, second)
	assertStored(second.Config)
	require.NotSame(t, first.Config.Stream, second.Config.Stream)
	require.NotSame(t, first.Config.Compensation, second.Config.Compensation)
	require.NotSame(t, first.Config.ZeroUsageRepair, second.Config.ZeroUsageRepair)
}

func TestCloneCacheStrategyConfigPreservesAbsentReferences(t *testing.T) {
	got := cloneCacheStrategyConfig(CacheStrategyConfig{})
	require.Nil(t, got.Stream)
	require.Nil(t, got.Compensation)
	require.Nil(t, got.ZeroUsageRepair)
	require.Nil(t, got.TrustUpstreamTTLTier)
	require.Nil(t, got.Usage.OutputUpliftEnabled)
	require.Nil(t, got.Usage.FinalOutputGuardEnabled)
	require.Nil(t, got.ModelMinCacheableOverrides)
}
