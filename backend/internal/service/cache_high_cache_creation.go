package service

import "time"

// External projection previews at the response frame, while successful completion
// re-evaluates the same computed candidate against the latest controller state.
func (p *cacheEmulationPlan) refreshHighCacheCreationPreview() {
	if p == nil || p.highCacheComputed == nil || p.profile == nil || p.guardOnly || p.skipProjection() || !p.usagePolicy.Enabled {
		return
	}
	usage := *p.highCacheComputed
	cfg := p.policyConfig()
	p.creationControlDecision = previewHighCacheCreationControlMode(p.controlKey(), cfg.CreationControl, &usage, p.nativeLocalHighCache && cfg.HitShaping.Enabled)
	if cfg.RatioMode == CacheRatioModeUniform {
		usage.CacheReadInputTokens = scaleCacheTokens(usage.CacheReadInputTokens, cfg.UsageRatio)
		usage.CacheCreationInputTokens = scaleCacheTokens(usage.CacheCreationInputTokens, cfg.UsageRatio)
		usage.CacheCreation5mInputTokens = scaleCacheTokens(usage.CacheCreation5mInputTokens, cfg.UsageRatio)
		usage.CacheCreation1hInputTokens = scaleCacheTokens(usage.CacheCreation1hInputTokens, cfg.UsageRatio)
	} else {
		usage.CacheReadInputTokens = scaleCacheTokens(usage.CacheReadInputTokens, cfg.ReadRatio)
		usage.CacheCreationInputTokens = scaleCacheTokens(usage.CacheCreationInputTokens, cfg.CreationRatio)
		usage.CacheCreation5mInputTokens, usage.CacheCreation1hInputTokens = scaleCacheCreationTTLTokens(
			usage.CacheCreation5mInputTokens, usage.CacheCreation1hInputTokens, usage.CacheCreationInputTokens, cfg.CreationRatio)
	}
	constrainReportedCacheUsage(&usage, p.highCacheComputedTotal, uncachedInputFloor(cfg), profileJitterSeed(p.profile))
	p.profile.reportedInputTokens = p.highCacheComputedTotal
	p.usage = &usage
}

// A failed upstream attempt never allocates controller state; source preview is read-only.
func previewHighCacheCreationControl(key uint64, control CacheCreationControl, usage *cacheEmulationUsage) cacheCreationControlDecision {
	return previewHighCacheCreationControlMode(key, control, usage, false)
}

func previewHighCacheCreationControlMode(key uint64, control CacheCreationControl, usage *cacheEmulationUsage, stable bool) cacheCreationControlDecision {
	now := time.Now()
	t := globalCacheTracker
	t.mu.Lock()
	state := t.controls[key]
	state.windowEvents = append([]cacheCreationWindowEvent(nil), state.windowEvents...)
	t.mu.Unlock()
	if creationControlIdleExpired(state, now, control.ExpireAfterIdleSeconds) {
		state = cacheControlState{}
	}
	state.windowSeconds = control.CreationBudgetWindowSeconds
	state.idleExpiryConfigured = true
	state.idleExpirySeconds = control.ExpireAfterIdleSeconds
	pruneCreationWindow(&state, now)
	return applyCacheCreationControlWithState(key, control, usage, state, now, stable)
}

func (p *cacheEmulationPlan) commitHighCacheCreation() {
	cfg := p.policyConfig()
	if !cfg.CreationControl.Enabled || !p.usagePolicy.Enabled || p.highCacheComputed == nil {
		return
	}
	t := globalCacheTracker
	now := time.Now()
	t.mu.Lock()
	defer t.mu.Unlock()
	state := t.creationWindowStateLocked(p.controlKey(), cfg.CreationControl, now)
	usage := *p.highCacheComputed
	decision := applyCacheCreationControlWithState(p.controlKey(), cfg.CreationControl, &usage, state, now, p.nativeLocalHighCache && cfg.HitShaping.Enabled)
	t.recordSuccessLocked(p.controlKey(), decision.attempted, decision.allowed, now)
	if p.nativeLocalHighCache && cfg.HitShaping.Enabled && decision.allowed > 0 {
		t.adjustFinalCreationLocked(p.controlKey(), decision.allowed, p.nativeFinalWrite)
	}
}

func (t *cacheTracker) adjustFinalCreationLocked(key uint64, controlled, final int) {
	if controlled <= 0 || final == controlled {
		return
	}
	state, ok := t.controls[key]
	if !ok || len(state.windowEvents) == 0 {
		return
	}
	state.windowEvents = append([]cacheCreationWindowEvent(nil), state.windowEvents...)
	delta := max(final, 0) - controlled
	last := len(state.windowEvents) - 1
	before := state.windowEvents[last].tokens
	state.windowEvents[last].tokens = max(before+delta, 0)
	state.windowTokens = max(state.windowTokens+state.windowEvents[last].tokens-before, 0)
	t.controls[key] = state
}

