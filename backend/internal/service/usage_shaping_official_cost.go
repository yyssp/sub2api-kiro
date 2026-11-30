package service

import "time"

// Snapshot both usages against one price object so later price edits cannot alter this comparison.
func recordOfficialShapingCosts(log *UsageLog, billing *BillingService, models []string, raw, shaped UsageTokens, serviceTier string, pricingAt time.Time, empty bool) {
	if log == nil || billing == nil {
		return
	}
	for _, model := range models {
		if model == "" {
			continue
		}
		price, err := billing.getModelPricingAt(model, pricingAt)
		if err != nil || price == nil {
			continue
		}
		before := billing.computeTokenBreakdown(price, raw, 1, serviceTier, true)
		after := billing.computeTokenBreakdown(price, shaped, 1, serviceTier, true)
		before.BillingMode, after.BillingMode = string(BillingModeToken), string(BillingModeToken)
		if empty {
			after.TotalCost = 0
		}
		log.OfficialBeforeCost, log.OfficialAfterCost = shapingCostValue(before), shapingCostValue(after)
		return
	}
}
