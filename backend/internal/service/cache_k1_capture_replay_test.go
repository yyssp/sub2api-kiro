//go:build unit

package service

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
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
	Status          string          `json:"status"`
	CredentialID    int64           `json:"credential_id"`
	RequestInput    int             `json:"request_input_tokens"`
	PricingModel    string          `json:"pricing_model"`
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
	if delta == 0 {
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
// conversation state there. INCLUDE_LOCAL also reports native local records;
// their response input is deliberately kept separate from the request estimate.
// Diagnostic only: no upstream calls, no database writes.
func TestK1CaptureReplay(t *testing.T) {
	input, strategiesPath := os.Getenv("K1_CAPTURE_REPLAY_INPUT"), os.Getenv("K1_CAPTURE_REPLAY_STRATEGIES")
	if input == "" || strategiesPath == "" {
		t.Skip("set K1_CAPTURE_REPLAY_INPUT and K1_CAPTURE_REPLAY_STRATEGIES")
	}
	useSourceEstimate := os.Getenv("K1_CAPTURE_REPLAY_SOURCE_ESTIMATE") == "1"
	includeLocal := os.Getenv("K1_CAPTURE_REPLAY_INCLUDE_LOCAL") == "1"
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
	externalRoutes := routes
	if path := os.Getenv("K1_CAPTURE_REPLAY_EXTERNAL_STRATEGIES"); path != "" {
		data, err = os.ReadFile(path)
		require.NoError(t, err)
		snapshot.Strategies = nil
		require.NoError(t, json.Unmarshal(data, &snapshot))
		externalRoutes = map[string]int64{}
		for _, s := range snapshot.Strategies {
			sid := s.ID + 2000000
			GlobalCacheStrategyRegistry().Put(&CacheStrategy{ID: sid, Enabled: true, Revision: 1, Config: s.Config})
			defer GlobalCacheStrategyRegistry().Delete(sid)
			externalRoutes[strings.TrimPrefix(s.Name, "k1 ")] = sid
		}
	}

	file, err := os.Open(input)
	require.NoError(t, err)
	defer func() { _ = file.Close() }()
	var records []k1CaptureRecord
	var offsets []int64
	var offset int64
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 1<<20), 64<<20)
	for scanner.Scan() {
		lineOffset := offset
		offset += int64(len(scanner.Bytes()) + 1)
		var r k1CaptureRecord
		require.NoError(t, json.Unmarshal(scanner.Bytes(), &r))
		external := r.RouteKind == "external_pool" && r.ExternalBilling != nil
		local := r.RouteKind == "local_credential" && (includeLocal || r.UsageSource == "local_prompt_cache") && r.LocalRaw != nil
		if (external || local) && len(r.Body) > 0 && string(r.Body) != "null" && (r.Status == "" || r.Status == "success") {
			r.Body = nil
			records = append(records, r)
			offsets = append(offsets, lineOffset)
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
	prices := map[string]*ModelPricing{}
	if path := os.Getenv("K1_CAPTURE_REPLAY_PRICING"); path != "" {
		data, err = os.ReadFile(path)
		require.NoError(t, err)
		var catalog []struct {
			Model  string  `json:"model"`
			Input  float64 `json:"input_cost_per_token"`
			Output float64 `json:"output_cost_per_token"`
			Read   float64 `json:"cache_read_input_token_cost"`
			Write  float64 `json:"cache_creation_input_token_cost"`
			Hour   float64 `json:"cache_creation_1h_input_token_cost"`
		}
		require.NoError(t, json.Unmarshal(data, &catalog))
		for _, price := range catalog {
			prices[price.Model] = &ModelPricing{InputPricePerToken: price.Input, OutputPricePerToken: price.Output, CacheReadPricePerToken: price.Read, CacheCreationPricePerToken: price.Write, CacheCreation5mPrice: price.Write, CacheCreation1hPrice: price.Hour, SupportsCacheBreakdown: true}
		}
	}
	plans := map[int]*cacheEmulationPlan{}
	estimates := map[int]int{}
	var previous time.Time
	var previousWall time.Time
	rows := make([]map[string]any, 0)
	unmapped := map[string]int{}
	for _, e := range events {
		now := time.Now()
		if !previous.IsZero() {
			shiftCacheTrackerBack(e.at.Sub(previous) - now.Sub(previousWall))
		}
		previous = e.at
		previousWall = now
		r := records[e.index]
		if !e.finish {
			_, err = file.Seek(offsets[e.index], io.SeekStart)
			require.NoError(t, err)
			reader := bufio.NewReader(file)
			line, err := reader.ReadBytes('\n')
			require.NoError(t, err)
			require.NoError(t, json.Unmarshal(line, &r))
		}
		external := r.RouteKind == "external_pool"
		routeMap := routes
		if external {
			routeMap = externalRoutes
		}
		sid, ok := routeMap[strings.TrimSuffix(r.Endpoint, "/v1/messages")]
		if !ok {
			if !e.finish {
				unmapped[r.Endpoint]++
			}
			continue
		}
		model := r.Model
		if r.PricingModel != "" {
			model = r.PricingModel
		}
		if external && r.ExternalBilling.PricingModel != "" {
			model = r.ExternalBilling.PricingModel
		}
		if !e.finish {
			estimate := estimateKiroInputTokensK1(r.Body)
			if useSourceEstimate && external && r.ExternalBilling.RequestInput > 0 {
				estimate = r.ExternalBilling.RequestInput
			}
			if useSourceEstimate && !external && r.RequestInput > 0 {
				estimate = r.RequestInput
			}
			estimates[e.index] = estimate
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest("POST", r.Endpoint, nil)
			group := &Group{ID: sid + 10000, Platform: PlatformAnthropic, CacheStrategyID: &sid}
			accountID := 1900000 + r.CredentialID
			platform := PlatformKiro
			if external {
				accountID = 900000 + r.ExternalPoolID
				platform = PlatformAnthropic
			}
			account := &Account{ID: accountID, Platform: platform, Type: AccountTypeAPIKey}
			plans[e.index] = prepareCachePlanForContext(context.Background(), c, account, group, r.Body, model, "anthropic_messages", estimate, svc)
			if p := plans[e.index]; p != nil && prices[model] != nil {
				p.pricing, p.compensationPricing = prices[model], prices[model]
			}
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
			if p.result() != nil {
				sim := p.result()
				stages["response_simulated"] = map[string]int{"input": sim.InputTokens, "read": sim.CacheReadInputTokens, "write": sim.CacheCreationInputTokens}
			}
			if p.profile != nil {
				stages["response_reported_total"] = p.profile.reportedInputTokens
				stages["native_split_total"] = p.profile.nativeSplitTotal()
				stages["native_split_ratio"] = p.nativeSplitRatio
				stages["native_raw_input"] = p.nativeLocalRawInput
			}
			stages["creation_attempted"], stages["creation_allowed"] = p.creationControlDecision.attempted, p.creationControlDecision.allowed
			p.commit()
		}
		if external || includeLocal {
			sourceInput := r.RequestInput
			if external {
				sourceInput = r.ExternalBilling.RequestInput
			}
			rows = append(rows, map[string]any{"id": r.ID, "endpoint": r.Endpoint, "route_kind": r.RouteKind, "usage_source": r.UsageSource, "strategy_id": sid, "model": model, "planned": p != nil,
				"request_input": estimates[e.index], "source_request_input": sourceInput, "response_input": raw.Input, "stages": stages,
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
	require.Empty(t, unmapped, "every captured successful route must have an explicit strategy mapping")
	t.Logf("replayed %d captured records (include local=%t): %s", len(rows), includeLocal, output)
}
