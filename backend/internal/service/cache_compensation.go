package service

import (
	"encoding/json"
	"fmt"
	"math"

	"github.com/tidwall/gjson"
)

// Compensation follows strategy shaping and shares the strategy's final guards.
// A nil module preserves existing configurations without adding implicit uplift.
type CacheCompensationPolicy struct {
	Enabled                 bool    `json:"enabled"`
	ApplyTo                 string  `json:"apply_to"`
	CacheReadMultiplier     float64 `json:"cache_read_multiplier"`
	CacheCreationMultiplier float64 `json:"cache_creation_multiplier"`
	OutputThresholdTokens   int     `json:"output_threshold_tokens"`
	OutputMultiplier        float64 `json:"output_multiplier"`
	CostFloorEnabled        bool    `json:"cost_floor_enabled"`
	CostFloorMarginPercent  float64 `json:"cost_floor_margin_percent"`
}

func (p *CacheCompensationPolicy) UnmarshalJSON(data []byte) error {
	type policy CacheCompensationPolicy
	value := policy{ApplyTo: "all", CacheReadMultiplier: 1, CacheCreationMultiplier: 1, OutputMultiplier: 1}
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	*p = CacheCompensationPolicy(value)
	return nil
}

func validateCacheCompensation(p *CacheCompensationPolicy) error {
	if p == nil {
		return nil
	}
	if p.ApplyTo != "" && p.ApplyTo != "all" && p.ApplyTo != "stream" && p.ApplyTo != "non_stream" {
		return fmt.Errorf("config.compensation.apply_to must be all, stream or non_stream")
	}
	for name, v := range map[string]float64{"cache_read_multiplier": p.CacheReadMultiplier, "cache_creation_multiplier": p.CacheCreationMultiplier, "output_multiplier": p.OutputMultiplier} {
		if !validCacheFloat(v, 3) {
			return fmt.Errorf("config.compensation.%s must be between 0 and 3", name)
		}
	}
	if p.OutputThresholdTokens < 0 || p.OutputThresholdTokens > cacheAbsoluteMaxInputTokens || !validCacheFloat(p.CostFloorMarginPercent, 200) {
		return fmt.Errorf("config.compensation has invalid threshold or cost margin")
	}
	return nil
}

func (p *cacheEmulationPlan) compensationActive() bool {
	c := p.policyConfig().Compensation
	return c != nil && c.Enabled && !p.guardOnly && !p.skipProjection() && p.usagePolicy.Enabled &&
		(c.ApplyTo == "" || c.ApplyTo == "all" || c.ApplyTo == "stream" && !p.nonStream || c.ApplyTo == "non_stream" && p.nonStream)
}

func compensationScale(tokens int, multiplier float64) int {
	if tokens <= 0 {
		return 0
	}
	return min(cacheAbsoluteMaxInputTokens, max(0, int(math.Ceil(math.Nextafter(float64(tokens)*multiplier, math.Inf(-1))))))
}

func (p *cacheEmulationPlan) applyCompensation(u *ClaudeUsage, raw ClaudeUsage) {
	if !p.compensationActive() || u == nil {
		return
	}
	// No output evidence means neither uplift nor a cost floor can manufacture a reply.
	if raw.rawUsage.isEmptyResponse() || raw.OutputTokens <= 0 {
		return
	}
	c := p.policyConfig().Compensation
	beforeWrite := u.CacheCreationInputTokens
	explicit := normalizeCacheProtocol(p.policyConfig().Protocol) == PlatformGemini && p.profile != nil && gjson.GetBytes(p.profile.rawBody, "cachedContent").String() != ""
	if !explicit {
		u.CacheReadInputTokens = compensationScale(u.CacheReadInputTokens, c.CacheReadMultiplier)
	}
	if normalizeCacheProtocol(p.policyConfig().Protocol) != PlatformGemini {
		u.CacheCreationInputTokens = compensationScale(beforeWrite, c.CacheCreationMultiplier)
		u.CacheCreation5mTokens, u.CacheCreation1hTokens = scaleCacheCreationTTLToTotal(u.CacheCreation5mTokens, u.CacheCreation1hTokens, u.CacheCreationInputTokens)
	}
	if c.OutputThresholdTokens > 0 && u.OutputTokens >= c.OutputThresholdTokens {
		u.OutputTokens = compensationScale(u.OutputTokens, c.OutputMultiplier)
	}
	p.applyCompensationGuards(u, raw)
	if c.CostFloorEnabled && (p.compensationPricing != nil || p.pricing != nil) {
		target := p.compensationCost(p.compensationFloorRaw(raw)) * (1 + c.CostFloorMarginPercent/100)
		baseline := p.compensationFloorRaw(raw)
		fields := []string{"input"}
		if baseline.CacheReadInputTokens > 0 || baseline.CacheCreationInputTokens > 0 {
			if explicit {
				return
			}
			fields = []string{"read"}
			if baseline.CacheCreationInputTokens > 0 && normalizeCacheProtocol(p.policyConfig().Protocol) != PlatformGemini {
				fields = []string{"write", "read"}
			}
		}
		for _, field := range fields {
			current := p.compensationCost(*u)
			if current+1e-12 >= target {
				break
			}
			probe := *u
			addCompensationTokens(&probe, baseline, 1, field)
			unit := p.compensationCost(probe) - current
			guardedProbe := probe
			p.applyCompensationGuards(&guardedProbe, raw)
			if effective := p.compensationCost(guardedProbe) - current; effective > 0 {
				unit = effective
			}
			if unit <= 0 || math.IsNaN(unit) || math.IsInf(unit, 0) {
				continue
			}
			candidate := *u
			extra := min(float64(cacheAbsoluteMaxInputTokens), math.Ceil((target-current)/unit))
			addCompensationTokens(&candidate, baseline, int(extra), field)
			p.applyCompensationGuards(&candidate, raw)
			if p.compensationCost(candidate) > current+1e-12 {
				*u = candidate
			}
		}
	}
}

