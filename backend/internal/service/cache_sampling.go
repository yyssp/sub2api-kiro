package service

// A projection keeps the candidate total fixed while individual fields are
// sampled, matching kiro.rs's CacheUsage.total_input_tokens snapshot.
func cachePolicyRandom(policy CacheUsagePolicy, usage ClaudeUsage, total int, seed uint64) uint64 {
	state := seed ^ 0x69b23f0a9c7df1e5
	for _, value := range []int{
		policy.Input.MaxTokens, policy.Input.TargetTokens,
		policy.Output.MaxTokens, policy.Output.TargetTokens,
		policy.CacheRead.MaxTokens, policy.CacheRead.TargetTokens,
		policy.CacheCreation.MaxTokens, policy.CacheCreation.TargetTokens,
		policy.FinalCacheReadMaxTokens, policy.FinalCacheReadJitterMinTokens, policy.FinalCacheReadJitterMaxTokens,
		policy.FinalCacheCreationMaxTokens, policy.FinalCacheCreationJitterMinTokens, policy.FinalCacheCreationJitterMaxTokens,
		total, usage.InputTokens, usage.CacheCreationInputTokens, usage.CacheReadInputTokens,
		usage.CacheCreation5mTokens, usage.CacheCreation1hTokens,
	} {
		state = splitmix64(state ^ uint64(max(value, 0)))
	}
	return state
}

func sampleUsageField(field CacheUsageFieldPolicy, current int, usage ClaudeUsage, total int, policy CacheUsagePolicy, seed, salt uint64) int {
	current = max(current, 0)
	if current == 0 {
		return 0
	}
	maximum := current
	switch field.Mode {
	case CacheUsageFieldSampleMax:
		if field.MaxTokens <= 0 {
			return current
		}
		maximum = min(maximum, field.MaxTokens)
	case CacheUsageFieldSampleTarget:
		if field.TargetTokens <= 0 {
			return current
		}
		maximum = min(maximum, safeScaledTokenLimit(field.TargetTokens, field.NormalMaxMultiplier))
	default:
		return current
	}
	random := cachePolicyRandom(policy, usage, total, seed)
	roll := random % 100
	low, high := 2, 25
	if roll >= 95 {
		low, high = 71, 100
	} else if roll >= 70 {
		low, high = 26, 70
	}
	return sampleTokenRange(splitmix64(random^salt), max(percentOfTokens(maximum, low), 1), max(percentOfTokens(maximum, high), 1), maximum)
}

func sampleUsageCreation(field CacheUsageFieldPolicy, usage ClaudeUsage, total int, seed uint64) int {
	current := max(usage.CacheCreationInputTokens, 0)
	if current == 0 {
		return 0
	}
	target, multiplier := field.TargetTokens, field.NormalMaxMultiplier
	switch field.Mode {
	case CacheUsageFieldSampleMax:
		target, multiplier = field.MaxTokens, 1
	case CacheUsageFieldSampleTarget:
	default:
		return current
	}
	if target <= 0 {
		return current
	}
	normalMax := safeScaledTokenLimit(target, multiplier)
	effectiveMax := min(current, normalMax)
	state := seed ^ 0xd6e8feb86659fd93
	for _, value := range []int{target, total, usage.InputTokens, current, usage.CacheReadInputTokens, usage.CacheCreation5mTokens, usage.CacheCreation1hTokens} {
		state = splitmix64(state ^ uint64(max(value, 0)))
	}
	roll := state % 100
	low, high := 1, 12
	if usage.CacheReadInputTokens > 0 {
		switch {
		case roll < 20:
			return 0
		case roll < 45:
			low, high = 1, 10
		case roll < 75:
			low, high = 11, 45
		case roll < 93:
			low, high = 46, 85
		default:
			low, high = 86, 100
		}
	} else {
		switch {
		case roll < 35:
			low, high = 1, 12
		case roll < 70:
			low, high = 13, 50
		case roll < 92:
			low, high = 51, 88
		default:
			low, high = 89, 100
		}
	}
	return sampleTokenRange(splitmix64(state^0x9e3779b97f4a7c15), max(percentOfTokens(normalMax, low), 1), max(percentOfTokens(normalMax, high), 1), effectiveMax)
}

func applyUsageFinalInputGuard(usage *ClaudeUsage, policy CacheUsagePolicy, seed uint64, gemini bool) {
	field := policy.Input
	cap := 0
	switch field.Mode {
	case CacheUsageFieldSampleMax:
		cap = field.MaxTokens
	case CacheUsageFieldSampleTarget:
		cap = safeScaledTokenLimit(field.TargetTokens, field.NormalMaxMultiplier)
	}
	if cap <= 0 || usage.InputTokens <= cap {
		return
	}
	before := usage.InputTokens
	total := usage.InputTokens + usage.CacheReadInputTokens + usage.CacheCreationInputTokens
	usage.InputTokens = sampleUsageField(field, before, *usage, total, policy, seed, 0xa24baed4963ee407)
	if field.MoveDeltaToCacheRead {
		delta := before - usage.InputTokens
		if usage.CacheReadInputTokens > 0 || gemini {
			usage.CacheReadInputTokens += delta
		} else {
			usage.CacheCreationInputTokens += delta
			usage.CacheCreation5mTokens += delta
		}
	}
}

func sourceFinalCap(value, ceiling, jitterMin, jitterMax int, policy CacheUsagePolicy, usage ClaudeUsage, total int, seed, salt uint64) int {
	if ceiling <= 0 {
		return value
	}
	jitterMin, jitterMax = normalizeFinalCapJitter(ceiling, jitterMin, jitterMax)
	deduction := 0
	if jitterMax > 0 {
		deduction = jitterMin + int(splitmix64(cachePolicyRandom(policy, usage, total, seed)^salt)%uint64(jitterMax-jitterMin+1))
	}
	return min(value, max(ceiling-deduction, 0))
}

func sourceCreationBreakdown(five, hour, limit int) (int, int) {
	five, hour, limit = max(five, 0), max(hour, 0), max(limit, 0)
	total := five + hour
	if limit == 0 || total == 0 {
		return 0, 0
	}
	if total <= limit {
		return five, hour
	}
	five = int(int64(five) * int64(limit) / int64(total))
	return five, limit - five
}

func applySourceCacheGuards(usage *ClaudeUsage, policy CacheUsagePolicy, total int, seed uint64) {
	if policy.FinalCacheReadMaxTokens > 0 {
		usage.CacheReadInputTokens = sourceFinalCap(usage.CacheReadInputTokens, policy.FinalCacheReadMaxTokens, policy.FinalCacheReadJitterMinTokens, policy.FinalCacheReadJitterMaxTokens, policy, *usage, total, seed, 0x4d528db9f7a62b3c)
		total = usage.InputTokens + usage.CacheReadInputTokens + usage.CacheCreationInputTokens
	}
	if policy.FinalCacheCreationMaxTokens > 0 {
		usage.CacheCreationInputTokens = sourceFinalCap(usage.CacheCreationInputTokens, policy.FinalCacheCreationMaxTokens, policy.FinalCacheCreationJitterMinTokens, policy.FinalCacheCreationJitterMaxTokens, policy, *usage, total, seed, 0x17e29f4b8c05c631)
		usage.CacheCreation5mTokens, usage.CacheCreation1hTokens = sourceCreationBreakdown(usage.CacheCreation5mTokens, usage.CacheCreation1hTokens, usage.CacheCreationInputTokens)
	}
}
