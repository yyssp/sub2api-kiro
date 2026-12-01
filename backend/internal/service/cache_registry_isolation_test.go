//go:build unit

package service

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCacheRegistryUsageFlagsSurviveReusedJSONDecode(t *testing.T) {
	registry := NewCacheStrategyRegistry()
	var strategy CacheStrategy
	require.NoError(t, json.Unmarshal([]byte(`{"id":1,"config":{"usage":{"output_uplift_enabled":true,"final_output_guard_enabled":false}}}`), &strategy))
	registry.Put(&strategy)
	require.NoError(t, json.Unmarshal([]byte(`{"id":2,"config":{"usage":{"output_uplift_enabled":false,"final_output_guard_enabled":true}}}`), &strategy))
	registry.Put(&strategy)
	local := registry.Get(1)
	require.True(t, *local.Config.Usage.OutputUpliftEnabled)
	require.False(t, *local.Config.Usage.FinalOutputGuardEnabled)
	*local.Config.Usage.OutputUpliftEnabled = false
	*local.Config.Usage.FinalOutputGuardEnabled = true
	again := registry.Get(1)
	require.True(t, *again.Config.Usage.OutputUpliftEnabled, "registry reads must own flag pointers")
	require.False(t, *again.Config.Usage.FinalOutputGuardEnabled)
}
