package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/semaphore"
	"golang.org/x/time/rate"
)

type moderationProviderError struct {
	Status     int
	RetryAfter time.Duration
	Detail     string
}

func (e *moderationProviderError) Error() string {
	return fmt.Sprintf("moderation api status %d", e.Status)
}

func moderationProviderDetail(err error) string {
	var unavailable *moderationChannelUnavailableError
	if errors.As(err, &unavailable) {
		return trimRunes(unavailable.Detail, 512)
	}
	var provider *moderationProviderError
	if errors.As(err, &provider) {
		return trimRunes(strings.Map(func(r rune) rune {
			if r == '\n' || r == '\r' || r == '\t' || r >= 0x20 {
				return r
			}
			return ' '
		}, provider.Detail), 512)
	}
	return ""
}

func moderationRetryAfter(value string, now time.Time) time.Duration {
	delay := time.Minute
	if seconds, err := strconv.ParseFloat(strings.TrimSpace(value), 64); err == nil && seconds >= 0 && seconds <= 300 {
		delay = time.Duration(seconds * float64(time.Second))
	} else if at, err := http.ParseTime(value); err == nil {
		delay = at.Sub(now)
	}
	return moderationCooldown(delay)
}

func moderationCooldown(delay time.Duration) time.Duration {
	if delay < time.Second {
		return time.Second
	}
	if delay > 5*time.Minute {
		return 5 * time.Minute
	}
	return delay
}

type moderationAdmissionError string

func (e moderationAdmissionError) Error() string { return string(e) }

// This request did not finish, but the model route and credential remain
// usable. A per-request deadline/queue outcome must not freeze the channel.
type moderationRequestError string

func (e moderationRequestError) Error() string { return string(e) }

func moderationRequestFailure(err error) bool {
	var request moderationRequestError
	return errors.As(err, &request) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled)
}

func moderationProviderStatus(err error) int {
	var provider *moderationProviderError
	if errors.As(err, &provider) {
		return provider.Status
	}
	return 0
}

func moderationFailureReason(err error) string {
	var request moderationRequestError
	if errors.As(err, &request) {
		return string(request)
	}
	var admission moderationAdmissionError
	if errors.As(err, &admission) {
		return string(admission)
	}
	var provider *moderationProviderError
	if errors.As(err, &provider) {
		switch provider.Status {
		case http.StatusTooManyRequests, 529:
			return "audit_provider_rate_limited"
		case http.StatusUnauthorized, http.StatusForbidden:
			return "audit_authentication_failed"
		case http.StatusBadRequest, http.StatusRequestEntityTooLarge:
			return "audit_request_rejected"
		}
	}
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "audit_timeout"
	case errors.Is(err, context.Canceled):
		return "audit_canceled"
	case errors.Is(err, errGuardrailInputUnsupported):
		return errGuardrailInputUnsupported.Error()
	case errors.Is(err, errGuardrailBadResponse):
		return errGuardrailBadResponse.Error()
	case errors.Is(err, errGuardrailTransport):
		return errGuardrailTransport.Error()
	}
	if errors.Is(err, errNoModerationAPIKey) {
		return "audit_keys_temporarily_unavailable"
	}
	if errors.Is(err, errNoModerationChannel) {
		return "no_available_audit_channel"
	}
	return "audit_evaluation_failed"
}

type moderationAdmissionState struct {
	rpm, concurrency int
	limiter          *rate.Limiter
	slots            *semaphore.Weighted
	pausedUntil      time.Time
}
type moderationAdmissionController struct {
	mu     sync.Mutex
	states map[string]*moderationAdmissionState
}

func moderationProviderIdentity(cfg *ContentModerationConfig) string {
	if cfg.Engine == ContentModerationEngineQwenGuard && cfg.Protection.SharedModelBudget != "" {
		return cfg.Engine + "\nshared:" + cfg.Protection.SharedModelBudget + "\n" + cfg.Model
	}
	// Keys can share an organization quota. Never assume rotating a key adds
	// provider capacity; neither business identity nor request text belongs here.
	return cfg.Engine + "\n" + strings.TrimRight(cfg.BaseURL, "/") + "\n" + cfg.Model
}

