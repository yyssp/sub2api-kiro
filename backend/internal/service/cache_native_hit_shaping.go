package service

import (
	"math"
	"strings"

	"github.com/tidwall/gjson"
)

const nativeHitMaxTokens = math.MaxInt32

type nativeHitShapingInput struct {
	policy          CacheHitShapingPolicy
	reusable        bool
	creationAllowed bool
	raw             ClaudeUsage
	pricing         *ModelPricing
	inputMax        int
	readCap         int
	creationCap     int
	seed            uint64
}

type nativeHitBounds struct {
	inputMin, inputMax, readCap, creationCap int
}

func (p *cacheEmulationPlan) shapeNativeHit(u *ClaudeUsage, raw ClaudeUsage) {
	cfg, policy := p.policyConfig(), p.usagePolicy
	total := u.InputTokens + u.CacheReadInputTokens + u.CacheCreationInputTokens
	inputMax := 0
	switch policy.Input.Mode {
	case CacheUsageFieldSampleMax:
		inputMax = max(policy.Input.MaxTokens, 0)
	case CacheUsageFieldSampleTarget:
		inputMax = safeScaledTokenLimit(policy.Input.TargetTokens, policy.Input.NormalMaxMultiplier)
	}
	readCap, creationCap := 0, 0
	if policy.FinalCacheReadMaxTokens > 0 {
		readCap = sourceFinalCap(policy.FinalCacheReadMaxTokens, policy.FinalCacheReadMaxTokens, policy.FinalCacheReadJitterMinTokens, policy.FinalCacheReadJitterMaxTokens, policy, *u, total, p.usageSeed(), 0x4d528db9f7a62b3c)
	}
	if policy.FinalCacheCreationMaxTokens > 0 {
		creationCap = sourceFinalCap(policy.FinalCacheCreationMaxTokens, policy.FinalCacheCreationMaxTokens, policy.FinalCacheCreationJitterMinTokens, policy.FinalCacheCreationJitterMaxTokens, policy, *u, total, p.usageSeed(), 0x17e29f4b8c05c631)
	}
	reusable := false
	for _, message := range gjson.GetBytes(p.profile.rawBody, "messages").Array() {
		if strings.EqualFold(message.Get("role").String(), "assistant") {
			reusable = true
			break
		}
	}
	if p.result() != nil && p.result().CacheReadInputTokens > 0 {
		reusable = true
	}
	*u = sourceNativeHitUsage(*u, nativeHitShapingInput{policy: cfg.HitShaping, reusable: reusable,
		creationAllowed: p.creationAllowed(), raw: raw, pricing: p.pricing, inputMax: inputMax,
		readCap: readCap, creationCap: creationCap, seed: p.usageSeed()})
}

// kiro.rs 5b5bfaf4 cache.rs:1210-1706. Bounds apply during the split;
// cost top-ups may then grow input beyond its sampling maximum.
func sourceNativeHitUsage(usage ClaudeUsage, in nativeHitShapingInput) ClaudeUsage {
	h := in.policy
	if !h.Enabled {
		return usage
	}
	usage = nativeNormalizeHitUsage(usage)
	total := nativeHitTotal(usage)
	if total <= 1 {
		return usage
	}
	cap := func(n int) int {
		if n > 0 {
			return n
		}
		return nativeHitMaxTokens
	}
	b := nativeHitBounds{inputMin: 1, inputMax: cap(in.inputMax), readCap: cap(in.readCap), creationCap: cap(in.creationCap)}
	if h.MaxReadMultiplier > 0 {
		b.readCap = min(b.readCap, max(1, nativeHitRounded(float64(max(nativeHitTotal(in.raw), 1))*h.MaxReadMultiplier)))
	}
	target := min(h.TargetHitRatio+h.RatioJitter*cacheShapingUnit(in.seed^0x3c6ef372fe94f82b), .99)
	shapeRatio := (in.reusable || usage.CacheReadInputTokens > 0) && h.TargetHitRatio > 0
	floor := 0.0
	if in.pricing != nil && h.MinCostRatio > 0 {
		floor = nativeHitCost(in.raw, in.pricing) * h.MinCostRatio
	}
	shaped := usage
	if shapeRatio {
		shaped = nativeSolveHitSplit(usage, total, target, b, h, in.creationAllowed)
		if in.pricing != nil && !nativeHitMeetsFloor(shaped, in.pricing, floor) {
			if h.ReadAwareCostFloor {
				shaped = nativeRaiseCostAtRatio(shaped, in.pricing, floor, target, b, in.creationAllowed, h.CostFloorTopUpInput)
			} else if v, ok := nativeLosslessHitSplit(usage, total, target, b, in, floor); ok {
				shaped = v
			}
		}
	}
	if read := shaped.CacheReadInputTokens; read > 0 && read < max(h.MinCacheReadTokens, 0) {
		shaped.CacheReadInputTokens = min(max(h.MinCacheReadTokens, 0), b.readCap)
	}
	if write := shaped.CacheCreationInputTokens; write > 0 && write < max(h.MinCacheCreationTokens, 0) {
		if in.creationAllowed && h.MinCacheCreationTokens <= b.creationCap {
			shaped.CacheCreationInputTokens = h.MinCacheCreationTokens
		} else {
			shaped.InputTokens = nativeHitAdd(shaped.InputTokens, write)
			shaped.CacheCreationInputTokens = 0
		}
	}
	if !in.creationAllowed && shaped.CacheCreationInputTokens > 0 {
		shaped.InputTokens = nativeHitAdd(shaped.InputTokens, shaped.CacheCreationInputTokens)
		shaped.CacheCreationInputTokens = 0
	}
	if in.pricing != nil {
		nativeRaiseHitCostToFloor(&shaped, in.pricing, floor, h, b, in.creationAllowed)
	}
	if in.creationAllowed && h.MinCreationRatio > 0 {
		minimum := min(max(nativeHitRounded(float64(nativeHitTotal(in.raw))*h.MinCreationRatio), max(h.MinCacheCreationTokens, 0)), b.creationCap)
		shaped.CacheCreationInputTokens = max(shaped.CacheCreationInputTokens, minimum)
	}
	if shapeRatio {
		others := float64(nativeHitAdd(max(shaped.InputTokens, 0), max(shaped.CacheCreationInputTokens, 0)))
		if others > 0 && target > 0 {
			needed := int(min(math.Ceil(target*others/(1-target)), float64(b.readCap)))
			shaped.CacheReadInputTokens = max(shaped.CacheReadInputTokens, needed)
		}
	}
	return nativeNormalizeHitUsage(shaped)
}

