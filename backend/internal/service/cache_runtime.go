package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/anthropictokenizer"
	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	kiropkg "github.com/Wei-Shaw/sub2api/internal/pkg/kiro"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"go.uber.org/zap"
)

const (
	cacheDefaultTTL       = 5 * time.Minute
	cacheOneHourTTL       = time.Hour
	cacheMaxSupportedTTL  = time.Hour
	kiroTokensPerTool     = 150
	kiroTokensPerMessage  = 4
	cacheMinTokensDefault = 1024
	cacheMinTokensOpus    = 4096
	// cacheMinTokensGPT 与 default 同值但语义独立：1024 对齐 OpenAI 官方的最小
	// 缓存粒度，不应随 default 一起调整。见 minimumCacheableTokens。
	cacheMinTokensGPT        = 1024
	cachePrefixLookbackLimit = 10
	// Hard safety ceiling used when the model capability registry does not
	// provide a context window. Strategy values can further reduce it. Keep
	// this above the combined 700k read + 500k creation stress boundary; a
	// 1M ceiling would silently force the second bucket back toward 30k even
	// when the strategy explicitly allows a larger simulated input.
	cacheAbsoluteMaxInputTokens = 4_000_000
	// capJitterCapRatio 限制触顶抖动最多能把上报值拉低多少，取值对齐 kiro.rs
	// cap_jitter() 里的 `max_simulated_input_tokens * 0.08`
	// （src/anthropic/cache.rs:1053）。
	capJitterCapRatio = 0.08
)

type cacheEmulationUsage struct {
	InputTokens                int
	CacheReadInputTokens       int
	CacheCreationInputTokens   int
	CacheCreation5mInputTokens int
	CacheCreation1hInputTokens int
}

type cacheEntry struct {
	tokens             int
	ttl                time.Duration
	expiresAt          time.Time
	lastUsedAt         time.Time
	estimatedBytes     int64
	expireAfterIdleSec int
}

type cacheTracker struct {
	mu       sync.Mutex
	entries  map[uint64]map[[32]byte]cacheEntry
	controls map[uint64]cacheControlState
}

type cacheControlState struct {
	lastUsedAt              time.Time
	retention               time.Duration
	idleExpiryConfigured    bool
	idleExpirySeconds       int
	successfulRequests      int
	successfulSinceCreation int
	lastCreationAt          time.Time
	windowStart             time.Time
	windowTokens            int
	windowSeconds           int
	windowEvents            []cacheCreationWindowEvent
	// pendingCreationTokens mirrors kiro.rs's pending_creation_tokens:
	// creation suppressed by request spacing, the minimum delta, an event cap,
	// or the window budget is carried forward instead of being discarded.
	pendingCreationTokens int
	costDeficit           float64
}

type cacheCreationWindowEvent struct {
	at     time.Time
	tokens int
}

type cacheCreationControlDecision struct {
	enabled   bool
	attempted int
	allowed   int
}

var globalCacheTracker = &cacheTracker{
	entries:  make(map[uint64]map[[32]byte]cacheEntry),
	controls: make(map[uint64]cacheControlState),
}

// cacheEmulationPlan 把缓存估算拆成"计算"与"落盘"两步：prepare 阶段只读 tracker
// 得到估算结果，commit() 才会把本次前缀写入 tracker。调用方应在确认上游请求成功后
// 再 commit()，避免请求失败/未发出时就把内容错误标记为已缓存，污染下一次请求的估算。
type cacheEmulationPlan struct {
	preparedAccountID int64
	outputEvidence    *usageOutputEvidence
	guardOnly         bool
	emptyResponse     bool
	usage             *cacheEmulationUsage
	cacheKey          uint64
	profile           *cacheProfile
	remote            KiroCacheEmulationRemoteStore
	// nonStream 取自请求体的 stream 字段（缺失按非流式算，与各网关的默认一致）。
	// 只用来判断 skip_non_stream_usage_projection 是否命中：投影的调用点散落在
	// 二十来处流式/非流式处理函数里，在计划上记一次比逐个透传参数可靠。
	compensationPricing     *ModelPricing
	pricing                 *ModelPricing
	costFloor               float64
	costReported            float64
	projectionIneligible    bool
	nonStream               bool
	usagePolicy             CacheUsagePolicy
	creationControlDecision cacheCreationControlDecision
	creationControlKey      uint64
	highCacheComputed       *cacheEmulationUsage
	highCacheComputedTotal  int
	nativeLocalHighCache    bool
	nativeLocalSplitCache   bool
	nativeLocalCacheSource  bool
	nativeLocalRawInput     int
	nativeControlledWrite   int
	nativeFinalWrite        int
	highCacheTrackerUsage   *cacheEmulationUsage
	nativeSplitTrackerUsage *cacheEmulationUsage
	nativeSplitRatio        *float64
	nativeSplitControlled   *cacheEmulationUsage
	nativeSplitFinalWrite   int
	committed               atomic.Bool
}

// skipProjection 表示这次响应应当原样透传上游 usage：非流式拿得到完整 usage，
// 配了 skip_non_stream_usage_projection 的策略更希望不套缓存整形。
func (p *cacheEmulationPlan) skipProjection() bool {
	return p != nil && (p.projectionIneligible || p.nonStream && p.usagePolicy.SkipNonStreamUsageProjection)
}

// policyConfig 安全读取计划所属的策略配置。profile 在部分路径上可能为 nil
// （见 applyReportedInputWithoutCacheClaude 的显式判空），零值配置正好等于
// 「不强制档位 + 采信上游」，与优先级链的默认语义一致。
func (p *cacheEmulationPlan) policyConfig() CacheStrategyConfig {
	if p == nil || p.profile == nil {
		return CacheStrategyConfig{}
	}
	return p.profile.policy
}

func (p *cacheEmulationPlan) result() *cacheEmulationUsage {
	if p == nil {
		return nil
	}
	return p.usage
}

// usageSeed is request-scoped rather than conversation-scoped. cacheKey is
// intentionally stable for a conversation so the tracker can find its prefix,
// but using it alone for usage projection made every capped turn emit the same
// jittered number. Mixing the canonical request body keeps retries stable while
// allowing successive turns and independent sessions to vary.
func (p *cacheEmulationPlan) controlKey() uint64 {
	if p == nil {
		return 0
	}
	if p.creationControlKey != 0 {
		return p.creationControlKey
	}
	return p.cacheKey
}

func (p *cacheEmulationPlan) usageSeed() uint64 {
	if p == nil {
		return 0
	}
	return splitmix64(p.cacheKey ^ profileJitterSeed(p.profile))
}

func (p *cacheEmulationPlan) commit() {
	if p == nil || p.profile == nil || p.cacheKey == 0 || p.skipProjection() || p.emptyResponse {
		return
	}
	if p.usesNativeLocalCache() && !p.nativeLocalCacheSource {
		return
	}
	if !p.committed.CompareAndSwap(false, true) {
		return
	}
	globalCacheTracker.update(p.cacheKey, p.profile, p.remote)
	if normalizeCacheProtocol(p.policyConfig().Protocol) == PlatformAnthropic && p.policyConfig().Kind == CacheStrategyKindBounded && p.policyConfig().HitShaping.CostFloorTopUpInput && p.creationAllowed() {
		globalCacheTracker.mu.Lock()
		state := globalCacheTracker.controls[p.controlKey()]
		if p.costFloor > 0 {
			state.costDeficit = math.Min(math.Max(0, state.costDeficit+p.costFloor-p.costReported), math.Max(state.costDeficit, p.costFloor*100))
		}
		globalCacheTracker.controls[p.controlKey()] = state
		globalCacheTracker.mu.Unlock()
	}
	if p.nativeLocalSplitCache {
		p.commitNativeLocalSplitCreation()
	} else if p.highCacheComputed != nil {
		p.commitHighCacheCreation()
	} else if p.creationControlDecision.enabled {
		globalCacheTracker.recordSuccess(p.controlKey(), p.creationControlDecision.attempted,
			p.creationControlDecision.allowed)
	}
}

func projectClaudeUsage(dst *ClaudeUsage, simulated *cacheEmulationUsage, policy CacheUsagePolicy, seed uint64, requestInput ...int) {
	if dst == nil || !policy.Enabled {
		return
	}
	rawInput, rawOutput := dst.InputTokens, dst.OutputTokens
	upstreamReadEvidence := dst.CacheReadInputTokens > 0
	// 默认「挂了生效的缓存策略 ⇒ 强制整形」：上报曲线由策略决定，不能因为上游某一档
	// 突然开始下发 cache 字段就断档（Kiro FREE 不发、付费档未知）。
	//
	// 但 preserve_upstream_cache_usage 开着时，这条默认让位于上游真值。此前这里写的是
	// `simulated == nil && policy.Preserve...`，而挂了策略 simulated 必然非 nil，于是开关
	// 恒不生效 —— UI 上的「优先保留上游缓存 usage」是个死开关。实测上游下发 0/0/21 的那轮
	// 被报成 19/0/5300（253x）。开关既然暴露给运维，就得真的能把真值放出来。
	//
	// 再让位一层：上游 usage 是「计费口径」时不能采信（判据见
	// upstreamUsageIsBillingScale）。Kiro 系上游折价后的三个字段之和只有真实 prompt
	// 的三分之一，采信它会把上下文规模连带计费一起缩掉三分之二。
	hadCacheEvidence := upstreamCacheUsageIsTrustworthy(policy.PreserveUpstreamCacheUsage, dst.UpstreamBillingScale) &&
		(dst.CacheReadInputTokens > 0 || dst.CacheCreationInputTokens > 0 ||
			dst.CacheCreation5mTokens > 0 || dst.CacheCreation1hTokens > 0)
	if !hadCacheEvidence && simulated != nil {
		dst.InputTokens = simulated.InputTokens
		dst.CacheReadInputTokens = simulated.CacheReadInputTokens
		dst.CacheCreationInputTokens = simulated.CacheCreationInputTokens
		dst.CacheCreation5mTokens = simulated.CacheCreation5mInputTokens
		dst.CacheCreation1hTokens = simulated.CacheCreation1hInputTokens
	}
	if !hadCacheEvidence && simulated != nil {
		rawInput = 0
	}
	if !hadCacheEvidence && len(requestInput) > 0 && requestInput[0] > 0 {
		rawInput = requestInput[0]
		if simulated == nil {
			dst.InputTokens = rawInput
			dst.CacheReadInputTokens, dst.CacheCreationInputTokens = 0, 0
			dst.CacheCreation5mTokens, dst.CacheCreation1hTokens = 0, 0
		}
	}
	if !hadCacheEvidence && len(requestInput) > 0 && requestInput[0] > 0 {
		if policy.CacheRead.Mode == CacheUsageFieldRaw {
			dst.CacheReadInputTokens = 0
		}
		if policy.CacheCreation.Mode == CacheUsageFieldRaw {
			dst.CacheCreationInputTokens, dst.CacheCreation5mTokens, dst.CacheCreation1hTokens = 0, 0, 0
		}
		applyUsageProjectionClaude(dst, rawInput, rawOutput, policy, seed, upstreamReadEvidence || dst.CacheReadInputTokens > 0)
		return
	}
	applyUsageProjectionClaude(dst, rawInput, rawOutput, policy, seed, upstreamReadEvidence || dst.CacheReadInputTokens > 0)
}

func projectOpenAIUsage(dst *OpenAIUsage, simulated *cacheEmulationUsage, policy CacheUsagePolicy, seed uint64) {
	if dst == nil || !policy.Enabled {
		return
	}
	rawInput, rawOutput := dst.InputTokens, dst.OutputTokens
	upstreamReadEvidence := dst.CacheReadInputTokens > 0
	// 与 projectClaudeUsage 同理：默认强制整形，preserve 开着、上游确有 cache 字段
	// 且那份 usage 不是计费口径时才让位于真值，见那边的说明。
	hadCacheEvidence := upstreamCacheUsageIsTrustworthy(policy.PreserveUpstreamCacheUsage, dst.UpstreamBillingScale) &&
		(dst.CacheReadInputTokens > 0 || dst.CacheCreationInputTokens > 0)
	if !hadCacheEvidence && simulated != nil {
		dst.InputTokens = simulated.InputTokens + simulated.CacheReadInputTokens + simulated.CacheCreationInputTokens
		dst.CacheReadInputTokens = simulated.CacheReadInputTokens
		dst.CacheCreationInputTokens = simulated.CacheCreationInputTokens
	}
	if !hadCacheEvidence && simulated != nil {
		rawInput = 0
	}
	applyUsageProjectionOpenAI(dst, rawInput, rawOutput, policy, seed, upstreamReadEvidence || dst.CacheReadInputTokens > 0)
}

func applyUsageProjectionClaude(dst *ClaudeUsage, rawInput, rawOutput int, policy CacheUsagePolicy, seed uint64, hadReadEvidence bool, totalSnapshot ...int) {
	total := max(dst.InputTokens, 0) + max(dst.CacheReadInputTokens, 0) + max(dst.CacheCreationInputTokens, 0)
	if len(totalSnapshot) > 0 {
		total = max(totalSnapshot[0], 0)
	}
	if (policy.Input.Mode == CacheUsageFieldRaw || policy.Input.Mode == CacheUsageFieldSampleMax || policy.Input.Mode == CacheUsageFieldSampleTarget) && rawInput > 0 {
		dst.InputTokens = rawInput
	}
	if policy.Output.Mode == CacheUsageFieldRaw && rawOutput > 0 {
		dst.OutputTokens = rawOutput
	}
	dst.OutputTokens = sampleUsageField(policy.Output, dst.OutputTokens, *dst, total, policy, seed, 0x6d2b79f5aa5421d1)
	if policy.OutputGuardOn() {
		if policy.OutputUpliftOn() && dst.OutputTokens > policy.OutputUpliftMinTokens {
			dst.OutputTokens = compensationScale(dst.OutputTokens, 1+float64(min(policy.OutputUpliftPercent, 200))/100)
		}
		dst.OutputTokens = sourceFinalCap(dst.OutputTokens, policy.FinalOutputMaxTokens, policy.FinalOutputJitterMinTokens, policy.FinalOutputJitterMaxTokens, policy, *dst, total, seed, 0xb31a126953f09d41)
	}
	dst.CacheReadInputTokens = sampleUsageField(policy.CacheRead, dst.CacheReadInputTokens, *dst, total, policy, seed, 0x94d049bb133111eb)
	dst.CacheCreationInputTokens = sampleUsageCreation(policy.CacheCreation, *dst, total, seed)
	dst.CacheCreation5mTokens, dst.CacheCreation1hTokens = sourceCreationBreakdown(dst.CacheCreation5mTokens, dst.CacheCreation1hTokens, dst.CacheCreationInputTokens)
	current := dst.InputTokens
	dst.InputTokens = sampleUsageField(policy.Input, current, *dst, total, policy, seed, 0xa24baed4963ee407)
	if dst.InputTokens < current && policy.Input.MoveDeltaToCacheRead {
		delta := current - dst.InputTokens
		if hadReadEvidence || dst.CacheReadInputTokens > 0 {
			dst.CacheReadInputTokens += delta
		} else {
			dst.CacheCreationInputTokens += delta
			dst.CacheCreation5mTokens += delta
		}
	}
	applySourceCacheGuards(dst, policy, total, seed)
}

func applyUsageProjectionOpenAI(dst *OpenAIUsage, rawInput, rawOutput int, policy CacheUsagePolicy, seed uint64, hadReadEvidence bool) {
	usage := ClaudeUsage{InputTokens: max(dst.InputTokens-dst.CacheReadInputTokens-dst.CacheCreationInputTokens, 0), OutputTokens: dst.OutputTokens, CacheReadInputTokens: dst.CacheReadInputTokens, CacheCreationInputTokens: dst.CacheCreationInputTokens, CacheCreation5mTokens: dst.CacheCreation5mTokens, CacheCreation1hTokens: dst.CacheCreation1hTokens}
	rawUncached := max(rawInput-dst.CacheReadInputTokens-dst.CacheCreationInputTokens, 0)
	applyUsageProjectionClaude(&usage, rawUncached, rawOutput, policy, seed, hadReadEvidence)
	dst.InputTokens = saturatingAddInt(usage.InputTokens, saturatingAddInt(usage.CacheReadInputTokens, usage.CacheCreationInputTokens))
	dst.OutputTokens, dst.CacheReadInputTokens, dst.CacheCreationInputTokens = usage.OutputTokens, usage.CacheReadInputTokens, usage.CacheCreationInputTokens
	dst.CacheCreation5mTokens, dst.CacheCreation1hTokens = usage.CacheCreation5mTokens, usage.CacheCreation1hTokens
}

// The jittered ceiling is effective before the value reaches the nominal cap,
// matching the source final guards. Smaller values remain unchanged.
func applyFinalCapWithJitter(value, capTokens, jitterMin, jitterMax int, seed uint64) int {
	if capTokens <= 0 {
		return value
	}
	jitterMin, jitterMax = normalizeFinalCapJitter(capTokens, jitterMin, jitterMax)
	if jitterMax <= 0 {
		return min(value, capTokens)
	}
	return min(value, max(capTokens-jitterWithin(jitterMin, jitterMax, seed), 1))
}

func projectUsageFieldWithRaw(policy CacheUsageFieldPolicy, current, raw int, seed uint64) int {
	if policy.Mode == CacheUsageFieldRaw && raw > 0 {
		current = raw
	}
	return projectUsageField(policy, current, seed)
}

func projectUsageField(policy CacheUsageFieldPolicy, current int, seed uint64) int {
	usage := ClaudeUsage{InputTokens: current}
	return sampleUsageField(policy, current, usage, current, CacheUsagePolicy{Input: policy}, seed, 0xa24baed4963ee407)
}

// projectCacheCreationField implements kiro.rs's sample-target creation
// projection. Unlike a generic field target, cache creation is sampled from
// different percentage buckets depending on whether this request also hit an
// existing cache prefix; a cache hit may legitimately report zero creation.
func projectCacheCreationField(policy CacheUsageFieldPolicy, current, cacheRead int, seed uint64) int {
	usage := ClaudeUsage{CacheCreationInputTokens: max(current, 0), CacheReadInputTokens: max(cacheRead, 0), CacheCreation5mTokens: max(current, 0)}
	return sampleUsageCreation(policy, usage, max(current, 0)+max(cacheRead, 0), seed)
}

func safeScaledTokenLimit(target int, multiplier float64) int {
	target = max(target, 0)
	if target == 0 {
		return 0
	}
	if math.IsNaN(multiplier) || math.IsInf(multiplier, 0) || multiplier <= 0 {
		multiplier = 1
	}
	scaled := float64(target) * multiplier
	if scaled >= float64(int(^uint(0)>>1)) {
		return int(^uint(0) >> 1)
	}
	return max(int(math.Round(scaled)), target)
}

func percentOfTokens(value, percent int) int {
	if value <= 0 || percent <= 0 {
		return 0
	}
	return int((int64(value) * int64(percent)) / 100)
}

func sampleTokenRange(random uint64, low, high, effectiveMax int) int {
	effectiveMax = max(effectiveMax, 1)
	low = min(max(low, 1), effectiveMax)
	high = min(max(high, 1), effectiveMax)
	if low > high {
		low, high = 1, effectiveMax
	}
	return low + int(random%uint64(high-low+1))
}

func cacheMinInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func cacheMaxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func capCacheCreationBreakdown(cache5m, cache1h, total int) (int, int) {
	total = cacheMaxInt(total, 0)
	cache5m = cacheMinInt(cacheMaxInt(cache5m, 0), total)
	cache1h = cacheMinInt(cacheMaxInt(cache1h, 0), total-cache5m)
	if cache5m+cache1h < total && cache5m == 0 && cache1h == 0 {
		cache5m = total
	}
	return cache5m, cache1h
}

func splitmix64(v uint64) uint64 {
	v += 0x9e3779b97f4a7c15
	v = (v ^ (v >> 30)) * 0xbf58476d1ce4e5b9
	v = (v ^ (v >> 27)) * 0x94d049bb133111eb
	return v ^ (v >> 31)
}

