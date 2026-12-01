package service

import "math"

const sourceCacheMaxTokens = int(1<<31 - 1)

// sourceSplitCacheUsage mirrors CacheSimulation::to_usage's split-input branch.
func sourceSplitCacheUsage(raw cacheEmulationUsage, responseBasis int, coveredRatio *float64, amplificationBasis int) cacheEmulationUsage {
	input := sourceCacheTokens(responseBasis)
	basis := max(input, sourceCacheTokens(amplificationBasis))
	read := sourceCacheTokens(raw.CacheReadInputTokens)
	creation := sourceCacheTokens(raw.CacheCreationInputTokens)
	out := cacheEmulationUsage{InputTokens: input}
	if coveredRatio != nil {
		if input == 0 {
			return out
		}
		ratio := math.Min(math.Max(*coveredRatio, 0), 1)
		rawCovered := min(sourceCacheRound(float64(input)*ratio), input)
		cached := rawCovered
		if basis > input {
			cached = max(sourceCacheRound(float64(basis)*ratio), rawCovered)
		}
		rawTotal := sourceCacheAdd(read, creation)
		if rawTotal == 0 || cached == 0 {
			return out
		}
		out.InputTokens = input - rawCovered
		out.CacheReadInputTokens = min(sourceCacheRound(float64(cached)*(float64(read)/float64(rawTotal))), cached)
		out.CacheCreationInputTokens = cached - out.CacheReadInputTokens
		out.CacheCreation5mInputTokens, out.CacheCreation1hInputTokens = sourceCapCacheCreationBreakdown(
			raw.CacheCreation5mInputTokens, raw.CacheCreation1hInputTokens, out.CacheCreationInputTokens)
		assigned := sourceCacheAdd(out.CacheCreation5mInputTokens, out.CacheCreation1hInputTokens)
		if remainder := max(out.CacheCreationInputTokens-assigned, 0); remainder > 0 {
			if out.CacheCreation1hInputTokens > 0 && out.CacheCreation5mInputTokens == 0 {
				out.CacheCreation1hInputTokens = sourceCacheAdd(out.CacheCreation1hInputTokens, remainder)
			} else {
				out.CacheCreation5mInputTokens = sourceCacheAdd(out.CacheCreation5mInputTokens, remainder)
			}
		}
		return out
	}
	if cached := sourceCacheAdd(creation, read); cached > basis {
		overflow := cached - basis
		readReduction := min(read, overflow)
		read -= readReduction
		creation = max(creation-(overflow-readReduction), 0)
	}
	out.CacheReadInputTokens, out.CacheCreationInputTokens = read, creation
	out.InputTokens = max(input-sourceCacheAdd(read, creation), 0)
	out.CacheCreation5mInputTokens = min(sourceCacheTokens(raw.CacheCreation5mInputTokens), creation)
	out.CacheCreation1hInputTokens = min(sourceCacheTokens(raw.CacheCreation1hInputTokens), creation-out.CacheCreation5mInputTokens)
	return out
}

// sourceSplitInputRange runs before reported policy and final cache shaping.
func sourceSplitInputRange(usage cacheEmulationUsage, minTokens, maxTokens int, seed uint64) cacheEmulationUsage {
	total := sourceCacheAdd(sourceCacheTokens(usage.InputTokens), sourceCacheAdd(
		sourceCacheTokens(usage.CacheReadInputTokens), sourceCacheTokens(usage.CacheCreationInputTokens)))
	if total == 0 {
		return usage
	}
	minimum := min(sourceCacheTokens(minTokens), total)
	maximum := total
	if maxTokens > 0 {
		maximum = min(max(sourceCacheTokens(maxTokens), minimum), total)
	}
	if minimum == 0 && maxTokens <= 0 {
		return usage
	}
	usage.InputTokens = min(sourceCacheTokens(usage.InputTokens), total)
	usage.CacheReadInputTokens = sourceCacheTokens(usage.CacheReadInputTokens)
	usage.CacheCreationInputTokens = sourceCacheTokens(usage.CacheCreationInputTokens)
	current := usage.InputTokens
	if current < minimum || current > maximum {
		target := minimum
		if maximum > minimum {
			state := seed
			for _, value := range []int{total, current, usage.CacheCreationInputTokens, usage.CacheReadInputTokens, usage.CacheCreation5mInputTokens, usage.CacheCreation1hInputTokens} {
				state = splitmix64(state ^ uint64(sourceCacheTokens(value)))
			}
			target += int(splitmix64(state^0x6751d5c488a2c713) % uint64(maximum-minimum+1))
		}
		if target > current {
			delta := target - current
			creationReduction := min(usage.CacheCreationInputTokens, delta)
			usage.CacheCreationInputTokens -= creationReduction
			delta -= creationReduction
			usage.CacheReadInputTokens -= min(usage.CacheReadInputTokens, delta)
			usage.InputTokens = max(total-usage.CacheCreationInputTokens-usage.CacheReadInputTokens, 0)
		} else {
			usage.InputTokens = target
			usage.CacheCreationInputTokens = sourceCacheAdd(usage.CacheCreationInputTokens, current-target)
		}
	}
	usage.CacheCreation5mInputTokens, usage.CacheCreation1hInputTokens = sourceCapCacheCreationBreakdown(
		usage.CacheCreation5mInputTokens, usage.CacheCreation1hInputTokens, usage.CacheCreationInputTokens)
	return usage
}

func sourceCapCacheCreationBreakdown(five, hour, limit int) (int, int) {
	five, hour, limit = sourceCacheTokens(five), sourceCacheTokens(hour), sourceCacheTokens(limit)
	total := sourceCacheAdd(five, hour)
	if limit == 0 || total == 0 {
		return 0, 0
	}
	if total <= limit {
		return five, hour
	}
	cappedFive := int(int64(five) * int64(limit) / int64(total))
	return cappedFive, limit - cappedFive
}

func sourceCacheTokens(value int) int {
	return min(max(value, 0), sourceCacheMaxTokens)
}

func sourceCacheAdd(a, b int) int {
	return min(sourceCacheTokens(a)+sourceCacheTokens(b), sourceCacheMaxTokens)
}

func sourceCacheRound(value float64) int {
	if math.IsNaN(value) || value <= 0 {
		return 0
	}
	return int(math.Min(math.Round(value), float64(sourceCacheMaxTokens)))
}
