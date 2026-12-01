package service

func (p *cacheEmulationPlan) enforceNativeLocalUsageLimits(u *ClaudeUsage, raw ClaudeUsage) {
	cfg := p.policyConfig()
	policy := p.usagePolicy
	u.InputTokens = min(max(u.InputTokens, 0), minPositiveCacheLimit(cfg.Limits.MaxInputTokens))
	u.OutputTokens = min(max(u.OutputTokens, 0), minPositiveCacheLimit(cfg.Limits.MaxOutputTokens))
	if raw.OutputTokens <= 0 {
		u.OutputTokens = 0
	}
	if cfg.Kind == CacheStrategyKindToolPlus {
		return
	}
	if cfg.Kind == CacheStrategyKindStableSegment {
		total := u.InputTokens + u.CacheReadInputTokens + u.CacheCreationInputTokens
		applySourceCacheGuards(u, policy, total, p.usageSeed())
		if policy.OutputGuardOn() {
			total = u.InputTokens + u.CacheReadInputTokens + u.CacheCreationInputTokens
			u.OutputTokens = sourceFinalCap(u.OutputTokens, policy.FinalOutputMaxTokens, policy.FinalOutputJitterMinTokens, policy.FinalOutputJitterMaxTokens, policy, *u, total, p.usageSeed(), 0xb31a126953f09d41)
		}
	}
	if cfg.Kind == CacheStrategyKindBounded {
		p.enforceBounds(u)
	}
	u.CacheCreation5mTokens, u.CacheCreation1hTokens = scaleCacheCreationTTLToTotal(u.CacheCreation5mTokens, u.CacheCreation1hTokens, u.CacheCreationInputTokens)
}