func cacheGroupFromContext(c *gin.Context, account *Account) *Group {
	if c != nil {
		if value, ok := c.Get("sub2api.group"); ok {
			if group, ok := value.(*Group); ok && group != nil {
				return group
			}
		}
		// SetCacheGroupContext 只有 OpenAI 兼容层的三个 handler 会调用，Anthropic 原生
		// 路由从不写 gin key。分组其实一直在 request context 里（鉴权中间件的
		// setGroupContext 写入 ctxkey.Group），这里兜底读它，否则所有 Anthropic 请求
		// 都会被当成「没有分组」⇒ 强制整形静默失效。
		if c.Request != nil {
			if group, ok := c.Request.Context().Value(ctxkey.Group).(*Group); ok && group != nil {
				return group
			}
		}
	}
	if account != nil {
		for _, group := range account.Groups {
			if group != nil {
				return group
			}
		}
	}
	return nil
}

func cachePlanFromContext(c *gin.Context) *cacheEmulationPlan {
	if c == nil {
		return nil
	}
	if value, ok := c.Get(cachePlanContextKey); ok {
		if plan, ok := value.(*cacheEmulationPlan); ok {
			return plan
		}
	}
	return nil
}

func setCachePlanContext(c *gin.Context, plan *cacheEmulationPlan) {
	if c == nil {
		return
	}
	if plan == nil {
		c.Set(cachePlanContextKey, (*cacheEmulationPlan)(nil))
		return
	}
	c.Set(cachePlanContextKey, plan)
	if observer := upstreamResponseModelObserverFromContext(c); observer != nil {
		plan.outputEvidence = &observer.outputEvidence
	}
}

const cachePlanContextKey = "sub2api.cache_plan"

// SetCacheGroupContext records the group selected by the request router. OpenAI
// compatibility services do not receive a group argument in their public API,
// so handlers must set this immediately after authenticating the API key.
func SetCacheGroupContext(c *gin.Context, group *Group) {
	if c == nil {
		return
	}
	if group == nil {
		c.Set("sub2api.group", (*Group)(nil))
		return
	}
	c.Set("sub2api.group", group)
}

const cachePricingContextKey = "sub2api.cache_pricing"

// SetCachePricingContext supplies the same catalog used to bill this request.
func (s *GatewayService) SetCachePricingContext(c *gin.Context) {
	if s != nil && c != nil {
		c.Set(cachePricingContextKey, s.billingService)
	}
}

// cachePlanForProtocol prepares a group-bound plan for any Claude Code
// compatible protocol. It intentionally has no Kiro-specific behavior; the
// historical method names remain only for source compatibility with existing
// callers and tests.
func cachePlanForProtocol(ctx context.Context, account *Account, group *Group, body []byte, model, protocol string, inputTokens int) *cacheEmulationPlan {
	return prepareProtocolCachePlan(&GatewayService{}, ctx, account, group, body, model, protocol, inputTokens)
}

func prepareCachePlanForContext(ctx context.Context, c *gin.Context, account *Account, group *Group, body []byte, model, protocol string, inputTokens int, services ...*GatewayService) (plan *cacheEmulationPlan) {
	if group != nil && group.CacheStrategyID != nil && effectiveCacheStrategyForGroup(group) == nil {
		setCachePlanContext(c, nil)
		return nil
	}
	if existing := cachePlanFromContext(c); existing != nil {
		if account == nil || existing.preparedAccountID == 0 || existing.preparedAccountID == account.ID {
			return existing
		}
		setCachePlanContext(c, nil)
	}
	// 缓存是旁路能力：策略配置再离谱、请求体再畸形，都不能让用户的请求失败。
	// 出问题就降级成「这次不用缓存」，正常转发。
	defer func() {
		if r := recover(); r != nil {
			logger.L().Error("cache plan panicked; forwarding without cache",
				zap.Any("panic", r), zap.String("model", model), zap.String("protocol", protocol))
			plan = nil
			setCachePlanContext(c, nil)
		}
	}()
	if c != nil {
		c.Set(cacheRequestProtocolKey, protocol)
	}
	svc := &GatewayService{}
	if c != nil {
		if value, ok := c.Get(cachePricingContextKey); ok {
			svc.billingService, _ = value.(*BillingService)
		}
	}
	if len(services) > 0 && services[0] != nil {
		svc = services[0]
	}
	plan = prepareProtocolCachePlan(svc, ctx, account, group, body, model, protocol, inputTokens)
	if plan == nil {
		if cfg, enabled := effectiveCacheStrategyConfig(group); enabled && cacheProtocolMatches(cfg.Protocol, protocol) {
			plan = &cacheEmulationPlan{profile: &cacheProfile{model: model, rawBody: append([]byte(nil), body...), policy: cfg, protocolFamily: protocol}, usagePolicy: cfg.Usage, nonStream: !requestBodyWantsStream(body)}
		}
	}
	if plan == nil && group != nil && group.CacheStrategyID != nil {
		if strategy := effectiveCacheStrategyForGroup(group); strategy != nil {
			if cfg := strategy.Config; cacheProtocolMatches(cfg.Protocol, protocol) {
				plan = &cacheEmulationPlan{profile: &cacheProfile{model: model, rawBody: append([]byte(nil), body...), policy: cfg, protocolFamily: protocol}, guardOnly: true, nonStream: !requestBodyWantsStream(body)}
			}
		}
	}
	if plan != nil && account != nil {
		plan.preparedAccountID = account.ID
		if account.Platform == PlatformKiro && protocol == "anthropic_messages" {
			cfg := plan.policyConfig()
			plan.nativeLocalHighCache = usesHighCacheTarget(cfg)
			plan.nativeLocalSplitCache = cfg.Kind == CacheStrategyKindToolPlus || cfg.Kind == CacheStrategyKindStableSegment
		}
	}
	if plan != nil && plan.profile != nil {
		if plan.profile.model == "" {
			plan.profile.model = model
		}
		if plan.profile.runtimeInputTokens <= 0 {
			plan.profile.runtimeInputTokens = max(inputTokens, 0)
		}
		attachCompensationPricing(plan, svc, model)
	}
	setCachePlanContext(c, plan)
	return plan
}

// mergeAndCommitCachePlan merges synthetic buckets only when the upstream did
// not provide authoritative cache usage, then records the prefix after a
// complete successful response. Callers must pass success=false for stream
// interruption, client cancellation, missing terminal events, or upstream
// errors.
func mergeAndCommitCachePlan(c *gin.Context, usage *ClaudeUsage, success bool) {
	plan := cachePlanFromContext(c)
	// usage 改写发生在响应即将返回给客户端时，此处 panic 会毁掉一个本已成功的请求。
	// 宁可这次不上报缓存字段，也不能让请求失败。
	defer func() {
		if r := recover(); r != nil {
			logger.L().Error("cache usage merge panicked; returning upstream usage as-is",
				zap.Any("panic", r))
		}
	}()
	if plan == nil {
		// 分组挂了生效的缓存策略 ⇒ 强制整形。建不出缓存档案（无会话标识、断点全被
		// min_cacheable_tokens 卡掉、请求体畸形）不等于「这个分组不整形」，那会让
		// 大量真实流量绕过策略、上报原始上游数字。缓存字段保持 0（诚实：确实没缓存），
		// 但 input/output 仍按策略投影。
		applyUsagePolicyWithoutPlanClaude(c, usage)
		return
	}
	if usage != nil {
		plan.projectClaude(usage)
	}
	markEmptyUsageResponse(c, usage)
	if success {
		commitCachePlan(c)
	}
}

func commitCachePlan(c *gin.Context) {
	if c != nil && c.Request != nil && c.Request.Context().Err() != nil {
		return
	}
	if plan := cachePlanFromContext(c); plan != nil {
		plan.commit()
	}
}

func mergeAndCommitOpenAICachePlan(c *gin.Context, usage *OpenAIUsage, success bool) {
	plan := cachePlanFromContext(c)
	if plan == nil {
		// 与 mergeAndCommitCachePlan 同理：挂了生效策略就一定整形。
		applyUsagePolicyWithoutPlanOpenAI(c, usage)
		return
	}
	if usage != nil {
		plan.projectOpenAI(usage)
	}
	if usage != nil && usage.rawUsage.isEmptyResponse() {
		markEmptyUsageResponse(c, &ClaudeUsage{rawUsage: usage.rawUsage})
	}
	if success {
		commitCachePlan(c)
	}
}

// usagePolicyWithoutPlan 取出「没有缓存档案时」仍应生效的 usage 策略。
//
// 只有分组挂着一个**生效**的策略才返回 ok：未挂、禁用、策略被删（registry 查不到）、
// kind=disabled 四种情况都由 effectiveCacheStrategyConfig 归并成 enabled=false，
// 此时必须原样透传上游数字，不做任何整形。
func usagePolicyWithoutPlan(c *gin.Context) (CacheUsagePolicy, bool) {
	if c == nil {
		return CacheUsagePolicy{}, false
	}
	group := cacheGroupFromContext(c, nil)
	policy, enabled := effectiveCacheStrategyConfig(group)
	if !enabled || !policy.Usage.Enabled || !cacheProtocolMatches(policy.Protocol, cacheRequestProtocol(c)) {
		return CacheUsagePolicy{}, false
	}
	return policy.Usage, true
}

// usageSeedWithoutPlan 派生确定性种子，保证同一请求重试时上报值一致。
// 没有缓存档案可用，退而用请求路径与 request id 作为稳定来源。
func usageSeedWithoutPlan(c *gin.Context) uint64 {
	h := fnv.New64a()
	if c != nil {
		if c.Request != nil && c.Request.URL != nil {
			_, _ = h.Write([]byte(c.Request.URL.Path))
		}
		_, _ = h.Write([]byte(c.GetString("request_id")))
	}
	return splitmix64(h.Sum64())
}

// applyUsagePolicyWithoutPlanClaude 在没有缓存档案时仍按策略整形 input/output。
// 缓存字段保持上游原值（通常为 0）：确实没有缓存，不能凭空造出 cache_read。
func applyUsagePolicyWithoutPlanClaude(c *gin.Context, usage *ClaudeUsage) {
	if usage == nil {
		return
	}
	policy, ok := usagePolicyWithoutPlan(c)
	if !ok {
		return
	}
	usage.captureRawUsage()
	seed := usageSeedWithoutPlan(c)
	applyUsageProjectionClaude(usage, usage.InputTokens, usage.OutputTokens, policy, seed,
		claudeUsageHasCacheEvidence(usage))
	// 这条路径上缓存字段保持上游原值，档位本就与上游一致（第 2 级），无需改写。
	// 唯一例外是管理员配了强制档位（第 1 级），它必须压过上游。
	if cfg, enabled := effectiveCacheStrategyConfig(cacheGroupFromContext(c, nil)); enabled &&
		(cfg.ForcedTTLTier == CacheTTLTier5m || cfg.ForcedTTLTier == CacheTTLTier1h) {
		applyTTLTierToClaudeUsage(usage, cfg.ForcedTTLTier)
	}
}

func applyUsagePolicyWithoutPlanOpenAI(c *gin.Context, usage *OpenAIUsage) {
	if usage == nil {
		return
	}
	policy, ok := usagePolicyWithoutPlan(c)
	if !ok {
		return
	}
	usage.captureRawUsage()
	seed := usageSeedWithoutPlan(c)
	applyUsageProjectionOpenAI(usage, usage.InputTokens, usage.OutputTokens, policy, seed,
		openAIUsageHasCacheEvidence(usage))
}

func claudeUsageHasCacheEvidence(usage *ClaudeUsage) bool {
	return usage != nil && (usage.CacheReadInputTokens > 0 ||
		usage.CacheCreationInputTokens > 0 ||
		usage.CacheCreation5mTokens > 0 ||
		usage.CacheCreation1hTokens > 0)
}

func openAIUsageHasCacheEvidence(usage *OpenAIUsage) bool {
	return usage != nil && (usage.CacheReadInputTokens > 0 || usage.CacheCreationInputTokens > 0)
}

// When a strategy has no reportable cache bucket (for example a cold request
// with creation disabled), the profile still owns the configured input
// projection. Without this path, raw upstream input would bypass
// reported_input_min/max and make those settings no-ops on the first request.
func applyReportedInputWithoutCacheClaude(usage *ClaudeUsage, plan *cacheEmulationPlan) {
	if usage == nil || plan == nil || plan.profile == nil {
		return
	}
	if plan.profile.reportedInputTokens > 0 {
		usage.InputTokens = plan.profile.reportedInputTokens
	}
}

func applyReportedInputWithoutCacheOpenAI(usage *OpenAIUsage, plan *cacheEmulationPlan) {
	if usage == nil || plan == nil || plan.profile == nil {
		return
	}
	if plan.profile.reportedInputTokens > 0 {
		usage.InputTokens = plan.profile.reportedInputTokens
		usage.CacheReadInputTokens = 0
		usage.CacheCreationInputTokens = 0
	}
}

// constrainClaudeUsageTotal applies the profile's projected total cap after
// field-level sampling. Overflow is taken from creation first, then from the
// uncached input above the floor, and only last from cache reads — a read is
// evidence of an already-existing prefix.
//
// Restoring the uncached floor is the exception: it takes its room from
// cache_read first, see the comment on that branch.
func constrainClaudeUsageTotal(usage *ClaudeUsage, totalCap, minInput int) {
	if usage == nil || totalCap <= 0 {
		return
	}
	totalCap = max(totalCap, 0)
	usage.InputTokens = max(usage.InputTokens, 0)
	usage.CacheReadInputTokens = max(usage.CacheReadInputTokens, 0)
	usage.CacheCreationInputTokens = max(usage.CacheCreationInputTokens, 0)
	usage.CacheCreation5mTokens = max(usage.CacheCreation5mTokens, 0)
	usage.CacheCreation1hTokens = max(usage.CacheCreation1hTokens, 0)
	usage.CacheCreation5mTokens, usage.CacheCreation1hTokens = capCacheCreationBreakdown(
		usage.CacheCreation5mTokens, usage.CacheCreation1hTokens, usage.CacheCreationInputTokens,
	)
	minInput = min(max(minInput, 0), totalCap)
	total := usage.InputTokens + usage.CacheReadInputTokens + usage.CacheCreationInputTokens
	if total > totalCap {
		overflow := total - totalCap
		reduceCreation := min(overflow, usage.CacheCreationInputTokens)
		usage.CacheCreationInputTokens -= reduceCreation
		overflow -= reduceCreation
		if overflow > 0 {
			reduceInput := min(overflow, max(usage.InputTokens-minInput, 0))
			usage.InputTokens -= reduceInput
			overflow -= reduceInput
		}
		if overflow > 0 {
			usage.CacheReadInputTokens = max(usage.CacheReadInputTokens-overflow, 0)
		}
	}
	if usage.InputTokens < minInput {
		deficit := minInput - usage.InputTokens
		// 从 cache_read 里让位，而不是先砍 cache_creation，理由同
		// constrainReportedCacheUsage：连续会话里 read 早已占满上报总量，而每轮
		// 真实新增只有几百 token，先砍 creation 会把"本轮写入"这个事件整个抹掉，
		// 报成"全是命中"；少报一点 read 不会凭空捏造任何东西。
		reduceRead := min(deficit, usage.CacheReadInputTokens)
		usage.CacheReadInputTokens -= reduceRead
		deficit -= reduceRead
		if deficit > 0 {
			reduceCreation := min(deficit, usage.CacheCreationInputTokens)
			usage.CacheCreationInputTokens -= reduceCreation
		}
		usage.InputTokens = max(totalCap-usage.CacheReadInputTokens-usage.CacheCreationInputTokens, 0)
	}
	usage.CacheCreation5mTokens, usage.CacheCreation1hTokens = capCacheCreationBreakdown(
		usage.CacheCreation5mTokens, usage.CacheCreation1hTokens, usage.CacheCreationInputTokens,
	)
}

func constrainOpenAIUsageTotal(usage *OpenAIUsage, totalCap, minInput int) {
	if usage == nil || totalCap <= 0 {
		return
	}
	totalCap = max(totalCap, 0)
	usage.InputTokens = max(usage.InputTokens, 0)
	usage.CacheReadInputTokens = max(usage.CacheReadInputTokens, 0)
	usage.CacheCreationInputTokens = max(usage.CacheCreationInputTokens, 0)
	uncached := max(usage.InputTokens-usage.CacheReadInputTokens-usage.CacheCreationInputTokens, 0)
	minInput = min(max(minInput, 0), totalCap)
	if usage.InputTokens > totalCap {
		overflow := usage.InputTokens - totalCap
		reduceCreation := min(overflow, usage.CacheCreationInputTokens)
		usage.CacheCreationInputTokens -= reduceCreation
		overflow -= reduceCreation
		if overflow > 0 {
			reduceUncached := min(overflow, max(uncached-minInput, 0))
			uncached -= reduceUncached
			overflow -= reduceUncached
		}
		if overflow > 0 {
			usage.CacheReadInputTokens = max(usage.CacheReadInputTokens-overflow, 0)
		}
		usage.InputTokens = uncached + usage.CacheReadInputTokens + usage.CacheCreationInputTokens
	}
	if uncached < minInput {
		deficit := minInput - uncached
		// 让位顺序与 constrainClaudeUsageTotal 保持一致：先 read 再 creation。
		reduceRead := min(deficit, usage.CacheReadInputTokens)
		usage.CacheReadInputTokens -= reduceRead
		deficit -= reduceRead
		if deficit > 0 {
			reduceCreation := min(deficit, usage.CacheCreationInputTokens)
			usage.CacheCreationInputTokens -= reduceCreation
		}
		uncached = max(totalCap-usage.CacheReadInputTokens-usage.CacheCreationInputTokens, 0)
		usage.InputTokens = uncached + usage.CacheReadInputTokens + usage.CacheCreationInputTokens
	}
}

func commitOpenAICachePlan(c *gin.Context) {
	if plan := cachePlanFromContext(c); plan != nil {
		plan.commit()
	}
}

func (s *GatewayService) buildCacheEmulationUsage(ctx context.Context, account *Account, group *Group, body []byte, model string, inputTokens int) *cacheEmulationUsage {
	plan := s.prepareCacheEmulationUsage(ctx, account, group, body, model, inputTokens)
	plan.commit()
	return plan.result()
}

// effectiveMinCacheableTokens 解析「最小可缓存 token」门槛。
//
// 语义（与页面提示一致）：
//   - 未挂生效策略：按模型取硬编码兜底（opus 4096，其余 1024）。
//   - 策略显式配了正数：用该值。
//   - 策略配了 0：不设门槛。0 曾经被当成「没填」而回退到硬编码兜底 —— 在 opus 上
//     反而收紧到 4096，与「0 = 不限制」的直觉完全相反，且该门槛一旦卡住全部断点
//     会让整条策略静默失效（buildCacheProfile* 返回 false → 无 plan）。
func effectiveMinCacheableTokens(group *Group, model string) int {
	policy, enabled := effectiveCacheStrategyConfig(group)
	if !enabled {
		return minimumCacheableTokens(model)
	}
	if policy.MinCacheableTokens < 0 {
		return minimumCacheableTokens(model)
	}
	return cacheModelMinimum(policy, model)
}

// Generic k1 profiles require a breakpoint, but apply the minimum to their full target later.
func cacheProfileBuildMinimum(group *Group, model string) int {
	policy, enabled := effectiveCacheStrategyConfig(group)
	if enabled && (policy.Kind == CacheStrategyKindPrefix || policy.Kind == CacheStrategyKindBounded) {
		return 0
	}
	return effectiveMinCacheableTokens(group, model)
}

