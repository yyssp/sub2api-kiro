//go:build unit

package service

import (
	"context"
	"encoding/json"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/sjson"
)

func TestGeminiDeploymentProfilesHaveDistinctEffectsAndBoundedUsage(t *testing.T) {
	data, err := os.ReadFile("../../../deploy/examples/gemini-shaping-strategies.json")
	require.NoError(t, err)
	var profiles []struct {
		Name   string         `json:"name"`
		Config map[string]any `json:"config"`
	}
	require.NoError(t, json.Unmarshal(data, &profiles))
	require.Len(t, profiles, 7)
	for index, profile := range profiles {
		t.Run(profile.Name, func(t *testing.T) {
			cfg, err := ParseCacheStrategyConfig(profile.Config)
			require.NoError(t, err)
			require.LessOrEqual(t, cfg.Limits.MaxInputTokens, 256000)
			require.Greater(t, cfg.Limits.MaxInputTokens, 0)
			for _, stream := range []bool{false, true} {
				for _, raw := range []ClaudeUsage{{InputTokens: 10000, OutputTokens: 1200}, {InputTokens: 1100000, OutputTokens: 100000}, {InputTokens: 1, OutputTokens: 1}, {InputTokens: 10000, OutputTokens: 1000}, {InputTokens: 10000, OutputTokens: 1001}, {InputTokens: 0, OutputTokens: 1200}, {InputTokens: 10000, OutputTokens: 0}, {InputTokens: 1, CacheReadInputTokens: 1100000, OutputTokens: 1200}} {
					resetCacheTracker()
					id := int64(909008 + index)
					GlobalCacheStrategyRegistry().Put(&CacheStrategy{ID: id, Revision: 1, Enabled: true, Name: profile.Name, Config: cfg})
					group := &Group{ID: id, Platform: PlatformGemini, CacheStrategyID: &id}
					account := geminiSignalTestAccount()
					for turn := 0; turn < 2; turn++ {
						body := geminiCacheTestBody("")
						body, err = sjson.SetBytes(body, "contents.0.parts.0.text", profile.Name)
						require.NoError(t, err)
						body, err = sjson.SetBytes(body, "stream", stream)
						require.NoError(t, err)
						p := cachePlanForProtocol(context.Background(), account, group, body, "gemini-2.5-pro", "gemini_generate_content", 0)
						require.NotNil(t, p)
						shaped := projectGeminiCacheUsage(p, raw)
						require.Positive(t, shaped.InputTokens)
						if raw.OutputTokens > 0 {
							require.Positive(t, shaped.OutputTokens)
						} else {
							require.Zero(t, shaped.OutputTokens)
						}
						require.LessOrEqual(t, shaped.InputTokens+shaped.CacheReadInputTokens, cfg.Limits.MaxInputTokens)
						require.LessOrEqual(t, shaped.OutputTokens, cfg.Limits.MaxOutputTokens)
						require.Zero(t, shaped.CacheCreationInputTokens)
						if raw.InputTokens == 10000 && raw.OutputTokens == 1200 {
							require.NotEqual(t, raw.OutputTokens, shaped.OutputTokens, "every preset must have a visible non-identity output setting")
						}
						if index == 6 && raw.OutputTokens == 1000 {
							require.Equal(t, 1000, shaped.OutputTokens)
						}
						if index == 6 && raw.OutputTokens == 1001 {
							require.Equal(t, 1502, shaped.OutputTokens)
						}
						p.commit()
					}
					GlobalCacheStrategyRegistry().Delete(id)
				}
			}
		})
	}
	resetCacheTracker()
}