func (c *moderationAdmissionController) stateLocked(cfg *ContentModerationConfig) *moderationAdmissionState {
	if c.states == nil {
		c.states = make(map[string]*moderationAdmissionState)
	}
	key := moderationProviderIdentity(cfg)
	state := c.states[key]
	if state == nil {
		state = &moderationAdmissionState{rpm: -1, concurrency: -1}
		c.states[key] = state
	}
	if state.rpm != cfg.Protection.RequestsPerMinute {
		state.rpm = cfg.Protection.RequestsPerMinute
		state.limiter = nil
		if state.rpm > 0 {
			state.limiter = rate.NewLimiter(rate.Limit(state.rpm)/60, 1)
		}
	}
	if state.concurrency != cfg.Protection.MaxConcurrency {
		state.concurrency = cfg.Protection.MaxConcurrency
		state.slots = nil
		if state.concurrency > 0 {
			state.slots = semaphore.NewWeighted(int64(state.concurrency))
		}
	}
	return state
}

func moderationQueueWait(cfg *ContentModerationConfig) time.Duration {
	wait := time.Duration(cfg.Protection.QueueWaitMS) * time.Millisecond
	if wait <= 0 {
		wait = 250 * time.Millisecond
	}
	return wait
}

func moderationQueueError(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return moderationAdmissionError("audit_capacity_exceeded")
}

func (s *ContentModerationService) acquireModerationPermit(ctx context.Context, cfg *ContentModerationConfig) (func(), error) {
	noop := func() {}
	if !protectedModerationEnabled(cfg) {
		return noop, nil
	}
	c := &s.moderationAdmission
	c.mu.Lock()
	state := c.stateLocked(cfg)
	paused, slots, limiter := state.pausedUntil.After(time.Now()), state.slots, state.limiter
	c.mu.Unlock()
	if paused {
		return nil, moderationAdmissionError("audit_provider_cooldown")
	}
	queueCtx, cancel := context.WithTimeout(ctx, moderationQueueWait(cfg))
	defer cancel()
	release := noop
	if slots != nil {
		if err := slots.Acquire(queueCtx, 1); err != nil {
			return nil, moderationQueueError(ctx)
		}
		release = func() { slots.Release(1) }
	}
	if limiter != nil {
		if err := limiter.Wait(queueCtx); err != nil {
			release()
			// Wait can reject a reservation *before* the deadline fires.
			// Report an exhausted request deadline separately from queue saturation.
			if deadline, ok := ctx.Deadline(); ok && ctx.Err() == nil {
				if queueDeadline, _ := queueCtx.Deadline(); queueDeadline.Equal(deadline) {
					return nil, context.DeadlineExceeded
				}
			}
			return nil, moderationQueueError(ctx)
		}
	}
	c.mu.Lock()
	paused = state.pausedUntil.After(time.Now())
	c.mu.Unlock()
	if paused {
		release()
		return nil, moderationAdmissionError("audit_provider_cooldown")
	}
	if err := ctx.Err(); err != nil {
		release()
		return nil, err
	}
	return release, nil
}

func (s *ContentModerationService) pauseModerationProvider(cfg *ContentModerationConfig, err error) {
	delay := time.Minute
	var provider *moderationProviderError
	if errors.As(err, &provider) {
		delay = provider.RetryAfter
	}
	delay = moderationCooldown(delay)
	c := &s.moderationAdmission
	c.mu.Lock()
	defer c.mu.Unlock()
	state := c.stateLocked(cfg)
	if until := time.Now().Add(delay); until.After(state.pausedUntil) {
		state.pausedUntil = until
	}
}