func (s *GatewayService) prepareCacheEmulationUsage(ctx context.Context, account *Account, group *Group, body []byte, model string, inputTokens int) *cacheEmulationPlan {
	if cfg, enabled := effectiveCacheStrategyConfig(group); enabled && (cfg.Kind == CacheStrategyKindUsageMultiplier || cfg.Kind == CacheStrategyKindUsageScale) && cacheProtocolMatches(cfg.Protocol, "anthropic_messages") {
		return usageMultiplierPlan(cfg, body, model, "anthropic_messages")
	}
	if cfg, enabled := effectiveCacheStrategyConfig(group); enabled && normalizeCacheProtocol(cfg.Protocol) != PlatformAnthropic {
		return nil
	}
	NormalizeGroupRuntimeFields(group)
	if group == nil || account == nil || account.ID <= 0 || len(body) == 0 {
		return nil
	}
	minCacheable := cacheProfileBuildMinimum(group, model)
	policy, enabled := effectiveCacheStrategyConfig(group)
	var profile *cacheProfile
	var ok bool
	if enabled {
		// handlers::cache_route_for_local_request and external usage_projection
		// both keep the official model minimum when strict checking is disabled.
		eligibility, valid := buildK1HighCacheProfile(body, model, inputTokens)
		strict := policy.Usage.StrictCacheEligibilityNonStream
		if requestBodyWantsStream(body) {
			strict = policy.Usage.StrictCacheEligibilityStream
		}
		if !valid || !requestQualifiesForPromptCacheMode(eligibility, strict) {
			return &cacheEmulationPlan{profile: &cacheProfile{model: model, policy: policy, rawBody: body}, usagePolicy: policy.Usage, projectionIneligible: true, nonStream: !requestBodyWantsStream(body)}
		}
		if policy.Kind == CacheStrategyKindPrefix || policy.Kind == CacheStrategyKindBounded {
			profile, ok = eligibility, true
		}
	}
	if enabled && (policy.Kind == CacheStrategyKindPrefix || policy.Kind == CacheStrategyKindBounded) {
		if profile == nil {
			profile, ok = buildK1HighCacheProfile(body, model, inputTokens)
		}
	} else if enabled && (policy.Kind == CacheStrategyKindToolPlus || account.Platform == PlatformKiro && policy.Kind == CacheStrategyKindStableSegment) {
		profile, ok = buildNativeSplitProfile(body, model, inputTokens, policy)
	} else {
		profile, ok = buildCacheProfileWithMin(ctx, s.kiroMeteringAlgorithm(ctx), body, model, inputTokens, minCacheable)
	}
	if !ok {
		return cacheIneligiblePlan(group, body)
	}
	profile.rawBody = append([]byte(nil), body...)
	profile.protocolFamily = "anthropic_messages"
	return s.prepareCacheEmulationPlanFromProfile(ctx, account, group, profile, inputTokens)
}

func (s *GatewayService) prepareResponsesCacheUsage(ctx context.Context, account *Account, group *Group, body []byte, model string, inputTokens int) *cacheEmulationPlan {
	if cfg, enabled := effectiveCacheStrategyConfig(group); enabled && (cfg.Kind == CacheStrategyKindUsageMultiplier || cfg.Kind == CacheStrategyKindUsageScale) && cacheProtocolMatches(cfg.Protocol, "openai_responses") {
		return usageMultiplierPlan(cfg, body, model, "openai_responses")
	}
	if cfg, enabled := effectiveCacheStrategyConfig(group); enabled && normalizeCacheProtocol(cfg.Protocol) != PlatformAnthropic {
		return nil
	}
	NormalizeGroupRuntimeFields(group)
	if group == nil || account == nil || account.ID <= 0 || len(body) == 0 {
		return nil
	}
	minCacheable := cacheProfileBuildMinimum(group, model)
	profile, ok := buildResponsesCacheProfileWithMin(ctx, body, model, inputTokens, minCacheable)
	if !ok {
		return cacheIneligiblePlan(group, body)
	}
	profile.rawBody = append([]byte(nil), body...)
	profile.protocolFamily = "openai_responses"
	return s.prepareCacheEmulationPlanFromProfile(ctx, account, group, profile, inputTokens)
}

func (s *GatewayService) prepareChatCompletionsCacheUsage(ctx context.Context, account *Account, group *Group, body []byte, model string, inputTokens int) *cacheEmulationPlan {
	if cfg, enabled := effectiveCacheStrategyConfig(group); enabled && (cfg.Kind == CacheStrategyKindUsageMultiplier || cfg.Kind == CacheStrategyKindUsageScale) && cacheProtocolMatches(cfg.Protocol, "openai_chat_completions") {
		return usageMultiplierPlan(cfg, body, model, "openai_chat_completions")
	}
	if cfg, enabled := effectiveCacheStrategyConfig(group); enabled && normalizeCacheProtocol(cfg.Protocol) != PlatformAnthropic {
		return nil
	}
	NormalizeGroupRuntimeFields(group)
	if group == nil || account == nil || account.ID <= 0 || len(body) == 0 {
		return nil
	}
	minCacheable := cacheProfileBuildMinimum(group, model)
	profile, ok := buildChatCompletionsCacheProfileWithMin(ctx, body, model, inputTokens, minCacheable)
	if !ok {
		return cacheIneligiblePlan(group, body)
	}
	profile.rawBody = append([]byte(nil), body...)
	effectiveInputTokens := inputTokens
	if effectiveInputTokens <= 0 {
		effectiveInputTokens = profile.totalInputTokens
	}
	profile.protocolFamily = "openai_chat_completions"
	return s.prepareCacheEmulationPlanFromProfile(ctx, account, group, profile, effectiveInputTokens)
}

func (s *GatewayService) prepareCacheEmulationPlanFromProfile(ctx context.Context, account *Account, group *Group, profile *cacheProfile, inputTokens int) *cacheEmulationPlan {
	if group == nil || account == nil || account.ID <= 0 || profile == nil {
		return nil
	}
	policy, enabled := effectiveCacheStrategyConfig(group)
	if !enabled || !cacheProtocolMatches(policy.Protocol, profile.protocolFamily) {
		return nil
	}
	profile.policy = policy
	profile.nativeLocalSplit = account.Platform == PlatformKiro && profile.protocolFamily == "anthropic_messages" && (policy.Kind == CacheStrategyKindToolPlus || policy.Kind == CacheStrategyKindStableSegment)
	stream := requestBodyWantsStream(profile.rawBody)
	strict := policy.Usage.StrictCacheEligibilityNonStream
	if stream {
		strict = policy.Usage.StrictCacheEligibilityStream
	}
	if strict && profile.protocolFamily != "anthropic_messages" && !requestQualifiesForPromptCache(profile) {
		return &cacheEmulationPlan{profile: profile, usagePolicy: policy.Usage, projectionIneligible: true, nonStream: !stream}
	}
	profile.policyEnabled = true
	applyCacheStrategyToProfile(profile, policy, modelFromProfile(profile))
	profile.minCacheable = cacheModelMinimum(policy, profile.model)
	var apiKeyID int64
	if ctx != nil {
		apiKeyID, _ = ctx.Value(ctxkey.APIKeyID).(int64)
	}
	scopeClient := ctx != nil && account.Platform == PlatformKiro && s.settingService != nil && s.settingService.IsGatewayKiroCacheScopeClientEnabled(ctx)
	cacheKey := cacheStrategyCacheKey(account, group, profile.protocolFamily, profile.model, profile.rawBody, scopeClient, apiKeyID)
	if cacheKey == 0 {
		return nil
	}
	creationControlKey := cacheKey
	if usesHighCacheTarget(policy) {
		creationControlKey = cacheCreationControlKey(account, group, profile.protocolFamily, profile.model, profile.rawBody, scopeClient, apiKeyID)
	}
	var remote KiroCacheEmulationRemoteStore
	if account.Platform == PlatformKiro && policy.Kind != CacheStrategyKindStableSegment {
		remote = s.kiroCacheEmulationRemoteStore()
	}
	result := globalCacheTracker.compute(ctx, remote, cacheKey, profile)
	if result == nil {
		return nil
	}
	var nativeSplitTrackerUsage *cacheEmulationUsage
	var nativeSplitRatio *float64
	if profile.nativeLocalSplit {
		candidate := *result
		nativeSplitTrackerUsage = &candidate
		ratio := profile.nativeSplitCoveredRatio()
		nativeSplitRatio = &ratio
	}
	rawReadTokens := result.CacheReadInputTokens
	rawCreationTokens := result.CacheCreationInputTokens
	// Hard per-request limits govern the actual state transition: they decide how
	// much of the prefix may be written at all, so the commit profile is trimmed
	// to the same boundary.
	if policy.MaxNewCreationTokensPerRequest > 0 && rawCreationTokens > policy.MaxNewCreationTokensPerRequest {
		rawCreationTokens = policy.MaxNewCreationTokensPerRequest
	}
	if !policy.IncrementalCreateEnabled && rawReadTokens > 0 {
		rawCreationTokens = 0
	}
	// The write set is chosen from the full candidate, *before* creation control
	// runs. Creation control shapes what gets reported, not whether the prefix
	// advances — the same split 2ue_kiro.rs makes in with_allowed_creation().
	//
	// Doing it the other way round deadlocks. Auto-derived breakpoints move to a
	// new position every turn, so a suppressed creation leaves the turn with no
	// committed breakpoint at all; the next turn finds nothing to read, produces
	// another suppressed creation, and cache_read stays 0 for the whole
	// conversation. Both the minimum interval and the per-event cap trigger this.
	committedCreationTokens := limitCacheProfileWriteSet(profile, rawReadTokens, rawCreationTokens)
	if profile.nativeLocalSplit {
		nativeSplitTrackerUsage.CacheCreationInputTokens = rawCreationTokens
		nativeSplitTrackerUsage.CacheCreation5mInputTokens, nativeSplitTrackerUsage.CacheCreation1hInputTokens = sourceCapCacheCreationBreakdown(nativeSplitTrackerUsage.CacheCreation5mInputTokens, nativeSplitTrackerUsage.CacheCreation1hInputTokens, rawCreationTokens)
		plan := &cacheEmulationPlan{usage: result, cacheKey: cacheKey, profile: profile, remote: remote, usagePolicy: policy.Usage,
			nonStream: !requestBodyWantsStream(profile.rawBody), creationControlKey: creationControlKey,
			nativeLocalSplitCache: true, nativeSplitTrackerUsage: nativeSplitTrackerUsage, nativeSplitRatio: nativeSplitRatio}
		if s.billingService != nil {
			resolver := NewModelPricingResolver(s.channelService, s.billingService)
			if resolved := resolver.Resolve(ctx, PricingInput{Model: profile.model, GroupID: &group.ID, Group: group}); resolved != nil {
				plan.pricing = resolver.GetIntervalPricing(resolved, profile.runtimeInputTokens)
			}
		}
		return plan
	}
	if profile.nativeSourceProfile && !profile.nativeLocalSplit {
		candidate := *result
		candidate.CacheCreationInputTokens = rawCreationTokens
		candidate.CacheCreation5mInputTokens, candidate.CacheCreation1hInputTokens = sourceCapCacheCreationBreakdown(candidate.CacheCreation5mInputTokens, candidate.CacheCreation1hInputTokens, rawCreationTokens)
		ratio := profile.nativeSplitCoveredRatio()
		converted := sourceSplitCacheUsage(candidate, profile.runtimeInputTokens, &ratio, profile.runtimeInputTokens)
		result = &converted
		rawReadTokens, rawCreationTokens = converted.CacheReadInputTokens, converted.CacheCreationInputTokens
		committedCreationTokens = rawCreationTokens
	}
	controlUsage := &cacheEmulationUsage{
		CacheReadInputTokens:       rawReadTokens,
		CacheCreationInputTokens:   committedCreationTokens,
		CacheCreation5mInputTokens: result.CacheCreation5mInputTokens,
		CacheCreation1hInputTokens: result.CacheCreation1hInputTokens,
	}
	// High-cache kinds report kiro.rs CacheSimulation::to_usage: the target is
	// CacheAmplification::apply(raw) × effective ratio, a hit keeps its
	// unamplified read and the difference lands on creation, and the real input
	// stays uncached on top (total = raw + read + creation). Creation control
	// then sees the amplified creation, matching the source order (amplify,
	// then control). The committed write set above stays unamplified because it
	// describes real prefix state.
	highCacheTotal := 0
	var highCacheComputed *cacheEmulationUsage
	var highCacheTrackerUsage *cacheEmulationUsage
	if usesHighCacheTarget(policy) {
		// The hit shape (partial / full / cold) comes from the tracker candidate,
		// as compute_with_bounds feeds it to to_target_ratio_usage. sk's own
		// per-request creation limits have no current_high_cache counterpart in
		// the source; they apply to the targeted creation afterwards so a
		// suppressed write cannot turn a partial hit into a full-target read.
		seed, _ := cacheProfileSourceSeed(profile)
		basis := cacheAmplifiedTotal(policy, profile.runtimeInputTokens, seed)
		candidate := &cacheEmulationUsage{
			CacheReadInputTokens:       rawReadTokens,
			CacheCreationInputTokens:   result.CacheCreationInputTokens,
			CacheCreation5mInputTokens: result.CacheCreation5mInputTokens,
			CacheCreation1hInputTokens: result.CacheCreation1hInputTokens,
		}
		trackerUsage := *candidate
		highCacheTrackerUsage = &trackerUsage
		applyHighCacheTarget(candidate, profile.runtimeInputTokens, basis, cacheEffectiveTargetRatio(policy.CoverageRatio, profile))
		highCacheTotal = max(profile.runtimeInputTokens, 0) + candidate.CacheReadInputTokens + candidate.CacheCreationInputTokens
		write := candidate.CacheCreationInputTokens
		if policy.MaxNewCreationTokensPerRequest > 0 {
			write = min(write, policy.MaxNewCreationTokensPerRequest)
		}
		if !policy.IncrementalCreateEnabled && candidate.CacheReadInputTokens > 0 {
			write = 0
		}
		controlUsage = candidate
		setCreationControlUsage(controlUsage, write)
		if normalizeCacheProtocol(policy.Protocol) == PlatformAnthropic {
			computed := *controlUsage
			highCacheComputed = &computed
		}
	}
	creationControl := policy.CreationControl
	if policy.Kind == CacheStrategyKindToolPlus {
		creationControl = CacheCreationControl{}
	}
	var creationControlDecision cacheCreationControlDecision
	if highCacheComputed != nil {
		creationControlDecision = previewHighCacheCreationControl(creationControlKey, creationControl, controlUsage)
	} else {
		creationControlDecision = applyCacheCreationControl(creationControlKey, creationControl, controlUsage)
	}
	rawCreationTokens = controlUsage.CacheCreationInputTokens
	if rawCreationTokens <= 0 {
		controlUsage.CacheCreation5mInputTokens = 0
		controlUsage.CacheCreation1hInputTokens = 0
	}
	// Creation suppressed for reporting is not lost: input_tokens is derived as
	// total - read - creation in constrainReportedCacheUsage, so it flows back
	// into uncached input exactly like 2ue_kiro.rs's saturating_add.
	controlUsage.CacheCreation5mInputTokens, controlUsage.CacheCreation1hInputTokens =
		scaleCacheCreationTTLToTotal(
			controlUsage.CacheCreation5mInputTokens,
			controlUsage.CacheCreation1hInputTokens,
			rawCreationTokens,
		)
	result.CacheReadInputTokens = controlUsage.CacheReadInputTokens
	result.CacheCreationInputTokens = rawCreationTokens
	result.CacheCreation5mInputTokens = controlUsage.CacheCreation5mInputTokens
	result.CacheCreation1hInputTokens = controlUsage.CacheCreation1hInputTokens
	if policy.RatioMode == CacheRatioModeUniform {
		ratio := policy.UsageRatio
		result.CacheReadInputTokens = scaleCacheTokens(result.CacheReadInputTokens, ratio)
		result.CacheCreationInputTokens = scaleCacheTokens(result.CacheCreationInputTokens, ratio)
		result.CacheCreation5mInputTokens = scaleCacheTokens(result.CacheCreation5mInputTokens, ratio)
		result.CacheCreation1hInputTokens = scaleCacheTokens(result.CacheCreation1hInputTokens, ratio)
	} else {
		creationRatio, readRatio := policy.CreationRatio, policy.ReadRatio
		result.CacheReadInputTokens = scaleCacheTokens(result.CacheReadInputTokens, readRatio)
		result.CacheCreationInputTokens = scaleCacheTokens(result.CacheCreationInputTokens, creationRatio)
		result.CacheCreation5mInputTokens, result.CacheCreation1hInputTokens = scaleCacheCreationTTLTokens(
			result.CacheCreation5mInputTokens,
			result.CacheCreation1hInputTokens,
			result.CacheCreationInputTokens,
			creationRatio,
		)
	}
	reportedTotal := profile.reportedInputTokens
	if reportedTotal <= 0 {
		reportedTotal = inputTokens
	}
	if highCacheTotal > 0 {
		// Suppressed creation reflows into input exactly like
		// with_allowed_creation's input += suppressed, because the total keeps
		// the pre-control creation.
		reportedTotal = highCacheTotal
		profile.reportedInputTokens = highCacheTotal
	}
	if policy.Kind == CacheStrategyKindStableSegment {
		realInput := max(profile.runtimeInputTokens-result.CacheReadInputTokens-result.CacheCreationInputTokens, 0)
		if profile.runtimeInputTokens >= policy.ScaleMinInputTokens && policy.TokenScale > 1 {
			ratio := float64(reportedTotal) / float64(max(profile.runtimeInputTokens, 1))
			result.CacheReadInputTokens = cacheRounded(float64(result.CacheReadInputTokens) * ratio)
			result.CacheCreationInputTokens = cacheRounded(float64(result.CacheCreationInputTokens) * ratio)
		}
		result.InputTokens = realInput
	} else {
		constrainReportedCacheUsage(result, reportedTotal, uncachedInputFloor(policy), profileJitterSeed(profile))
	}
	if result.CacheReadInputTokens == 0 && result.CacheCreationInputTokens == 0 &&
		!creationControlSuppressedReportableWrite(policy, committedCreationTokens) {
		// Nothing is reportable and nothing was written. Do not commit a profile
		// that would make hidden entries readable on a later request.
		profile.breakpoints = nil
		result = nil
	}
	if result == nil {
		// A ratio-disabled or otherwise non-reportable plan must not advance the
		// creation controller. There was no observable cache write to account for.
		creationControlDecision = cacheCreationControlDecision{}
		highCacheComputed = nil
	}
	plan := &cacheEmulationPlan{
		usage: result, cacheKey: cacheKey, profile: profile, remote: remote, usagePolicy: policy.Usage,
		nonStream:               !requestBodyWantsStream(profile.rawBody),
		creationControlDecision: creationControlDecision,
		creationControlKey:      creationControlKey,
		highCacheComputed:       highCacheComputed, highCacheComputedTotal: highCacheTotal,
		nativeLocalHighCache:  account.Platform == PlatformKiro && profile.protocolFamily == "anthropic_messages" && normalizeCacheProtocol(policy.Protocol) == PlatformAnthropic && usesHighCacheTarget(policy),
		highCacheTrackerUsage: highCacheTrackerUsage,
	}
	if s.billingService != nil {
		resolver := NewModelPricingResolver(s.channelService, s.billingService)
		resolved := resolver.Resolve(ctx, PricingInput{Model: profile.model, GroupID: &group.ID, Group: group})
		if resolved != nil {
			plan.pricing = resolver.GetIntervalPricing(resolved, profile.runtimeInputTokens)
		}
	}
	if policy.Kind == CacheStrategyKindToolPlus {
		plan.preparePlus()
	}
	return plan
}

// requestBodyWantsStream 读取请求体的 stream 字段。三种协议（Messages /
// Chat Completions / Responses）都用这个布尔字段，字段缺失或请求体畸形时返回
// false，与各网关「默认非流式」的行为一致。
func requestBodyWantsStream(body []byte) bool {
	return gjson.GetBytes(body, "stream").Bool()
}

// usesHighCacheTarget reports whether the kind follows kiro.rs's high-cache
// simulation (PromptCacheStrategyType::uses_high_cache_simulation:
// current_high_cache and bounded_high_cache). Those kinds report
// CacheSimulation::to_target_ratio_usage: the real input stays uncached and the
// cached buckets come on top of it, sized from the amplified basis.
func usesHighCacheTarget(policy CacheStrategyConfig) bool {
	return policy.Kind == CacheStrategyKindPrefix || policy.Kind == CacheStrategyKindBounded
}

// cacheAmplificationMaxTokenScale is CacheAmplification::MAX_TOKEN_SCALE.
const cacheAmplificationMaxTokenScale = 3.0

// cacheAmplifiedTotal is kiro.rs CacheAmplification::new + apply
// (src/anthropic/cache.rs:1717-1790) for both protocols: below
// scale_min_input_tokens the total is unchanged; otherwise it is scaled, never
// below the base, and above max_simulated_input_tokens it is held under a soft
// cap that subtracts the deterministic cap_jitter. reported_input_min/max are
// not part of the source amplification and must not be applied here.
func cacheAmplifiedTotal(cfg CacheStrategyConfig, rawTotal int, seed uint64) int {
	scale := cfg.TokenScale
	if math.IsNaN(scale) || math.IsInf(scale, 0) || scale <= 0 {
		scale = 1
	}
	scale = math.Min(math.Max(scale, 1), cacheAmplificationMaxTokenScale)
	maxSimulated := max(cfg.MaxSimulatedInputTokens, 0)
	jitterMin, jitterMax := max(cfg.CapJitterMinTokens, 0), max(cfg.CapJitterMaxTokens, 0)
	if jitterMin > jitterMax {
		jitterMin, jitterMax = jitterMax, jitterMin
	}
	base := max(rawTotal, 0)
	if base <= 1 || base < max(cfg.ScaleMinInputTokens, 0) {
		return base
	}
	scaled := max(cacheRounded(float64(base)*scale), base)
	if maxSimulated <= 1 || scaled <= maxSimulated {
		return scaled
	}
	jitter := 0
	if jitterMax > 0 {
		relative := int(math.Round(float64(maxSimulated) * 0.08))
		maxJitter := max(min(jitterMax, relative, maxSimulated-1), 0)
		if maxJitter > 0 {
			minJitter := max(min(jitterMin, maxJitter), 0)
			jitter = minJitter + int(seed%uint64(maxJitter-minJitter+1))
		}
	}
	softCap := min(max(maxSimulated-jitter, 1), maxSimulated)
	return min(scaled, softCap)
}

