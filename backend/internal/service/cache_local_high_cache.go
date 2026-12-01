package service

func (p *cacheEmulationPlan) refreshNativeLocalHighCache(raw ClaudeUsage) {
	if p == nil || !p.nativeLocalHighCache || p.profile == nil || p.guardOnly || p.skipProjection() || !p.usagePolicy.Enabled {
		return
	}
	p.nativeLocalCacheSource = false
	if claudeUsageHasCacheEvidence(&raw) || p.highCacheTrackerUsage == nil {
		p.usage = nil
		p.highCacheComputed = nil
		p.creationControlDecision = cacheCreationControlDecision{}
		return
	}
	cfg := p.policyConfig()
	input := max(raw.InputTokens, p.profile.runtimeInputTokens)
	seed, _ := cacheProfileSourceSeed(p.profile)
	candidate := *p.highCacheTrackerUsage
	applyHighCacheTarget(&candidate, input, cacheAmplifiedTotal(cfg, input, seed), cacheEffectiveTargetRatio(cfg.CoverageRatio, p.profile))
	p.nativeLocalCacheSource = candidate.CacheReadInputTokens > 0 || candidate.CacheCreationInputTokens > 0
	p.highCacheComputedTotal = input + candidate.CacheReadInputTokens + candidate.CacheCreationInputTokens
	write := candidate.CacheCreationInputTokens
	if cfg.MaxNewCreationTokensPerRequest > 0 {
		write = min(write, cfg.MaxNewCreationTokensPerRequest)
	}
	if !cfg.IncrementalCreateEnabled && candidate.CacheReadInputTokens > 0 {
		write = 0
	}
	setCreationControlUsage(&candidate, write)
	p.highCacheComputed = &candidate
	if !p.nativeLocalCacheSource {
		p.usage = nil
		p.highCacheComputed = nil
		p.creationControlDecision = cacheCreationControlDecision{}
	}
}
