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

func TestK1SmallFallbackPlanRetainsCatalogAndRequestEstimate(t *testing.T) {
	cfg := DefaultCacheStrategyConfig(CacheStrategyKindPrefix)
	cfg.MinCacheableTokens = 1024
	cfg.AllowDerivedSession = false
	cfg.HitShaping.Enabled = false
	cfg.Usage.Input = CacheUsageFieldPolicy{Mode: CacheUsageFieldSampleMax, MaxTokens: 40000, MoveDeltaToCacheRead: true, NormalMaxMultiplier: 1.1}
	cfg.Compensation = &CacheCompensationPolicy{Enabled: true, CacheReadMultiplier: 1.5, CacheCreationMultiplier: 1.5, OutputMultiplier: 1, CostFloorEnabled: true, CostFloorMarginPercent: 20}
	const id int64 = 998902
	GlobalCacheStrategyRegistry().Put(&CacheStrategy{ID: id, Enabled: true, Revision: 1, Config: cfg})
	defer GlobalCacheStrategyRegistry().Delete(id)
	group := &Group{ID: id + 1, Platform: PlatformAnthropic, CacheStrategyID: func() *int64 { v := id; return &v }()}
	billing := newTestBillingServiceWithPrices(map[string]*ModelPricing{"claude-haiku-4.5": {InputPricePerToken: 1e-6, OutputPricePerToken: 5e-6, CacheReadPricePerToken: .1e-6, CacheCreationPricePerToken: 1.25e-6}})
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/messages", nil)
	body := []byte(`{"model":"claude-haiku-4-5","stream":true,"max_tokens":100,"messages":[{"role":"user","content":"Respond OK"}]}`)
	plan := prepareCachePlanForContext(context.Background(), c, &Account{ID: id + 2, Platform: PlatformAnthropic}, group, body, "claude-haiku-4-5", "anthropic_messages", 47, &GatewayService{billingService: billing})
	require.NotNil(t, plan)
	require.Nil(t, plan.usage)
	require.NotNil(t, plan.compensationPricing)
	require.Equal(t, 47, plan.profile.runtimeInputTokens)
	require.True(t, plan.projectionIneligible, "a short request keeps fallback context but does not qualify for cache projection")
	raw := ClaudeUsage{InputTokens: 23, OutputTokens: 51, CacheReadInputTokens: 463, CacheCreationInputTokens: 107, CacheCreation5mTokens: 107}
	shaped := raw
	plan.projectClaude(&shaped)
	require.Equal(t, raw.billingUsageTokens(), shaped.billingUsageTokens(), "ineligible fallback keeps the upstream usage despite configured compensation")
	plan.commit()
	require.False(t, plan.committed.Load())
}
