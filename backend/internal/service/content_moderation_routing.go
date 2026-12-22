package service

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

var moderationChannelIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
var errNoModerationChannel = errors.New("no available moderation channel for this input")
var errNoModerationAPIKey = errors.New("no moderation api key available")

type moderationChannelUnavailableError struct{ Detail string }

func (e *moderationChannelUnavailableError) Error() string { return errNoModerationChannel.Error() }
func (e *moderationChannelUnavailableError) Unwrap() error { return errNoModerationChannel }

type ContentModerationRoutingConfig struct {
	Enabled  bool                       `json:"enabled"`
	Channels []ContentModerationChannel `json:"channels"`
}

// ContentModerationChannelInspection controls how one audit channel receives
// the already extracted request content. A nil value keeps the safe channel
// defaults for configurations written before these fields existed.
type ContentModerationChannelInspection struct {
	ChunkEnabled  bool `json:"chunk_enabled"`
	ChunkRunes    int  `json:"chunk_runes"`
	ExcludeImages bool `json:"exclude_images"`
}

func defaultContentModerationChannelInspection() *ContentModerationChannelInspection {
	return &ContentModerationChannelInspection{ChunkEnabled: false, ChunkRunes: 2000, ExcludeImages: true}
}

func (settings ContentModerationChannelSettings) inspectionSettings() ContentModerationChannelInspection {
	if settings.Inspection == nil {
		return *defaultContentModerationChannelInspection()
	}
	inspection := *settings.Inspection
	if inspection.ChunkRunes == 0 {
		inspection.ChunkRunes = 2000
	}
	return inspection
}

type ContentModerationChannelSettings struct {
	ID             string                              `json:"id"`
	Name           string                              `json:"name"`
	Engine         string                              `json:"engine"`
	Enabled        bool                                `json:"enabled"`
	Priority       int                                 `json:"priority"`
	Weight         int                                 `json:"weight"`
	MaxConcurrency int64                               `json:"max_concurrency"`
	Inspection     *ContentModerationChannelInspection `json:"inspection,omitempty"`
}

type ContentModerationChannel struct {
	ContentModerationChannelSettings
	Profile *ContentModerationEngineConfig `json:"profile,omitempty"`
}

type ContentModerationChannelView struct {
	ContentModerationChannelSettings
	BaseURL     string `json:"base_url"`
	Model       string `json:"model"`
	ProxyID     *int64 `json:"proxy_id"`
	TimeoutMS   int    `json:"timeout_ms"`
	APIKeyCount int    `json:"api_key_count"`
}

type ContentModerationRoutingView struct {
	Enabled  bool                           `json:"enabled"`
	Channels []ContentModerationChannelView `json:"channels"`
}

type UpdateContentModerationRoutingInput struct {
	Enabled  bool                                  `json:"enabled"`
	Channels []UpdateContentModerationChannelInput `json:"channels"`
}

type UpdateContentModerationChannelInput struct {
	AccessKeyID     string `json:"access_key_id,omitempty"`
	AccessKeySecret string `json:"access_key_secret,omitempty"`
	ContentModerationChannelSettings
	BaseURL     string    `json:"base_url"`
	Model       string    `json:"model"`
	ProxyID     *int64    `json:"proxy_id"`
	TimeoutMS   int       `json:"timeout_ms"`
	APIKeys     *[]string `json:"api_keys"`
	ClearAPIKey bool      `json:"clear_api_key"`
}

type ContentModerationChannelStatus struct {
	ContentModerationChannelSettings
	Available     bool       `json:"available"`
	Active        int64      `json:"active"`
	Succeeded     int64      `json:"succeeded"`
	Errors        int64      `json:"errors"`
	CooldownUntil *time.Time `json:"cooldown_until,omitempty"`
}

type moderationRoute struct {
	ContentModerationChannelSettings
	config *ContentModerationConfig
	state  *moderationRouteState
}

type moderationRouteState struct {
	active        atomic.Int64
	succeeded     atomic.Int64
	errors        atomic.Int64
	cooldownUntil atomic.Int64
}

func validateModerationChannelURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return infraerrors.BadRequest("INVALID_CONTENT_MODERATION_BASE_URL", "审计地址必须是有效的 HTTP(S) URL，且不能包含凭据、查询参数或片段")
	}
	return nil
}

func validModerationChannelEngine(engine string) bool {
	return validModerationEngine(engine) || engine == ContentModerationEngineQwen ||
		engine == ContentModerationEngineQwenGuard || engine == ContentModerationEngineBailian || engine == ContentModerationEngineAliyun
}

func (s *ContentModerationService) updateModerationRouting(ctx context.Context, cfg *ContentModerationConfig, input UpdateContentModerationRoutingInput) error {
	previous := make(map[string]ContentModerationChannel)
	if cfg.Routing != nil {
		for _, channel := range cfg.Routing.Channels {
			previous[channel.ID] = channel
		}
	}
	routing := &ContentModerationRoutingConfig{Enabled: input.Enabled, Channels: make([]ContentModerationChannel, 0, len(input.Channels))}
	seen := make(map[string]struct{}, len(input.Channels))
	hasEnabled := false
	for _, item := range input.Channels {
		settings := item.ContentModerationChannelSettings
		if settings.Inspection != nil {
			inspection := settings.inspectionSettings()
			if inspection.ChunkRunes < 512 || inspection.ChunkRunes > 12000 {
				return infraerrors.BadRequest("INVALID_MODERATION_CHANNEL_INSPECTION", "渠道分片大小须在512至12000字符之间")
			}
			settings.Inspection = &inspection
		}
		settings.Name = strings.TrimSpace(settings.Name)
		if !moderationChannelIDPattern.MatchString(settings.ID) || settings.Name == "" || utf8.RuneCountInString(settings.Name) > 80 || !validModerationChannelEngine(settings.Engine) {
			return infraerrors.BadRequest("INVALID_MODERATION_CHANNEL", "审核渠道 ID、名称或类型无效")
		}
		if _, duplicate := seen[settings.ID]; duplicate {
			return infraerrors.BadRequest("DUPLICATE_MODERATION_CHANNEL", "审核渠道 ID 不能重复")
		}
		seen[settings.ID] = struct{}{}
		if settings.Priority < 1 || settings.Priority > 1000 || settings.Weight < 1 || settings.Weight > 1000 || settings.MaxConcurrency < 0 {
			return infraerrors.BadRequest("INVALID_MODERATION_CHANNEL_LIMITS", "优先级和权重须在 1–1000 之间，并发上限不能小于 0")
		}
		channel := ContentModerationChannel{ContentModerationChannelSettings: settings}
		if validModerationEngine(settings.ID) {
			if settings.ID != settings.Engine {
				return infraerrors.BadRequest("INVALID_MODERATION_CHANNEL_ENGINE", "内置渠道类型与 ID 不匹配")
			}
		} else {
			profile := moderationEngineDefaults(settings.Engine)
			old := previous[settings.ID]
			if old.Profile != nil && old.Engine == settings.Engine {
				preserved := *old.Profile
				preserved.APIKeys = append([]string(nil), old.Profile.APIKeys...)
				preserved.Thresholds = cloneFloatMap(old.Profile.Thresholds)
				preserved.ProxyID = cloneInt64Ptr(old.Profile.ProxyID)
				profile = &preserved
			}
			if strings.TrimSpace(item.BaseURL) != "" {
				profile.BaseURL = strings.TrimSpace(item.BaseURL)
			}
			if strings.TrimSpace(item.Model) != "" {
				profile.Model = strings.TrimSpace(item.Model)
			}
			if err := validateModerationChannelURL(profile.BaseURL); err != nil {
				return err
			}
			if profile.Model == "" {
				return infraerrors.BadRequest("INVALID_MODERATION_CHANNEL_MODEL", "请填写审核模型")
			}
			if settings.Engine == ContentModerationEngineAliyun {
				if err := validateAliyunGuardrailEndpoint(profile.BaseURL); err != nil {
					return err
				}
				if !aliyunGuardrailServiceSupported(profile.Model) {
					return infraerrors.BadRequest("INVALID_MODERATION_CHANNEL_MODEL", "请选择支持的审核服务")
				}
				if item.APIKeys != nil {
					return infraerrors.BadRequest("INVALID_MODERATION_CREDENTIALS", "请使用访问密钥字段配置此审核渠道")
				}
				key, err := aliyunGuardrailKey(item.AccessKeyID, item.AccessKeySecret)
				if err != nil {
					return err
				}
				if key != "" {
					profile.APIKeys = []string{key}
				}
			}
			if item.TimeoutMS == 0 {
				item.TimeoutMS = profile.TimeoutMS
			}
			if item.TimeoutMS < 1 {
				return infraerrors.BadRequest("INVALID_MODERATION_CHANNEL_TIMEOUT", "审核渠道超时须为正数毫秒")
			}
			profile.TimeoutMS = item.TimeoutMS
			if item.ProxyID != nil && *item.ProxyID > 0 {
				if _, err := s.resolveModerationProxyURL(ctx, *item.ProxyID); err != nil {
					return infraerrors.BadRequest("INVALID_CONTENT_MODERATION_PROXY", "审核渠道代理不可用")
				}
				profile.ProxyID = cloneInt64Ptr(item.ProxyID)
			} else if item.ProxyID != nil {
				profile.ProxyID = nil
			}
			if item.ClearAPIKey {
				profile.APIKeys = []string{}
			} else if item.APIKeys != nil {
				profile.APIKeys = normalizeModerationAPIKeys(*item.APIKeys)
			}
			channel.Profile = profile
		}
		routing.Channels = append(routing.Channels, channel)
		hasEnabled = hasEnabled || settings.Enabled
	}
	if routing.Enabled && !hasEnabled {
		return infraerrors.BadRequest("INVALID_MODERATION_CHANNELS", "启用分流时至少需要启用一个审核渠道")
	}
	cfg.Routing = routing
	return nil
}

