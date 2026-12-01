//go:build unit

package service

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type k1CaptureRecord struct {
	ID              string          `json:"id"`
	StartedAt       time.Time       `json:"ts"`
	CompletedAt     time.Time       `json:"completed_at"`
	Endpoint        string          `json:"endpoint"`
	Model           string          `json:"model"`
	RouteKind       string          `json:"route_kind"`
	UsageSource     string          `json:"usage_source"`
	ExternalPoolID  int64           `json:"external_pool_id"`
	Body            json.RawMessage `json:"body"`
	LocalRaw        *k1ReplayUsage  `json:"local_raw"`
	ExternalBilling *struct {
		Raw          k1ReplayUsage `json:"rawUsage"`
		RequestInput int           `json:"requestInputTokens"`
		PricingModel string        `json:"pricingModel"`
	} `json:"external_billing"`
}

// shiftCacheTrackerBack moves every recorded instant back by delta so the
// tracker observes recorded request gaps without sleeping or adding a clock
// hook to the production path.
func shiftCacheTrackerBack(delta time.Duration) {
	if delta <= 0 {
		return
	}
	globalCacheTracker.mu.Lock()
	defer globalCacheTracker.mu.Unlock()
	back := func(t time.Time) time.Time {
		if t.IsZero() {
			return t
		}
		return t.Add(-delta)
	}
	for key, state := range globalCacheTracker.controls {
		state.lastCreationAt = back(state.lastCreationAt)
		state.windowStart = back(state.windowStart)
		state.lastUsedAt = back(state.lastUsedAt)
		for i := range state.windowEvents {
			state.windowEvents[i].at = back(state.windowEvents[i].at)
		}
		globalCacheTracker.controls[key] = state
	}
	for key, entries := range globalCacheTracker.entries {
		for hash, entry := range entries {
			entry.expiresAt = back(entry.expiresAt)
			entry.lastUsedAt = back(entry.lastUsedAt)
			globalCacheTracker.entries[key][hash] = entry
		}
	}
}

