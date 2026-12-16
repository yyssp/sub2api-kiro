package service

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"time"
)

const (
	modelDiagnosisTTL         = 2 * time.Second
	modelDiagnosisTimeout     = 250 * time.Millisecond
	modelDiagnosisMaxEntries  = 256
	modelDiagnosisMaxInFlight = 2 // per gateway; diagnostics must not monopolize the shared DB pool
)

type modelDiagnosisKey struct {
	groupID                      int64
	hasGroup, simpleMode         bool
	platform, model, publicModel string
	thinking, hasThinking        bool
}

func newModelDiagnosisKey(ctx context.Context, groupID *int64, model, platform string, simple bool) modelDiagnosisKey {
	key := modelDiagnosisKey{model: model, platform: platform, simpleMode: simple}
	if groupID != nil {
		key.groupID, key.hasGroup = *groupID, true
	}
	// Match isModelSupportedByAccountWithContext, including its distinction
	// between an absent thinking preference and an explicit false.
	key.thinking, key.hasThinking = ThinkingEnabledFromContext(ctx)
	if source, _ := CompositeRouteSourceFromContext(ctx); source == CompositeRouteSourceAccount {
		key.publicModel, _ = RequestedPublicModelFromContext(ctx)
	}
	return key
}

func (k modelDiagnosisKey) queryGroup() *int64 {
	if !k.hasGroup {
		return nil
	}
	return &k.groupID
}

type modelDiagnosisEntry struct {
	result  ModelAvailabilityDiagnosis
	expires time.Time
}

type modelDiagnosisFlight struct {
	done   <-chan struct{}
	result ModelAvailabilityDiagnosis
}

// Only used after selection has failed. No account data or scheduling
// decisions are retained. The zero value is safe for concurrent callers.
type modelDiagnosisCache struct {
	mu       sync.Mutex
	entries  map[modelDiagnosisKey]modelDiagnosisEntry
	inFlight map[modelDiagnosisKey]*modelDiagnosisFlight
}

type modelDiagnosisLoader func(context.Context, modelDiagnosisKey) (ModelAvailabilityDiagnosis, error)

func (c *modelDiagnosisCache) lookup(ctx context.Context, key modelDiagnosisKey, load modelDiagnosisLoader) ModelAvailabilityDiagnosis {
	fallback := ModelAvailabilityDiagnosis{HasAccountsInPool: true, HasModelSupport: true}
	if ctx == nil || ctx.Err() != nil {
		return fallback
	}
	c.mu.Lock()
	if entry, ok := c.entries[key]; ok {
		if time.Now().Before(entry.expires) {
			c.mu.Unlock()
			return entry.result
		}
		delete(c.entries, key)
	}
	flight := c.inFlight[key]
	if flight == nil {
		// Admit distinct keys before spawning any work. Duplicate callers
		// share a single deadline and signal, even at capacity.
		if len(c.inFlight) >= modelDiagnosisMaxInFlight {
			c.mu.Unlock()
			return fallback
		}
		if c.inFlight == nil {
			c.inFlight = make(map[modelDiagnosisKey]*modelDiagnosisFlight)
		}
		queryCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), modelDiagnosisTimeout)
		flight = &modelDiagnosisFlight{done: queryCtx.Done(), result: fallback}
		c.inFlight[key] = flight
		go c.run(queryCtx, cancel, key, flight, load)
	}
	c.mu.Unlock()

	select {
	case <-ctx.Done():
		return fallback
	case <-flight.done:
		// The deadline can fire while a slow driver is still returning. Read
		// the default 503 in that case, keeping the slot until the query exits.
		c.mu.Lock()
		defer c.mu.Unlock()
		return flight.result
	}
}

func (c *modelDiagnosisCache) run(ctx context.Context, cancel context.CancelFunc, key modelDiagnosisKey, flight *modelDiagnosisFlight, load modelDiagnosisLoader) {
	defer cancel()
	defer func() {
		c.mu.Lock()
		delete(c.inFlight, key)
		c.mu.Unlock()
		if recovered := recover(); recovered != nil {
			slog.Error("model availability diagnosis panicked", "panic", recovered)
		}
	}()
	result, err := load(ctx, key)
	if err != nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if ctx.Err() != nil {
		return
	}
	flight.result = result
	// A stale 404 can hide a newly added mapping. Only reuse 503-path
	// diagnoses across requests, and never cache a database error.
	if result.HasAccountsInPool && !result.HasModelSupport {
		return
	}
	if len(key.platform)+len(key.model)+len(key.publicModel) > 2048 {
		return
	}
	if c.entries == nil {
		c.entries = make(map[modelDiagnosisKey]modelDiagnosisEntry)
	}
	if len(c.entries) >= modelDiagnosisMaxEntries {
		var oldest modelDiagnosisKey
		var earliest time.Time
		for candidate, entry := range c.entries {
			if earliest.IsZero() || entry.expires.Before(earliest) {
				oldest, earliest = candidate, entry.expires
			}
		}
		delete(c.entries, oldest)
	}
	// A model may be a small substring of a large request body.
	key.model, key.publicModel, key.platform = strings.Clone(key.model), strings.Clone(key.publicModel), strings.Clone(key.platform)
	c.entries[key] = modelDiagnosisEntry{result: result, expires: time.Now().Add(modelDiagnosisTTL)}
}