func (cfg *ContentModerationConfig) moderationRoutingEnabled() bool {
	return cfg.Routing != nil && cfg.Routing.Enabled
}

func (cfg *ContentModerationConfig) moderationChannelConfig(channel ContentModerationChannel) *ContentModerationConfig {
	profile := channel.Profile
	if profile == nil {
		profile = cfg.engineProfile(channel.Engine)
	}
	out := *cfg
	out.Engine = channel.Engine
	out.moderationChannelID = channel.ID
	out.Routing, out.moderationRoutes = nil, nil
	out.applyEngineProfile(profile)
	inspection := channel.inspectionSettings()
	out.Protection.ChunkEnabled = inspection.ChunkEnabled
	out.Protection.ChunkRunes = inspection.ChunkRunes
	out.Protection.ExcludeImages = inspection.ExcludeImages
	return &out
}

func (cfg *ContentModerationConfig) moderationKeyScope() string {
	if cfg.moderationChannelID == "" || validModerationEngine(cfg.moderationChannelID) {
		return cfg.Engine
	}
	return "channel:" + cfg.moderationChannelID
}

func (cfg *ContentModerationConfig) moderationChannelForTest(id, engine string) (*ContentModerationConfig, error) {
	if cfg.Routing != nil {
		for _, channel := range cfg.Routing.Channels {
			if channel.ID == id && (engine == "" || channel.Engine == engine) {
				return cfg.moderationChannelConfig(channel), nil
			}
		}
	}
	if !moderationChannelIDPattern.MatchString(id) || !validModerationChannelEngine(engine) || (validModerationEngine(id) && id != engine) {
		return nil, infraerrors.BadRequest("INVALID_MODERATION_CHANNEL", "审核渠道 ID 或类型无效")
	}
	channel := ContentModerationChannel{ContentModerationChannelSettings: ContentModerationChannelSettings{ID: id, Engine: engine}}
	if !validModerationEngine(id) {
		channel.Profile = moderationEngineDefaults(engine)
	}
	return cfg.moderationChannelConfig(channel), nil
}