// cacheProfileSourceSeed is PromptCacheProfile::cache_jitter_seed: the first
// eight bytes (big endian) of the last lookup point's prefix fingerprint. The
// high-cache source profile looks up every block, so the last block is used.
func cacheProfileSourceSeed(profile *cacheProfile) (uint64, bool) {
	if profile == nil || len(profile.blocks) == 0 {
		return 0, false
	}
	fp := profile.blocks[len(profile.blocks)-1].prefixFingerprint
	return binary.BigEndian.Uint64(fp[:8]), true
}

// cacheTargetReadRatioSpread is TARGET_READ_RATIO_SPREAD (prompt_cache.rs:18).
const cacheTargetReadRatioSpread = 0.03

// cacheEffectiveTargetRatio is effective_cache_read_ratio
// (prompt_cache.rs:1865): the configured ratio is spread ±0.03 by the
// profile fingerprint, inside [0, 0.99]. Without a fingerprint the unit is 0.5.
func cacheEffectiveTargetRatio(target float64, profile *cacheProfile) float64 {
	target = math.Min(math.Max(target, 0), 0.99)
	if target <= 0 {
		return 0
	}
	low, high := math.Max(target-cacheTargetReadRatioSpread, 0), math.Min(target+cacheTargetReadRatioSpread, 0.99)
	if high <= low {
		return low
	}
	unit := 0.5
	if seed, ok := cacheProfileSourceSeed(profile); ok {
		unit = float64(seed) / float64(math.MaxUint64)
	}
	// The explicit conversion keeps arm64 from fusing this into an FMA, which
	// would differ from Rust in the last bit.
	return low + float64(unit*(high-low))
}

// applyHighCacheTarget is CacheSimulation::to_target_ratio_usage
// (cache.rs:2106): the cached target is cache_basis × ratio; a partial hit
// keeps its unamplified read and the difference becomes creation, a full hit
// reads the whole target, a cold request writes it. Any 1h creation in the
// candidate moves the whole creation to 1h.
func applyHighCacheTarget(usage *cacheEmulationUsage, rawInput, basis int, ratio float64) {
	if usage == nil {
		return
	}
	read, write := max(usage.CacheReadInputTokens, 0), max(usage.CacheCreationInputTokens, 0)
	hour := usage.CacheCreation1hInputTokens > 0
	target := 0
	if rawInput > 1 {
		target = cacheRounded(float64(max(basis, 0)) * math.Min(math.Max(ratio, 0), 0.99))
	}
	switch {
	case rawInput <= 1:
		read, write = 0, 0
	case read > 0 && write > 0:
		read = min(read, target)
		write = target - read
	case read > 0:
		read = target
	case write > 0:
		write = target
	}
	usage.CacheReadInputTokens = read
	usage.CacheCreationInputTokens = write
	usage.CacheCreation5mInputTokens, usage.CacheCreation1hInputTokens = write, 0
	if hour {
		usage.CacheCreation5mInputTokens, usage.CacheCreation1hInputTokens = 0, write
	}
}

// uncachedInputBand describes the range the reported uncached input_tokens is
// restored into when the cache buckets would otherwise swallow the whole
// prompt. min == 0 disables the floor entirely.
type uncachedInputBand struct {
	min int
	max int
}

// uncachedInputFloor resolves the effective band. reported_input_min_tokens is
// honoured as a legacy fallback: before the dedicated uncached_input_* fields
// existed it doubled as this floor, and strategies stored in the database still
// carry the old shape.
func uncachedInputFloor(policy CacheStrategyConfig) uncachedInputBand {
	band := uncachedInputBand{min: policy.UncachedInputMinTokens, max: policy.UncachedInputMaxTokens}
	if band.min <= 0 {
		band.min = policy.ReportedInputMinTokens
	}
	if band.min < 0 {
		band.min = 0
	}
	if band.max < band.min {
		band.max = band.min
	}
	return band
}

// constrainReportedCacheUsage keeps the reported buckets within the projected
// total and preserves the configured uncached-input floor whenever feasible.
// Cache creation is trimmed before cache reads because writes are optional
// state transitions, while a hit is evidence of an already-existing prefix.
// The uncached-input floor below is the exception: it takes its room from
// cache_read first, see the comment there.
//
// The restored value is jittered inside [band.min, band.max] and derived from
// the request fingerprint, so a capped conversation does not report the exact
// same input_tokens on every turn while retries stay stable. Input that is
// already above the floor is left alone — pushing it back down into
// cache_creation would reclassify cheap tokens as more expensive ones.
func constrainReportedCacheUsage(result *cacheEmulationUsage, reportedTotal int, band uncachedInputBand, seed uint64) {
	if result == nil {
		return
	}
	reportedTotal = max(reportedTotal, 0)
	result.CacheReadInputTokens = min(max(result.CacheReadInputTokens, 0), reportedTotal)
	remaining := max(reportedTotal-result.CacheReadInputTokens, 0)
	result.CacheCreationInputTokens = min(max(result.CacheCreationInputTokens, 0), remaining)
	result.CacheCreation5mInputTokens, result.CacheCreation1hInputTokens = capCacheCreationBreakdown(
		result.CacheCreation5mInputTokens,
		result.CacheCreation1hInputTokens,
		result.CacheCreationInputTokens,
	)

	minInput := min(max(band.min, 0), reportedTotal)
	input := reportedTotal - result.CacheReadInputTokens - result.CacheCreationInputTokens
	if minInput > 0 && input < minInput {
		target := jitterWithin(minInput, min(max(band.max, minInput), reportedTotal), seed)
		deficit := target - input
		// 从 cache_read 里让位，而不是先砍 cache_creation。
		//
		// 连续会话里每轮新增的内容不多（实测约 530 token），而 read 已经占满了
		// 上报总量。先砍 creation 会把这几百 token 整个抹掉，于是 cache_creation
		// 从第二轮起恒为 0：本轮确实写入了新前缀，却被报成"全是命中"。read 反而
		// 是更该让位的一方 —— 它体量大得多，少报一点不会凭空捏造出一次缓存写入，
		// 而抹掉 creation 会让"写入"这个事件在账单上彻底消失。
		reduceRead := min(deficit, result.CacheReadInputTokens)
		result.CacheReadInputTokens -= reduceRead
		deficit -= reduceRead
		if deficit > 0 {
			reduceCreation := min(deficit, result.CacheCreationInputTokens)
			result.CacheCreationInputTokens -= reduceCreation
		}
		result.CacheCreation5mInputTokens, result.CacheCreation1hInputTokens = capCacheCreationBreakdown(
			result.CacheCreation5mInputTokens,
			result.CacheCreation1hInputTokens,
			result.CacheCreationInputTokens,
		)
		input = reportedTotal - result.CacheReadInputTokens - result.CacheCreationInputTokens
	}
	result.InputTokens = max(input, 0)
}

// creationControlSuppressedReportableWrite reports whether a write really
// happened this turn and only creation control kept it out of the response.
//
// Both cases end with zero reported cache usage, but they must not be treated
// alike:
//
//   - The ratios zeroed it out (read_ratio/creation_ratio = 0, usage disabled).
//     Nothing is ever reportable for this strategy, so committing the profile
//     would create cache state the client can never see — hidden entries that
//     silently become readable later. Drop it.
//   - Creation control smoothed it away (per-event cap, minimum interval,
//     window budget). The prefix write is legitimate and the suppressed tokens
//     reflow into input_tokens; dropping the commit here is what used to stall
//     the cache for an entire conversation.
func creationControlSuppressedReportableWrite(policy CacheStrategyConfig, committedCreationTokens int) bool {
	if committedCreationTokens <= 0 || !policy.CreationControl.Enabled {
		return false
	}
	creationRatio := policy.UsageRatio
	if policy.RatioMode == CacheRatioModeIndependent {
		creationRatio = policy.CreationRatio
	}
	// A zero ratio means this strategy never reports creation at all, so the
	// suppression cannot be attributed to creation control.
	return creationRatio > 0 && scaleCacheTokens(committedCreationTokens, creationRatio) > 0
}

// limitCacheProfileWriteSet keeps only complete breakpoints that can be
// justified by the allowed read + creation token budget. This prevents hidden
// cache state when a usage ratio, per-request cap, or creation controller
// suppresses part of the candidate creation.
func limitCacheProfileWriteSet(profile *cacheProfile, readTokens, creationTokens int) int {
	if profile == nil {
		return 0
	}
	limit := max(readTokens, 0) + max(creationTokens, 0)
	if profile.nativeSourceProfile {
		points := profile.lookupPoints()
		if len(points) == 0 {
			return 0
		}
		profile.committedCacheTokens = min(limit, profile.nativeCoveredTokens(points[len(points)-1].cumulativeTokens))
		return max(profile.committedCacheTokens-max(readTokens, 0), 0)
	}
	if profile.k1HighCacheBlocks && limit >= profile.cacheTargetTokens() {
		return max(profile.cacheTargetTokens()-max(readTokens, 0), 0)
	}
	if profile.policy.Kind == CacheStrategyKindStableSegment {
		filtered := make([]cacheBreakpoint, 0, len(profile.breakpoints))
		actualTarget := 0
		for _, breakpoint := range profile.breakpoints {
			if breakpoint.blockIndex < 0 || breakpoint.blockIndex >= len(profile.blocks) {
				continue
			}
			tokens := profile.cacheTokensForBreakpoint(profile.blocks[breakpoint.blockIndex].cumulativeTokens)
			if tokens <= 0 || tokens > limit {
				continue
			}
			filtered = append(filtered, breakpoint)
			actualTarget = tokens
		}
		profile.breakpoints = filtered
		profile.committedCacheTokens = actualTarget
		return max(actualTarget-max(readTokens, 0), 0)
	}
	if limit <= 0 {
		profile.breakpoints = nil
		return 0
	}
	filtered := make([]cacheBreakpoint, 0, len(profile.breakpoints))
	actualTarget := 0
	for _, breakpoint := range profile.breakpoints {
		// 这里遍历的是未经 cacheableBreakpoints() 过滤的原始断点，blockIndex 可能越界。
		// 缓存是旁路能力，任何情况下都不能让请求 panic。
		if breakpoint.blockIndex < 0 || breakpoint.blockIndex >= len(profile.blocks) {
			continue
		}
		tokens := profile.cacheTokensForBreakpoint(profile.blocks[breakpoint.blockIndex].cumulativeTokens)
		if tokens <= 0 || tokens > limit {
			continue
		}
		filtered = append(filtered, breakpoint)
		actualTarget = tokens
	}
	profile.breakpoints = filtered
	if actualTarget <= readTokens {
		return 0
	}
	return actualTarget - readTokens
}

func modelFromProfile(profile *cacheProfile) string {
	if profile == nil {
		return ""
	}
	return profile.model
}

func applyCacheStrategyToProfile(profile *cacheProfile, policy CacheStrategyConfig, model string) {
	if profile == nil {
		return
	}
	if profile.nativeSourceProfile {
		return
	}
	if !profile.k1HighCacheBlocks {
		excludeDynamicCacheTail(profile, policy)
	}
	if policy.Kind == CacheStrategyKindStableSegment {
		prepareStableSegmentProfile(profile, policy)
	} else if !profile.k1HighCacheBlocks {
		profile.pendingBlocks = filterCacheStrategyBlocks(profile.pendingBlocks, policy)
	}
	if policy.BreakpointMode == CacheBreakpointAuto && policy.Kind != CacheStrategyKindStableSegment && !profile.k1HighCacheBlocks {
		applyDefaultCacheBreakpoints(profile.pendingBlocks, cacheDefaultTTL)
		profile.defaultedBreakpoints = true
	}
	rebuildCacheProfile(profile)
	// Automatically-derived breakpoints must stop before the current dynamic
	// user turn. An explicit client cache_control remains authoritative, while
	// auto/hybrid fallback only caches stable history/system/tool prefixes.
	if profile.defaultedBreakpoints && !policy.CacheCurrentUserStablePrefix && !profile.k1HighCacheBlocks {
		removeFinalMessageBreakpoints(profile)
	}
	runtimeInputTokens := profile.runtimeInputTokens
	if runtimeInputTokens <= 0 {
		runtimeInputTokens = profile.totalInputTokens
	}
	reportedInputTokens := runtimeInputTokens
	if policy.ReportedInputMinTokens > 0 {
		reportedInputTokens = max(reportedInputTokens, policy.ReportedInputMinTokens)
	}
	capApplied := false
	if policy.ReportedInputMaxTokens > 0 {
		if reportedInputTokens > policy.ReportedInputMaxTokens {
			reportedInputTokens = policy.ReportedInputMaxTokens
			capApplied = true
		}
	}
	if policy.TokenScale > 1 && reportedInputTokens >= policy.ScaleMinInputTokens {
		reportedInputTokens = int(math.Round(float64(reportedInputTokens) * policy.TokenScale))
		if policy.MaxSimulatedInputTokens > 0 {
			if reportedInputTokens > policy.MaxSimulatedInputTokens {
				reportedInputTokens = policy.MaxSimulatedInputTokens
				capApplied = true
			}
		}
	}
	// Token scaling can move the value back above the explicit reported-input
	// maximum, so enforce that cap again after scaling.
	if policy.ReportedInputMaxTokens > 0 && reportedInputTokens > policy.ReportedInputMaxTokens {
		reportedInputTokens = policy.ReportedInputMaxTokens
		capApplied = true
	}
	if reportedInputTokens > cacheAbsoluteMaxInputTokens {
		reportedInputTokens = cacheAbsoluteMaxInputTokens
		capApplied = true
	}
	if capApplied {
		reportedInputTokens = applyReportedInputJitter(
			reportedInputTokens,
			policy.CapJitterMinTokens,
			policy.CapJitterMaxTokens,
			profileJitterSeed(profile),
			policy.ReportedInputMinTokens,
		)
	}
	profile.reportedInputTokens = reportedInputTokens
	if profile.defaultedBreakpoints {
		defaultTTL := time.Duration(policy.DefaultTTLSeconds) * time.Second
		if defaultTTL <= 0 {
			defaultTTL = cacheDefaultTTL
		}
		for i := range profile.breakpoints {
			profile.breakpoints[i].ttl = minDuration(defaultTTL, cacheMaxSupportedTTL)
		}
	}
	if policy.HourTTLSeconds > 0 {
		hourTTL := minDuration(time.Duration(policy.HourTTLSeconds)*time.Second, cacheMaxSupportedTTL)
		for i := range profile.breakpoints {
			if profile.breakpoints[i].ttl >= cacheOneHourTTL {
				profile.breakpoints[i].ttl = hourTTL
			}
		}
	}
	if policy.BreakpointMode == CacheBreakpointClientOnly && profile.defaultedBreakpoints {
		profile.breakpoints = nil
	}
}

func removeFinalMessageBreakpoints(profile *cacheProfile) {
	if profile == nil || len(profile.breakpoints) == 0 || len(profile.pendingBlocks) == 0 {
		return
	}
	lastMessage := -1
	for _, block := range profile.pendingBlocks {
		if block.messageIndex != nil && *block.messageIndex > lastMessage {
			lastMessage = *block.messageIndex
		}
	}
	if lastMessage < 0 {
		return
	}
	filtered := profile.breakpoints[:0]
	for _, breakpoint := range profile.breakpoints {
		if breakpoint.blockIndex >= 0 && breakpoint.blockIndex < len(profile.pendingBlocks) {
			block := profile.pendingBlocks[breakpoint.blockIndex]
			if block.messageIndex != nil && *block.messageIndex == lastMessage {
				continue
			}
		}
		filtered = append(filtered, breakpoint)
	}
	profile.breakpoints = filtered
}

// applyReportedInputJitter applies a deterministic reduction only when a
// reported-input cap was actually reached. The reduction never crosses the
// configured lower bound and is derived from the normalized profile, so
// retries of the same request remain stable while different profiles can vary.
func applyReportedInputJitter(capped, minJitter, maxJitter int, seed uint64, lowerBound int) int {
	if capped <= 0 || maxJitter <= 0 {
		return capped
	}
	if minJitter < 0 {
		minJitter = 0
	}
	if maxJitter < minJitter {
		maxJitter = minJitter
	}
	maxAllowed := capped - max(lowerBound, 0)
	if maxAllowed <= 0 {
		return capped
	}
	minJitter = min(minJitter, maxAllowed)
	maxJitter = min(maxJitter, maxAllowed)
	if maxJitter < minJitter {
		maxJitter = minJitter
	}
	// 抖动只是给触顶值加一点噪声，不能把它整体拉低一个量级：cap_jitter 的默认值
	// （12k~24k）是按 kiro.rs 30 万的模拟上限定的，直接用在 3 万的上限上会砍掉八成。
	//
	// 比例与夹取方式对齐 kiro.rs 的 cap_jitter()（src/anthropic/cache.rs:1049）：
	// 上限取「触顶值的 8%」，min 直接夹到 max 而不是按比例缩放。夹取后区间可能塌成
	// 一个点（此时该上限下的记录取值相同），这与参考实现一致 —— 想要区间就把
	// cap_jitter_min/max 配到上限的 8% 以内。
	if ceiling := int(float64(capped) * capJitterCapRatio); ceiling > 0 && maxJitter > ceiling {
		maxJitter = ceiling
		minJitter = min(minJitter, maxJitter)
	}
	span := maxJitter - minJitter + 1
	jitter := minJitter
	if span > 1 {
		jitter += int(splitmix64(seed) % uint64(span))
	}
	return max(capped-jitter, max(lowerBound, 0))
}

// jitterWithin picks a deterministic value inside [low, high]. The same seed
// always yields the same value so retries of one request stay consistent.
func jitterWithin(low, high int, seed uint64) int {
	if high <= low {
		return low
	}
	return low + int(splitmix64(seed)%uint64(high-low+1))
}

func profileJitterSeed(profile *cacheProfile) uint64 {
	if profile == nil {
		return 0
	}
	h := fnv.New64a()
	_, _ = h.Write(profile.rawBody)
	_, _ = h.Write([]byte(profile.model))
	return h.Sum64()
}

func filterCacheStrategyBlocks(blocks []pendingCacheBlock, policy CacheStrategyConfig) []pendingCacheBlock {
	if len(blocks) == 0 {
		return nil
	}
	lastMessage := -1
	hasEarlierStable := false
	for _, block := range blocks {
		if block.messageIndex != nil && *block.messageIndex > lastMessage {
			lastMessage = *block.messageIndex
		}
	}
	for _, block := range blocks {
		if block.messageIndex == nil || (lastMessage >= 0 && *block.messageIndex < lastMessage) {
			hasEarlierStable = true
			break
		}
	}
	out := make([]pendingCacheBlock, 0, len(blocks))
	currentUserTokens := 0
	currentUserMax := policy.CurrentUserStablePrefixMaxTokens
	for _, block := range blocks {
		kind := ""
		if value, ok := block.value.(map[string]any); ok {
			kind, _ = value["kind"].(string)
		}
		if kind == "tool" && !policy.CacheTools {
			continue
		}
		if kind == "system" && !policy.CacheSystem {
			continue
		}
		if !policy.CacheToolResults && (strings.Contains(kind, "tool") && kind != "tool" || cacheValueIsToolResult(block.value)) {
			continue
		}
		if block.messageIndex != nil {
			if *block.messageIndex < lastMessage && !policy.CacheHistory {
				continue
			}
			if *block.messageIndex == lastMessage && !policy.CacheCurrentUserStablePrefix &&
				block.breakpointTTL == nil && hasEarlierStable {
				continue
			}
			if *block.messageIndex == lastMessage && currentUserMax > 0 {
				if currentUserTokens >= currentUserMax {
					continue
				}
				if currentUserTokens+max(block.tokens, 0) > currentUserMax {
					continue
				}
				currentUserTokens += max(block.tokens, 0)
			}
		}
		out = append(out, block)
	}
	if currentUserMax > 0 && len(out) > 0 {
		// A token cap may drop the original final block (and its breakpoint).
		// Keep the retained prefix cacheable by moving the same TTL marker to
		// the last retained block of the current message.
		for i := len(out) - 1; i >= 0; i-- {
			if out[i].messageIndex != nil && *out[i].messageIndex == lastMessage {
				if out[i].breakpointTTL == nil {
					ttl := cacheDefaultTTL
					out[i].breakpointTTL = &ttl
				}
				break
			}
		}
	}
	return out
}