func (t *cacheTracker) recordSuccessLocked(cacheKey uint64, attemptedCreationTokens, allowedCreationTokens int, now time.Time) {
	if t.controls == nil {
		t.controls = make(map[uint64]cacheControlState)
	}
	state := t.controls[cacheKey]
	state.windowEvents = append([]cacheCreationWindowEvent(nil), state.windowEvents...)
	pruneCreationWindow(&state, now)
	state.lastUsedAt = now
	state.successfulRequests++
	attemptedCreationTokens = max(attemptedCreationTokens, 0)
	allowedCreationTokens = min(max(allowedCreationTokens, 0), attemptedCreationTokens)
	if allowedCreationTokens > 0 {
		state.lastCreationAt = now
		state.successfulSinceCreation = 0
		// Match kiro.rs: once a creation is allowed, previously pending
		// suppressed tokens are consumed; only this event's remainder stays
		// pending when the event cap/window trimmed it.
		state.pendingCreationTokens = 0
		if allowedCreationTokens < attemptedCreationTokens {
			state.pendingCreationTokens = attemptedCreationTokens - allowedCreationTokens
		}
	} else {
		state.successfulSinceCreation++
		state.pendingCreationTokens = saturatingAddInt(state.pendingCreationTokens, attemptedCreationTokens)
	}
	if state.windowStart.IsZero() {
		state.windowStart = now
	}
	if state.windowSeconds > 0 && allowedCreationTokens > 0 {
		appendCreationWindow(&state, now, allowedCreationTokens)
	}
	t.controls[cacheKey] = state
}

func (t *cacheTracker) creationWindowStateLocked(cacheKey uint64, control CacheCreationControl, now time.Time) cacheControlState {
	if t.controls == nil {
		t.controls = make(map[uint64]cacheControlState)
	}
	state := t.controls[cacheKey]
	if creationControlIdleExpired(state, now, control.ExpireAfterIdleSeconds) {
		state = cacheControlState{}
	}
	state.windowEvents = append([]cacheCreationWindowEvent(nil), state.windowEvents...)
	state.idleExpiryConfigured = true
	state.idleExpirySeconds = control.ExpireAfterIdleSeconds
	state.retention = time.Duration(control.ExpireAfterIdleSeconds) * time.Second
	state.windowSeconds = control.CreationBudgetWindowSeconds
	pruneCreationWindow(&state, now)
	t.controls[cacheKey] = state
	state.windowEvents = append([]cacheCreationWindowEvent(nil), state.windowEvents...)
	return state
}

func applyCacheCreationControlWithState(cacheKey uint64, control CacheCreationControl, usage *cacheEmulationUsage, state cacheControlState, now time.Time, stable bool) cacheCreationControlDecision {
	decision := cacheCreationControlDecision{enabled: control.Enabled}
	if usage == nil {
		return decision
	}
	decision.attempted = max(usage.CacheCreationInputTokens, 0)
	decision.allowed = decision.attempted
	if !control.Enabled || decision.attempted <= 0 {
		return decision
	}
	if control.MinSuccessfulRequestsBetween > 0 &&
		!state.lastCreationAt.IsZero() &&
		state.successfulSinceCreation < control.MinSuccessfulRequestsBetween {
		setCreationControlUsage(usage, 0)
		decision.allowed = 0
		return decision
	}
	if control.MinCreationIntervalSeconds > 0 &&
		!state.lastCreationAt.IsZero() &&
		now.Sub(state.lastCreationAt) < time.Duration(control.MinCreationIntervalSeconds)*time.Second {
		setCreationControlUsage(usage, 0)
		decision.allowed = 0
		return decision
	}
	// The minimum delta is a release threshold, not a per-event cap. A
	// suppressed event contributes to pendingCreationTokens and the next
	// eligible event may release its current creation once the accumulated
	// amount reaches the threshold, matching kiro.rs.
	if control.MinCreationDeltaTokens > 0 &&
		!state.lastCreationAt.IsZero() &&
		saturatingAddInt(state.pendingCreationTokens, decision.attempted) < control.MinCreationDeltaTokens {
		setCreationControlUsage(usage, 0)
		decision.allowed = 0
		return decision
	}
	if control.MaxCreationTokensPerEvent > 0 {
		cap := jitteredCreationLimit(
			control.MaxCreationTokensPerEvent,
			creationControlSeed(cacheKey, state, control, decision.attempted, 0x9b6d9f4321a40f17),
		)
		setCreationControlUsage(usage, min(usage.CacheCreationInputTokens, cap))
	}
	if control.CreationBudgetWindowSeconds > 0 && control.MaxCreationTokensPerWindow > 0 {
		remaining := max(control.MaxCreationTokensPerWindow-state.windowTokens, 0)
		seed := creationControlSeed(cacheKey, state, control, decision.attempted, 0xc2a45d138e9f62b7)
		if stable {
			remaining = min(remaining, max(jitteredCreationLimit(control.MaxCreationTokensPerWindow, seed)-state.windowTokens, 0))
		} else {
			remaining = jitteredCreationLimit(remaining, seed)
		}
		setCreationControlUsage(usage, min(usage.CacheCreationInputTokens, remaining))
	}
	if stable && usage.CacheCreationInputTokens < decision.attempted && usage.CacheCreationInputTokens < 1024 {
		setCreationControlUsage(usage, 0)
	}
	decision.allowed = max(usage.CacheCreationInputTokens, 0)
	return decision
}

func creationControlIdleExpired(state cacheControlState, now time.Time, seconds int) bool {
	return seconds > 0 && !state.lastUsedAt.IsZero() && now.Sub(state.lastUsedAt) >= time.Duration(seconds)*time.Second
}
