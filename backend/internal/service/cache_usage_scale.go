package service

import (
	"fmt"
	"math"
)

type CacheUsageScaleRule struct {
	Condition       string  `json:"condition"`
	ThresholdTokens int     `json:"threshold_tokens"`
	UpperTokens     int     `json:"upper_tokens"`
	Multiplier      float64 `json:"multiplier"`
	MaxTokens       int     `json:"max_tokens"`
}

type CacheUsageScalePolicy struct {
	Input         CacheUsageScaleRule `json:"input"`
	Output        CacheUsageScaleRule `json:"output"`
	CacheRead     CacheUsageScaleRule `json:"cache_read"`
	CacheCreation CacheUsageScaleRule `json:"cache_creation"`
}

func defaultCacheUsageScalePolicy() *CacheUsageScalePolicy {
	rule := CacheUsageScaleRule{Condition: "always", Multiplier: 1, MaxTokens: cacheAbsoluteMaxInputTokens}
	return &CacheUsageScalePolicy{Input: rule, Output: rule, CacheRead: rule, CacheCreation: rule}
}

func validateCacheUsageScale(policy *CacheUsageScalePolicy) error {
	if policy == nil {
		return fmt.Errorf("config.usage_scale is required for usage_scale")
	}
	for name, rule := range map[string]CacheUsageScaleRule{"input": policy.Input, "output": policy.Output, "cache_read": policy.CacheRead, "cache_creation": policy.CacheCreation} {
		switch rule.Condition {
		case "always", "gt", "gte", "lt", "lte", "eq", "neq", "between":
		default:
			return fmt.Errorf("config.usage_scale.%s.condition is invalid", name)
		}
		if rule.ThresholdTokens < 0 || rule.ThresholdTokens > cacheAbsoluteMaxInputTokens || rule.UpperTokens < 0 || rule.UpperTokens > cacheAbsoluteMaxInputTokens || !validCacheFloat(rule.Multiplier, 1000) || rule.MaxTokens < 0 || rule.MaxTokens > cacheAbsoluteMaxInputTokens {
			return fmt.Errorf("config.usage_scale.%s requires thresholds and max_tokens 0..4000000 and multiplier 0..1000", name)
		}
		if rule.Condition == "between" && rule.UpperTokens < rule.ThresholdTokens {
			return fmt.Errorf("config.usage_scale.%s upper_tokens must be at least threshold_tokens", name)
		}
	}
	return nil
}

func scaleRawUsageField(value int, rule CacheUsageScaleRule) int {
	value = max(value, 0)
	matches := false
	switch rule.Condition {
	case "always":
		matches = true
	case "gt":
		matches = value > rule.ThresholdTokens
	case "gte":
		matches = value >= rule.ThresholdTokens
	case "lt":
		matches = value < rule.ThresholdTokens
	case "lte":
		matches = value <= rule.ThresholdTokens
	case "eq":
		matches = value == rule.ThresholdTokens
	case "neq":
		matches = value != rule.ThresholdTokens
	case "between":
		matches = value >= rule.ThresholdTokens && value <= rule.UpperTokens
	}
	if matches {
		value = int(math.Min(math.Round(float64(value)*rule.Multiplier), float64(cacheAbsoluteMaxInputTokens)))
	}
	return min(value, rule.MaxTokens)
}

func (p *cacheEmulationPlan) directUsageScale() bool {
	return p != nil && p.policyConfig().Kind == CacheStrategyKindUsageScale
}

