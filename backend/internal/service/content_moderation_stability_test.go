package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestModerationStabilityDefaultsAndExplicitFailurePolicy(t *testing.T) {
	cfg, err := parseContentModerationConfig(`{"enabled":true,"protection":{"enabled":true}}`)
	require.NoError(t, err)
	require.Equal(t, "allow", cfg.Protection.FailurePolicy)
	require.Equal(t, "current_user", cfg.Protection.InputScope)
	require.True(t, protectionFailure(cfg, "moderation_unavailable").Allowed)
	cfg.Protection.FailurePolicy = "block"
	require.True(t, protectionFailure(cfg, "moderation_unavailable").Blocked)
}

func TestModerationStabilityRateLimitDoesNotFreezeOtherKeys(t *testing.T) {
	cfg := protectedTestConfig()
	cfg.APIKeys = []string{"audit-a", "audit-b", "audit-c"}
	cfg.RetryCount = 2
	cfg.Protection.FailurePolicy = "allow"
	var calls atomic.Int32
	svc, repo := protectionTestService(t, cfg, func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Header().Set("Retry-After", "1")
		w.WriteHeader(http.StatusTooManyRequests)
	})
	for i := 0; i < 20; i++ {
		d, err := svc.Check(context.Background(), protectedTestInput("benign request "+strings.Repeat("a", i)))
		require.NoError(t, err)
		require.True(t, d.Allowed)
		require.False(t, d.Flagged)
	}
	require.Equal(t, int32(1), calls.Load(), "provider quota must not trigger calls on every key")
	status, err := svc.GetStatus(context.Background())
	require.NoError(t, err)
	require.Equal(t, int64(2), status.PreBlockAPIKeyAvailableCount)
	logs := requireContentModerationLogCount(t, repo, 20)
	for _, log := range logs {
		require.Equal(t, "allowed", log.EngineMeta.FailureDisposition)
		require.False(t, log.Flagged)
	}
	require.Equal(t, "audit_provider_rate_limited", logs[0].Error)
	require.Equal(t, "audit_provider_cooldown", logs[1].Error)
	require.Empty(t, svc.protectionCache.entries)
	// Admission recovers after the provider's stated window.
	svc.moderationAdmission.mu.Lock()
	for _, state := range svc.moderationAdmission.states {
		state.pausedUntil = time.Now().Add(-time.Second)
	}
	svc.moderationAdmission.mu.Unlock()
	_, err = svc.Check(context.Background(), protectedTestInput("request after cooldown"))
	require.NoError(t, err)
	require.Equal(t, int32(2), calls.Load())
}

func TestModerationStabilityRateAndConcurrencyAdmissionAreBounded(t *testing.T) {
	cfg := protectedTestConfig()
	cfg.Protection.MaxConcurrency = 1
	cfg.Protection.QueueWaitMS = 10
	svc := &ContentModerationService{}
	release, err := svc.acquireModerationPermit(context.Background(), cfg)
	require.NoError(t, err)
	var rejected atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := svc.acquireModerationPermit(context.Background(), cfg)
			if err != nil {
				rejected.Add(1)
			}
		}()
	}
	wg.Wait()
	require.Equal(t, int32(8), rejected.Load())
	release()
	release, err = svc.acquireModerationPermit(context.Background(), cfg)
	require.NoError(t, err)
	release()
	cfg.Protection.RequestsPerMinute = 60
	release, err = svc.acquireModerationPermit(context.Background(), cfg)
	require.NoError(t, err)
	release()
	_, err = svc.acquireModerationPermit(context.Background(), cfg)
	require.Equal(t, "audit_capacity_exceeded", moderationFailureReason(err))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = svc.acquireModerationPermit(ctx, cfg)
	require.Error(t, err)
}

