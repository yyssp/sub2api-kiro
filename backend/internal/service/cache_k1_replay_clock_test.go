//go:build unit

package service

import (
	"testing"
	"time"
)

func setK1ReplayClockAuditTracker(t *testing.T, base time.Time) {
	t.Helper()
	previous := globalCacheTracker
	t.Cleanup(func() { globalCacheTracker = previous })
	globalCacheTracker = &cacheTracker{
		controls: map[uint64]cacheControlState{1: {
			lastCreationAt: base, windowStart: base.Add(-time.Second), lastUsedAt: base.Add(time.Second),
			windowTokens: 123, windowSeconds: 300, pendingCreationTokens: 17,
			windowEvents: []cacheCreationWindowEvent{{at: base.Add(-2 * time.Second), tokens: 123}, {tokens: 0}},
		}, 2: {}},
		entries: map[uint64]map[[32]byte]cacheEntry{1: {
			{1}: {tokens: 123, ttl: time.Hour, expiresAt: base.Add(time.Hour), lastUsedAt: base, expireAfterIdleSec: 300},
			{2}: {},
		}},
	}
}

func TestK1ReplayClockShiftCoversAllTimestampsAndPreservesZero(t *testing.T) {
	base := time.Unix(1700000000, 0).UTC()
	for _, delta := range []time.Duration{7 * time.Second, -25 * time.Millisecond, 0} {
		t.Run(delta.String(), func(t *testing.T) {
			setK1ReplayClockAuditTracker(t, base)
			shiftCacheTrackerBack(delta)
			state := globalCacheTracker.controls[1]
			entry := globalCacheTracker.entries[1][[32]byte{1}]
			for _, pair := range []struct {
				name        string
				got, before time.Time
			}{
				{"lastCreationAt", state.lastCreationAt, base},
				{"windowStart", state.windowStart, base.Add(-time.Second)},
				{"controlLastUsedAt", state.lastUsedAt, base.Add(time.Second)},
				{"windowEvent", state.windowEvents[0].at, base.Add(-2 * time.Second)},
				{"expiresAt", entry.expiresAt, base.Add(time.Hour)},
				{"entryLastUsedAt", entry.lastUsedAt, base},
			} {
				if want := pair.before.Add(-delta); !pair.got.Equal(want) {
					t.Fatalf("%s: got %v want %v", pair.name, pair.got, want)
				}
			}
			zeroState := globalCacheTracker.controls[2]
			zeroEntry := globalCacheTracker.entries[1][[32]byte{2}]
			for _, stamp := range []time.Time{zeroState.lastCreationAt, zeroState.windowStart, zeroState.lastUsedAt, zeroEntry.expiresAt, zeroEntry.lastUsedAt, state.windowEvents[1].at} {
				if !stamp.IsZero() {
					t.Fatalf("zero timestamp changed to %v", stamp)
				}
			}
			if state.windowTokens != 123 || state.windowEvents[0].tokens != 123 || state.pendingCreationTokens != 17 || entry.tokens != 123 || entry.ttl != time.Hour || entry.expireAfterIdleSec != 300 {
				t.Fatal("clock shift changed non-clock state")
			}
		})
	}
}

func TestK1ReplayClockCompensationDoesNotAccumulateWallTime(t *testing.T) {
	base := time.Unix(1700000000, 0).UTC()
	setK1ReplayClockAuditTracker(t, base)
	wall, historical := base, time.Duration(0)
	for _, step := range []struct{ recordedGap, wallElapsed time.Duration }{
		{0, 11 * time.Second},
		{5 * time.Second, 3 * time.Millisecond},
		{time.Minute, 130 * time.Second},
		{0, 20 * time.Second},
	} {
		wall = wall.Add(step.wallElapsed)
		historical += step.recordedGap
		shiftCacheTrackerBack(step.recordedGap - step.wallElapsed)
		state := globalCacheTracker.controls[1]
		entry := globalCacheTracker.entries[1][[32]byte{1}]
		if got := wall.Sub(state.lastCreationAt); got != historical {
			t.Fatalf("creation age got %s want %s", got, historical)
		}
		if got := wall.Sub(entry.lastUsedAt); got != historical {
			t.Fatalf("entry age got %s want %s", got, historical)
		}
		if got := entry.expiresAt.Sub(wall); got != time.Hour-historical {
			t.Fatalf("TTL remainder got %s want %s", got, time.Hour-historical)
		}
	}
}

func TestK1ReplayClockRetainsOnlyEventLocalLatencyDifference(t *testing.T) {
	base := time.Unix(1700000000, 0).UTC()
	for _, readDelay := range []time.Duration{3 * time.Millisecond, 13 * time.Millisecond} {
		t.Run(readDelay.String(), func(t *testing.T) {
			setK1ReplayClockAuditTracker(t, base)
			writeDelay, historicalGap, wallElapsed := 8*time.Millisecond, 10*time.Second, 130*time.Second
			entry := globalCacheTracker.entries[1][[32]byte{1}]
			entry.lastUsedAt = base.Add(writeDelay)
			entry.expiresAt = base.Add(writeDelay + historicalGap)
			globalCacheTracker.entries[1][[32]byte{1}] = entry
			shiftCacheTrackerBack(historicalGap - wallElapsed)
			entry = globalCacheTracker.entries[1][[32]byte{1}]
			readAt := base.Add(wallElapsed + readDelay)
			if got, want := readAt.Sub(entry.lastUsedAt), historicalGap+readDelay-writeDelay; got != want {
				t.Fatalf("age got %s want %s", got, want)
			}
			if got, want := entry.expiresAt.Sub(readAt), writeDelay-readDelay; got != want {
				t.Fatalf("boundary remainder got %s want %s", got, want)
			}
			if entry.expiresAt.After(readAt) != (readDelay < writeDelay) {
				t.Fatal("event-local delay boundary mismatch")
			}
		})
	}
}
