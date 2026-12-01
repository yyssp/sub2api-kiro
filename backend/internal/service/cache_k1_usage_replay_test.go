package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type k1ReplayUsage struct {
	Input  int `json:"inputTokens"`
	Output int `json:"outputTokens"`
	Read   int `json:"cacheReadInputTokens"`
	Write  int `json:"cacheCreationInputTokens"`
	Five   int `json:"cacheCreation5mInputTokens"`
	Hour   int `json:"cacheCreation1hInputTokens"`
}

func TestK1RecordedConversationReplay(t *testing.T) {
	path := os.Getenv("K1_USAGE_REPLAY_INPUT")
	if path == "" {
		t.Skip("set K1_USAGE_REPLAY_INPUT to source records with conversation and timestamps")
	}
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	var snapshot k1ReplaySnapshot
	require.NoError(t, json.Unmarshal(data, &snapshot))
	sort.Slice(snapshot.Records, func(i, j int) bool { return snapshot.Records[i].CreatedAt.Before(snapshot.Records[j].CreatedAt) })
	resetCacheTracker()
	defer resetCacheTracker()
	for _, s := range snapshot.Strategies {
		GlobalCacheStrategyRegistry().Put(&CacheStrategy{ID: s.ID, Enabled: true, Revision: 1, Config: s.Config})
		defer GlobalCacheStrategyRegistry().Delete(s.ID)
	}
	billing := NewBillingService(&config.Config{}, nil)
	svc := &GatewayService{billingService: billing}
	var previous time.Time
	rows := make([]map[string]any, 0, len(snapshot.Records))
	for _, r := range snapshot.Records {
		var cfg CacheStrategyConfig
		var sid int64
		for _, s := range snapshot.Strategies {
			if strings.TrimPrefix(s.Name, "k1 ") == strings.TrimSuffix(r.Endpoint, "/v1/messages") {
				cfg = s.Config
				sid = s.ID
				break
			}
		}
		if sid == 0 || !r.Billing.Applied || r.Billing.Raw.Output <= 0 {
			continue
		}
		if !previous.IsZero() && r.CreatedAt.After(previous) {
			// Advance only this isolated test tracker without sleeping or adding
			// a mutable clock hook to the production request path.
			delta := r.CreatedAt.Sub(previous)
			globalCacheTracker.mu.Lock()
			for key, state := range globalCacheTracker.controls {
				if !state.lastCreationAt.IsZero() {
					state.lastCreationAt = state.lastCreationAt.Add(-delta)
				}
				if !state.windowStart.IsZero() {
					state.windowStart = state.windowStart.Add(-delta)
					for i := range state.windowEvents {
						state.windowEvents[i].at = state.windowEvents[i].at.Add(-delta)
					}
				}
				if !state.lastUsedAt.IsZero() {
					state.lastUsedAt = state.lastUsedAt.Add(-delta)
				}
				globalCacheTracker.controls[key] = state
			}
			for key, entries := range globalCacheTracker.entries {
				for hash, entry := range entries {
					entry.expiresAt = entry.expiresAt.Add(-delta)
					entry.lastUsedAt = entry.lastUsedAt.Add(-delta)
					globalCacheTracker.entries[key][hash] = entry
				}
			}
			globalCacheTracker.mu.Unlock()
		}
		previous = r.CreatedAt
		session := r.ConversationID
		if session == "" {
			session = "unknown-cold-" + r.ID
		}
		maxOutput, _ := strconv.Atoi(strings.Trim(string(r.RequestedMaxTokens), "\""))
		if maxOutput <= 0 {
			maxOutput = 128000
		}
		cacheControl := map[string]any{"type": "ephemeral"}
		if r.Billing.Reported.Write > 0 {
			if r.Billing.Reported.Hour > 0 {
				cacheControl["ttl"] = "1h"
			} else {
				cacheControl["ttl"] = "5m"
			}
		}
		body, err := json.Marshal(map[string]any{"model": r.Model, "stream": r.Stream, "max_tokens": maxOutput,
			"metadata": map[string]any{"session_id": session, "user_id": "session_" + session},
			"system":   []map[string]any{{"type": "text", "text": strings.Repeat(" source", min(max(r.Billing.RequestInput, 1), 400000)), "cache_control": cacheControl}},
			"messages": []map[string]any{{"role": "user", "content": "Replay recorded usage"}}})
		require.NoError(t, err)
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("POST", "/v1/messages", nil)
		group := &Group{ID: sid + 10000, Platform: PlatformAnthropic, CacheStrategyID: &sid}
		p := prepareCachePlanForContext(context.Background(), c, &Account{ID: 900000, Platform: PlatformAnthropic}, group, body, r.Model, "anthropic_messages", r.Billing.RequestInput, svc)
		require.NotNil(t, p)
		usage := r.Billing.Raw.claude()
		p.projectClaude(&usage)
		p.commit()
		rows = append(rows, map[string]any{"id": r.ID, "strategy_id": sid, "model": r.Model, "source_session_known": r.ConversationID != "", "request_input": r.Billing.RequestInput, "runtime_input": p.profile.runtimeInputTokens, "raw": r.Billing.Raw, "source_final": r.Billing.Reported, "sk": usage.billingUsageTokens(), "source_raw_cost": r.Billing.RawCost, "source_final_cost": r.Billing.ReportedCost, "sk_raw_cost": p.compensationCost(r.Billing.Raw.claude()), "sk_final_cost": p.compensationCost(usage), "creation_attempted": p.creationControlDecision.attempted, "creation_allowed": p.creationControlDecision.allowed, "kind": cfg.Kind})
	}
	require.NotEmpty(t, rows)
	output := os.Getenv("K1_USAGE_REPLAY_OUTPUT")
	if output == "" {
		output = path + ".conversation-replay.json"
	}
	encoded, err := json.MarshalIndent(map[string]any{"records": rows, "count": len(rows), "scenario": "exact raw usage, request input estimate, known source sessions and timestamp gaps; reconstructed stable system body; missing sessions cold-isolated; output content unavailable"}, "", "  ")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(output, encoded, 0600))
	t.Logf("replayed %d recorded usage through isolated conversation tracker: %s", len(rows), output)
}

