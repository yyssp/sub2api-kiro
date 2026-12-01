package service

// handlers::ensure_reported_usage_for_record_with_raw repeats the policy only
// when the first local result still requires an output rewrite or a final cap.
func (p *cacheEmulationPlan) ensureNativeLocalReportedUsage(u *ClaudeUsage, raw ClaudeUsage) {
	policy := p.usagePolicy
	if !p.nativeLocalHighCache || !policy.Enabled {
		return
	}
	cached := claudeUsageHasCacheEvidence(u)
	rewrite := policy.Input.Mode == CacheUsageFieldSampleMax && policy.Input.MaxTokens > 0 && u.InputTokens > policy.Input.MaxTokens
	if u.OutputTokens > 0 {
		rewrite = rewrite || policy.Output.Mode == CacheUsageFieldSampleMax && policy.Output.MaxTokens > 0 || policy.Output.Mode == CacheUsageFieldSampleTarget && policy.Output.TargetTokens > 0
		rewrite = rewrite || policy.OutputGuardOn() && policy.OutputUpliftOn() && policy.OutputUpliftPercent > 0 && policy.OutputUpliftMinTokens > 0 && u.OutputTokens > policy.OutputUpliftMinTokens
		if policy.OutputGuardOn() {
			rewrite = rewrite || nativeReportedCapRequired(u.OutputTokens, policy.FinalOutputMaxTokens, policy.FinalOutputJitterMinTokens, policy.FinalOutputJitterMaxTokens, policy, *u, p.usageSeed(), 0xb31a126953f09d41)
		}
	}
	rewrite = rewrite || nativeReportedCapRequired(u.CacheReadInputTokens, policy.FinalCacheReadMaxTokens, policy.FinalCacheReadJitterMinTokens, policy.FinalCacheReadJitterMaxTokens, policy, *u, p.usageSeed(), 0x4d528db9f7a62b3c)
	rewrite = rewrite || nativeReportedCapRequired(u.CacheCreationInputTokens, policy.FinalCacheCreationMaxTokens, policy.FinalCacheCreationJitterMinTokens, policy.FinalCacheCreationJitterMaxTokens, policy, *u, p.usageSeed(), 0x17e29f4b8c05c631)
	if cached && !rewrite {
		return
	}
	total := u.InputTokens + u.CacheReadInputTokens + u.CacheCreationInputTokens
	if !cached {
		u.InputTokens, u.OutputTokens = raw.InputTokens, raw.OutputTokens
		u.CacheReadInputTokens, u.CacheCreationInputTokens = raw.CacheReadInputTokens, raw.CacheCreationInputTokens
		u.CacheCreation5mTokens, u.CacheCreation1hTokens = raw.CacheCreation5mTokens, raw.CacheCreation1hTokens
		total = raw.InputTokens + raw.CacheReadInputTokens + raw.CacheCreationInputTokens
	}
	if policy.Input.Mode == CacheUsageFieldRaw || policy.Input.Mode == CacheUsageFieldSampleMax || policy.Input.Mode == CacheUsageFieldSampleTarget {
		u.InputTokens = raw.InputTokens
	}
	if policy.Output.Mode == CacheUsageFieldRaw {
		u.OutputTokens = raw.OutputTokens
	}
	if policy.CacheRead.Mode == CacheUsageFieldRaw {
		u.CacheReadInputTokens = raw.CacheReadInputTokens
	}
	if policy.CacheCreation.Mode == CacheUsageFieldRaw {
		u.CacheCreationInputTokens = raw.CacheCreationInputTokens
		u.CacheCreation5mTokens, u.CacheCreation1hTokens = raw.CacheCreation5mTokens, raw.CacheCreation1hTokens
	}
	applyUsageProjectionClaude(u, raw.InputTokens, raw.OutputTokens, policy, p.usageSeed(), raw.CacheReadInputTokens > 0 || u.CacheReadInputTokens > 0, total)
}

func nativeReportedCapRequired(value, capTokens, jitterMin, jitterMax int, policy CacheUsagePolicy, usage ClaudeUsage, seed, salt uint64) bool {
	if capTokens <= 0 {
		return false
	}
	total := usage.InputTokens + usage.CacheReadInputTokens + usage.CacheCreationInputTokens
	return value > sourceFinalCap(value, capTokens, jitterMin, jitterMax, policy, usage, total, seed, salt)
}
