//go:build unit

package service

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestK1GeminiNativePlanUsesRequestCatalogForFloor(t *testing.T) {
	cfg := DefaultCacheStrategyConfigForProtocol(CacheStrategyKindUsageMultiplier, PlatformGemini)
	cfg.UsageMultiplier.Input.Multiplier = .1
	cfg.UsageMultiplier.Output.Multiplier = .1
	cfg.UsageMultiplier.CacheRead.Multiplier = .1
	cfg.Compensation = &CacheCompensationPolicy{Enabled: true, CacheReadMultiplier: 1.5, CacheCreationMultiplier: 1, OutputThresholdTokens: 2000, OutputMultiplier: 1.7, CostFloorEnabled: true, CostFloorMarginPercent: 20}
	const id int64 = 998901
	GlobalCacheStrategyRegistry().Put(&CacheStrategy{ID: id, Enabled: true, Revision: 1, Config: cfg})
	defer GlobalCacheStrategyRegistry().Delete(id)
	gid := id + 1
	group := &Group{ID: gid, Platform: PlatformGemini, CacheStrategyID: func() *int64 { v := id; return &v }()}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1beta/models/gemini-3.1-pro:generateContent", nil)
	SetCacheGroupContext(c, group)
	billing := newTestBillingServiceWithPrices(map[string]*ModelPricing{"gemini-3.1-pro": {InputPricePerToken: 1.25e-6, OutputPricePerToken: 10e-6, CacheReadPricePerToken: .125e-6}})
	svc := &GatewayService{billingService: billing}
	svc.SetCachePricingContext(c)
	prepareGeminiCacheContext(context.Background(), c, &Account{ID: id + 2, Platform: PlatformGemini}, []byte(`{"contents":[{"role":"user","parts":[{"text":"hello"}]}],"generationConfig":{"maxOutputTokens":20000}}`), "gemini-3.1-pro", false)
	p := cachePlanFromContext(c)
	require.NotNil(t, p)
	require.NotNil(t, p.compensationPricing)
	raw := ClaudeUsage{InputTokens: 1000, OutputTokens: 100, CacheReadInputTokens: 2000}
	shaped := projectGeminiCacheUsage(p, raw)
	require.GreaterOrEqual(t, p.compensationCost(shaped)+1e-10, p.compensationCost(raw)*1.2)
	require.Zero(t, shaped.CacheCreationInputTokens)
}