func (cfg *ContentModerationConfig) moderationRoutingView() *ContentModerationRoutingView {
	if cfg.Routing == nil {
		return nil
	}
	view := &ContentModerationRoutingView{Enabled: cfg.Routing.Enabled, Channels: make([]ContentModerationChannelView, 0, len(cfg.Routing.Channels))}
	for _, channel := range cfg.Routing.Channels {
		profile := cfg.moderationChannelConfig(channel)
		view.Channels = append(view.Channels, ContentModerationChannelView{
			ContentModerationChannelSettings: channel.ContentModerationChannelSettings,
			BaseURL:                          profile.BaseURL, Model: profile.Model, ProxyID: profile.ProxyID, TimeoutMS: profile.TimeoutMS, APIKeyCount: len(profile.apiKeys()),
		})
	}
	return view
}

func (cfg *ContentModerationConfig) moderationRuntimeConfig(previous *contentModerationRuntimeSnapshot) *ContentModerationConfig {
	out := cfg.effectiveEngine(cfg.Engine)
	if !cfg.moderationRoutingEnabled() {
		return out
	}
	for _, channel := range cfg.Routing.Channels {
		if !channel.Enabled ||
			!moderationChannelIDPattern.MatchString(channel.ID) || !validModerationChannelEngine(channel.Engine) ||
			channel.Priority < 1 || channel.Priority > 1000 || channel.Weight < 1 || channel.Weight > 1000 ||
			channel.MaxConcurrency < 0 {
			continue
		}
		profile := cfg.moderationChannelConfig(channel)
		route := &moderationRoute{ContentModerationChannelSettings: channel.ContentModerationChannelSettings, config: profile, state: &moderationRouteState{}}
		if previous != nil {
			for _, old := range previous.config.moderationRoutes {
				if old.ID == route.ID && moderationProviderIdentity(old.config) == moderationProviderIdentity(profile) &&
					moderationProxyID(old.config.ProxyID) == moderationProxyID(profile.ProxyID) && slices.Equal(old.config.APIKeys, profile.APIKeys) {
					route.state = old.state
					break
				}
			}
		}
		out.moderationRoutes = append(out.moderationRoutes, route)
	}
	slices.SortStableFunc(out.moderationRoutes, func(a, b *moderationRoute) int { return a.Priority - b.Priority })
	return out
}

func moderationProxyID(id *int64) int64 {
	if id == nil {
		return 0
	}
	return *id
}

func (s *ContentModerationService) moderationRoutingStatus(cfg *ContentModerationConfig) []ContentModerationChannelStatus {
	routes := cfg.moderationRuntimeConfig(s.runtimeSnapshot.Load()).moderationRoutes
	statuses := make([]ContentModerationChannelStatus, 0, len(cfg.Routing.Channels))
	now := time.Now()
	for _, channel := range cfg.Routing.Channels {
		status := ContentModerationChannelStatus{ContentModerationChannelSettings: channel.ContentModerationChannelSettings}
		for _, route := range routes {
			if route.ID != channel.ID {
				continue
			}
			status.Active, status.Succeeded, status.Errors = route.state.active.Load(), route.state.succeeded.Load(), route.state.errors.Load()
			status.Available = s.moderationChannelHasKey(route.config) && (channel.MaxConcurrency == 0 || status.Active < channel.MaxConcurrency)
			if until := time.Unix(0, route.state.cooldownUntil.Load()); now.Before(until) {
				status.CooldownUntil, status.Available = &until, false
			}
			break
		}
		statuses = append(statuses, status)
	}
	return statuses
}

func (s *ContentModerationService) moderationChannelHasKey(cfg *ContentModerationConfig) bool {
	keys := cfg.apiKeys()
	return (len(keys) == 0 && cfg.Engine == ContentModerationEngineQwenGuard) || s.preBlockAPIKeyAvailableCount(keys, cfg.moderationKeyScope()) > 0
}

func (s *ContentModerationService) selectModerationRoute(routes []*moderationRoute, images []string) *moderationRoute {
	selected, _ := s.tryModerationRoute(routes, images)
	return selected
}