func (p *cacheEmulationPlan) projectRawUsageScale(dst *ClaudeUsage) {
	if dst.rawUsage == nil && dst.CacheCreationInputTokens == 0 {
		dst.CacheCreation5mTokens, dst.CacheCreation1hTokens = 0, 0
	}
	dst.captureRawUsage()
	raw := dst.rawUsage.upstreamClaudeUsage()
	snapshot := dst.rawUsage
	dst.InputTokens, dst.OutputTokens = raw.InputTokens, raw.OutputTokens
	dst.CacheReadInputTokens, dst.CacheCreationInputTokens = raw.CacheReadInputTokens, raw.CacheCreationInputTokens
	dst.CacheCreation5mTokens, dst.CacheCreation1hTokens = raw.CacheCreation5mTokens, raw.CacheCreation1hTokens
	dst.ImageOutputTokens = raw.ImageOutputTokens
	dst.rawUsage = snapshot
	if !p.usagePolicy.Enabled {
		return
	}
	policy := p.policyConfig().UsageScale
	if policy == nil {
		return
	}
	dst.InputTokens = scaleRawUsageField(raw.InputTokens, policy.Input)
	dst.OutputTokens = scaleRawUsageField(raw.OutputTokens, policy.Output)
	dst.CacheReadInputTokens = scaleRawUsageField(raw.CacheReadInputTokens, policy.CacheRead)
	dst.CacheCreationInputTokens = scaleRawUsageField(raw.CacheCreationInputTokens, policy.CacheCreation)
	dst.ImageOutputTokens = scaleCacheUsageDetail(raw.ImageOutputTokens, raw.OutputTokens, dst.OutputTokens)
	if normalizeCacheProtocol(p.policyConfig().Protocol) == PlatformGemini {
		dst.CacheCreationInputTokens = 0
	}
	if raw.CacheCreation5mTokens > 0 || raw.CacheCreation1hTokens > 0 {
		dst.CacheCreation5mTokens, dst.CacheCreation1hTokens = scaleCacheCreationTTLToTotal(raw.CacheCreation5mTokens, raw.CacheCreation1hTokens, dst.CacheCreationInputTokens)
	}
}

func (p *cacheEmulationPlan) projectOpenAIRawUsageScale(dst *OpenAIUsage) {
	if dst.rawUsage == nil && dst.CacheCreationInputTokens == 0 {
		dst.CacheCreation5mTokens, dst.CacheCreation1hTokens = 0, 0
		dst.CacheCreation30mInputTokens, dst.CacheCreation12hInputTokens = 0, 0
	}
	dst.captureRawUsage()
	raw := dst.rawUsage.UpstreamTokens
	u := dst.rawUsage.upstreamClaudeUsage()
	p.projectRawUsageScale(&u)
	dst.InputTokens = saturatingAddInt(u.InputTokens, saturatingAddInt(u.CacheReadInputTokens, u.CacheCreationInputTokens))
	dst.OutputTokens, dst.CacheReadInputTokens, dst.CacheCreationInputTokens = u.OutputTokens, u.CacheReadInputTokens, u.CacheCreationInputTokens
	if raw.CacheCreation5mTokens > 0 || raw.CacheCreation1hTokens > 0 {
		dst.CacheCreation5mTokens, dst.CacheCreation1hTokens = scaleCacheCreationTTLToTotal(raw.CacheCreation5mTokens, raw.CacheCreation1hTokens, u.CacheCreationInputTokens)
	}
	if raw.CacheCreation30mTokens > 0 || raw.CacheCreation12hTokens > 0 {
		dst.CacheCreation30mInputTokens, dst.CacheCreation12hInputTokens = scaleCacheCreationTTLToTotal(raw.CacheCreation30mTokens, raw.CacheCreation12hTokens, u.CacheCreationInputTokens)
	}
	dst.ImageInputTokens = saturatingAddInt(scaleCacheUsageDetail(raw.ImageInputTokens, raw.InputTokens, u.InputTokens), scaleCacheUsageDetail(raw.ImageCacheReadTokens, raw.CacheReadTokens, u.CacheReadInputTokens))
	dst.ImageCacheReadTokens = scaleCacheUsageDetail(raw.ImageCacheReadTokens, raw.CacheReadTokens, u.CacheReadInputTokens)
	dst.ImageOutputTokens = scaleCacheUsageDetail(raw.ImageOutputTokens, raw.OutputTokens, u.OutputTokens)
}
