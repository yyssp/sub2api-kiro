//go:build unit

package service

import (
	"fmt"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestK1CompensationAllStrategiesAndProtocols(t *testing.T) {
	for _, protocol := range []string{PlatformAnthropic, PlatformGemini} {
		for _, kind := range []string{CacheStrategyKindPrefix, CacheStrategyKindToolAware, CacheStrategyKindStableSegment, CacheStrategyKindToolPlus, CacheStrategyKindBounded, CacheStrategyKindUsageMultiplier} {
			for _, stream := range []bool{false, true} {
				t.Run(protocol+"/"+kind+fmt.Sprint(stream), func(t *testing.T) {
					cfg := DefaultCacheStrategyConfigForProtocol(kind, protocol)
					cfg.Compensation = &CacheCompensationPolicy{Enabled: true, CacheReadMultiplier: 1.5, CacheCreationMultiplier: 1.5, OutputThresholdTokens: 2000, OutputMultiplier: 1.7, CostFloorEnabled: true, CostFloorMarginPercent: 20}
					cfg.Limits = CacheStrategyLimits{MaxInputTokens: 80000, MaxOutputTokens: 8000}
					observations := simplificationRun(t, cfg, stream)
					require.Len(t, observations, 8)
					for _, obs := range observations {
						require.LessOrEqual(t, obs.Usage.InputTokens+obs.Usage.CacheReadTokens+obs.Usage.CacheCreationTokens, 80000)
						require.LessOrEqual(t, obs.Usage.OutputTokens, 8000)
						if protocol == PlatformGemini {
							require.Zero(t, obs.Usage.CacheCreationTokens)
						}
					}
				})
			}
		}
	}
}