func (s *ContentModerationService) tryModerationRoute(routes []*moderationRoute, images []string) (*moderationRoute, bool) {
	busy := false
	aliyunImages := slices.IndexFunc(images, func(image string) bool { return !aliyunGuardrailImageURL(image) }) < 0
	now := time.Now().UnixNano()
	for len(routes) > 0 {
		priority := routes[0].Priority
		eligible := make([]*moderationRoute, 0, len(routes))
		weight := 0
		for len(routes) > 0 && routes[0].Priority == priority {
			route := routes[0]
			routes = routes[1:]
			channelImages := images
			if route.config != nil && route.config.Protection.ExcludeImages {
				channelImages = nil
			}
			canAuditImages := route.Engine == ContentModerationEngineOpenAI ||
				(route.Engine == ContentModerationEngineAliyun && route.config.Model == aliyunGuardrailImageService && aliyunImages)
			if len(channelImages) > 0 && !canAuditImages || route.state.cooldownUntil.Load() > now ||
				!s.moderationChannelHasKey(route.config) {
				continue
			}
			if route.MaxConcurrency > 0 && route.state.active.Load() >= route.MaxConcurrency {
				busy = true
				continue
			}
			eligible = append(eligible, route)
			weight += route.Weight
		}
		for len(eligible) > 0 {
			index := 0
			if len(eligible) > 1 {
				for pick := rand.IntN(weight); pick >= eligible[index].Weight; index++ {
					pick -= eligible[index].Weight
				}
			}
			route := eligible[index]
			if route.reserve() {
				return route, false
			}
			busy = true
			weight -= route.Weight
			eligible = slices.Delete(eligible, index, index+1)
		}
	}
	return nil, busy
}

// Try all eligible priorities before waiting. A cold, uncredentialed or
// incompatible channel cannot make progress on a slot release.
func (s *ContentModerationService) acquireModerationRoute(ctx context.Context, cfg *ContentModerationConfig, routes []*moderationRoute, images []string) (*moderationRoute, error) {
	route, busy := s.tryModerationRoute(routes, images)
	if route != nil || !busy || !protectedModerationEnabled(cfg) {
		return route, nil
	}
	queueCtx, cancel := context.WithTimeout(ctx, moderationQueueWait(cfg))
	defer cancel()
	for {
		if queueCtx.Err() != nil {
			return nil, moderationQueueError(ctx)
		}
		// Subscribe before rechecking so a concurrent release cannot be lost.
		s.routeWaitMu.Lock()
		if s.routeAvailable == nil {
			s.routeAvailable = make(chan struct{})
		}
		available := s.routeAvailable
		s.routeWaitMu.Unlock()
		route, busy = s.tryModerationRoute(routes, images)
		if route != nil || !busy {
			return route, nil
		}
		select {
		case <-available:
		case <-queueCtx.Done():
			return nil, moderationQueueError(ctx)
		}
	}
}

func (s *ContentModerationService) releaseModerationRoute(route *moderationRoute) {
	route.state.active.Add(-1)
	s.routeWaitMu.Lock()
	if s.routeAvailable != nil {
		close(s.routeAvailable)
		s.routeAvailable = nil
	}
	s.routeWaitMu.Unlock()
}

func (route *moderationRoute) reserve() bool {
	for {
		active := route.state.active.Load()
		if (route.MaxConcurrency > 0 && active >= route.MaxConcurrency) || route.state.cooldownUntil.Load() > time.Now().UnixNano() {
			return false
		}
		if route.state.active.CompareAndSwap(active, active+1) {
			return true
		}
	}
}

