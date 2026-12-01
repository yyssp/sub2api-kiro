//go:build unit

package service

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// The snapshot combines the existing 35 strategies with the 20 adapted k1 routes.
func TestK1StrategySnapshotColdHotProjection(t *testing.T) {
	data, err := os.ReadFile("testdata/k1-strategy-adaptation-20261201.json")
	require.NoError(t, err)
	var snapshot struct {
		Strategies []struct {
			ID     int64          `json:"id"`
			Config map[string]any `json:"config"`
		} `json:"strategies"`
	}
	require.NoError(t, json.Unmarshal(data, &snapshot))
	require.Len(t, snapshot.Strategies, 55)
	for _, strategy := range snapshot.Strategies {
		t.Run(fmt.Sprint(strategy.ID), func(t *testing.T) {
			resetCacheTracker()
			t.Cleanup(resetCacheTracker)
			cfg, err := ParseCacheStrategyConfig(strategy.Config)
			require.NoError(t, err)
			id := strategy.ID + 980000
			GlobalCacheStrategyRegistry().Put(&CacheStrategy{ID: id, Enabled: true, Revision: 1, Config: cfg})
			t.Cleanup(func() { GlobalCacheStrategyRegistry().Delete(id) })
			group := &Group{ID: id, Platform: cfg.Protocol, CacheStrategyID: &id}
			account := &Account{ID: id, Platform: cfg.Protocol, Type: AccountTypeAPIKey}
			body := []byte(`{"model":"claude-sonnet-4-6","metadata":{"session_id":"snapshot"},"system":[{"type":"text","text":"` + strings.Repeat("stable context ", 12000) + `","cache_control":{"type":"ephemeral"}}],"messages":[{"role":"user","content":"first question"}],"max_tokens":32}`)
			model, wire, input := "claude-sonnet-4-6", "anthropic_messages", 50000
			if cfg.Protocol == PlatformGemini {
				body = []byte(`{"systemInstruction":{"parts":[{"text":"` + strings.Repeat("stable context ", 12000) + `"}]},"contents":[{"role":"user","parts":[{"text":"first question"}]}],"generationConfig":{"maxOutputTokens":32}}`)
				model, wire, input = "gemini-2.5-pro", "gemini_generate_content", 0
			}
			for turn := 0; turn < 3; turn++ {
				p := cachePlanForProtocol(context.Background(), account, group, body, model, wire, input)
				if cfg.Kind == CacheStrategyKindDisabled {
					require.Nil(t, p)
					continue
				}
				require.NotNil(t, p)
				u := ClaudeUsage{InputTokens: 50000, OutputTokens: 1200}
				if cfg.Protocol == PlatformGemini {
					u = projectGeminiCacheUsage(p, u)
					require.Zero(t, u.CacheCreationInputTokens)
				} else {
					p.projectClaude(&u)
					require.Equal(t, u.CacheCreationInputTokens, u.CacheCreation5mTokens+u.CacheCreation1hTokens)
				}
				require.Positive(t, u.InputTokens+u.CacheReadInputTokens+u.CacheCreationInputTokens)
				require.Positive(t, u.OutputTokens)
				require.GreaterOrEqual(t, u.InputTokens, 0)
				require.GreaterOrEqual(t, u.CacheReadInputTokens, 0)
				require.GreaterOrEqual(t, u.CacheCreationInputTokens, 0)
				require.LessOrEqual(t, u.InputTokens+u.CacheReadInputTokens+u.CacheCreationInputTokens, minPositiveCacheLimit(cfg.Limits.MaxInputTokens))
				p.commit()
			}
		})
	}
}