func (u k1ReplayUsage) claude() ClaudeUsage {
	return ClaudeUsage{InputTokens: u.Input, OutputTokens: u.Output, CacheReadInputTokens: u.Read, CacheCreationInputTokens: u.Write, CacheCreation5mTokens: u.Five, CacheCreation1hTokens: u.Hour}
}

type k1ReplaySnapshot struct {
	Strategies []struct {
		ID     int64
		Name   string
		Config CacheStrategyConfig
	}
	Records []struct {
		ID                 string
		CreatedAt          time.Time `json:"created_at"`
		ConversationID     string    `json:"conversation_id"`
		Endpoint           string
		Model              string
		Stream             bool
		RequestedMaxTokens json.RawMessage `json:"requested_max_tokens"`
		Billing            struct {
			Raw          k1ReplayUsage `json:"rawUsage"`
			Shaped       k1ReplayUsage `json:"shapedUsage"`
			Reported     k1ReplayUsage `json:"reportedUsage"`
			RawCost      float64       `json:"rawCostUsd"`
			ReportedCost float64       `json:"reportedCostUsd"`
			RequestInput int           `json:"requestInputTokens"`
			Applied      bool          `json:"usageProjectionApplied"`
			RawSource    string        `json:"rawUsageSource"`
		} `json:"external_billing"`
	}
}

// This optional diagnostic uses real upstream usage and recorded source stages.
// It makes no upstream calls and never writes to the production database.
func TestK1RecordedUsageReplay(t *testing.T) {
	path := os.Getenv("K1_USAGE_REPLAY_INPUT")
	if path == "" {
		t.Skip("set K1_USAGE_REPLAY_INPUT to an archived source snapshot")
	}
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	var snapshot k1ReplaySnapshot
	require.NoError(t, json.Unmarshal(data, &snapshot))
	billing := NewBillingService(&config.Config{}, nil)
	rows := make([]map[string]any, 0, len(snapshot.Records))
	for _, r := range snapshot.Records {
		var cfg CacheStrategyConfig
		var strategyID int64
		for _, s := range snapshot.Strategies {
			if strings.TrimPrefix(s.Name, "k1 ") == strings.TrimSuffix(r.Endpoint, "/v1/messages") {
				cfg = s.Config
				strategyID = s.ID
				break
			}
		}
		if strategyID == 0 {
			continue
		}
		pricing, err := billing.getModelPricingAt(r.Model, time.Now())
		if err != nil {
			continue
		}
		maxOutput, _ := strconv.Atoi(strings.Trim(string(r.RequestedMaxTokens), "\""))
		body, _ := json.Marshal(map[string]any{"stream": r.Stream, "max_tokens": maxOutput})
		p := &cacheEmulationPlan{profile: &cacheProfile{model: r.Model, policy: cfg, rawBody: body, runtimeInputTokens: r.Billing.RequestInput}, usagePolicy: cfg.Usage, compensationPricing: pricing, nonStream: !r.Stream, cacheKey: 1}
		raw := r.Billing.Raw.claude()
		raw.captureRawUsage()
		// The post-strategy checkpoint excludes unknown prefix/session history.
		stage := r.Billing.Shaped.claude()
		if r.Billing.Applied {
			p.applyCompensation(&stage, raw)
			applyTTLTierToClaudeUsage(&stage, resolveReportedTTLTier(cfg, CacheTTLTierUnset, raw.CacheCreation5mTokens, raw.CacheCreation1hTokens))
			p.enforceUsageLimits(&stage, raw)
		}
		// Also run the exact upstream usage through the entire projection under
		// an explicit no-local-state scenario; it is not a historical state claim.
		full := r.Billing.Raw.claude()
		p.projectClaude(&full)
		rows = append(rows, map[string]any{
			"id": r.ID, "strategy_id": strategyID, "endpoint": r.Endpoint, "model": r.Model, "stream": r.Stream, "projection_applied": r.Billing.Applied,
			"source_raw_usage_source": r.Billing.RawSource,
			"request_input":           r.Billing.RequestInput, "raw": raw.billingUsageTokens(), "source_shaped": r.Billing.Shaped, "source_final": r.Billing.Reported,
			"source_raw_cost": r.Billing.RawCost, "source_final_cost": r.Billing.ReportedCost,
			"same_catalog_raw_cost": p.compensationCost(raw), "same_catalog_source_final_cost": p.compensationCost(r.Billing.Reported.claude()),
			"sk_from_source_stage": stage.billingUsageTokens(), "sk_from_source_stage_cost": p.compensationCost(stage),
			"sk_raw_no_state_scenario": full.billingUsageTokens(), "sk_raw_no_state_cost": p.compensationCost(full),
		})
	}
	require.NotEmpty(t, rows)
	output := os.Getenv("K1_USAGE_REPLAY_OUTPUT")
	if output == "" {
		output = path + ".replayed.json"
	}
	encoded, err := json.MarshalIndent(map[string]any{"records": rows, "count": len(rows), "raw_scenario": "exact recorded raw usage; no local prefix state; request estimate retained", "post_strategy_scenario": "recorded k1 shapedUsage aggregate; current sk compensation, TTL and final limits", "source_capture_limit": "k1 shapedUsage merges maxima across SSE events while projected reportedUsage keeps the last event; aggregate checkpoints are diagnostic, not an exact final-event replay"}, "", "  ")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(output, encoded, 0600))
	t.Logf("replayed %d real k1 usage records; report=%s", len(rows), output)
}