func TestModerationStabilityMultipleImagesAreAllInspected(t *testing.T) {
	cfg := protectedTestConfig()
	var seen []string
	svc, _ := protectionTestService(t, cfg, func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			Input []moderationAPIInputPart `json:"input"`
		}
		require.NoError(t, json.NewDecoder(r.Body).Decode(&payload))
		for _, part := range payload.Input {
			if part.ImageURL != nil {
				seen = append(seen, part.ImageURL.URL)
			}
		}
		writeProtectionScores(w, false)
	})
	input := protectedTestInput("")
	input.Body = []byte(`{"messages":[{"role":"user","content":[{"type":"text","text":"Check these screenshots."},{"type":"image","source":{"type":"url","url":"https://example.test/one.png"}},{"type":"image","source":{"type":"url","url":"https://example.test/two.png"}}]}]}`)
	d, err := svc.Check(context.Background(), input)
	require.NoError(t, err)
	require.True(t, d.Allowed)
	require.Equal(t, []string{"https://example.test/one.png", "https://example.test/two.png"}, seen)
}

func TestModerationStabilityIncompleteInputStillRunsLocalRules(t *testing.T) {
	cfg := protectedTestConfig()
	cfg.Protection.FailurePolicy = "allow"
	cfg.Protection.MaxInputRunes = 512
	cfg.BlockedKeywords = []string{"LOCAL_BLOCK_CANARY"}
	cfg.KeywordBlockingMode = ContentModerationKeywordModeKeywordAndAPI
	var calls atomic.Int32
	svc, _ := protectionTestService(t, cfg, func(w http.ResponseWriter, _ *http.Request) { calls.Add(1); writeProtectionScores(w, false) })
	d, err := svc.Check(context.Background(), protectedTestInput("LOCAL_BLOCK_CANARY "+strings.Repeat("normal text ", 200)))
	require.NoError(t, err)
	require.True(t, d.Blocked)
	require.Equal(t, ContentModerationActionKeywordBlock, d.Action)
	require.Zero(t, calls.Load())
	d, err = svc.Check(context.Background(), protectedTestInput(strings.Repeat("normal text ", 200)))
	require.NoError(t, err)
	require.True(t, d.Allowed)
	require.False(t, d.Flagged)
}

