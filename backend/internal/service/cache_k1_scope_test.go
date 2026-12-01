package service

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestK1HighCacheScopeSharesModelsAndSeparatesCreationCredentials(t *testing.T) {
	id := int64(900021)
	cfg := smallPayloadCacheConfig(CacheStrategyKindPrefix)
	cfg.ScopeMode = CacheScopeModeGroupSession
	GlobalCacheStrategyRegistry().Put(&CacheStrategy{ID: id, Enabled: true, Revision: 1, Config: cfg})
	t.Cleanup(func() { GlobalCacheStrategyRegistry().Delete(id) })
	group := &Group{ID: 90021, Platform: PlatformAnthropic, CacheStrategyID: &id}
	account := &Account{ID: 90022, Platform: PlatformAnthropic}
	other := &Account{ID: 90023, Platform: PlatformAnthropic}
	body := []byte(`{"metadata":{"user_id":"user_session_12345678-1234-1234-1234-123456789abc"},"messages":[{"role":"user","content":"hello"}]}`)
	key := cacheStrategyCacheKey(account, group, "anthropic_messages", "sonnet", body, false, 0)
	require.NotZero(t, key)
	require.Equal(t, key, cacheStrategyCacheKey(other, group, "anthropic_messages", "opus", body, false, 0))
	control := cacheCreationControlKey(account, group, "anthropic_messages", "sonnet", body, false, 0)
	require.Equal(t, control, cacheCreationControlKey(other, group, "anthropic_messages", "sonnet", body, false, 0))
	cfg.CreationControl.ScopeMode = "credential_conversation_model"
	GlobalCacheStrategyRegistry().Put(&CacheStrategy{ID: id, Enabled: true, Revision: 1, Config: cfg})
	control = cacheCreationControlKey(account, group, "anthropic_messages", "sonnet", body, false, 0)
	require.NotEqual(t, control, cacheCreationControlKey(other, group, "anthropic_messages", "sonnet", body, false, 0))
	require.NotEqual(t, control, cacheCreationControlKey(account, group, "anthropic_messages", "opus", body, false, 0))
	otherGroup := &Group{ID: 90024, Platform: PlatformAnthropic, CacheStrategyID: &id}
	require.NotEqual(t, key, cacheStrategyCacheKey(account, otherGroup, "anthropic_messages", "sonnet", body, false, 0))
}

func TestK1HighCacheSessionNormalizesTypedSystemAndVolatileIDs(t *testing.T) {
	body := map[string]any{"system": []any{map[string]any{"type": "text", "text": "policy", "extra": "ignored by source type"}}, "tools": []any{map[string]any{"name": "tool"}}, "messages": []any{map[string]any{"role": "user", "content": []any{map[string]any{"type": "tool_result", "tool_use_id": "toolu_old", "content": "result"}}}}}
	first, err := json.Marshal(body)
	require.NoError(t, err)
	key := k1HighCacheSessionKey(first)
	require.Len(t, key, 36)
	body["system"] = []any{map[string]any{"text": "policy"}}
	body["tools"] = []any{map[string]any{"name": "tool", "description": "", "input_schema": map[string]any{}}}
	messages, ok := body["messages"].([]any)
	require.True(t, ok)
	message, ok := messages[0].(map[string]any)
	require.True(t, ok)
	content, ok := message["content"].([]any)
	require.True(t, ok)
	block, ok := content[0].(map[string]any)
	require.True(t, ok)
	block["tool_use_id"] = "toolu_new"
	second, err := json.Marshal(body)
	require.NoError(t, err)
	require.Equal(t, key, k1HighCacheSessionKey(second))
	require.Equal(t, "12345678-1234-1234-1234-123456789abc", k1HighCacheSessionKey([]byte(`{"metadata":{"user_id":"prefix_session_12345678-1234-1234-1234-123456789abc_suffix"},"messages":[]}`)))
}

func TestK1HighCacheScopeMatchesSourceRustGolden(t *testing.T) {
	data, err := os.ReadFile("testdata/k1-high-cache-scope-golden.json")
	require.NoError(t, err)
	var rows []struct {
		Body    json.RawMessage `json:"body"`
		ScopeID string          `json:"scope_id"`
	}
	require.NoError(t, json.Unmarshal(data, &rows))
	require.Len(t, rows, 4)
	for _, row := range rows {
		require.Equal(t, row.ScopeID, k1HighCacheSessionKey(row.Body))
	}
	for _, invalid := range []string{"12345678-1234-1234-1234-123456789abz", "------------------------------------"} {
		require.False(t, k1ConversationUUID(invalid))
	}
}