func (s *ContentModerationService) routeModeration(ctx context.Context, cfg *ContentModerationConfig, images []string, evaluate func(context.Context, *ContentModerationConfig) (*moderationAPIResult, error)) (*moderationAPIResult, error) {
	routes := append([]*moderationRoute(nil), cfg.moderationRoutes...)
	allRoutes := append([]*moderationRoute(nil), routes...)
	var result *moderationAPIResult
	lastErr := errNoModerationChannel
	for len(routes) > 0 && ctx.Err() == nil {
		route, waitErr := s.acquireModerationRoute(ctx, cfg, routes, images)
		if waitErr != nil {
			return result, waitErr
		}
		if route == nil {
			break
		}
		routes = slices.DeleteFunc(routes, func(candidate *moderationRoute) bool { return candidate == route })
		var err error
		result, err = func() (*moderationAPIResult, error) {
			defer s.releaseModerationRoute(route)
			value, err := evaluate(ctx, route.config)
			if err != nil {
				route.state.errors.Add(1)
				route.coolDownIfUnavailable(ctx, err)
				if value == nil {
					value = &moderationAPIResult{}
				}
			} else {
				route.state.succeeded.Add(1)
			}
			if value.EngineMeta == nil {
				value.EngineMeta = &ContentModerationEngineMeta{Engine: route.Engine, Model: route.config.Model}
			}
			value.EngineMeta.ChannelID, value.EngineMeta.ChannelName = route.ID, route.Name
			if err != nil {
				value.EngineMeta.FailureStatusCode = moderationProviderStatus(err)
				value.EngineMeta.FailureReason = moderationFailureReason(err)
				value.EngineMeta.FailureDetail = moderationProviderDetail(err)
			}
			value.evaluationConfig = route.config
			return value, err
		}()
		if err == nil {
			return result, nil
		}
		lastErr = err
	}
	if ctx.Err() != nil {
		return result, ctx.Err()
	}
	if errors.Is(lastErr, errNoModerationChannel) {
		detail := moderationRouteUnavailableDetail(s, allRoutes, images)
		// No provider was called. Keep the routing diagnosis in the saved
		// failure record instead of attributing it to the default engine.
		result = &moderationAPIResult{EngineMeta: &ContentModerationEngineMeta{Engine: "routing", FailureDetail: detail}}
		return result, &moderationChannelUnavailableError{Detail: detail}
	}
	return result, lastErr
}

func moderationRouteUnavailableDetail(s *ContentModerationService, routes []*moderationRoute, images []string) string {
	if len(routes) == 0 {
		return "all_enabled_routes_exhausted_or_incompatible"
	}
	compatible, credentialed, busy, cooling := 0, 0, 0, 0
	now := time.Now().UnixNano()
	aliyunImages := slices.IndexFunc(images, func(image string) bool { return !aliyunGuardrailImageURL(image) }) < 0
	for _, route := range routes {
		channelImages := images
		if route.config != nil && route.config.Protection.ExcludeImages {
			channelImages = nil
		}
		canAuditImages := route.Engine == ContentModerationEngineOpenAI ||
			(route.Engine == ContentModerationEngineAliyun && route.config.Model == aliyunGuardrailImageService && aliyunImages)
		if len(channelImages) > 0 && !canAuditImages {
			continue
		}
		compatible++
		if route.state.cooldownUntil.Load() > now {
			cooling++
		}
		if !s.moderationChannelHasKey(route.config) {
			continue
		}
		credentialed++
		if route.MaxConcurrency > 0 && route.state.active.Load() >= route.MaxConcurrency {
			busy++
		}
	}
	return fmt.Sprintf("routes=%d compatible=%d credentialed=%d busy=%d images=%d cooldown=%d", len(routes), compatible, credentialed, busy, len(images), cooling)
}

func (route *moderationRoute) coolDownIfUnavailable(ctx context.Context, err error) {
	if ctx.Err() != nil || moderationRequestFailure(err) {
		return
	}
	var admission moderationAdmissionError
	if errors.As(err, &admission) || errors.Is(err, errNoModerationAPIKey) || errors.Is(err, errGuardrailInputUnsupported) {
		return
	}
	var provider *moderationProviderError
	status := 0
	if errors.As(err, &provider) {
		status = provider.Status
	}
	if status == http.StatusBadRequest || status == http.StatusRequestEntityTooLarge || status == http.StatusUnprocessableEntity {
		return
	}
	cooldown := contentModerationFreezeDurationForHTTPStatus(status)
	if provider != nil && (status == http.StatusTooManyRequests || status == 529) {
		cooldown = provider.RetryAfter
	}
	if cooldown == 0 {
		cooldown = contentModerationKeyHTTPErrorFreezeDuration
	}
	until := time.Now().Add(cooldown).UnixNano()
	for previous := route.state.cooldownUntil.Load(); previous < until; previous = route.state.cooldownUntil.Load() {
		if route.state.cooldownUntil.CompareAndSwap(previous, until) {
			break
		}
	}
}