func (p *cacheEmulationPlan) compensationFloorRaw(raw ClaudeUsage) ClaudeUsage {
	if raw.rawUsage != nil {
		raw = raw.rawUsage.claudeUsage()
	}
	// k1 repairs implausibly small uncached upstream counts before comparing costs.
	if p.profile != nil && raw.CacheReadInputTokens == 0 && raw.CacheCreationInputTokens == 0 && p.profile.runtimeInputTokens >= 512 && (raw.InputTokens <= 1 || int64(raw.InputTokens)*20 < int64(p.profile.runtimeInputTokens)) {
		raw.InputTokens = p.profile.runtimeInputTokens
	}
	return raw
}

func addCompensationTokens(u *ClaudeUsage, raw ClaudeUsage, tokens int, field string) {
	switch field {
	case "input":
		u.InputTokens = min(cacheAbsoluteMaxInputTokens, saturatingAddInt(u.InputTokens, tokens))
	case "read":
		u.CacheReadInputTokens = min(cacheAbsoluteMaxInputTokens, saturatingAddInt(u.CacheReadInputTokens, tokens))
	case "write":
		five, hour := scaleCacheCreationTTLToTotal(raw.CacheCreation5mTokens, raw.CacheCreation1hTokens, tokens)
		u.CacheCreationInputTokens = min(cacheAbsoluteMaxInputTokens, saturatingAddInt(u.CacheCreationInputTokens, tokens))
		u.CacheCreation5mTokens = saturatingAddInt(u.CacheCreation5mTokens, five)
		u.CacheCreation1hTokens = saturatingAddInt(u.CacheCreation1hTokens, hour)
	}
}

func (p *cacheEmulationPlan) applyCompensationGuards(u *ClaudeUsage, raw ClaudeUsage) {
	policy, seed := p.usagePolicy, p.usageSeed()
	// Source final input guards move capped uncached input into a cache bucket.
	// A cost top-up must follow that same path instead of silently dropping it.
	field := policy.Input
	capInput := field.Mode == CacheUsageFieldSampleMax && field.MaxTokens > 0 && u.InputTokens > field.MaxTokens || field.Mode == CacheUsageFieldSampleTarget && field.TargetTokens > 0 && u.InputTokens > safeScaledTokenLimit(field.TargetTokens, field.NormalMaxMultiplier)
	if p.policyConfig().Kind != CacheStrategyKindUsageMultiplier && capInput {
		before := u.InputTokens
		u.InputTokens = projectUsageField(field, before, seed^0x11)
		if field.MoveDeltaToCacheRead && before > u.InputTokens {
			if u.CacheReadInputTokens > 0 {
				u.CacheReadInputTokens = saturatingAddInt(u.CacheReadInputTokens, before-u.InputTokens)
			} else if normalizeCacheProtocol(p.policyConfig().Protocol) != PlatformGemini {
				addCompensationTokens(u, raw, before-u.InputTokens, "write")
			}
		}
	}
	if policy.OutputGuardOn() {
		u.OutputTokens = applyFinalCapWithJitter(u.OutputTokens, policy.FinalOutputMaxTokens, policy.FinalOutputJitterMinTokens, policy.FinalOutputJitterMaxTokens, seed^0x55)
	}
	explicit := normalizeCacheProtocol(p.policyConfig().Protocol) == PlatformGemini && p.profile != nil && gjson.GetBytes(p.profile.rawBody, "cachedContent").String() != ""
	if !explicit {
		u.CacheReadInputTokens = applyFinalCapWithJitter(u.CacheReadInputTokens, policy.FinalCacheReadMaxTokens, policy.FinalCacheReadJitterMinTokens, policy.FinalCacheReadJitterMaxTokens, seed^0x66)
		u.CacheCreationInputTokens = applyFinalCapWithJitter(u.CacheCreationInputTokens, policy.FinalCacheCreationMaxTokens, policy.FinalCacheCreationJitterMinTokens, policy.FinalCacheCreationJitterMaxTokens, seed^0x77)
		u.CacheCreation5mTokens, u.CacheCreation1hTokens = capCacheCreationBreakdown(u.CacheCreation5mTokens, u.CacheCreation1hTokens, u.CacheCreationInputTokens)
	}
	p.enforceUsageLimits(u, raw)
	if p.policyConfig().Kind == CacheStrategyKindBounded {
		p.enforceBounds(u)
	}
}

func (p *cacheEmulationPlan) compensationCost(u ClaudeUsage) float64 {
	pricing := p.compensationPricing
	if pricing == nil {
		pricing = p.pricing
	}
	if pricing == nil {
		return 0
	}
	return (&BillingService{}).computeTokenBreakdown(pricing, u.billingUsageTokens(), 1, "", true).TotalCost
}