func rebuildCacheProfile(profile *cacheProfile) {
	if profile == nil {
		return
	}
	prefixState := make([]byte, 8+len(profile.preludeCanonical))
	binary.BigEndian.PutUint64(prefixState[:8], uint64(len(profile.preludeCanonical)))
	copy(prefixState[8:], profile.preludeCanonical)
	profile.blocks = nil
	profile.breakpoints = nil
	cumulativeTokens := 0
	var activeTTL *time.Duration
	seenBreakpoints := make(map[int]struct{})
	sourceHasher := sha256.New()
	for index, block := range profile.pendingBlocks {
		cumulativeTokens += max(block.tokens, 0)
		var blockJSON []byte
		var err error
		if profile.k1HighCacheBlocks || profile.nativeSourceProfile {
			blockJSON, err = k1CacheCanonicalJSON(block.value)
		} else {
			blockJSON, err = canonicalJSON(block.value)
		}
		if err != nil {
			continue
		}
		var prefixFingerprint [32]byte
		if profile.k1HighCacheBlocks || profile.nativeSourceProfile {
			_, _ = sourceHasher.Write([]byte(strconv.Itoa(len(blockJSON))))
			_, _ = sourceHasher.Write([]byte{0})
			_, _ = sourceHasher.Write(blockJSON)
			_, _ = sourceHasher.Write([]byte{0})
			copy(prefixFingerprint[:], sourceHasher.Sum(nil))
		} else {
			blockHash := sha256.Sum256(blockJSON)
			h := sha256.New()
			_, _ = h.Write(prefixState)
			_, _ = h.Write(blockHash[:])
			prefixFingerprint = [32]byte(h.Sum(nil))
			prefixState = prefixFingerprint[:]
		}
		profile.blocks = append(profile.blocks, cacheBlock{prefixFingerprint: prefixFingerprint, cumulativeTokens: cumulativeTokens})
		if block.breakpointTTL != nil {
			ttl := minDuration(*block.breakpointTTL, cacheMaxSupportedTTL)
			activeTTL = &ttl
			if _, ok := seenBreakpoints[index]; !ok {
				profile.breakpoints = append(profile.breakpoints, cacheBreakpoint{blockIndex: index, ttl: ttl})
				seenBreakpoints[index] = struct{}{}
			}
		}
		if block.isMessageEnd && block.messageIndex != nil && activeTTL != nil && profile.policy.Kind != CacheStrategyKindStableSegment {
			if _, ok := seenBreakpoints[index]; !ok {
				profile.breakpoints = append(profile.breakpoints, cacheBreakpoint{blockIndex: index, ttl: *activeTTL})
				seenBreakpoints[index] = struct{}{}
			}
		}
	}
}

func scaleCacheCreationTTLToTotal(tokens5m, tokens1h, total int) (int, int) {
	if total <= 0 {
		return 0, 0
	}
	if tokens5m <= 0 && tokens1h <= 0 {
		return total, 0
	}
	base := tokens5m + tokens1h
	if base <= 0 {
		return total, 0
	}
	five := int(math.Round(float64(tokens5m) * float64(total) / float64(base)))
	if five < 0 {
		five = 0
	}
	if five > total {
		five = total
	}
	return five, total - five
}

func scaleCacheCreationTTLTokens(tokens5m, tokens1h, scaledTotal int, ratio float64) (int, int) {
	if scaledTotal <= 0 || ratio <= 0 {
		return 0, 0
	}
	if tokens5m <= 0 && tokens1h <= 0 {
		return 0, 0
	}
	if tokens1h <= 0 {
		return scaledTotal, 0
	}
	if tokens5m <= 0 {
		return 0, scaledTotal
	}
	scaled5m := scaleCacheTokens(tokens5m, ratio)
	if scaled5m > scaledTotal {
		scaled5m = scaledTotal
	}
	scaled1h := scaledTotal - scaled5m
	return scaled5m, scaled1h
}

// kiro.rs prompt_cache.rs:1865-1888 (5b5bfaf4).

func deterministicRatioUnit(p *cacheProfile) float64 {
	points := p.lookupPoints()
	if len(points) == 0 {
		return 0.5
	}
	last := points[len(points)-1]
	if last.blockIndex < 0 || last.blockIndex >= len(p.blocks) {
		return 0.5
	}
	fp := p.blocks[last.blockIndex].prefixFingerprint
	raw := binary.BigEndian.Uint64(fp[:8])
	return float64(raw) / float64(math.MaxUint64)
}

func effectiveCacheReadRatio(p *cacheProfile, targetReadRatio float64) float64 {
	return cacheEffectiveTargetRatio(targetReadRatio, p)
}

func scaleCacheTokens(tokens int, ratio float64) int {
	if tokens <= 0 || ratio <= 0 {
		return 0
	}
	if ratio >= 1 {
		return tokens
	}
	return int(math.Round(float64(tokens) * ratio))
}

type cacheProfile struct {
	committedCacheTokens          int
	totalInputTokens              int
	runtimeInputTokens            int
	reportedInputTokens           int
	minCacheable                  int
	model                         string
	protocolFamily                string
	rawBody                       []byte
	policy                        CacheStrategyConfig
	policyEnabled                 bool
	defaultedBreakpoints          bool
	k1HighCacheBlocks             bool
	nativeLocalSplit              bool
	nativeSourceProfile           bool
	suppressFirstTurnFallbackRead bool
	preludeCanonical              []byte
	pendingBlocks                 []pendingCacheBlock
	// scaleBreakpointsToInputTokens 决定断点累计值是否归一化到 totalInputTokens 所在的
	// token 空间，三条协议路径都必须置为 true。
	//
	// 两侧计数口径本就不同：断点累计值由 countKiroMessageContentTokens 逐块累加，只统计
	// text/thinking 正文；而 totalInputTokens 来自 countKiroInputTokensFromPayload，统计
	// 的是整个 messages 的序列化 JSON，并额外计入每消息 kiroTokensPerMessage、每工具
	// kiroTokensPerTool。后者天然包含 JSON 结构开销（字段名、role 包装、转义、tool_use 的
	// id/name），前者对这些一律计 0。
	//
	// 因为 InputTokens = totalInputTokens - CacheRead - CacheCreation（见
	// prepareCacheEmulationPlanFromProfile），不归一化就等于让分子分母各用一套口径，
	// cache_read 被系统性低估：tool_use / tool_result 密集的 Claude Code 流量里缺口可达
	// 25%~45%，即使前缀完全命中，cache_read/totalInputTokens 也只能到 55%~75%。
	//
	// 归一化后最后一个可缓存断点恰好映射为 totalInputTokens，靠前断点按累计占比等比缩放。
	// 这依赖「最后一个可缓存断点落在最后一个块上」，三条路径各有保证：
	//   - responses / chat_completions：applyDefaultCacheBreakpoints 显式在末块放断点。
	//   - Anthropic 且客户端下发了 cache_control：buildCacheProfileFromBlocks 的消息边界
	//     断点传播（一旦出现任一 cache_control，其后每个消息末尾都会补断点，而消息块恒排在
	//     tools/system 之后）。
	//   - Anthropic 且客户端未下发：buildCacheProfile 的兜底同样走
	//     applyDefaultCacheBreakpoints。
	scaleBreakpointsToInputTokens bool
	blocks                        []cacheBlock
	breakpoints                   []cacheBreakpoint
}

type cacheBlock struct {
	prefixFingerprint [32]byte
	cumulativeTokens  int
}

type cacheBreakpoint struct {
	blockIndex int
	ttl        time.Duration
}

type resolvedCacheBreakpoint struct {
	blockIndex       int
	cumulativeTokens int
	ttl              time.Duration
}

type pendingCacheBlock struct {
	value         any
	tokens        int
	breakpointTTL *time.Duration
	messageIndex  *int
	isMessageEnd  bool
}

func buildCacheProfileWithMin(ctx context.Context, alg anthropictokenizer.Algorithm, body []byte, model string, inputTokens int, minCacheable int) (*cacheProfile, bool) {
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, false
	}
	blocks := flattenCacheBlocks(ctx, payload)
	if len(blocks) == 0 {
		return nil, false
	}
	// 客户端未下发任何 cache_control 时兜底补断点。
	//
	// Anthropic 路径的断点原本完全依赖客户端：无 cache_control ⇒ 无断点 ⇒
	// lastCacheableBreakpoint 为 nil ⇒ buildCacheProfileFromBlocks 返回 false ⇒ usage
	// 为 nil，该请求零 cache_read 却仍计入命中率分母。Claude Code 会下发，但 curl、
	// Cherry Studio 等 OpenAI 风格客户端普遍不发，这批流量是纯粹的分母污染。
	//
	// 只在「完全没有客户端断点」时兜底，不与客户端断点混用：若客户端已标注，额外补断点等于
	// 在真实 API 不会缓存的位置模拟出 cache_read，会高估命中率、少计费。
	defaultedBreakpoints := false
	if !hasClientCacheBreakpoint(blocks) {
		applyDefaultCacheBreakpoints(blocks, cacheDefaultTTL)
		defaultedBreakpoints = true
	}
	totalTokens := inputTokens
	if totalTokens <= 0 {
		totalTokens = countKiroInputTokensFromPayload(ctx, alg, payload)
	}
	prelude := map[string]any{
		"model":       payload["model"],
		"tool_choice": payload["tool_choice"],
	}
	profile, ok := buildCacheProfileFromBlocksWithMin(model, totalTokens, prelude, blocks, minCacheable)
	if ok {
		// 与 responses / chat_completions 路径对齐，理由见 scaleBreakpointsToInputTokens。
		profile.scaleBreakpointsToInputTokens = true
		profile.defaultedBreakpoints = defaultedBreakpoints
	}
	return profile, ok
}

func buildResponsesCacheProfileWithMin(ctx context.Context, body []byte, model string, inputTokens int, minCacheable int) (*cacheProfile, bool) {
	var req apicompat.ResponsesRequest
	if err := json.Unmarshal(body, &req); err != nil {
		return nil, false
	}
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, false
	}
	blocks := flattenResponsesCacheBlocks(ctx, payload)
	if len(blocks) == 0 {
		return nil, false
	}
	ttl := cacheDefaultTTL
	applyDefaultCacheBreakpoints(blocks, ttl)

	effectiveTools, err := apicompat.EffectiveResponsesTools(&req)
	if err != nil {
		return nil, false
	}
	effectiveModel := strings.TrimSpace(model)
	if effectiveModel == "" {
		effectiveModel, _ = payload["model"].(string)
	}
	totalTokens := inputTokens
	if totalTokens <= 0 {
		totalTokens = countKiroResponsesInputTokens(payload, blocks, len(effectiveTools))
	}
	prelude := map[string]any{
		"protocol":             "responses",
		"model":                effectiveModel,
		"tool_choice":          payload["tool_choice"],
		"tools":                kiroJSONCompatibleValue(effectiveTools),
		"prompt_cache_key":     payload["prompt_cache_key"],
		"previous_response_id": payload["previous_response_id"],
		"reasoning_effort":     kiroNestedValue(payload, "reasoning", "effort"),
		"text_format":          kiroNestedValue(payload, "text", "format"),
	}
	profile, ok := buildCacheProfileFromBlocksWithMin(effectiveModel, totalTokens, prelude, blocks, minCacheable)
	if ok {
		profile.scaleBreakpointsToInputTokens = true
		profile.defaultedBreakpoints = true
	}
	return profile, ok
}

func buildChatCompletionsCacheProfileWithMin(ctx context.Context, body []byte, model string, inputTokens int, minCacheable int) (*cacheProfile, bool) {
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, false
	}
	blocks := flattenChatCompletionsCacheBlocks(ctx, payload)
	if len(blocks) == 0 {
		return nil, false
	}
	applyDefaultCacheBreakpoints(blocks, cacheDefaultTTL)

	effectiveModel := strings.TrimSpace(model)
	if effectiveModel == "" {
		effectiveModel, _ = payload["model"].(string)
	}
	tools, _ := payload["tools"].([]any)
	functions, _ := payload["functions"].([]any)
	totalTokens := inputTokens
	if totalTokens <= 0 {
		totalTokens = countKiroChatCompletionsInputTokens(payload, blocks, len(tools)+len(functions))
	}
	prelude := map[string]any{
		"protocol":            "chat_completions",
		"model":               effectiveModel,
		"instructions":        payload["instructions"],
		"tool_choice":         payload["tool_choice"],
		"function_call":       payload["function_call"],
		"tools":               kiroJSONCompatibleValue(payload["tools"]),
		"functions":           kiroJSONCompatibleValue(payload["functions"]),
		"parallel_tool_calls": payload["parallel_tool_calls"],
		"reasoning_effort":    payload["reasoning_effort"],
		"response_format":     kiroJSONCompatibleValue(payload["response_format"]),
	}
	profile, ok := buildCacheProfileFromBlocksWithMin(effectiveModel, totalTokens, prelude, blocks, minCacheable)
	if ok {
		profile.scaleBreakpointsToInputTokens = true
		profile.defaultedBreakpoints = true
	}
	return profile, ok
}

func buildCacheProfileFromBlocksWithMin(model string, totalTokens int, preludeValue any, blocks []pendingCacheBlock, minCacheable int) (*cacheProfile, bool) {
	prelude, err := canonicalJSON(preludeValue)
	if err != nil {
		return nil, false
	}
	prefixState := make([]byte, 8+len(prelude))
	binary.BigEndian.PutUint64(prefixState[:8], uint64(len(prelude)))
	copy(prefixState[8:], prelude)

	profile := &cacheProfile{
		totalInputTokens:    max(totalTokens, 0),
		runtimeInputTokens:  max(totalTokens, 0),
		reportedInputTokens: max(totalTokens, 0),
		minCacheable:        max(minCacheable, 0),
		model:               strings.TrimSpace(model),
		preludeCanonical:    append([]byte(nil), prelude...),
		pendingBlocks:       append([]pendingCacheBlock(nil), blocks...),
	}
	cumulativeTokens := 0
	var activeTTL *time.Duration
	seenBreakpoints := make(map[int]struct{})
	for index, block := range blocks {
		cumulativeTokens += max(block.tokens, 0)
		blockJSON, err := canonicalJSON(block.value)
		if err != nil {
			return nil, false
		}
		blockHash := sha256.Sum256(blockJSON)
		h := sha256.New()
		_, _ = h.Write(prefixState)
		_, _ = h.Write(blockHash[:])
		prefixFingerprint := [32]byte(h.Sum(nil))
		prefixState = prefixFingerprint[:]
		profile.blocks = append(profile.blocks, cacheBlock{prefixFingerprint: prefixFingerprint, cumulativeTokens: cumulativeTokens})

		if block.breakpointTTL != nil {
			ttl := minDuration(*block.breakpointTTL, cacheMaxSupportedTTL)
			activeTTL = &ttl
			if _, ok := seenBreakpoints[index]; !ok {
				profile.breakpoints = append(profile.breakpoints, cacheBreakpoint{blockIndex: index, ttl: ttl})
				seenBreakpoints[index] = struct{}{}
			}
		}
		if block.isMessageEnd && block.messageIndex != nil && activeTTL != nil {
			if _, ok := seenBreakpoints[index]; !ok {
				profile.breakpoints = append(profile.breakpoints, cacheBreakpoint{blockIndex: index, ttl: *activeTTL})
				seenBreakpoints[index] = struct{}{}
			}
		}
	}
	if profile.lastCacheableBreakpoint() == nil {
		return nil, false
	}
	return profile, true
}

func flattenCacheBlocks(ctx context.Context, payload map[string]any) []pendingCacheBlock {
	var blocks []pendingCacheBlock
	if tools, ok := payload["tools"].([]any); ok {
		for toolIndex, tool := range tools {
			value := stripCacheControl(tool)
			blocks = append(blocks, pendingCacheBlock{
				value: map[string]any{"kind": "tool", "tool_index": toolIndex, "tool": value},
				// 工具块按序列化后的真实 token 计数，不用 kiroTokensPerTool 拍平值。
				//
				// 真实 Claude Code 工具 schema 单个 300~1500 token，15 个工具实测约 21000，
				// 而拍平估算只给 15*150=2250，低估约 9 倍。后果不是「命中率略低」而是
				// 「整个 profile 被拒」：cacheableBreakpoints 用累计值与 minCacheable 比较，
				// opus 系阈值 4096（见 minimumCacheableTokens，该值是被
				// TestKiroMinimumCacheableTokens 钉死的显式契约，不应为此调低）。带 tools 的
				// opus 短请求累计值卡在 2000 上下 → lastCacheableBreakpoint 为 nil →
				// buildCacheProfileFromBlocks 返回 false → 该请求零缓存，却仍然计入
				// 命中率分母。
				//
				// 只改这里（B 侧）不动 countKiroInputTokensFromPayload 等计数器（T 侧）：
				// P1 归一化后命中率 = B_matched/B_last，T 被约掉，所以修正 B 即可解决问题；
				// 而 T 还喂给计费兜底与 count_tokens 对外契约，改动会牵连账单。两侧工具口径
				// 因此不一致，但归一化把 B_last 精确映射到 T，该差异不会外泄。
				tokens:        countKiroSerializedValueTokens(value),
				breakpointTTL: extractCacheTTL(tool),
			})
		}
	}
	for systemIndex, systemBlock := range normalizeKiroSystemBlocks(payload["system"]) {
		value := stripCacheControl(systemBlock)
		canonicalizeKiroSystemBlock(value)
		blocks = append(blocks, pendingCacheBlock{
			value:  map[string]any{"kind": "system", "system_index": systemIndex, "block": value},
			tokens: countKiroSystemBlockTokens(systemBlock), breakpointTTL: extractCacheTTL(systemBlock),
		})
	}
	messages, _ := payload["messages"].([]any)
	for messageIndex, rawMessage := range messages {
		message, _ := rawMessage.(map[string]any)
		role, _ := message["role"].(string)
		content := message["content"]
		switch typed := content.(type) {
		case string:
			mi := messageIndex
			block := map[string]any{"type": "text", "text": typed}
			blocks = append(blocks, pendingCacheBlock{
				value:  map[string]any{"kind": "message", "message_index": messageIndex, "role": role, "block_index": 0, "block": block},
				tokens: countKiroMessageContentTokens(ctx, block), messageIndex: &mi, isMessageEnd: true,
			})
		case []any:
			lastBlockIndex := len(typed) - 1
			for blockIndex, rawBlock := range typed {
				mi := messageIndex
				value := stripCacheControl(rawBlock)
				blocks = append(blocks, pendingCacheBlock{
					value:  map[string]any{"kind": "message", "message_index": messageIndex, "role": role, "block_index": blockIndex, "block": value},
					tokens: countKiroMessageContentTokens(ctx, rawBlock), breakpointTTL: extractCacheTTL(rawBlock), messageIndex: &mi, isMessageEnd: blockIndex == lastBlockIndex,
				})
			}
		}
	}
	return blocks
}

func flattenResponsesCacheBlocks(ctx context.Context, payload map[string]any) []pendingCacheBlock {
	var blocks []pendingCacheBlock
	if instructions, ok := payload["instructions"].(string); strings.TrimSpace(instructions) != "" && ok {
		block := map[string]any{"type": "input_text", "text": strings.TrimSpace(instructions)}
		blocks = append(blocks, pendingCacheBlock{
			value:        map[string]any{"kind": "instructions", "block": block},
			tokens:       countKiroMessageContentTokens(ctx, block),
			isMessageEnd: true,
		})
	}

	switch input := payload["input"].(type) {
	case string:
		block := map[string]any{"type": "input_text", "text": input}
		blocks = append(blocks, pendingCacheBlock{
			value:        map[string]any{"kind": "input", "input_index": 0, "role": "user", "block_index": 0, "block": block},
			tokens:       countKiroMessageContentTokens(ctx, block),
			isMessageEnd: true,
		})
	case []any:
		cacheableItemCount := countResponsesCacheableInputItems(input)
		seenCacheableItems := 0
		for itemIndex, rawItem := range input {
			if !isResponsesCacheableInputItem(rawItem) {
				blocks = appendKiroResponsesInputItemBlocks(ctx, blocks, itemIndex, rawItem, false)
				continue
			}
			seenCacheableItems++
			isStableHistoryItem := seenCacheableItems < cacheableItemCount
			blocks = appendKiroResponsesInputItemBlocks(ctx, blocks, itemIndex, rawItem, isStableHistoryItem)
		}
	}
	return blocks
}

