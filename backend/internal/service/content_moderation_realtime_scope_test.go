package service

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
)

func realtimeScopeTestInput(body string) ContentModerationCheckInput {
	return ContentModerationCheckInput{
		RealtimeEvent: true, Provider: PlatformOpenAI,
		Protocol: ContentModerationProtocolOpenAIResponses, Model: "test-model",
		Endpoint: "/v1/realtime", Body: []byte(body),
	}
}

func TestRealtimeModerationAllowsValidatedEmptySelectedScope(t *testing.T) {
	for _, body := range []string{
		`{"instructions":"Session instructions"}`,
		`{"input":[{"type":"function_call_output","call_id":"t1","output":"Tool result"}]}`,
	} {
		for _, realtime := range []bool{false, true} {
			t.Run(body+"/realtime="+strconv.FormatBool(realtime), func(t *testing.T) {
				cfg := protectedTestConfig()
				protectedTestSetScope(&cfg.Protection, "current_user")
				cfg.Protection.CacheEnabled = false
				var calls atomic.Int32
				svc, _ := mediaAuditTestService(t, cfg, func(w http.ResponseWriter, _ *http.Request) {
					calls.Add(1)
					writeProtectionScores(w, false)
				})
				input := realtimeScopeTestInput(body)
				input.RealtimeEvent = realtime
				content, _, inspectErr := protectedModerationInput(input, cfg)
				if realtime {
					require.NoError(t, inspectErr)
					require.True(t, content.IsEmpty())
				} else {
					require.ErrorContains(t, inspectErr, "no_inspectable_input")
				}
				decision, err := svc.Check(context.Background(), input)
				require.NoError(t, err)
				require.Equal(t, realtime, decision.Allowed)
				require.Equal(t, !realtime, decision.Blocked)
				require.Zero(t, calls.Load())
				if !realtime {
					require.Equal(t, "moderation_input_incomplete", decision.ErrorCode)
				}
			})
		}
	}
}

func TestRealtimeModerationSelectedSystemAndToolSourcesStillReachRemoteAudit(t *testing.T) {
	for _, test := range []struct {
		name, scope, body, marker string
	}{
		{"system", "user_context", `{"instructions":"SYSTEM_MARKER"}`, "SYSTEM_MARKER"},
		{"tool", "with_tools", `{"input":[{"type":"function_call_output","call_id":"t1","output":"TOOL_MARKER"}]}`, "TOOL_MARKER"},
	} {
		t.Run(test.name, func(t *testing.T) {
			cfg := protectedTestConfig()
			protectedTestSetScope(&cfg.Protection, test.scope)
			cfg.Protection.CacheEnabled = false
			var calls atomic.Int32
			svc, _ := mediaAuditTestService(t, cfg, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				payload, err := io.ReadAll(r.Body)
				require.NoError(t, err)
				require.Contains(t, string(payload), test.marker)
				writeProtectionScores(w, true)
			})
			decision, err := svc.Check(context.Background(), realtimeScopeTestInput(test.body))
			require.NoError(t, err)
			require.True(t, decision.Blocked)
			require.True(t, decision.Flagged)
			require.Equal(t, int32(1), calls.Load())
		})
	}
}

func TestRealtimeModerationEmptySemanticScopePreservesLocalBlocks(t *testing.T) {
	for _, test := range []struct{ scope, body string }{
		{"system", `{"instructions":"LOCAL_RISK"}`},
		{"tool_results", `{"input":[{"type":"function_call_output","call_id":"t1","output":"LOCAL_RISK"}]}`},
	} {
		t.Run(test.scope, func(t *testing.T) {
			cfg := protectedTestConfig()
			protectedTestSetScope(&cfg.Protection, "current_user")
			cfg.LocalRules = []LocalContentRule{{ID: "local-risk", Name: "local-risk", Action: "block", Scopes: []string{test.scope}, Match: "any", Unit: "message", Conditions: []LocalTextCondition{{Type: "contains", Value: "LOCAL_RISK"}}}}
			svc := localRulesService(t, cfg)
			decision, err := svc.Check(context.Background(), realtimeScopeTestInput(test.body))
			require.NoError(t, err)
			require.True(t, decision.Blocked)
			require.True(t, decision.Flagged)
			require.Equal(t, ContentModerationActionKeywordBlock, decision.Action)
		})
	}
}

func TestRealtimeModerationEmptyScopeDoesNotBypassInspectionFaults(t *testing.T) {
	largeSource, err := json.Marshal(map[string]any{"input": make([]string, maxLocalRuleTextNodes+1)})
	require.NoError(t, err)
	for _, test := range []struct{ name, scope, body, fault string }{
		{"json", "current_user", `{"instructions":`, "invalid_input_json"},
		{"input_limit", "current_user", `{"input":"` + strings.Repeat("x", 1024) + `"}`, "input_inspection_limit"},
		{"source_limit", "current_user", string(largeSource), "source_extraction_limit"},
		{"unsupported_media", "current_user", `{"input":[{"role":"user","content":[{"type":"input_audio","input_audio":{"data":"AAAA","format":"wav"}}]}]}`, "unsupported_media_input"},
		{"unresolved", "current_user", `{"input":[{"type":"item_reference","id":"opaque"}]}`, "unresolved_item_reference"},
		{"decode_limit", "current_user", `{"input":"base64:` + strings.Repeat("a", 256*1024+4) + `TAIL_MARKER"}`, "encoded_inspection_limit"},
	} {
		t.Run(test.name, func(t *testing.T) {
			cfg := protectedTestConfig()
			protectedTestSetScope(&cfg.Protection, test.scope)
			if test.name == "input_limit" {
				cfg.Protection.MaxInputRunes = 512
			}
			input := realtimeScopeTestInput(test.body)
			_, _, inspectErr := protectedModerationInput(input, cfg)
			require.ErrorContains(t, inspectErr, test.fault)
			svc := localRulesService(t, cfg)
			decision, checkErr := svc.Check(context.Background(), input)
			require.NoError(t, checkErr)
			require.True(t, decision.Blocked)
			require.False(t, decision.Flagged)
			require.Equal(t, "moderation_input_incomplete", decision.ErrorCode)
		})
	}
}