func nativeSolveHitSplit(usage ClaudeUsage, total int, ratio float64, b nativeHitBounds, h CacheHitShapingPolicy, allow bool) ClaudeUsage {
	read := min(nativeHitRounded(float64(total)*math.Min(math.Max(ratio, 0), .99)), total, b.readCap)
	nonRead := total - read
	input, creation := 0, 0
	if allow {
		input = min(min(max(usage.InputTokens, b.inputMin), b.inputMax), nonRead)
		creation = nonRead - input
	} else {
		input = min(min(max(nonRead, b.inputMin), b.inputMax), nonRead)
		overflow := nonRead - input
		toRead := min(overflow, max(b.readCap-read, 0))
		input = nativeHitAdd(input, overflow-toRead)
	}
	minimum := max(h.MinCacheCreationTokens, 0)
	if creation > 0 && creation < minimum {
		if allow && max(nonRead-minimum, 0) >= b.inputMin {
			creation, input = minimum, nonRead-minimum
		} else if nonRead <= b.inputMax {
			input, creation = nonRead, 0
		}
	}
	if creation > b.creationCap {
		input = nativeHitAdd(input, creation-b.creationCap)
		creation = b.creationCap
	}
	usage.InputTokens, usage.CacheReadInputTokens, usage.CacheCreationInputTokens = input, max(total-input-creation, 0), creation
	return usage
}

func nativeLosslessHitSplit(usage ClaudeUsage, total int, target float64, b nativeHitBounds, in nativeHitShapingInput, floor float64) (ClaudeUsage, bool) {
	split := func(ratio float64) ClaudeUsage {
		return nativeSolveHitSplit(usage, total, ratio, b, in.policy, in.creationAllowed)
	}
	if !nativeHitMeetsFloor(split(0), in.pricing, floor) {
		return ClaudeUsage{}, false
	}
	lo, hi := 0.0, target
	for i := 0; i < 40; i++ {
		mid := (lo + hi) / 2
		if nativeHitMeetsFloor(split(mid), in.pricing, floor) {
			lo = mid
		} else {
			hi = mid
		}
	}
	shaped := split(math.Max(lo-in.policy.RatioJitter*cacheShapingUnit(in.seed^0x9f1d2b7c44e8a613), 0))
	if nativeHitMeetsFloor(shaped, in.pricing, floor) {
		return shaped, true
	}
	return split(lo), true
}