func flattenChatCompletionsCacheBlocks(ctx context.Context, payload map[string]any) []pendingCacheBlock {
	var blocks []pendingCacheBlock
	if instructions, ok := payload["instructions"].(string); ok && strings.TrimSpace(instructions) != "" {
		block := map[string]any{"type": "input_text", "text": strings.TrimSpace(instructions)}
		blocks = append(blocks, pendingCacheBlock{
			value:  map[string]any{"kind": "instructions", "block": block},
			tokens: countKiroMessageContentTokens(ctx, block),
		})
	}

	messages, _ := payload["messages"].([]any)
	for messageIndex, rawMessage := range messages {
		markMessageEnd := isChatCompletionsCacheableMessage(rawMessage)
		blocks = appendKiroChatCompletionsMessageBlocks(ctx, blocks, messageIndex, rawMessage, markMessageEnd)
	}
	return blocks
}

func isChatCompletionsCacheableMessage(rawMessage any) bool {
	message, ok := rawMessage.(map[string]any)
	if !ok {
		return false
	}
	role, _ := message["role"].(string)
	return strings.TrimSpace(role) != ""
}

func appendKiroChatCompletionsMessageBlocks(ctx context.Context, blocks []pendingCacheBlock, messageIndex int, rawMessage any, markMessageEnd bool) []pendingCacheBlock {
	start := len(blocks)
	message, ok := rawMessage.(map[string]any)
	if !ok {
		return blocks
	}
	role, _ := message["role"].(string)
	name, _ := message["name"].(string)

	if content, ok := message["content"]; ok {
		blocks = appendKiroChatCompletionsContentBlocks(ctx, blocks, messageIndex, role, name, content)
	}
	if reasoning, ok := message["reasoning_content"].(string); ok && reasoning != "" {
		block := map[string]any{"type": "reasoning", "thinking": reasoning}
		blocks = append(blocks, pendingCacheBlock{
			value:  map[string]any{"kind": "message_reasoning", "message_index": messageIndex, "role": role, "name": name, "block": block},
			tokens: countKiroMessageContentTokens(ctx, block),
		})
	}
	if toolCalls, ok := message["tool_calls"]; ok {
		value := kiroJSONCompatibleValue(toolCalls)
		blocks = append(blocks, pendingCacheBlock{
			value:  map[string]any{"kind": "message_tool_calls", "message_index": messageIndex, "role": role, "name": name, "block": value},
			tokens: countKiroSerializedValueTokens(value),
		})
	}
	if toolCallID, ok := message["tool_call_id"].(string); ok && toolCallID != "" {
		value := map[string]any{"tool_call_id": toolCallID}
		blocks = append(blocks, pendingCacheBlock{
			value:  map[string]any{"kind": "message_tool_call_id", "message_index": messageIndex, "role": role, "name": name, "block": value},
			tokens: countKiroSerializedValueTokens(value),
		})
	}
	if functionCall, ok := message["function_call"]; ok {
		value := kiroJSONCompatibleValue(functionCall)
		blocks = append(blocks, pendingCacheBlock{
			value:  map[string]any{"kind": "message_function_call", "message_index": messageIndex, "role": role, "name": name, "block": value},
			tokens: countKiroSerializedValueTokens(value),
		})
	}
	return markKiroResponsesInputItemEnd(blocks, start, messageIndex, markMessageEnd)
}

func appendKiroChatCompletionsContentBlocks(ctx context.Context, blocks []pendingCacheBlock, messageIndex int, role string, name string, content any) []pendingCacheBlock {
	switch typed := content.(type) {
	case string:
		block := map[string]any{"type": "text", "text": typed}
		return append(blocks, pendingCacheBlock{
			value:  map[string]any{"kind": "message", "message_index": messageIndex, "role": role, "name": name, "block_index": 0, "block": block},
			tokens: countKiroMessageContentTokens(ctx, block),
		})
	case []any:
		for blockIndex, rawBlock := range typed {
			block := rawBlock
			if text, ok := rawBlock.(string); ok {
				block = map[string]any{"type": "text", "text": text}
			}
			blocks = append(blocks, pendingCacheBlock{
				value:  map[string]any{"kind": "message", "message_index": messageIndex, "role": role, "name": name, "block_index": blockIndex, "block": kiroJSONCompatibleValue(block)},
				tokens: countKiroMessageContentTokens(ctx, block),
			})
		}
	case map[string]any:
		blocks = append(blocks, pendingCacheBlock{
			value:  map[string]any{"kind": "message", "message_index": messageIndex, "role": role, "name": name, "block_index": 0, "block": kiroJSONCompatibleValue(typed)},
			tokens: countKiroMessageContentTokens(ctx, typed),
		})
	}
	return blocks
}

// applyDefaultCacheBreakpoints 在每个消息末尾与最后一个块上放置断点。
//
// 注意它会无条件覆写 breakpointTTL。responses / chat_completions 是 OpenAI 形态、客户端
// 不下发 cache_control，无值可覆盖；Anthropic 路径必须先用 hasClientCacheBreakpoint
// 判空后才可调用，否则会把客户端显式的 ttl:"1h" 降级成默认 5m。
func applyDefaultCacheBreakpoints(blocks []pendingCacheBlock, ttl time.Duration) {
	if len(blocks) == 0 {
		return
	}
	for i := range blocks {
		if blocks[i].isMessageEnd {
			blocks[i].breakpointTTL = &ttl
		}
	}
	// Keep the first stable prelude block cacheable on every turn. The previous
	// implementation marked only the newest block before the current user turn.
	// On the first request that was usually the system block, but on later turns
	// it moved to the previous assistant message; the already-written system
	// prefix then had no matching breakpoint and a large conversation appeared
	// to have cache_read=0 forever. The prelude fingerprint is stable and must
	// remain a breakpoint while history grows.
	lastMessage := -1
	for _, block := range blocks {
		if block.messageIndex != nil && *block.messageIndex > lastMessage {
			lastMessage = *block.messageIndex
		}
	}
	for i := range blocks {
		if blocks[i].messageIndex == nil ||
			(lastMessage >= 0 && blocks[i].messageIndex != nil && *blocks[i].messageIndex < lastMessage) {
			blocks[i].breakpointTTL = &ttl
			break
		}
	}
	for i := len(blocks) - 1; i >= 0; i-- {
		if blocks[i].messageIndex == nil || lastMessage < 0 || *blocks[i].messageIndex < lastMessage {
			blocks[i].breakpointTTL = &ttl
			break
		}
	}
	blocks[len(blocks)-1].breakpointTTL = &ttl
}

// hasClientCacheBreakpoint 判断客户端是否下发了任何 cache_control 断点。
func hasClientCacheBreakpoint(blocks []pendingCacheBlock) bool {
	for i := range blocks {
		if blocks[i].breakpointTTL != nil {
			return true
		}
	}
	return false
}

func countResponsesCacheableInputItems(input []any) int {
	count := 0
	for _, rawItem := range input {
		if isResponsesCacheableInputItem(rawItem) {
			count++
		}
	}
	return count
}

func isResponsesCacheableInputItem(rawItem any) bool {
	if _, ok := rawItem.(string); ok {
		return true
	}
	item, ok := rawItem.(map[string]any)
	if !ok {
		return false
	}
	itemType, _ := item["type"].(string)
	return itemType != "additional_tools"
}

func appendKiroResponsesInputItemBlocks(ctx context.Context, blocks []pendingCacheBlock, itemIndex int, rawItem any, markMessageEnd bool) []pendingCacheBlock {
	start := len(blocks)
	if text, ok := rawItem.(string); ok {
		block := map[string]any{"type": "input_text", "text": text}
		blocks = append(blocks, pendingCacheBlock{
			value:  map[string]any{"kind": "input", "input_index": itemIndex, "role": "user", "block_index": 0, "block": block},
			tokens: countKiroMessageContentTokens(ctx, block),
		})
		return markKiroResponsesInputItemEnd(blocks, start, itemIndex, markMessageEnd)
	}
	item, ok := rawItem.(map[string]any)
	if !ok {
		return blocks
	}
	itemType, _ := item["type"].(string)
	if itemType == "additional_tools" {
		return blocks
	}
	role, _ := item["role"].(string)
	if role == "" && (itemType == "message" || itemType == "") {
		role = "user"
	}
	if content, ok := item["content"]; ok {
		blocks = appendKiroResponsesContentBlocks(ctx, blocks, itemIndex, role, content)
		return markKiroResponsesInputItemEnd(blocks, start, itemIndex, markMessageEnd)
	}
	value := kiroJSONCompatibleValue(item)
	blocks = append(blocks, pendingCacheBlock{
		value:  map[string]any{"kind": "input_item", "input_index": itemIndex, "type": itemType, "block": value},
		tokens: countKiroSerializedValueTokens(value),
	})
	return markKiroResponsesInputItemEnd(blocks, start, itemIndex, markMessageEnd)
}

func markKiroResponsesInputItemEnd(blocks []pendingCacheBlock, start, itemIndex int, markMessageEnd bool) []pendingCacheBlock {
	if !markMessageEnd || len(blocks) <= start {
		return blocks
	}
	last := len(blocks) - 1
	mi := itemIndex
	blocks[last].messageIndex = &mi
	blocks[last].isMessageEnd = true
	return blocks
}

func appendKiroResponsesContentBlocks(ctx context.Context, blocks []pendingCacheBlock, itemIndex int, role string, content any) []pendingCacheBlock {
	switch typed := content.(type) {
	case string:
		block := map[string]any{"type": "input_text", "text": typed}
		return append(blocks, pendingCacheBlock{
			value:  map[string]any{"kind": "input", "input_index": itemIndex, "role": role, "block_index": 0, "block": block},
			tokens: countKiroMessageContentTokens(ctx, block),
		})
	case []any:
		for blockIndex, rawBlock := range typed {
			block := rawBlock
			if text, ok := rawBlock.(string); ok {
				block = map[string]any{"type": "input_text", "text": text}
			}
			blocks = append(blocks, pendingCacheBlock{
				value:  map[string]any{"kind": "input", "input_index": itemIndex, "role": role, "block_index": blockIndex, "block": kiroJSONCompatibleValue(block)},
				tokens: countKiroMessageContentTokens(ctx, block),
			})
		}
	case map[string]any:
		blocks = append(blocks, pendingCacheBlock{
			value:  map[string]any{"kind": "input", "input_index": itemIndex, "role": role, "block_index": 0, "block": kiroJSONCompatibleValue(typed)},
			tokens: countKiroMessageContentTokens(ctx, typed),
		})
	}
	return blocks
}

func countKiroResponsesInputTokens(payload map[string]any, blocks []pendingCacheBlock, toolCount int) int {
	tokens := toolCount * kiroTokensPerTool
	for _, block := range blocks {
		tokens += max(block.tokens, 0)
	}
	if input, ok := payload["input"].([]any); ok {
		tokens += len(input) * kiroTokensPerMessage
	}
	return max(tokens, 1)
}

func countKiroChatCompletionsInputTokens(payload map[string]any, blocks []pendingCacheBlock, toolCount int) int {
	tokens := toolCount * kiroTokensPerTool
	for _, block := range blocks {
		tokens += max(block.tokens, 0)
	}
	if messages, ok := payload["messages"].([]any); ok {
		tokens += len(messages) * kiroTokensPerMessage
	}
	return max(tokens, 1)
}

func kiroNestedValue(payload map[string]any, keys ...string) any {
	var current any = payload
	for _, key := range keys {
		m, ok := current.(map[string]any)
		if !ok {
			return nil
		}
		current = m[key]
	}
	return current
}

func kiroJSONCompatibleValue(value any) any {
	b, err := json.Marshal(value)
	if err != nil {
		return value
	}
	var out any
	if err := json.Unmarshal(b, &out); err != nil {
		return value
	}
	return out
}

func normalizeKiroSystemBlocks(system any) []any {
	switch typed := system.(type) {
	case nil:
		return nil
	case string:
		return []any{map[string]any{"type": "text", "text": typed}}
	case []any:
		return typed
	default:
		return []any{typed}
	}
}

func canonicalizeKiroSystemBlock(value any) {
	obj, ok := value.(map[string]any)
	if !ok {
		return
	}
	blockType, _ := obj["type"].(string)
	if blockType != "" && blockType != "text" {
		return
	}
	text, _ := obj["text"].(string)
	if strings.HasPrefix(text, "x-anthropic-billing-header:") {
		obj["text"] = "__anthropic_billing_header__"
	}
}

func extractCacheTTL(value any) *time.Duration {
	obj, ok := value.(map[string]any)
	if !ok {
		return nil
	}
	cc, ok := obj["cache_control"].(map[string]any)
	if !ok || !strings.EqualFold(strings.TrimSpace(cacheAsString(cc["type"])), "ephemeral") {
		return nil
	}
	ttl := cacheDefaultTTL
	if strings.EqualFold(strings.TrimSpace(cacheAsString(cc["ttl"])), "1h") {
		ttl = cacheOneHourTTL
	}
	return &ttl
}

func (p *cacheProfile) cacheableBreakpoints() []resolvedCacheBreakpoint {
	if p == nil {
		return nil
	}
	resolved := make([]resolvedCacheBreakpoint, 0, len(p.breakpoints))
	for _, breakpoint := range p.breakpoints {
		if breakpoint.blockIndex < 0 || breakpoint.blockIndex >= len(p.blocks) {
			continue
		}
		block := p.blocks[breakpoint.blockIndex]
		minTokens := p.minCacheable
		if p.policy.Kind == CacheStrategyKindStableSegment {
			minTokens = max(minTokens, p.policy.StableSegment.MinSegmentTokens)
		}
		if block.cumulativeTokens < minTokens {
			continue
		}
		resolved = append(resolved, resolvedCacheBreakpoint{blockIndex: breakpoint.blockIndex, cumulativeTokens: block.cumulativeTokens, ttl: breakpoint.ttl})
	}
	return resolved
}

func (p *cacheProfile) lastCacheableBreakpoint() *resolvedCacheBreakpoint {
	if p == nil {
		return nil
	}
	if p.usesPerBlockLookupPoints() {
		for i := len(p.breakpoints) - 1; i >= 0; i-- {
			b := p.breakpoints[i]
			if b.blockIndex >= 0 && b.blockIndex < len(p.blocks) {
				return &resolvedCacheBreakpoint{blockIndex: b.blockIndex, cumulativeTokens: p.blocks[b.blockIndex].cumulativeTokens, ttl: b.ttl}
			}
		}
		return nil
	}
	breakpoints := p.cacheableBreakpoints()
	if len(breakpoints) == 0 {
		return nil
	}
	last := breakpoints[len(breakpoints)-1]
	return &last
}

func (p *cacheProfile) usesPerBlockLookupPoints() bool {
	return p != nil && (p.policy.Kind == CacheStrategyKindPrefix || p.policy.Kind == CacheStrategyKindBounded)
}

func (p *cacheProfile) lookupPoints() []resolvedCacheBreakpoint {
	if p == nil {
		return nil
	}
	if !p.usesPerBlockLookupPoints() {
		return p.cacheableBreakpoints()
	}
	uniformTTL := cacheDefaultTTL
	if n := len(p.breakpoints); n > 0 {
		uniformTTL = p.breakpoints[n-1].ttl
	}
	resolved := make([]resolvedCacheBreakpoint, 0, len(p.blocks))
	for i, block := range p.blocks {
		resolved = append(resolved, resolvedCacheBreakpoint{blockIndex: i, cumulativeTokens: block.cumulativeTokens, ttl: uniformTTL})
	}
	return resolved
}

func (t *cacheTracker) compute(ctx context.Context, remote KiroCacheEmulationRemoteStore, cacheKey uint64, profile *cacheProfile) *cacheEmulationUsage {
	out := &cacheEmulationUsage{}
	if t == nil || profile == nil || cacheKey == 0 {
		return out
	}
	if profile.nativeSourceProfile && profile.policy.Kind == CacheStrategyKindStableSegment && profile.nativeSplitTotal() < profile.policy.StableSegment.MinTotalInputTokens {
		return out
	}
	lastBreakpoint := profile.lastCacheableBreakpoint()
	if lastBreakpoint == nil {
		return out
	}
	lastBreakpointTokens := profile.cacheTokensForBreakpoint(lastBreakpoint.cumulativeTokens)
	if profile.usesPerBlockLookupPoints() {
		lastBreakpointTokens = profile.cacheTargetTokens()
	}
	if profile.usesPerBlockLookupPoints() && lastBreakpointTokens <= 0 {
		return out
	}
	if profile.nativeSourceProfile && profile.policy.Kind == CacheStrategyKindStableSegment && lastBreakpointTokens < max(profile.policy.StableSegment.MinSegmentTokens, 1) {
		return out
	}
	if profile.suppressFirstTurnFallbackRead {
		out.CacheCreationInputTokens = lastBreakpointTokens
		out.CacheCreation5mInputTokens, out.CacheCreation1hInputTokens = profile.ttlBreakdown(0)
		return out
	}
	now := time.Now()
	t.mu.Lock()
	t.pruneLocked(now)

	matchedTokens := 0
	var refreshed *KiroCacheRemoteEntry
	if accountEntries := t.entries[cacheKey]; accountEntries != nil {
		breakpoints := profile.lookupPoints()
		perBlock := profile.usesPerBlockLookupPoints()
		lookup := func(from, to int) bool {
			for i := from; i >= to; i-- {
				breakpoint := breakpoints[i]
				if perBlock && breakpoint.cumulativeTokens < profile.minCacheable {
					continue
				}
				candidate := profile.blocks[breakpoint.blockIndex]
				entry, ok := accountEntries[candidate.prefixFingerprint]
				if !ok || !entry.expiresAt.After(now) {
					continue
				}
				if perBlock {
					matchedTokens = min(max(entry.tokens, 0), lastBreakpointTokens)
					entry.lastUsedAt = now
					entry.expiresAt = now.Add(cacheStateTTL(profile.policy, entry.ttl))
					accountEntries[candidate.prefixFingerprint] = entry
					refreshed = &KiroCacheRemoteEntry{Fingerprint: candidate.prefixFingerprint, Tokens: entry.tokens, TTL: cacheStateTTL(profile.policy, entry.ttl)}
					return true
				}
				matchedTokens = profile.cacheTokensForBreakpoint(breakpoint.cumulativeTokens)
				if profile.policy.Kind == CacheStrategyKindStableSegment || profile.nativeSourceProfile {
					matchedTokens = min(matchedTokens, entry.tokens)
				}
				if profile.nativeSourceProfile {
					entry.lastUsedAt = now
					entry.expiresAt = now.Add(cacheStateTTL(profile.policy, entry.ttl))
					accountEntries[candidate.prefixFingerprint] = entry
					refreshed = &KiroCacheRemoteEntry{Fingerprint: candidate.prefixFingerprint, Tokens: entry.tokens, TTL: cacheStateTTL(profile.policy, entry.ttl)}
				}
				return true
			}
			return false
		}
		if len(breakpoints) > 0 {
			fastStart := len(breakpoints) - 1
			fastEnd := max(len(breakpoints)-cachePrefixLookbackLimit, 0)
			found := lookup(fastStart, fastEnd)
			if !found && fastEnd > 0 {
				lookup(fastEnd-1, 0)
			}
		}
	}
	t.mu.Unlock()
	if refreshed != nil && remote != nil {
		refreshKiroCacheRemote(remote, cacheKey, *refreshed)
	}

	if matchedTokens == 0 && remote != nil && ctx != nil {
		matchedTokens = t.lookupRemoteAndBackfill(ctx, remote, cacheKey, profile, now)
	}
	newTokens := max(lastBreakpointTokens-matchedTokens, 0)
	out.CacheReadInputTokens = max(matchedTokens, 0)
	out.CacheCreationInputTokens = newTokens
	out.CacheCreation5mInputTokens, out.CacheCreation1hInputTokens = profile.ttlBreakdown(matchedTokens)
	return out
}

