//go:build unit

package service

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestCacheCreationControlDefaultsAndExplicitIdleDisableRoundTrip(t *testing.T) {
	for _, raw := range []map[string]any{
		{"kind": CacheStrategyKindPrefix},
		{"kind": CacheStrategyKindPrefix, "creation_control": map[string]any{"enabled": true}},
	} {
		cfg, err := ParseCacheStrategyConfig(raw)
		require.NoError(t, err)
		require.Equal(t, CacheCreationScopeConversationModel, cfg.CreationControl.ScopeMode)
		require.Equal(t, 3600, cfg.CreationControl.ExpireAfterIdleSeconds)
	}
	cfg, err := ParseCacheStrategyConfig(map[string]any{"kind": CacheStrategyKindPrefix, "creation_control": map[string]any{"scope_mode": CacheCreationScopeCredentialConversationModel, "expire_after_idle_seconds": 0}})
	require.NoError(t, err)
	require.Zero(t, cfg.CreationControl.ExpireAfterIdleSeconds)
	data, err := json.Marshal(cfg)
	require.NoError(t, err)
	var saved CacheStrategyConfig
	require.NoError(t, json.Unmarshal(data, &saved))
	require.Equal(t, cfg.CreationControl, saved.CreationControl)
	for _, control := range []map[string]any{
		{"scope_mode": "credential"},
		{"expire_after_idle_seconds": -1},
		{"expire_after_idle_seconds": 2592001},
	} {
		_, err := ParseCacheStrategyConfig(map[string]any{"kind": CacheStrategyKindPrefix, "creation_control": control})
		require.Error(t, err)
	}
}

func TestCreationControlIdleExpiryResetsStateWithoutWaitingForWindow(t *testing.T) {
	resetCacheTracker()
	defer resetCacheTracker()
	now := time.Now()
	old := cacheControlState{lastUsedAt: now.Add(-10 * time.Second), lastCreationAt: now.Add(-10 * time.Second), pendingCreationTokens: 700, costDeficit: 0.4, successfulRequests: 9, successfulSinceCreation: 3, windowSeconds: 300, windowEvents: []cacheCreationWindowEvent{{at: now.Add(-10 * time.Second), tokens: 900}}}
	globalCacheTracker.setControlState(7, old)
	control := CacheCreationControl{Enabled: true, ExpireAfterIdleSeconds: 10, CreationBudgetWindowSeconds: 300}
	state := globalCacheTracker.creationWindowState(7, control, now)
	require.Zero(t, state.windowTokens)
	require.Zero(t, state.pendingCreationTokens)
	require.Zero(t, state.costDeficit)
	require.Zero(t, state.successfulRequests)
	require.True(t, state.lastCreationAt.IsZero())

	globalCacheTracker.setControlState(8, old)
	control.ExpireAfterIdleSeconds = 0
	state = globalCacheTracker.creationWindowState(8, control, now)
	require.Equal(t, 900, state.windowTokens)
	require.Equal(t, old.lastUsedAt, state.lastUsedAt, "previews do not count as successful activity")
	state = globalCacheTracker.creationWindowState(8, control, now.Add(301*time.Second))
	require.Zero(t, state.windowTokens, "window events still expire when idle expiry is disabled")
	require.Equal(t, 700, state.pendingCreationTokens)
	require.Equal(t, 0.4, state.costDeficit)
}