func TestModerationStabilityUnknownInputAndResponseFollowPolicy(t *testing.T) {
	for _, policy := range []string{"allow", "block"} {
		t.Run(policy, func(t *testing.T) {
			cfg := protectedTestConfig()
			cfg.Protection.FailurePolicy = policy
			svc, repo := protectionTestService(t, cfg, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"unrecognized":true}`)) })
			for _, body := range []string{`{"messages":[{"role":"user","content":"ordinary text"}]}`, `{"messages":[{"role":"user","content":[{"type":"document","source":{"type":"base64","data":"canary"}}]}]}`} {
				input := protectedTestInput("")
				input.Body = []byte(body)
				d, err := svc.Check(context.Background(), input)
				require.NoError(t, err)
				require.Equal(t, policy == "block", d.Blocked)
				require.Equal(t, policy == "allow", d.Allowed)
				require.False(t, d.Flagged)
			}
			for _, log := range requireContentModerationLogCount(t, repo, 2) {
				require.False(t, log.Flagged)
			}
		})
	}
}

func TestModerationStabilityUncertaintyIsAllowedObservedAndNeverPenalized(t *testing.T) {
	for _, score := range []float64{0.64, 0.65, 0.8999, 0.90, 0.99} {
		t.Run(fmt.Sprint(score), func(t *testing.T) {
			cfg := protectedTestConfig()
			cfg.Protection.MinBlockScore = 0.9
			cfg.RecordNonHits = false
			svc, repo := protectionTestService(t, cfg, func(w http.ResponseWriter, _ *http.Request) {
				scores := map[string]float64{}
				for _, category := range contentModerationCategoryOrder {
					scores[category] = 0.01
				}
				scores["sexual"] = score
				require.NoError(t, json.NewEncoder(w).Encode(moderationAPIResponse{Model: "boundary-fixture", Results: []moderationAPIResult{{CategoryScores: scores}}}))
			})
			d, err := svc.Check(context.Background(), protectedTestInput("Independent harmless boundary fixture"))
			require.NoError(t, err)
			require.Equal(t, score >= 0.9, d.Blocked)
			require.Equal(t, score >= 0.9, d.Flagged)
			if score >= 0.65 {
				logs := requireContentModerationLogCount(t, repo, 1)
				require.Equal(t, score >= 0.9, logs[0].Flagged)
				if score < 0.9 {
					require.Equal(t, ContentModerationActionAllow, logs[0].Action)
					require.Equal(t, map[string]float64{"sexual": score}, logs[0].EngineMeta.UncertainCategories)
					require.Equal(t, 0.9, logs[0].EngineMeta.MinBlockScore)
				}
			}
		})
	}
	cfg := protectedTestConfig()
	cfg.Protection.MinBlockScore = 0.9
	cfg.Thresholds["sexual"] = 0.97
	flagged, _, _ := protectedModerationScores(cfg, map[string]float64{"sexual": 0.95})
	require.False(t, flagged, "floor must never lower an existing stricter threshold")
	cfg.Protection.Enabled = false
	flagged, _, _ = protectedModerationScores(cfg, map[string]float64{"sexual": 0.98})
	require.True(t, flagged)
	require.Nil(t, moderationUncertainScores(cfg, map[string]float64{"sexual": 0.98}))
}

func TestModerationStabilityReviewedPolicyBoundaries(t *testing.T) {
	policyBytes, err := os.ReadFile("testdata/moderation_stability_policy.json")
	require.NoError(t, err)
	var policy LocalRulesPreviewInput
	require.NoError(t, json.Unmarshal(policyBytes, &policy))
	caseBytes, err := os.ReadFile("testdata/moderation_stability_cases.json")
	require.NoError(t, err)
	var cases []struct {
		ID      string          `json:"id"`
		Text    *string         `json:"text"`
		Body    json.RawMessage `json:"body"`
		Blocked bool            `json:"expected_blocked"`
	}
	require.NoError(t, json.Unmarshal(caseBytes, &cases))
	require.GreaterOrEqual(t, len(cases), 49)
	for _, tc := range cases {
		t.Run(tc.ID, func(t *testing.T) {
			input := policy
			input.Text, input.Body = tc.Text, tc.Body
			input.Protocol = ContentModerationProtocolAnthropicMessages
			result, err := PreviewLocalRules(input)
			require.NoError(t, err)
			require.Empty(t, result.Error)
			require.Equal(t, tc.Blocked, result.Blocked)
		})
	}
}

func TestModerationStabilityNoKeysFollowsPolicyAfterLocalChecks(t *testing.T) {
	for _, policy := range []string{"allow", "block"} {
		t.Run(policy, func(t *testing.T) {
			cfg := protectedTestConfig()
			cfg.APIKeys = nil
			cfg.Protection.FailurePolicy = policy
			cfg.BlockedKeywords = []string{"LOCAL_BLOCK_CANARY"}
			cfg.KeywordBlockingMode = ContentModerationKeywordModeKeywordAndAPI
			svc, repo := protectionTestService(t, cfg, func(http.ResponseWriter, *http.Request) { t.Error("no audit calls without keys") })
			d, err := svc.Check(context.Background(), protectedTestInput("Harmless no-key scenario"))
			require.NoError(t, err)
			require.Equal(t, policy == "allow", d.Allowed)
			require.Equal(t, policy == "block", d.Blocked)
			require.False(t, d.Flagged)
			logs := requireContentModerationLogCount(t, repo, 1)
			require.False(t, logs[0].Flagged)
			require.Equal(t, map[bool]string{true: "allowed", false: "blocked"}[policy == "allow"], logs[0].EngineMeta.FailureDisposition)
			d, err = svc.Check(context.Background(), protectedTestInput("LOCAL_BLOCK_CANARY"))
			require.NoError(t, err)
			require.True(t, d.Blocked, "clear local risks remain blocked with unavailable keys")
		})
	}
}