// TestK1CaptureReplay replays k1's captured client bodies on the recorded
// timeline: plans are prepared at request start and committed at completion,
// in global order, so concurrent turns see the same state k1 saw. Requests k1
// served from its own prompt cache also commit, because they advanced the same
// conversation state there. Only external-pool records are reported.
// Diagnostic only: no upstream calls, no database writes.
func TestK1CaptureReplay(t *testing.T) {
	input, strategiesPath := os.Getenv("K1_CAPTURE_REPLAY_INPUT"), os.Getenv("K1_CAPTURE_REPLAY_STRATEGIES")
	if input == "" || strategiesPath == "" {
		t.Skip("set K1_CAPTURE_REPLAY_INPUT and K1_CAPTURE_REPLAY_STRATEGIES")
	}
	useSourceEstimate := os.Getenv("K1_CAPTURE_REPLAY_SOURCE_ESTIMATE") == "1"
	data, err := os.ReadFile(strategiesPath)
	require.NoError(t, err)
	var snapshot struct {
		Strategies []struct {
			ID     int64               `json:"id"`
			Name   string              `json:"name"`
			Config CacheStrategyConfig `json:"config"`
		} `json:"strategies"`
	}
	require.NoError(t, json.Unmarshal(data, &snapshot))
	resetCacheTracker()
	defer resetCacheTracker()
	routes := map[string]int64{}
	for _, s := range snapshot.Strategies {
		GlobalCacheStrategyRegistry().Put(&CacheStrategy{ID: s.ID, Enabled: true, Revision: 1, Config: s.Config})
		defer GlobalCacheStrategyRegistry().Delete(s.ID)
		routes[strings.TrimPrefix(s.Name, "k1 ")] = s.ID
	}

	file, err := os.Open(input)
	require.NoError(t, err)
	defer file.Close()
	var records []k1CaptureRecord
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 1<<20), 64<<20)
	for scanner.Scan() {
		var r k1CaptureRecord
		require.NoError(t, json.Unmarshal(scanner.Bytes(), &r))
		external := r.RouteKind == "external_pool" && r.ExternalBilling != nil
		local := r.RouteKind == "local_credential" && r.UsageSource == "local_prompt_cache" && r.LocalRaw != nil
		if external || local {
			records = append(records, r)
		}
	}
	require.NoError(t, scanner.Err())

	type event struct {
		at     time.Time
		finish bool
		index  int
	}
	events := make([]event, 0, 2*len(records))
	for i, r := range records {
		events = append(events, event{at: r.StartedAt, index: i}, event{at: r.CompletedAt, finish: true, index: i})
	}
	sort.SliceStable(events, func(i, j int) bool {
		if !events[i].at.Equal(events[j].at) {
			return events[i].at.Before(events[j].at)
		}
		return !events[i].finish && events[j].finish
	})

	svc := &GatewayService{billingService: NewBillingService(&config.Config{}, nil)}
	plans := map[int]*cacheEmulationPlan{}
	estimates := map[int]int{}
	var previous time.Time
	rows := make([]map[string]any, 0)
	for _, e := range events {
		if !previous.IsZero() {
			shiftCacheTrackerBack(e.at.Sub(previous))
		}
		previous = e.at
		r := records[e.index]
		sid, ok := routes[strings.TrimSuffix(r.Endpoint, "/v1/messages")]
		if !ok {
			continue
		}
		external := r.RouteKind == "external_pool"
		model := r.Model
		if external && r.ExternalBilling.PricingModel != "" {
			model = r.ExternalBilling.PricingModel
		}
		if !e.finish {
			estimate := estimateKiroInputTokensK1(r.Body)
			if useSourceEstimate && external && r.ExternalBilling.RequestInput > 0 {
				estimate = r.ExternalBilling.RequestInput
			}
			estimates[e.index] = estimate
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest("POST", r.Endpoint, nil)
			group := &Group{ID: sid + 10000, Platform: PlatformAnthropic, CacheStrategyID: &sid}
			account := &Account{ID: 900000 + r.ExternalPoolID, Platform: PlatformAnthropic, Type: AccountTypeAPIKey}
			plans[e.index] = prepareCachePlanForContext(context.Background(), c, account, group, r.Body, model, "anthropic_messages", estimate, svc)
			continue
		}
		p := plans[e.index]
		delete(plans, e.index)
		raw := r.LocalRaw
		if external {
			raw = &r.ExternalBilling.Raw
		}
		usage := raw.claude()
		stages := map[string]any{}
		if p != nil {
			if sim := p.result(); sim != nil {
				stages["simulated"] = map[string]int{"input": sim.InputTokens, "read": sim.CacheReadInputTokens, "write": sim.CacheCreationInputTokens}
			}
			if p.profile != nil {
				stages["reported_total"] = p.profile.reportedInputTokens
				stages["runtime_input"] = p.profile.runtimeInputTokens
			}
			stages["creation_attempted"], stages["creation_allowed"] = p.creationControlDecision.attempted, p.creationControlDecision.allowed
			p.projectClaude(&usage)
			p.commit()
		}
		if external {
			rows = append(rows, map[string]any{"id": r.ID, "strategy_id": sid, "model": model, "planned": p != nil,
				"request_input": estimates[e.index], "source_request_input": r.ExternalBilling.RequestInput, "stages": stages,
				"reported": map[string]int{"input": usage.InputTokens, "output": usage.OutputTokens, "read": usage.CacheReadInputTokens,
					"write": usage.CacheCreationInputTokens, "five": usage.CacheCreation5mTokens, "hour": usage.CacheCreation1hTokens}})
		}
	}
	require.NotEmpty(t, rows)
	output := os.Getenv("K1_CAPTURE_REPLAY_OUTPUT")
	if output == "" {
		output = input + ".sk-replay.json"
	}
	encoded, err := json.Marshal(rows)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(output, encoded, 0o600))
	t.Logf("replayed %d captured external records: %s", len(rows), output)
}
