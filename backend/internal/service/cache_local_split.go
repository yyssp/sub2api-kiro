package service

import (
	"encoding/binary"
	"math"
	"time"
)

func (p *cacheEmulationPlan) usesNativeLocalCache() bool {
	return p != nil && (p.nativeLocalHighCache || p.nativeLocalSplitCache)
}

func (p *cacheProfile) nativeSplitTotal() int {
	total := max(p.runtimeInputTokens, 0)
	if len(p.blocks) > 0 {
		total = max(total, p.blocks[len(p.blocks)-1].cumulativeTokens)
	}
	return total
}

func (p *cacheProfile) nativeCoveredTokens(tokens int) int {
	covered := int(math.Floor(float64(max(tokens, 0)) * math.Min(math.Max(p.policy.CoverageRatio, 0), 1)))
	covered = min(covered, p.nativeSplitTotal())
	if p.policy.MaxCoverageTokens > 0 {
		covered = min(covered, p.policy.MaxCoverageTokens)
	}
	return covered
}

func (p *cacheProfile) nativeSplitCoveredRatio() float64 {
	points := p.lookupPoints()
	total := p.nativeSplitTotal()
	if len(points) == 0 || total <= 0 {
		return 0
	}
	return float64(p.nativeCoveredTokens(points[len(points)-1].cumulativeTokens)) / float64(total)
}

func (p *cacheProfile) nativeSplitSeed() uint64 {
	points := p.lookupPoints()
	if len(points) == 0 {
		return 0
	}
	i := points[len(points)-1].blockIndex
	if i < 0 || i >= len(p.blocks) {
		return 0
	}
	return binary.BigEndian.Uint64(p.blocks[i].prefixFingerprint[:8])
}

func (p *cacheEmulationPlan) refreshNativeLocalSplit(raw ClaudeUsage) {
	if p == nil || !p.nativeLocalSplitCache || p.profile == nil || p.guardOnly || p.skipProjection() || !p.usagePolicy.Enabled {
		return
	}
	p.nativeLocalCacheSource = false
	p.nativeSplitControlled = nil
	p.creationControlDecision = cacheCreationControlDecision{}
	cfg := p.policyConfig()
	basis := max(raw.InputTokens, p.profile.runtimeInputTokens)
	amplified := basis
	seed := p.profile.nativeSplitSeed()
	if cfg.Kind == CacheStrategyKindStableSegment {
		amplified = cacheAmplifiedTotal(cfg, basis, seed)
	}
	usage := cacheEmulationUsage{InputTokens: raw.InputTokens, CacheReadInputTokens: raw.CacheReadInputTokens, CacheCreationInputTokens: raw.CacheCreationInputTokens, CacheCreation5mInputTokens: raw.CacheCreation5mTokens, CacheCreation1hInputTokens: raw.CacheCreation1hTokens}
	if !claudeUsageHasCacheEvidence(&raw) && p.nativeSplitTrackerUsage != nil {
		usage = sourceSplitCacheUsage(*p.nativeSplitTrackerUsage, basis, p.nativeSplitRatio, amplified)
		p.nativeLocalCacheSource = usage.CacheReadInputTokens > 0 || usage.CacheCreationInputTokens > 0
	}
	if cfg.Kind == CacheStrategyKindStableSegment {
		if p.nativeLocalCacheSource {
			usage = sourceSplitInputRange(usage, cfg.StableSegment.ReportedInputMinTokens, cfg.StableSegment.ReportedInputMaxTokens, seed)
		}
	} else {
		shape, rawMode, disable := p.selectedPlusProfile()
		if disable {
			usage.InputTokens += usage.CacheReadInputTokens + usage.CacheCreationInputTokens
			usage.CacheReadInputTokens = 0
			usage.CacheCreationInputTokens = 0
			usage.CacheCreation5mInputTokens = 0
			usage.CacheCreation1hInputTokens = 0
		}
		if !rawMode {
			usage.InputTokens = cacheShapeField(usage.InputTokens, shape.Input, p.usageSeed()^0x6a09e667f3bcc908, false)
			usage.CacheReadInputTokens = cacheShapeField(usage.CacheReadInputTokens, shape.CacheRead, p.usageSeed()^0x3c6ef372fe94f82b, false)
			usage.CacheCreationInputTokens = cacheShapeField(usage.CacheCreationInputTokens, shape.CacheCreation, p.usageSeed()^0xa54ff53a5f1d36f1, false)
			usage.CacheCreation5mInputTokens, usage.CacheCreation1hInputTokens = plusCreationBreakdown(usage.CacheCreation5mInputTokens, usage.CacheCreation1hInputTokens, usage.CacheCreationInputTokens)
		}
		if rawMode || disable {
			p.usage = &usage
			return
		}
	}
	if !p.nativeLocalCacheSource {
		p.usage = &usage
		return
	}
	candidate := usage
	p.nativeSplitControlled = &candidate
	control := cfg.CreationControl
	if control.Enabled && cfg.Kind == CacheStrategyKindToolPlus {
		now := time.Now()
		tracker := globalCacheTracker
		tracker.mu.Lock()
		state := tracker.controls[p.controlKey()]
		state.windowEvents = append([]cacheCreationWindowEvent(nil), state.windowEvents...)
		tracker.mu.Unlock()
		if creationControlIdleExpired(state, now, control.ExpireAfterIdleSeconds) {
			state = cacheControlState{}
		}
		state.windowSeconds = control.CreationBudgetWindowSeconds
		pruneCreationWindow(&state, now)
		p.creationControlDecision = applyCacheCreationControlWithState(p.controlKey(), control, &usage, state, now, true)
		suppressed := max(candidate.CacheCreationInputTokens-usage.CacheCreationInputTokens, 0)
		if cfg.Kind == CacheStrategyKindToolPlus && cfg.ToolPlus.SuppressedCreationTarget == "cache_read" {
			usage.CacheReadInputTokens += suppressed
		} else if cfg.Kind != CacheStrategyKindToolPlus || cfg.ToolPlus.SuppressedCreationTarget != "drop" {
			usage.InputTokens += suppressed
		}
	}
	p.usage = &usage
}

func (p *cacheEmulationPlan) commitNativeLocalSplitCreation() {
	if p.nativeSplitControlled == nil || p.policyConfig().Kind != CacheStrategyKindToolPlus || !p.policyConfig().CreationControl.Enabled {
		return
	}
	tracker := globalCacheTracker
	now := time.Now()
	control := p.policyConfig().CreationControl
	tracker.mu.Lock()
	defer tracker.mu.Unlock()
	state := tracker.creationWindowStateLocked(p.controlKey(), control, now)
	candidate := *p.nativeSplitControlled
	decision := applyCacheCreationControlWithState(p.controlKey(), control, &candidate, state, now, true)
	tracker.recordSuccessLocked(p.controlKey(), decision.attempted, decision.allowed, now)
	tracker.adjustFinalCreationLocked(p.controlKey(), decision.allowed, p.nativeSplitFinalWrite)
}

func (p *cacheEmulationPlan) applyNativeStableOutputUplift(usage *ClaudeUsage) {
	if p == nil || usage == nil || !p.nativeLocalSplitCache || p.policyConfig().Kind != CacheStrategyKindStableSegment {
		return
	}
	policy := p.usagePolicy
	if policy.OutputUpliftOn() && usage.OutputTokens > policy.OutputUpliftMinTokens {
		usage.OutputTokens = compensationScale(usage.OutputTokens, 1+float64(min(policy.OutputUpliftPercent, 200))/100)
	}
}