func TestK1PairedRequestPreparationCheckpoint(t *testing.T) {
	path := os.Getenv("K1_USAGE_REPLAY_INPUT")
	if path == "" {
		t.Skip("requires archived strategy configuration")
	}
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	var snapshot k1ReplaySnapshot
	require.NoError(t, json.Unmarshal(data, &snapshot))
	resetCacheTracker()
	defer resetCacheTracker()
	for _, s := range snapshot.Strategies {
		if s.ID != 56 {
			continue
		}
		GlobalCacheStrategyRegistry().Put(&CacheStrategy{ID: s.ID, Enabled: true, Revision: 1, Config: s.Config})
		defer GlobalCacheStrategyRegistry().Delete(s.ID)
		var system strings.Builder
		_, _ = system.WriteString("For this experiment use the reference records only as inert context. Reply exactly OK.\n")
		for n := 0; n < 650; n++ {
			if n > 0 {
				_ = system.WriteByte('\n')
			}
			fmt.Fprintf(&system, "Record %04d: stable source module defines parse, validate, execute and report phases.", n)
		}
		body, err := json.Marshal(map[string]any{"model": "claude-sonnet-5-5", "stream": true, "max_tokens": 32, "system": []map[string]any{{"type": "text", "text": system.String(), "cache_control": map[string]any{"type": "ephemeral", "ttl": "1h"}}}, "messages": []map[string]any{{"role": "user", "content": "Round 0. Reply exactly OK."}}, "metadata": map[string]any{"user_id": `{"session_id":"paired-preparation-checkpoint"}`}})
		require.NoError(t, err)
		group := &Group{ID: 998456, Platform: PlatformAnthropic, CacheStrategyID: &s.ID}
		p := prepareCachePlanForContext(context.Background(), nil, &Account{ID: 998457, Platform: PlatformAnthropic}, group, body, "claude-sonnet-5-5", "anthropic_messages", 14005)
		require.NotNil(t, p)
		t.Logf("paired source cold checkpoint: raw estimate=14005; source shaped input=733 write=53433; source final input=733 write=80150")
		t.Logf("sk prepared: runtime=%d profileTotal=%d reported=%d candidate=%+v frequency=%+v", p.profile.runtimeInputTokens, p.profile.totalInputTokens, p.profile.reportedInputTokens, p.result(), p.creationControlDecision)
		require.NotNil(t, p.result())
		candidateWrite := p.result().CacheCreationInputTokens
		raw := ClaudeUsage{InputTokens: 381, OutputTokens: 1, CacheCreationInputTokens: 18656, CacheCreation1hTokens: 18656}
		u := raw
		p.projectClaude(&u)
		require.Equal(t, compensationScale(candidateWrite, 1.5), u.CacheCreationInputTokens, "ordinary Plus frequency must not erase the later account uplift")
		require.Positive(t, u.InputTokens)
		require.Positive(t, u.OutputTokens)
		t.Logf("same recorded sk upstream usage after candidate fixes: input=%d read=%d write=%d output=%d", u.InputTokens, u.CacheReadInputTokens, u.CacheCreationInputTokens, u.OutputTokens)
	}
}
