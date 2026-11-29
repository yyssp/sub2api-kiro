package service

import (
	"fmt"
	"math"
)

type CacheZeroUsageSidePolicy struct {
	Enabled      bool    `json:"enabled"`
	Fallback     string  `json:"fallback"`
	MinTokens    int     `json:"min_tokens"`
	MaxTokens    int     `json:"max_tokens"`
	RatioPercent float64 `json:"ratio_percent"`
}

type CacheZeroUsageRepairPolicy struct {
	Input  CacheZeroUsageSidePolicy `json:"input"`
	Output CacheZeroUsageSidePolicy `json:"output"`
}

func validateCacheZeroUsageRepair(policy *CacheZeroUsageRepairPolicy) error {
	if policy == nil {
		return nil
	}
	for name, side := range map[string]CacheZeroUsageSidePolicy{"input": policy.Input, "output": policy.Output} {
		if side.Fallback != "keep" && side.Fallback != "range" && side.Fallback != "ratio" {
			return fmt.Errorf("config.zero_usage_repair.%s.fallback is invalid", name)
		}
		if side.MinTokens < 1 || side.MaxTokens < side.MinTokens || side.MaxTokens > 1000000 || math.IsNaN(side.RatioPercent) || math.IsInf(side.RatioPercent, 0) || side.RatioPercent <= 0 || side.RatioPercent > 10000 {
			return fmt.Errorf("config.zero_usage_repair.%s has invalid bounds or ratio", name)
		}
	}
	return nil
}

func cacheZeroUsageFallback(side CacheZeroUsageSidePolicy, other int, seed uint64) int {
	if !side.Enabled {
		return 0
	}
	switch side.Fallback {
	case "range":
		return side.MinTokens + int(seed%uint64(side.MaxTokens-side.MinTokens+1))
	case "ratio":
		return min(side.MaxTokens, max(side.MinTokens, cacheRounded(float64(max(other, 0))*side.RatioPercent/100)))
	default:
		return 0
	}
}
