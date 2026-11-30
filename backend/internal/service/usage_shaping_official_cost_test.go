//go:build unit

package service

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestOfficialShapingCostsUseOneCatalogSnapshotWithoutDiscount(t *testing.T) {
	billing := newTestBillingServiceWithPrices(map[string]*ModelPricing{"claude-sonnet-4": {InputPricePerToken: .001, OutputPricePerToken: .002, CacheReadPricePerToken: .0001}})
	log := &UsageLog{TotalCost: 99, ActualCost: 9.9}
	recordOfficialShapingCosts(log, billing, []string{"missing", "claude-sonnet-4"}, UsageTokens{InputTokens: 1000, OutputTokens: 100}, UsageTokens{InputTokens: 2000, OutputTokens: 200}, "", time.Now(), false)
	require.NotNil(t, log.OfficialBeforeCost)
	require.InDelta(t, 1.2, *log.OfficialBeforeCost, 1e-10)
	require.InDelta(t, 2.4, *log.OfficialAfterCost, 1e-10)
	require.Equal(t, 99.0, log.TotalCost)
	require.Equal(t, 9.9, log.ActualCost)
}
func TestOfficialShapingCostsDoNotInventMissingPricesAndKeepEmptyFree(t *testing.T) {
	billing := newTestBillingServiceWithPrices(map[string]*ModelPricing{"claude-sonnet-4": {InputPricePerToken: .001, OutputPricePerToken: .002}})
	log := &UsageLog{}
	recordOfficialShapingCosts(log, billing, []string{"no-price-for-this-model"}, UsageTokens{InputTokens: 1}, UsageTokens{InputTokens: 2}, "", time.Now(), false)
	require.Nil(t, log.OfficialBeforeCost)
	require.Nil(t, log.OfficialAfterCost)
	recordOfficialShapingCosts(log, billing, []string{"claude-sonnet-4"}, UsageTokens{InputTokens: 100}, UsageTokens{InputTokens: 200}, "", time.Now(), true)
	require.NotNil(t, log.OfficialBeforeCost)
	require.NotNil(t, log.OfficialAfterCost)
	require.InDelta(t, .1, *log.OfficialBeforeCost, 1e-10)
	require.Zero(t, *log.OfficialAfterCost)
}