func (t *cacheTracker) lookupRemoteAndBackfill(ctx context.Context, remote KiroCacheEmulationRemoteStore, cacheKey uint64, profile *cacheProfile, now time.Time) int {
	perBlock := profile.usesPerBlockLookupPoints()
	points := profile.lookupPoints()
	candidates := make([]resolvedCacheBreakpoint, 0, len(points))
	fingerprints := make([][32]byte, 0, len(points))
	for i := len(points) - 1; i >= 0; i-- {
		point := points[i]
		if perBlock && point.cumulativeTokens < profile.minCacheable {
			continue
		}
		candidates = append(candidates, point)
		fingerprints = append(fingerprints, profile.blocks[point.blockIndex].prefixFingerprint)
	}
	alive, err := remote.LookupAlive(ctx, cacheKey, fingerprints)
	if err != nil {
		return 0
	}
	for i, point := range candidates {
		stored, ok := alive[fingerprints[i]]
		if !ok || stored.TTL <= 0 || stored.RemainingTTL <= 0 {
			continue
		}
		ttl := minDuration(stored.TTL, point.ttl)
		remaining := minDuration(stored.RemainingTTL, ttl)
		tokens := profile.blocks[point.blockIndex].cumulativeTokens
		if profile.nativeSourceProfile {
			tokens = min(tokens, max(stored.Tokens, 0))
			ttl = cacheStateTTL(profile.policy, stored.TTL)
			remaining = ttl
		}
		if perBlock {
			tokens = stored.Tokens
			ttl = cacheStateTTL(profile.policy, stored.TTL)
			remaining = ttl
		}
		t.mu.Lock()
		accountEntries := t.entries[cacheKey]
		if accountEntries == nil {
			accountEntries = make(map[[32]byte]cacheEntry)
			t.entries[cacheKey] = accountEntries
		}
		accountEntries[fingerprints[i]] = cacheEntry{
			tokens: tokens, ttl: ttl, expiresAt: now.Add(remaining), lastUsedAt: now,
			estimatedBytes: 64, expireAfterIdleSec: profile.policy.ExpireAfterIdleSeconds,
		}
		t.mu.Unlock()
		if perBlock {
			refreshKiroCacheRemote(remote, cacheKey, KiroCacheRemoteEntry{Fingerprint: fingerprints[i], Tokens: tokens, TTL: ttl})
			return min(max(tokens, 0), profile.cacheTargetTokens())
		}
		if profile.nativeSourceProfile {
			refreshKiroCacheRemote(remote, cacheKey, KiroCacheRemoteEntry{Fingerprint: fingerprints[i], Tokens: tokens, TTL: ttl})
			return min(profile.cacheTokensForBreakpoint(point.cumulativeTokens), tokens)
		}
		return profile.cacheTokensForBreakpoint(point.cumulativeTokens)
	}
	return 0
}

// target_cache_tokens is based on the request total, not on breakpoint position.
func (p *cacheProfile) cacheTargetTokens() int {
	if p == nil {
		return 0
	}
	total := p.runtimeInputTokens
	if p.k1HighCacheBlocks {
		total = p.totalInputTokens
	}
	if total <= 1 {
		return 0
	}
	target := min(scaleCacheTokens(total, effectiveCacheReadRatio(p, p.policy.CoverageRatio)), total-1)
	if p.policy.MaxCoverageTokens > 0 {
		target = min(target, p.policy.MaxCoverageTokens)
	}
	if target < p.minCacheable {
		return 0
	}
	return target
}

func (p *cacheProfile) cacheTokensForBreakpoint(cumulativeTokens int) int {
	if p == nil {
		return 0
	}
	if p.nativeSourceProfile {
		points := p.lookupPoints()
		if len(points) == 0 {
			return 0
		}
		return min(max(cumulativeTokens, 0), p.nativeCoveredTokens(points[len(points)-1].cumulativeTokens))
	}
	if p.usesPerBlockLookupPoints() && p.policyEnabled {
		points := p.lookupPoints()
		if len(points) == 0 || points[len(points)-1].cumulativeTokens <= 0 {
			return 0
		}
		flatTotal := points[len(points)-1].cumulativeTokens
		target := p.cacheTargetTokens()
		return min(cacheRounded(float64(max(cumulativeTokens, 0))/float64(flatTotal)*float64(target)), target)
	}
	if !p.scaleBreakpointsToInputTokens {
		tokens := min(max(cumulativeTokens, 0), p.runtimeInputTokens)
		if p.policy.Kind == CacheStrategyKindStableSegment {
			tokens = scaleCacheTokens(tokens, p.policy.CoverageRatio)
			if p.policy.MaxCoverageTokens > 0 {
				tokens = min(tokens, p.policy.MaxCoverageTokens)
			}
		}
		return tokens
	}
	lastBreakpoint := p.lastCacheableBreakpoint()
	if lastBreakpoint == nil || lastBreakpoint.cumulativeTokens <= 0 {
		return min(max(cumulativeTokens, 0), p.runtimeInputTokens)
	}
	scaled := int(math.Round(float64(max(cumulativeTokens, 0)) * float64(p.runtimeInputTokens) / float64(lastBreakpoint.cumulativeTokens)))
	if p.policyEnabled {
		scaled = scaleCacheTokens(scaled, p.policy.CoverageRatio)
		if p.policy.MaxCoverageTokens > 0 {
			scaled = min(scaled, p.policy.MaxCoverageTokens)
		}
	}
	return min(max(scaled, 0), p.runtimeInputTokens)
}

func (p *cacheProfile) ttlBreakdown(matchedTokens int) (int, int) {
	newTokens := p.creationTokens(matchedTokens)
	if newTokens == 0 {
		return 0, 0
	}
	// 这里只按「客户端声明」（优先级第 3 级）先做一次分桶。第 1、2 级在
	// mergeAndCommit* 里拿到上游响应后才可能翻转，见 resolveReportedTTLTier。
	if p.clientTTLTier() == CacheTTLTier1h {
		return 0, newTokens
	}
	return newTokens, 0
}

// creationTokens 是本次请求新写入缓存的 token 数，ttlBreakdown 的两个桶之和恒等于它。
func (p *cacheProfile) creationTokens(matchedTokens int) int {
	lastBreakpoint := p.lastCacheableBreakpoint()
	if lastBreakpoint == nil {
		return 0
	}
	if p.usesPerBlockLookupPoints() {
		return max(p.cacheTargetTokens()-matchedTokens, 0)
	}
	return max(p.cacheTokensForBreakpoint(lastBreakpoint.cumulativeTokens)-matchedTokens, 0)
}

// clientTTLTier 返回客户端通过 cache_control.ttl 表达的档位（优先级第 3 级）。
//
// 注意这里无法区分「客户端显式写了 5m」和「客户端没表态、断点吃了默认 TTL」：
// 两者在 breakpointTTL 上都落成 DefaultTTLSeconds。这个区分对最终结果没有影响 ——
// 第 4 级的协议缺省也是 5m，两条路殊途同归。真正需要区分「未表态」的只有第 1、2 级，
// 它们各有独立的表达方式（空串 / 两个桶都为 0）。
func (p *cacheProfile) clientTTLTier() string {
	if p == nil {
		return CacheTTLTierUnset
	}
	if p.policy.ReportedTTLMode != "" {
		return explicitRequestCacheTTLTier(p.rawBody)
	}
	lastBreakpoint := p.lastCacheableBreakpoint()
	if lastBreakpoint == nil {
		return CacheTTLTierUnset
	}
	if lastBreakpoint.ttl >= cacheOneHourTTL {
		return CacheTTLTier1h
	}
	return CacheTTLTier5m
}

// trustUpstreamTTLTier：nil ⇒ true。存量策略没有这个字段，默认必须是「采信上游」，
// 否则三方按 1h 计费而我们按 5m 上报，差价由平台吃掉。
func trustUpstreamTTLTier(policy CacheStrategyConfig) bool {
	return policy.TrustUpstreamTTLTier == nil || *policy.TrustUpstreamTTLTier
}

// upstreamTTLTier 读上游响应实际返回的档位（优先级第 2 级）。
// 两个桶都为 0 ⇒ 上游未表态，返回 Unset 让优先级链继续往下走；
// 两个桶都非零（混合写入）⇒ 取较大的一侧，因为分桶是二选一，无法如实表达混合。
func upstreamTTLTier(fiveMin, oneHour int) string {
	if oneHour > 0 && oneHour >= fiveMin {
		return CacheTTLTier1h
	}
	if fiveMin > 0 {
		return CacheTTLTier5m
	}
	return CacheTTLTierUnset
}

// resolveReportedTTLTier 按四级优先级链定出最终上报档位：
//
//  1. 策略强制档位     —— 管理员意志
//  2. 上游实际返回档位 —— 成本真相（可由 trust_upstream_ttl_tier 关闭）
//  3. 客户端声明档位   —— 用户意图
//  4. 5m              —— Anthropic 协议缺省（未声明 ttl 即为 5m）
//
// 返回值恒为 CacheTTLTier5m 或 CacheTTLTier1h，绝不返回 Unset：上报时
// cache_creation_input_tokens 必须与两个桶自洽，留空会让下游计费算出 0。
func resolveReportedTTLTier(policy CacheStrategyConfig, clientTier string, upstream5m, upstream1h int) string {
	if policy.ForcedTTLTier == CacheTTLTier5m || policy.ForcedTTLTier == CacheTTLTier1h {
		return policy.ForcedTTLTier
	}
	if policy.ReportedTTLMode != "" {
		switch policy.ReportedTTLMode {
		case "force_5m":
			return CacheTTLTier5m
		case "force_1h":
			return CacheTTLTier1h
		case "upstream_then_request_default_5m":
			if upstream1h > 0 {
				return CacheTTLTier1h
			}
		}
		if clientTier == CacheTTLTier5m || clientTier == CacheTTLTier1h {
			return clientTier
		}
		if policy.ReportedTTLMode == "follow_request_default_1h" {
			return CacheTTLTier1h
		}
		return CacheTTLTier5m
	}
	if trustUpstreamTTLTier(policy) {
		if tier := upstreamTTLTier(upstream5m, upstream1h); tier != CacheTTLTierUnset {
			return tier
		}
	}
	if clientTier == CacheTTLTier1h || clientTier == CacheTTLTier5m {
		return clientTier
	}
	return CacheTTLTier5m
}

// applyTTLTierToClaudeUsage 把已经算好的 cache_creation_input_tokens 全额压进
// 目标档位的桶，另一个桶清零。总额不变 —— 这是「能被正常计费」的硬要求：
// ephemeral_5m + ephemeral_1h 必须恒等于 cache_creation_input_tokens。
func applyTTLTierToClaudeUsage(usage *ClaudeUsage, tier string) {
	if usage == nil {
		return
	}
	total := usage.CacheCreationInputTokens
	if total <= 0 {
		// 没有新建缓存时两个桶都必须是 0，不能残留上一次投影的值。
		usage.CacheCreation5mTokens = 0
		usage.CacheCreation1hTokens = 0
		return
	}
	if tier == CacheTTLTier1h {
		usage.CacheCreation5mTokens = 0
		usage.CacheCreation1hTokens = total
		return
	}
	usage.CacheCreation5mTokens = total
	usage.CacheCreation1hTokens = 0
}

func (t *cacheTracker) update(cacheKey uint64, profile *cacheProfile, remote KiroCacheEmulationRemoteStore) {
	if t == nil || profile == nil || cacheKey == 0 {
		return
	}
	if profile.nativeSourceProfile && profile.policy.Kind == CacheStrategyKindStableSegment && profile.nativeSplitTotal() < profile.policy.StableSegment.MinTotalInputTokens {
		return
	}
	now := time.Now()
	t.mu.Lock()
	t.pruneLocked(now)
	accountEntries := t.entries[cacheKey]
	if accountEntries == nil {
		accountEntries = make(map[[32]byte]cacheEntry)
		t.entries[cacheKey] = accountEntries
	}
	perBlock := profile.usesPerBlockLookupPoints()
	lookupPoints := profile.lookupPoints()
	flatTotalTokens := 0
	if perBlock && len(lookupPoints) > 0 {
		flatTotalTokens = lookupPoints[len(lookupPoints)-1].cumulativeTokens
	}
	lastBreakpoint := profile.lastCacheableBreakpoint()
	targetTokens := 0
	if perBlock && lastBreakpoint != nil {
		targetTokens = profile.cacheTargetTokens()
		if targetTokens < profile.minCacheable {
			targetTokens = 0
		}
	}
	if perBlock && targetTokens <= 0 {
		t.enforceBoundsLocked(cacheKey, profile.policy)
		t.mu.Unlock()
		return
	}
	for _, breakpoint := range lookupPoints {
		block := profile.blocks[breakpoint.blockIndex]
		if profile.policy.Kind == CacheStrategyKindStableSegment || profile.nativeSourceProfile {
			if profile.committedCacheTokens <= 0 {
				continue
			}
			block.cumulativeTokens = min(profile.cacheTokensForBreakpoint(block.cumulativeTokens), profile.committedCacheTokens)
			if profile.policy.Kind == CacheStrategyKindStableSegment && block.cumulativeTokens < profile.policy.StableSegment.MinSegmentTokens {
				continue
			}
		}
		if perBlock {
			if flatTotalTokens <= 0 || targetTokens <= 0 {
				continue
			}
			scaled := int(math.Round(float64(block.cumulativeTokens) / float64(flatTotalTokens) * float64(targetTokens)))
			scaled = min(max(scaled, 0), targetTokens)
			if scaled < profile.minCacheable {
				continue
			}
			block.cumulativeTokens = scaled
		}
		stateTTL := cacheStateTTL(profile.policy, breakpoint.ttl)
		expiresAt := now.Add(stateTTL)
		if perBlock {
			accountEntries[block.prefixFingerprint] = cacheEntry{
				tokens:             block.cumulativeTokens,
				ttl:                stateTTL,
				expiresAt:          expiresAt,
				lastUsedAt:         now,
				estimatedBytes:     64,
				expireAfterIdleSec: profile.policy.ExpireAfterIdleSeconds,
			}
			continue
		}
		entry, ok := accountEntries[block.prefixFingerprint]
		if ok {
			entry.tokens = max(entry.tokens, block.cumulativeTokens)
			entry.ttl = stateTTL
			if expiresAt.After(entry.expiresAt) {
				entry.expiresAt = expiresAt
			}
			entry.lastUsedAt = now
			if profile.policy.ExpireAfterIdleSeconds > 0 {
				entry.expireAfterIdleSec = profile.policy.ExpireAfterIdleSeconds
			}
			accountEntries[block.prefixFingerprint] = entry
			continue
		}
		accountEntries[block.prefixFingerprint] = cacheEntry{
			tokens:             block.cumulativeTokens,
			ttl:                stateTTL,
			expiresAt:          expiresAt,
			lastUsedAt:         now,
			estimatedBytes:     64,
			expireAfterIdleSec: profile.policy.ExpireAfterIdleSeconds,
		}
	}
	t.enforceBoundsLocked(cacheKey, profile.policy)
	t.mu.Unlock()

	if remote == nil {
		return
	}
	entries := make([]KiroCacheRemoteEntry, 0, len(lookupPoints))
	for _, breakpoint := range lookupPoints {
		block := profile.blocks[breakpoint.blockIndex]
		tokens := block.cumulativeTokens
		if profile.policy.Kind == CacheStrategyKindStableSegment || profile.nativeSourceProfile {
			if profile.committedCacheTokens <= 0 {
				continue
			}
			tokens = min(profile.cacheTokensForBreakpoint(tokens), profile.committedCacheTokens)
			if profile.policy.Kind == CacheStrategyKindStableSegment && tokens < profile.policy.StableSegment.MinSegmentTokens {
				continue
			}
		}
		if perBlock {
			if flatTotalTokens <= 0 || targetTokens <= 0 {
				continue
			}
			scaled := int(math.Round(float64(tokens) / float64(flatTotalTokens) * float64(targetTokens)))
			scaled = min(max(scaled, 0), targetTokens)
			if scaled < profile.minCacheable {
				continue
			}
			tokens = scaled
		}
		entries = append(entries, KiroCacheRemoteEntry{
			Fingerprint: block.prefixFingerprint,
			Tokens:      tokens,
			TTL:         cacheStateTTL(profile.policy, breakpoint.ttl),
		})
	}
	remoteStore := remote
	kiroCacheEmulationAsyncDispatch(func() {
		ctx, cancel := context.WithTimeout(context.Background(), kiroCacheEmulationRemoteWriteTimeout)
		defer cancel()
		_ = remoteStore.StoreEntries(ctx, cacheKey, entries)
	})
}