func nativeRaiseCostAtRatio(u ClaudeUsage, pricing *ModelPricing, floor, ratio float64, b nativeHitBounds, allowed, topUp bool) ClaudeUsage {
	ratio = math.Min(math.Max(ratio, 0), .99)
	for i := 0; i < 8; i++ {
		gap := floor - nativeHitCost(u, pricing)
		if gap <= 0 {
			break
		}
		creationRoom := 0
		if allowed && pricing.CacheCreationPricePerToken > 0 {
			creationRoom = max(b.creationCap-max(u.CacheCreationInputTokens, 0), 0)
		}
		unitCost, room := pricing.CacheCreationPricePerToken, creationRoom
		if creationRoom <= 0 {
			if !topUp {
				break
			}
			unitCost, room = pricing.InputPricePerToken, nativeHitMaxTokens
		}
		readRoom := max(b.readCap-max(u.CacheReadInputTokens, 0), 0)
		share := 0.0
		if readRoom > 0 {
			share = ratio / (1 - ratio)
		}
		cost := unitCost + share*pricing.CacheReadPricePerToken
		if cost <= 0 {
			break
		}
		n := min(nativeHitCeil(gap/cost), room)
		if share > 0 {
			n = min(n, int(math.Floor(float64(readRoom)/share)))
		}
		if n <= 0 {
			if share > 0 {
				u.CacheReadInputTokens = nativeHitAdd(max(u.CacheReadInputTokens, 0), readRoom)
				continue
			}
			break
		}
		read := min(nativeHitRounded(float64(n)*share), readRoom)
		if creationRoom > 0 {
			u.CacheCreationInputTokens = nativeHitAdd(max(u.CacheCreationInputTokens, 0), n)
		} else {
			u.InputTokens = nativeHitAdd(u.InputTokens, n)
		}
		u.CacheReadInputTokens = nativeHitAdd(max(u.CacheReadInputTokens, 0), read)
	}
	return u
}

func nativeRaiseHitCostToFloor(u *ClaudeUsage, pricing *ModelPricing, floor float64, h CacheHitShapingPolicy, b nativeHitBounds, allowed bool) {
	if nativeHitMeetsFloor(*u, pricing, floor) {
		return
	}
	if allowed && pricing.CacheCreationPricePerToken > 0 {
		gap := floor - nativeHitCost(*u, pricing)
		existing := max(u.CacheCreationInputTokens, 0)
		tokens := nativeHitCeil(gap / pricing.CacheCreationPricePerToken)
		minimum := max(h.MinCacheCreationTokens, 0)
		if existing+tokens < minimum {
			tokens = minimum - existing
		}
		add := min(tokens, max(b.creationCap-existing, 0))
		if existing+add >= minimum || existing > 0 {
			u.CacheCreationInputTokens = nativeHitAdd(existing, add)
		}
	}
	if h.CostFloorTopUpInput && !nativeHitMeetsFloor(*u, pricing, floor) && pricing.InputPricePerToken > 0 {
		u.InputTokens = nativeHitAdd(u.InputTokens, nativeHitCeil((floor-nativeHitCost(*u, pricing))/pricing.InputPricePerToken))
	}
}

func nativeNormalizeHitUsage(u ClaudeUsage) ClaudeUsage {
	u.InputTokens, u.CacheReadInputTokens, u.CacheCreationInputTokens = max(u.InputTokens, 0), max(u.CacheReadInputTokens, 0), max(u.CacheCreationInputTokens, 0)
	u.CacheCreation5mTokens, u.CacheCreation1hTokens = sourceCreationBreakdown(u.CacheCreation5mTokens, u.CacheCreation1hTokens, u.CacheCreationInputTokens)
	remainder := max(u.CacheCreationInputTokens-u.CacheCreation5mTokens-u.CacheCreation1hTokens, 0)
	if u.CacheCreation1hTokens > 0 && u.CacheCreation5mTokens == 0 {
		u.CacheCreation1hTokens = nativeHitAdd(u.CacheCreation1hTokens, remainder)
	} else {
		u.CacheCreation5mTokens = nativeHitAdd(u.CacheCreation5mTokens, remainder)
	}
	return u
}

func nativeHitCost(u ClaudeUsage, p *ModelPricing) float64 {
	hour := p.CacheCreation1hPrice
	if hour <= 0 {
		hour = p.InputPricePerToken * 2
	}
	assigned := min(max(u.CacheCreation1hTokens, 0), max(u.CacheCreationInputTokens, 0))
	return float64(max(u.InputTokens, 0))*p.InputPricePerToken + float64(max(u.OutputTokens, 0))*p.OutputPricePerToken + float64(max(u.CacheCreationInputTokens, 0)-assigned)*p.CacheCreationPricePerToken + float64(assigned)*hour + float64(max(u.CacheReadInputTokens, 0))*p.CacheReadPricePerToken
}

func nativeHitMeetsFloor(u ClaudeUsage, p *ModelPricing, floor float64) bool {
	return nativeHitCost(u, p) >= floor*(1-1e-9)
}

func nativeHitAdd(a, b int) int { return min(a+b, nativeHitMaxTokens) }
func nativeHitRounded(v float64) int {
	return int(math.Min(math.Max(math.Round(v), 0), nativeHitMaxTokens))
}
func nativeHitCeil(v float64) int {
	return int(math.Min(math.Max(math.Ceil(v), 0), nativeHitMaxTokens))
}
func nativeHitTotal(u ClaudeUsage) int {
	return nativeHitAdd(max(u.InputTokens, 0), nativeHitAdd(max(u.CacheReadInputTokens, 0), max(u.CacheCreationInputTokens, 0)))
}
