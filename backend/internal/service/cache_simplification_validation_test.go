//go:build unit

package service

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/tidwall/gjson"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type simplificationFixture struct {
	ID     string              `json:"id"`
	Config CacheStrategyConfig `json:"config"`
}
type simplificationEntry struct {
	Tokens int
	TTL    int64
}
type simplificationObservation struct {
	Usage           UsageTokens
	Cost            float64
	Entries         []simplificationEntry
	CreationAllowed int
	Deficit         float64
}

func simplificationFixtures(t *testing.T) []simplificationFixture {
	t.Helper()
	data, err := os.ReadFile("testdata/cache_simplification_configs.json")
	require.NoError(t, err)
	var entries []simplificationFixture
	require.NoError(t, json.Unmarshal(data, &entries))
	data, err = os.ReadFile("../../../frontend/src/views/admin/cacheStrategyDefaults.json")
	require.NoError(t, err)
	var defaults map[string]CacheStrategyConfig
	require.NoError(t, json.Unmarshal(data, &defaults))
	keys := make([]string, 0, len(defaults))
	for k := range defaults {
		if defaults[k].Kind == CacheStrategyKindUsageScale {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		entries = append(entries, simplificationFixture{ID: "default-" + k, Config: defaults[k]})
	}
	require.Len(t, entries, 49)
	return entries
}

func simplificationRun(t *testing.T, cfg CacheStrategyConfig, stream bool) []simplificationObservation {
	t.Helper()
	resetCacheTracker()
	defer resetCacheTracker()
	const id int64 = 998877
	GlobalCacheStrategyRegistry().Put(&CacheStrategy{ID: id, Name: "isolated", Enabled: true, Revision: 1, Config: cfg})
	defer GlobalCacheStrategyRegistry().Delete(id)
	group := &Group{ID: 998878, Platform: cfg.Protocol, CacheStrategyID: func() *int64 { v := id; return &v }()}
	account := &Account{ID: 998879, Platform: cfg.Protocol, Type: AccountTypeAPIKey}
	pricing := &ModelPricing{InputPricePerToken: 3e-6, OutputPricePerToken: 15e-6, CacheReadPricePerToken: .3e-6, CacheCreationPricePerToken: 3.75e-6, CacheCreation1hPrice: 6e-6, SupportsCacheBreakdown: true}
	result := []simplificationObservation{}
	for turn := 0; turn < 8; turn++ {
		body := buildMultiTurnBody("simplification-fixed", 4+turn)
		model, wire := "claude-sonnet-4-6", "anthropic_messages"
		if cfg.Protocol == PlatformGemini {
			body = geminiCacheTestBody(fmt.Sprintf("turn-%d", turn))
			model, wire = "gemini-2.5-pro", "gemini_generate_content"
		}
		var req map[string]any
		require.NoError(t, json.Unmarshal(body, &req))
		req["stream"] = stream
		body, err := json.Marshal(req)
		require.NoError(t, err)
		raw := ClaudeUsage{InputTokens: []int{1, 2048, 25000, 190000, 1100000, 25000, 10000, 25000}[turn], OutputTokens: []int{1, 1000, 1001, 100000, 200, 10, 0, 200}[turn]}
		if turn == 5 {
			raw.CacheReadInputTokens = 12000
			raw.CacheCreationInputTokens = 4000
			raw.CacheCreation1hTokens = 4000
		}
		if cfg.Protocol == PlatformGemini {
			raw.CacheCreationInputTokens = 0
			raw.CacheCreation1hTokens = 0
		}
		p := cachePlanForProtocol(context.Background(), account, group, body, model, wire, raw.InputTokens)
		shaped := raw
		if p != nil {
			p.pricing = pricing
			if cfg.Protocol == PlatformGemini {
				shaped = projectGeminiCacheUsage(p, raw)
			} else {
				p.projectClaude(&shaped)
			}
		}
		obs := simplificationObservation{Usage: shaped.billingUsageTokens(), Cost: cacheTokenCost(shaped, pricing), Entries: []simplificationEntry{}}
		require.GreaterOrEqual(t, shaped.InputTokens, 1)
		if raw.OutputTokens > 0 {
			require.Positive(t, shaped.OutputTokens)
		}
		require.GreaterOrEqual(t, obs.Cost, 0.0)
		if cfg.Protocol == PlatformGemini {
			require.Zero(t, shaped.CacheCreationInputTokens)
		}
		// Failed responses may be projected, but cannot mutate tracker state.
		if p != nil && turn != 3 {
			p.commit()
		}
		if p != nil {
			obs.CreationAllowed = p.creationControlDecision.allowed
			globalCacheTracker.mu.Lock()
			for _, entry := range globalCacheTracker.entries[p.cacheKey] {
				obs.Entries = append(obs.Entries, simplificationEntry{Tokens: entry.tokens, TTL: int64(entry.ttl / time.Second)})
			}
			obs.Deficit = globalCacheTracker.controls[p.cacheKey].costDeficit
			globalCacheTracker.mu.Unlock()
			sort.Slice(obs.Entries, func(i, j int) bool {
				if obs.Entries[i].Tokens != obs.Entries[j].Tokens {
					return obs.Entries[i].Tokens < obs.Entries[j].Tokens
				}
				return obs.Entries[i].TTL < obs.Entries[j].TTL
			})
		}
		result = append(result, obs)
	}
	return result
}

func TestCacheSimplificationEditorDifferential(t *testing.T) {
	path := os.Getenv("CACHE_SIMPLIFICATION_ROUNDTRIP")
	if path == "" {
		t.Skip("跨语言验证需先运行 scripts/verify-cache-simplification.sh")
	}
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	var returned []simplificationFixture
	require.NoError(t, json.Unmarshal(data, &returned))
	byID := map[string]CacheStrategyConfig{}
	for _, e := range returned {
		byID[e.ID] = e.Config
	}
	for _, entry := range simplificationFixtures(t) {
		t.Run(entry.ID, func(t *testing.T) {
			got, ok := byID[entry.ID]
			require.True(t, ok)
			original, err := NormalizeCacheStrategyConfig(entry.Config)
			require.NoError(t, err)
			edited, err := NormalizeCacheStrategyConfig(got)
			require.NoError(t, err)
			require.Equal(t, original, edited, "表单不得改变归一化配置")
			for _, stream := range []bool{false, true} {
				require.Equal(t, simplificationRun(t, original, stream), simplificationRun(t, edited, stream), "stream=%v 四桶、费用、TTL、写入频控和欠额必须相同", stream)
			}
		})
	}
}

func TestCacheSimplificationLossyCounterexamples(t *testing.T) {
	t.Run("exception-priority", func(t *testing.T) {
		p := advancedCachePlan(CacheStrategyKindToolPlus)
		p.nonStream = true
		p.profile.policy.ToolPlus.NonStream.Mode = "custom"
		p.profile.policy.ToolPlus.NonStream.Profile.Output.Multiplier = 4
		p.profile.policy.ToolPlus.SmallRequest.Enabled = true
		p.profile.policy.ToolPlus.SmallRequest.MaxInputTokens = 20000
		p.profile.policy.ToolPlus.SmallRequest.Mode = "inherit"
		chosen, raw, _ := p.selectedPlusProfile()
		require.False(t, raw)
		require.Equal(t, 1.0, chosen.Output.Multiplier)
		p.profile.policy.ToolPlus.SmallRequest.Enabled = false
		chosen, _, _ = p.selectedPlusProfile()
		require.Equal(t, 4.0, chosen.Output.Multiplier, "删除看似继承的小请求例外改变结果")
	})
	t.Run("global-skip-versus-plus-raw", func(t *testing.T) {
		p := advancedCachePlan(CacheStrategyKindToolPlus)
		p.nonStream = true
		p.usagePolicy.SkipNonStreamUsageProjection = true
		p.profile.policy.ToolPlus.SmallRequest.Enabled = true
		p.profile.policy.ToolPlus.SmallRequest.MaxInputTokens = 20000
		p.profile.policy.ToolPlus.SmallRequest.Mode = "custom"
		p.profile.policy.ToolPlus.SmallRequest.Profile.Output.Multiplier = 4
		raw := ClaudeUsage{InputTokens: 10000, OutputTokens: 20}
		a := raw
		p.projectClaude(&a)
		require.Equal(t, 20, a.OutputTokens)
		p.usagePolicy.SkipNonStreamUsageProjection = false
		p.profile.policy.ToolPlus.NonStream.Mode = "raw"
		b := raw
		p.projectClaude(&b)
		require.Equal(t, 80, b.OutputTokens, "全局skip改成Plus raw后，小请求会覆盖它")
	})
	t.Run("state-lifetime-versus-billing-tier", func(t *testing.T) {
		c := DefaultCacheStrategyConfig(CacheStrategyKindPrefix)
		c.StateTTLSeconds = 60
		c.EntryTTLSeconds = 86400
		c.ReportedTTLMode = "force_1h"
		require.Equal(t, time.Minute, cacheStateTTL(c, time.Hour))
		tier := resolveReportedTTLTier(c, "", 0, 0)
		require.Equal(t, CacheTTLTier1h, tier)
		a := ClaudeUsage{InputTokens: 100, OutputTokens: 20, CacheCreationInputTokens: 10000}
		applyTTLTierToClaudeUsage(&a, tier)
		b := ClaudeUsage{InputTokens: 100, OutputTokens: 20, CacheCreationInputTokens: 10000}
		applyTTLTierToClaudeUsage(&b, CacheTTLTier5m)
		price := advancedCachePlan(CacheStrategyKindPrefix).pricing
		price.CacheCreation1hPrice = 6e-6
		price.SupportsCacheBreakdown = true
		require.NotEqual(t, cacheTokenCost(a, price), cacheTokenCost(b, price), "合并TTL会改变价格和命中寿命")
	})
	t.Run("sampling-before-final-cap", func(t *testing.T) {
		p := advancedCachePlan(CacheStrategyKindPrefix)
		p.usagePolicy.Output = CacheUsageFieldPolicy{Mode: CacheUsageFieldSampleMax, MaxTokens: 1000}
		p.usagePolicy.FinalOutputGuardEnabled = boolPtr(true)
		p.usagePolicy.FinalOutputMaxTokens = 400
		p.usagePolicy.FinalOutputJitterMinTokens = 0
		p.usagePolicy.FinalOutputJitterMaxTokens = 0
		raw := ClaudeUsage{InputTokens: 10000, OutputTokens: 100000}
		a := raw
		p.projectClaude(&a)
		p.usagePolicy.Output.MaxTokens = 400
		p.usagePolicy.FinalOutputMaxTokens = 0
		b := raw
		p.projectClaude(&b)
		require.NotEqual(t, a.OutputTokens, b.OutputTokens, "采样分布和最终截断不等价")
	})
}

// The upstream is a real local HTTP server. Production JSON/SSE parsers,
// protocol projection and commit paths consume its response.
func TestCacheSimplificationHTTPWireDifferential(t *testing.T) {
	path := os.Getenv("CACHE_SIMPLIFICATION_ROUNDTRIP")
	if path == "" {
		t.Skip("run scripts/verify-cache-simplification.sh")
	}
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	var returned []simplificationFixture
	require.NoError(t, json.Unmarshal(data, &returned))
	edited := map[string]CacheStrategyConfig{}
	for _, e := range returned {
		edited[e.ID] = e.Config
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw := `{"input_tokens":25000,"output_tokens":1200,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}`
		if strings.Contains(r.URL.Path, "gemini") || strings.Contains(r.URL.Path, "generateContent") || strings.Contains(r.URL.Path, "GenerateContent") {
			payload := `{"candidates":[{"content":{"role":"model","parts":[{"text":"mock answer"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":25000,"candidatesTokenCount":1200,"totalTokenCount":26200}}`
			if strings.Contains(r.URL.Path, "stream") {
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, "data: "+payload+"\n\n")
			} else {
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, payload)
			}
		} else if r.URL.Query().Get("stream") == "true" {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, tnSSEEvent(`{"type":"message_start","message":{"id":"msg_fixed","type":"message","role":"assistant","model":"claude-sonnet-4-6","content":[],"usage":{"input_tokens":25000,"output_tokens":0}}}`)+tnSSEEvent(`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`)+tnSSEEvent(`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"mock answer"}}`)+tnSSEEvent(`{"type":"content_block_stop","index":0}`)+tnSSEEvent(`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":1200}}`)+tnSSEEvent(`{"type":"message_stop"}`))
		} else {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"id":"msg_fixed","type":"message","role":"assistant","model":"claude-sonnet-4-6","content":[{"type":"text","text":"mock answer"}],"stop_reason":"end_turn","usage":`+raw+`}`)
		}
	}))
	defer server.Close()
	for _, entry := range simplificationFixtures(t) {
		t.Run(entry.ID, func(t *testing.T) {
			for _, stream := range []bool{false, true} {
				original, err := NormalizeCacheStrategyConfig(entry.Config)
				require.NoError(t, err)
				after, err := NormalizeCacheStrategyConfig(edited[entry.ID])
				require.NoError(t, err)
				run := func(cfg CacheStrategyConfig) []string {
					resetCacheTracker()
					defer resetCacheTracker()
					const id int64 = 998882
					GlobalCacheStrategyRegistry().Put(&CacheStrategy{ID: id, Enabled: true, Revision: 1, Config: cfg})
					defer GlobalCacheStrategyRegistry().Delete(id)
					group := &Group{ID: 998883, Platform: cfg.Protocol, CacheStrategyID: func() *int64 { v := id; return &v }()}
					account := geminiSignalTestAccount()
					account.Platform = cfg.Protocol
					observations := []string{}
					for turn := 0; turn < 3; turn++ {
						c, rec := newGeminiNativeTestContext(t)
						SetCacheGroupContext(c, group)
						var usage ClaudeUsage
						if cfg.Protocol == PlatformGemini {
							svc := newGeminiSignalService("", "")
							svc.httpUpstream = &simplificationHTTPClient{server: server.URL, client: server.Client()}
							action := "generateContent"
							if stream {
								action = "streamGenerateContent"
							}
							result, err := svc.ForwardNative(context.Background(), c, account, "gemini-2.5-pro", action, stream, geminiCacheTestBody("same question"))
							require.NoError(t, err)
							usage = result.Usage
							wire := strings.TrimPrefix(strings.TrimSpace(rec.Body.String()), "data: ")
							require.EqualValues(t, usage.InputTokens+usage.CacheReadInputTokens, gjson.Get(wire, "usageMetadata.promptTokenCount").Int())
							require.EqualValues(t, usage.OutputTokens, gjson.Get(wire, "usageMetadata.candidatesTokenCount").Int())
						} else {
							var body map[string]any
							require.NoError(t, json.Unmarshal(buildMultiTurnBody("http-fixed", 4+turn), &body))
							body["stream"] = stream
							payload, err := json.Marshal(body)
							require.NoError(t, err)
							p := cachePlanForProtocol(context.Background(), account, group, payload, "claude-sonnet-4-6", "anthropic_messages", 25000)
							setCachePlanContext(c, p)
							resp, err := server.Client().Get(fmt.Sprintf("%s/anthropic?stream=%v", server.URL, stream))
							require.NoError(t, err)
							svc := newToolNameSplitGatewayService()
							if stream {
								result, err := svc.handleStreamingResponse(context.Background(), resp, c, account, time.Now(), "claude-sonnet-4-6", "claude-sonnet-4-6", false)
								require.NoError(t, err)
								usage = *result.usage
							} else {
								result, err := svc.handleNonStreamingResponse(context.Background(), resp, c, account, "claude-sonnet-4-6", "claude-sonnet-4-6")
								require.NoError(t, err)
								usage = *result
							}
							require.NoError(t, resp.Body.Close())
							if !stream {
								require.EqualValues(t, usage.InputTokens, gjson.GetBytes(rec.Body.Bytes(), "usage.input_tokens").Int())
								require.EqualValues(t, usage.OutputTokens, gjson.GetBytes(rec.Body.Bytes(), "usage.output_tokens").Int())
							}
						}
						require.Positive(t, usage.InputTokens)
						require.Positive(t, usage.OutputTokens)
						require.NotNil(t, usage.rawUsage)
						b, err := json.Marshal(struct {
							Wire  string
							Usage UsageTokens
							Raw   RawUsageSnapshot
						}{rec.Body.String(), usage.billingUsageTokens(), *usage.rawUsage})
						require.NoError(t, err)
						observations = append(observations, string(b))
					}
					return observations
				}
				require.Equal(t, run(original), run(after), "stream=%v 真实 HTTP mock 的 wire/原始/最终 usage 必须一致", stream)
			}
		})
	}
}

type simplificationHTTPClient struct {
	server string
	client *http.Client
}

func (h *simplificationHTTPClient) Do(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
	target, err := url.Parse(h.server)
	if err != nil {
		return nil, err
	}
	request := req.Clone(req.Context())
	request.URL.Scheme = target.Scheme
	request.URL.Host = target.Host
	request.Host = target.Host
	return h.client.Do(request)
}
func (h *simplificationHTTPClient) DoWithTLS(req *http.Request, proxy string, id int64, concurrency int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	return h.Do(req, proxy, id, concurrency)
}