func (t *cacheTracker) controlState(cacheKey uint64, retention ...time.Duration) cacheControlState {
	if t == nil || cacheKey == 0 {
		return cacheControlState{}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.controls == nil {
		t.controls = make(map[uint64]cacheControlState)
	}
	state := t.controls[cacheKey]
	state.windowEvents = append([]cacheCreationWindowEvent(nil), state.windowEvents...)
	state.lastUsedAt = time.Now()
	if len(retention) > 0 {
		state.retention = retention[0]
	}
	if state.windowStart.IsZero() {
		state.windowStart = time.Now()
	}
	t.controls[cacheKey] = state
	return state
}

func (t *cacheTracker) recordSuccess(cacheKey uint64, attemptedCreationTokens, allowedCreationTokens int) {
	if t == nil || cacheKey == 0 {
		return
	}
	now := time.Now()
	t.mu.Lock()
	defer t.mu.Unlock()
	t.recordSuccessLocked(cacheKey, attemptedCreationTokens, allowedCreationTokens, now)
}

func applyCacheCreationControl(cacheKey uint64, control CacheCreationControl, usage *cacheEmulationUsage, stableWindow ...bool) cacheCreationControlDecision {
	decision := cacheCreationControlDecision{
		enabled: control.Enabled,
	}
	if usage == nil {
		return decision
	}
	decision.attempted = max(usage.CacheCreationInputTokens, 0)
	decision.allowed = decision.attempted
	if !control.Enabled || decision.attempted <= 0 {
		return decision
	}
	now := time.Now()
	state := globalCacheTracker.creationWindowState(cacheKey, control, now)
	stable := len(stableWindow) > 0 && stableWindow[0]
	return applyCacheCreationControlWithState(cacheKey, control, usage, state, now, stable)
}

func (t *cacheTracker) creationWindowState(cacheKey uint64, control CacheCreationControl, now time.Time) cacheControlState {
	if t == nil || cacheKey == 0 {
		return cacheControlState{}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.creationWindowStateLocked(cacheKey, control, now)
}

func pruneCreationWindow(state *cacheControlState, now time.Time) {
	if state.windowSeconds <= 0 {
		state.windowEvents = nil
		state.windowTokens = 0
		return
	}
	expired := 0
	for expired < len(state.windowEvents) && now.Sub(state.windowEvents[expired].at) >= time.Duration(state.windowSeconds)*time.Second {
		expired++
	}
	if expired > 0 {
		state.windowEvents = append([]cacheCreationWindowEvent(nil), state.windowEvents[expired:]...)
	}
	state.windowTokens = 0
	for _, event := range state.windowEvents {
		state.windowTokens = saturatingAddInt(state.windowTokens, event.tokens)
	}
}

func appendCreationWindow(state *cacheControlState, now time.Time, tokens int) {
	const maxWindowEvents = 128
	state.windowEvents = append(state.windowEvents, cacheCreationWindowEvent{at: now, tokens: tokens})
	if len(state.windowEvents) > maxWindowEvents {
		// Merging into the later timestamp bounds storage without releasing budget early.
		state.windowEvents[1].tokens = saturatingAddInt(state.windowEvents[0].tokens, state.windowEvents[1].tokens)
		copy(state.windowEvents, state.windowEvents[1:])
		state.windowEvents = state.windowEvents[:maxWindowEvents]
	}
	state.windowTokens = saturatingAddInt(state.windowTokens, tokens)
}

func setCreationControlUsage(usage *cacheEmulationUsage, allowed int) {
	if usage == nil {
		return
	}
	usage.CacheCreationInputTokens = max(allowed, 0)
	usage.CacheCreation5mInputTokens, usage.CacheCreation1hInputTokens =
		scaleCacheCreationTTLToTotal(
			usage.CacheCreation5mInputTokens,
			usage.CacheCreation1hInputTokens,
			usage.CacheCreationInputTokens,
		)
}

// jitteredCreationLimit mirrors kiro.rs's per-event/window cap. The cap
// remains an upper bound, but a deterministic 1/33..12% deduction avoids
// a column of identical 30k/100k values while preserving retry stability.
func jitteredCreationLimit(maxTokens int, seed uint64) int {
	maxTokens = max(maxTokens, 0)
	if maxTokens <= 1 {
		return maxTokens
	}
	minJitter := min(max(maxTokens/33, 1), maxTokens-1)
	maxJitter := min(max(maxTokens*12/100, minJitter), maxTokens-1)
	return max(maxTokens-jitterWithin(minJitter, maxJitter, seed), 0)
}

func creationControlSeed(cacheKey uint64, state cacheControlState, control CacheCreationControl, attempted int, salt uint64) uint64 {
	seed := cacheKey ^ salt
	for _, value := range []uint64{
		uint64(max(state.successfulRequests, 0)),
		uint64(max(state.successfulSinceCreation, 0)),
		uint64(max(state.pendingCreationTokens, 0)),
		uint64(max(state.windowTokens, 0)),
		uint64(max(control.MaxCreationTokensPerEvent, 0)),
		uint64(max(control.MaxCreationTokensPerWindow, 0)),
		uint64(max(attempted, 0)),
	} {
		seed = splitmix64(seed ^ value)
	}
	return seed
}

func saturatingAddInt(a, b int) int {
	if a <= 0 {
		return max(b, 0)
	}
	if b <= 0 {
		return a
	}
	if a > int(^uint(0)>>1)-b {
		return int(^uint(0) >> 1)
	}
	return a + b
}

func (t *cacheTracker) pruneLocked(now time.Time) {
	for cacheKey, accountEntries := range t.entries {
		for fp, entry := range accountEntries {
			if !entry.expiresAt.After(now) {
				delete(accountEntries, fp)
				continue
			}
			if entry.expireAfterIdleSec > 0 && !entry.lastUsedAt.IsZero() &&
				now.Sub(entry.lastUsedAt) >= time.Duration(entry.expireAfterIdleSec)*time.Second {
				delete(accountEntries, fp)
			}
		}
		if len(accountEntries) == 0 {
			delete(t.entries, cacheKey)
		}
	}
	for key, state := range t.controls {
		if state.idleExpiryConfigured {
			if creationControlIdleExpired(state, now, state.idleExpirySeconds) {
				delete(t.controls, key)
			}
			continue
		}
		last := state.lastUsedAt
		if last.IsZero() {
			last = state.windowStart
		}
		if last.IsZero() {
			last = state.lastCreationAt
		}
		if !last.IsZero() && now.Sub(last) > maxDuration(state.retention, time.Hour) {
			delete(t.controls, key)
		}
	}
}

func (t *cacheTracker) enforceBoundsLocked(cacheKey uint64, policy CacheStrategyConfig) {
	if t == nil {
		return
	}
	entries := t.entries[cacheKey]
	if policy.MaxEntriesPerScope > 0 && len(entries) > policy.MaxEntriesPerScope {
		removeLeastRecentlyUsed(entries, len(entries)-policy.MaxEntriesPerScope)
	}
	if policy.MaxEntriesGlobal <= 0 && policy.EstimatedBytesLimit <= 0 {
		return
	}

	type entryRef struct {
		key       uint64
		fp        [32]byte
		lastUsed  time.Time
		expiresAt time.Time
		estimated int64
	}
	all := make([]entryRef, 0)
	var totalBytes int64
	for key, scopeEntries := range t.entries {
		for fp, entry := range scopeEntries {
			estimated := entry.estimatedBytes
			if estimated <= 0 {
				estimated = 64
			}
			all = append(all, entryRef{key: key, fp: fp, lastUsed: entry.lastUsedAt, expiresAt: entry.expiresAt, estimated: estimated})
			totalBytes += estimated
		}
	}
	sort.Slice(all, func(i, j int) bool {
		if !all[i].lastUsed.Equal(all[j].lastUsed) {
			return all[i].lastUsed.Before(all[j].lastUsed)
		}
		if !all[i].expiresAt.Equal(all[j].expiresAt) {
			return all[i].expiresAt.Before(all[j].expiresAt)
		}
		if all[i].key != all[j].key {
			return all[i].key < all[j].key
		}
		return bytes.Compare(all[i].fp[:], all[j].fp[:]) < 0
	})
	remove := 0
	for len(all)-remove > policy.MaxEntriesGlobal && policy.MaxEntriesGlobal > 0 {
		ref := all[remove]
		delete(t.entries[ref.key], ref.fp)
		remove++
		totalBytes -= ref.estimated
	}
	for totalBytes > policy.EstimatedBytesLimit && remove < len(all) && policy.EstimatedBytesLimit > 0 {
		ref := all[remove]
		if scope, ok := t.entries[ref.key]; ok {
			if _, exists := scope[ref.fp]; exists {
				delete(scope, ref.fp)
				totalBytes -= ref.estimated
			}
		}
		remove++
	}
	for key, scope := range t.entries {
		if len(scope) == 0 {
			delete(t.entries, key)
		}
	}
}

func removeLeastRecentlyUsed(entries map[[32]byte]cacheEntry, count int) {
	if count <= 0 || len(entries) == 0 {
		return
	}
	type ref struct {
		fp        [32]byte
		lastUsed  time.Time
		expiresAt time.Time
	}
	refs := make([]ref, 0, len(entries))
	for fp, entry := range entries {
		refs = append(refs, ref{fp: fp, lastUsed: entry.lastUsedAt, expiresAt: entry.expiresAt})
	}
	sort.Slice(refs, func(i, j int) bool {
		if !refs[i].lastUsed.Equal(refs[j].lastUsed) {
			return refs[i].lastUsed.Before(refs[j].lastUsed)
		}
		if !refs[i].expiresAt.Equal(refs[j].expiresAt) {
			return refs[i].expiresAt.Before(refs[j].expiresAt)
		}
		return bytes.Compare(refs[i].fp[:], refs[j].fp[:]) < 0
	})
	if count > len(refs) {
		count = len(refs)
	}
	for _, item := range refs[:count] {
		delete(entries, item.fp)
	}
}

// cacheCredentialKey 返回模拟缓存 tracker 的一级命名空间键，按账号维度隔离。
//
// 这里必须用 account.ID，不能用凭证内容拼接，也不能用 kiropkg.BuildAccountKey：
//   - refresh_token 会轮转。上游返回非空即覆盖写回（见 pkg/kiro/oauth.go 的 RefreshToken
//     与 KiroOAuthService.BuildAccountCredentials），刷新窗口 kiroRefreshWindow=15min、
//     access_token 典型 1h 有效，即每小时至少一次。凭证一旦参与计算，键就随之改变，该账号
//     已积累的全部前缀指纹一次性作废、退回冷启动，命中率被反复打回。
//   - client_id_hash / client_id 是「OAuth 客户端应用」标识，同一应用注册被多账号共用，
//     会大量重复。用它做键（BuildAccountKey 的优先级短路正是先取它）会把不同账号合并进
//     同一命名空间，产生跨账号误命中：cache_read 按 1/10 价计费而上游实际全价，属少计费，
//     比冷启动严重得多。
//
// account.ID 同时满足三个必要属性：轮转时稳定、账号间唯一、恒定存在。调用方
// prepareCacheEmulationPlanFromProfile 及三个 prepare 入口均已前置校验 account.ID > 0，
// 故此处无需兜底分支。
//
// 取舍：同一上游账号若被导入成两行 accounts 记录，两者不再共享缓存，会多算一次
// cache_creation、少算 cache_read——偏保守（多计费），方向上优于误命中导致的少计费。
func cacheCredentialKey(account *Account) uint64 {
	if account == nil || account.ID <= 0 {
		return 0
	}
	h := fnv.New64a()
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], uint64(account.ID))
	_, _ = h.Write(buf[:])
	return h.Sum64()
}

func cacheCredentialIdentity(account *Account) string {
	if account == nil {
		return ""
	}
	parts := make([]string, 0, 8)
	for _, key := range []string{"client_id_hash", "client_id", "refresh_token", "profile_arn", "kiro_api_key", "kiroApiKey", "api_key"} {
		if value := strings.TrimSpace(account.GetCredential(key)); value != "" {
			parts = append(parts, key+":"+value)
		}
	}
	if len(parts) == 0 && account.ID > 0 {
		parts = append(parts, "account:"+fmt.Sprint(account.ID))
	}
	return strings.Join(parts, "|")
}

// minimumCacheableTokens 返回「前缀至少多少 token 才值得记进缓存」的阈值。
// 目前只有两档特例：GPT-5.6 系列取 1024（对齐 OpenAI 官方最小缓存粒度），opus 系取
// 4096；其余 Kiro 模型走默认档。GPT 用 kiropkg.IsKiroGPTModel 精确匹配，opus 仍用
// 子串以覆盖 -thinking 与带日期后缀的变体。
// 各模型的期望值由 TestKiroMinimumCacheableTokens 钉死。
func minimumCacheableTokens(model string) int {
	if kiropkg.IsKiroGPTModel(model) {
		return cacheMinTokensGPT
	}
	if strings.Contains(strings.ToLower(model), "opus") {
		return cacheMinTokensOpus
	}
	return cacheMinTokensDefault
}

func stripCacheControl(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, child := range x {
			if k == "cache_control" {
				continue
			}
			out[k] = stripCacheControl(child)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, child := range x {
			out[i] = stripCacheControl(child)
		}
		return out
	default:
		return v
	}
}

func countKiroInputTokensFromPayload(ctx context.Context, alg anthropictokenizer.Algorithm, payload map[string]any) int {
	if payload == nil {
		return 1
	}
	tokens := 0
	for _, block := range normalizeKiroSystemBlocks(payload["system"]) {
		tokens += countKiroSystemBlockTokensWithAlgorithm(alg, block)
	}
	messages, _ := payload["messages"].([]any)
	if len(messages) > 0 {
		sanitizedMessages, imageTokens := sanitizeKiroImagesForTokenEstimate(ctx, messages)
		canonical, err := canonicalJSON(sanitizedMessages)
		if err == nil {
			tokens += alg.CountTokens(string(canonical))
		}
		tokens += imageTokens
		tokens += len(messages) * kiroTokensPerMessage
	}
	if tools, ok := payload["tools"].([]any); ok {
		tokens += len(tools) * kiroTokensPerTool
	}
	return max(tokens, 1)
}

// estimateKiroInputTokensK1 matches k1 token.rs for cache plans; metering keeps its existing estimator.
func estimateKiroInputTokensK1(body []byte) int {
	if len(body) == 0 {
		return 1
	}
	var payload map[string]any
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if !json.Valid(body) || decoder.Decode(&payload) != nil || payload == nil {
		tokens := len(body) / 4
		if tokens == 0 {
			return 1
		}
		return tokens
	}
	return int(anthropictokenizer.K1CountAllTokens(
		k1SystemFromPayload(payload["system"]),
		k1MessagesFromPayload(payload["messages"]),
		k1ToolsFromPayload(payload["tools"]),
	))
}

func k1SystemFromPayload(value any) any {
	switch v := value.(type) {
	case string:
		return v
	case []any:
		blocks := make([]anthropictokenizer.K1SystemMessage, 0, len(v))
		for _, item := range v {
			block, ok := item.(map[string]any)
			if !ok {
				continue
			}
			text, _ := block["text"].(string)
			blocks = append(blocks, anthropictokenizer.K1SystemMessage{Text: text})
		}
		return blocks
	default:
		return nil
	}
}

func k1MessagesFromPayload(value any) []any {
	messages, ok := value.([]any)
	if !ok {
		return nil
	}
	contents := make([]any, 0, len(messages))
	for _, item := range messages {
		msg, ok := item.(map[string]any)
		if !ok {
			contents = append(contents, nil)
			continue
		}
		contents = append(contents, msg["content"])
	}
	return contents
}

func k1ToolsFromPayload(value any) []anthropictokenizer.K1Tool {
	tools, ok := value.([]any)
	if !ok {
		return nil
	}
	out := make([]anthropictokenizer.K1Tool, 0, len(tools))
	for _, item := range tools {
		tool, ok := item.(map[string]any)
		if !ok {
			continue
		}
		name, _ := tool["name"].(string)
		description, _ := tool["description"].(string)
		schema := tool["input_schema"]
		if schema == nil {
			schema = map[string]any{}
		}
		out = append(out, anthropictokenizer.K1Tool{
			Name:        name,
			Description: description,
			InputSchema: schema,
		})
	}
	return out
}

func countKiroSystemBlockTokens(value any) int {
	return countKiroSystemBlockTokensWithAlgorithm(anthropictokenizer.AlgorithmOfficial, value)
}

func countKiroSystemBlockTokensWithAlgorithm(alg anthropictokenizer.Algorithm, value any) int {
	switch typed := value.(type) {
	case string:
		return alg.CountTokens(typed)
	case map[string]any:
		if text, ok := typed["text"].(string); ok {
			return alg.CountTokens(text)
		}
		return 0
	default:
		return 0
	}
}

func countKiroMessageContentTokens(ctx context.Context, value any) int {
	switch typed := value.(type) {
	case nil:
		return 0
	case string:
		return anthropictokenizer.CountTokens(typed)
	case []any:
		total := 0
		for _, item := range typed {
			total += countKiroMessageContentTokens(ctx, item)
		}
		return total
	case map[string]any:
		if mediaType, source, ok := kiroImageTokenSource(typed); ok {
			return kiropkg.EstimateImageTokens(ctx, mediaType, source)
		}
		if text, ok := typed["text"].(string); ok {
			return anthropictokenizer.CountTokens(text)
		}
		if thinking, ok := typed["thinking"].(string); ok {
			return anthropictokenizer.CountTokens(thinking)
		}
		if input, ok := typed["input"]; ok {
			return countKiroSerializedValueTokens(input)
		}
		if content, ok := typed["content"]; ok {
			return countKiroMessageContentTokens(ctx, content)
		}
		return 0
	default:
		return 0
	}
}

func sanitizeKiroImagesForTokenEstimate(ctx context.Context, value any) (any, int) {
	switch typed := value.(type) {
	case []any:
		out := make([]any, len(typed))
		tokens := 0
		for i, item := range typed {
			out[i], tokens = sanitizeKiroImageItem(ctx, item, tokens)
		}
		return out, tokens
	case map[string]any:
		if mediaType, source, ok := kiroImageTokenSource(typed); ok {
			return sanitizeKiroImageBlock(typed), kiropkg.EstimateImageTokens(ctx, mediaType, source)
		}
		out := make(map[string]any, len(typed))
		tokens := 0
		for key, item := range typed {
			out[key], tokens = sanitizeKiroImageItem(ctx, item, tokens)
		}
		return out, tokens
	default:
		return value, 0
	}
}

func sanitizeKiroImageItem(ctx context.Context, value any, currentTokens int) (any, int) {
	sanitized, tokens := sanitizeKiroImagesForTokenEstimate(ctx, value)
	return sanitized, currentTokens + tokens
}

func sanitizeKiroImageBlock(value map[string]any) map[string]any {
	out := make(map[string]any, len(value))
	for key, item := range value {
		switch typed := item.(type) {
		case map[string]any:
			out[key] = sanitizeKiroImageBlock(typed)
		case []any:
			items := make([]any, len(typed))
			for i, child := range typed {
				if childMap, ok := child.(map[string]any); ok {
					items[i] = sanitizeKiroImageBlock(childMap)
				} else {
					items[i] = child
				}
			}
			out[key] = items
		case string:
			lowerKey := strings.ToLower(key)
			if lowerKey == "data" || lowerKey == "url" || lowerKey == "image_url" {
				out[key] = "[image]"
			} else {
				out[key] = typed
			}
		default:
			out[key] = item
		}
	}
	return out
}

func kiroImageTokenSource(value map[string]any) (mediaType, source string, ok bool) {
	kind, _ := value["type"].(string)
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "image":
		mediaType, source = kiroImageSourceFields(value)
		return mediaType, source, true
	case "image_url", "input_image":
		mediaType, source = kiroImageSourceFields(value)
		if raw, exists := value["image_url"]; exists {
			switch typed := raw.(type) {
			case string:
				source = typed
			case map[string]any:
				if url, found := typed["url"].(string); found {
					source = url
				}
			}
		}
		return mediaType, source, true
	default:
		return "", "", false
	}
}

func kiroImageSourceFields(value map[string]any) (mediaType, source string) {
	container := value
	if nested, ok := value["source"].(map[string]any); ok {
		container = nested
	}
	for _, key := range []string{"media_type", "mediaType", "mime_type"} {
		if candidate, ok := container[key].(string); ok && strings.TrimSpace(candidate) != "" {
			mediaType = candidate
			break
		}
	}
	for _, key := range []string{"data", "url"} {
		if candidate, ok := container[key].(string); ok && strings.TrimSpace(candidate) != "" {
			source = candidate
			break
		}
	}
	return mediaType, source
}

func countKiroSerializedValueTokens(value any) int {
	canonical, err := canonicalJSON(value)
	if err != nil {
		return 0
	}
	return anthropictokenizer.CountTokens(string(canonical))
}

func canonicalJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	if err := writeCanonicalJSON(&buf, v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func writeCanonicalJSON(buf *bytes.Buffer, v any) error {
	switch x := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			if k == "cache_control" {
				continue
			}
			keys = append(keys, k)
		}
		sort.Strings(keys)
		_ = buf.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				_ = buf.WriteByte(',')
			}
			kb, _ := json.Marshal(k)
			_, _ = buf.Write(kb)
			_ = buf.WriteByte(':')
			// Position counters and transport-generated identifiers must not
			// change a cache fingerprint. Preserve the field shape with null,
			// matching the reference canonicalizer, so semantically equivalent
			// tool/message blocks remain comparable.
			if isCachePositionKey(k) || isCacheVolatileKey(k, x[k], x) {
				_, _ = buf.WriteString("null")
				continue
			}
			if err := writeCanonicalJSON(buf, x[k]); err != nil {
				return err
			}
		}
		_ = buf.WriteByte('}')
		return nil
	case []any:
		_ = buf.WriteByte('[')
		for i, child := range x {
			if i > 0 {
				_ = buf.WriteByte(',')
			}
			if err := writeCanonicalJSON(buf, child); err != nil {
				return err
			}
		}
		_ = buf.WriteByte(']')
		return nil
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		_, _ = buf.Write(b)
		return nil
	}
}

func isCachePositionKey(key string) bool {
	switch key {
	case "tool_index", "system_index", "message_index", "block_index", "input_index":
		return true
	default:
		return false
	}
}

func isCacheVolatileKey(key string, value any, object map[string]any) bool {
	switch key {
	case "tool_use_id", "toolUseId", "request_id", "requestId", "message_id", "messageId":
		return true
	case "id":
		id, _ := value.(string)
		if id == "" {
			return false
		}
		kind, _ := object["type"].(string)
		return kind == "tool_use" || kind == "tool_result" || kind == "message" ||
			strings.HasPrefix(id, "toolu_") || strings.HasPrefix(id, "srvtoolu_") ||
			strings.HasPrefix(id, "msg_") || strings.HasPrefix(id, "req_") ||
			looksLikeUUID(id)
	default:
		return false
	}
}

func looksLikeUUID(value string) bool {
	if len(value) != 36 {
		return false
	}
	for index, char := range []byte(value) {
		if index == 8 || index == 13 || index == 18 || index == 23 {
			if char != '-' {
				return false
			}
			continue
		}
		if (char < '0' || char > '9') && (char < 'a' || char > 'f') && (char < 'A' || char > 'F') {
			return false
		}
	}
	return true
}

func cacheAsString(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func minDuration(a, b time.Duration) time.Duration {
	if a < b {
		return a
	}
	return b
}

func maxDuration(a, b time.Duration) time.Duration {
	if a > b {
		return a
	}
	return b
}

func (u *cacheEmulationUsage) toKiroUsage() *kiropkg.Usage {
	if u == nil {
		return nil
	}
	return &kiropkg.Usage{
		InputTokens:                u.InputTokens,
		CacheReadInputTokens:       u.CacheReadInputTokens,
		CacheCreationInputTokens:   u.CacheCreationInputTokens,
		CacheCreation5mInputTokens: u.CacheCreation5mInputTokens,
		CacheCreation1hInputTokens: u.CacheCreation1hInputTokens,
	}
}
