package admin

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	httputil "github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

type ContentModerationHandler struct {
	service *service.ContentModerationService
}

func NewContentModerationHandler(svc *service.ContentModerationService) *ContentModerationHandler {
	return &ContentModerationHandler{service: svc}
}

type contentModerationConfigRequest struct {
	Reroute           *service.ContentModerationRerouteTarget               `json:"reroute"`
	Routing           *service.UpdateContentModerationRoutingInput          `json:"routing"`
	Protection        *service.ContentModerationProtectionConfig            `json:"protection"`
	LocalRules        *[]service.LocalContentRule                           `json:"local_rules"`
	KeywordExceptions *[]service.KeywordException                           `json:"keyword_exceptions"`
	Engine            *string                                               `json:"engine"`
	EngineConfigs     map[string]service.UpdateContentModerationEngineInput `json:"engine_configs"`
	Enabled           *bool                                                 `json:"enabled"`
	Mode              *string                                               `json:"mode"`
	BaseURL           *string                                               `json:"base_url"`
	Model             *string                                               `json:"model"`
	// 审计请求使用的代理服务器：null 不修改；0 清除（直连）；>0 指定代理。
	ProxyID              *int64              `json:"proxy_id"`
	APIKey               *string             `json:"api_key"`
	APIKeys              *[]string           `json:"api_keys"`
	APIKeysMode          string              `json:"api_keys_mode"`
	DeleteAPIKeyHashes   *[]string           `json:"delete_api_key_hashes"`
	ClearAPIKey          bool                `json:"clear_api_key"`
	TimeoutMS            *int                `json:"timeout_ms"`
	SampleRate           *int                `json:"sample_rate"`
	AllGroups            *bool               `json:"all_groups"`
	GroupIDs             *[]int64            `json:"group_ids"`
	RecordNonHits        *bool               `json:"record_non_hits"`
	Thresholds           *map[string]float64 `json:"thresholds"`
	WorkerCount          *int                `json:"worker_count"`
	QueueSize            *int                `json:"queue_size"`
	BlockStatus          *int                `json:"block_status"`
	BlockMessage         *string             `json:"block_message"`
	BlockErrorCode       *string             `json:"block_error_code"`
	EmailOnHit           *bool               `json:"email_on_hit"`
	AutoBanEnabled       *bool               `json:"auto_ban_enabled"`
	BanThreshold         *int                `json:"ban_threshold"`
	ViolationWindowHours *int                `json:"violation_window_hours"`
	// cyber_policy 命中是否排除出自动封号计数；前端 RiskControlView 已发送该字段，
	// service.UpdateContentModerationConfigInput 已支持，此前 handler 层缺透传导致开关静默失效。
	CyberPolicyExcludeFromBanCount *bool                                 `json:"cyber_policy_exclude_from_ban_count"`
	RetryCount                     *int                                  `json:"retry_count"`
	HitRetentionDays               *int                                  `json:"hit_retention_days"`
	NonHitRetentionDays            *int                                  `json:"non_hit_retention_days"`
	PreHashCheckEnabled            *bool                                 `json:"pre_hash_check_enabled"`
	BlockedKeywords                *[]string                             `json:"blocked_keywords"`
	KeywordBlockingMode            *string                               `json:"keyword_blocking_mode"`
	ModelFilter                    *service.ContentModerationModelFilter `json:"model_filter"`
}

type contentModerationAPIKeyTestRequest struct {
	AccessKeyID     string              `json:"access_key_id,omitempty"`
	AccessKeySecret string              `json:"access_key_secret,omitempty"`
	ChannelID       string              `json:"channel_id"`
	Engine          string              `json:"engine"`
	Thresholds      *map[string]float64 `json:"thresholds"`
	APIKeys         []string            `json:"api_keys"`
	BaseURL         string              `json:"base_url"`
	Model           string              `json:"model"`
	TimeoutMS       int                 `json:"timeout_ms"`
	ProxyID         *int64              `json:"proxy_id"`
	Prompt          string              `json:"prompt"`
	Images          []string            `json:"images"`
}

type contentModerationHashRequest struct {
	InputHash string `json:"input_hash"`
}

func (h *ContentModerationHandler) GetConfig(c *gin.Context) {
	cfg, err := h.service.GetConfig(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, cfg)
}

func (h *ContentModerationHandler) UpdateConfig(c *gin.Context) {
	var req contentModerationConfigRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	cfg, err := h.service.UpdateConfig(c.Request.Context(), service.UpdateContentModerationConfigInput{
		Reroute:    req.Reroute,
		Routing:    req.Routing,
		Protection: req.Protection,
		Engine:     req.Engine, EngineConfigs: req.EngineConfigs,
		LocalRules: req.LocalRules, KeywordExceptions: req.KeywordExceptions,
		Enabled:                        req.Enabled,
		Mode:                           req.Mode,
		BaseURL:                        req.BaseURL,
		Model:                          req.Model,
		ProxyID:                        req.ProxyID,
		APIKey:                         req.APIKey,
		APIKeys:                        req.APIKeys,
		APIKeysMode:                    req.APIKeysMode,
		DeleteAPIKeyHashes:             req.DeleteAPIKeyHashes,
		ClearAPIKey:                    req.ClearAPIKey,
		TimeoutMS:                      req.TimeoutMS,
		SampleRate:                     req.SampleRate,
		AllGroups:                      req.AllGroups,
		GroupIDs:                       req.GroupIDs,
		RecordNonHits:                  req.RecordNonHits,
		Thresholds:                     req.Thresholds,
		WorkerCount:                    req.WorkerCount,
		QueueSize:                      req.QueueSize,
		BlockStatus:                    req.BlockStatus,
		BlockMessage:                   req.BlockMessage,
		BlockErrorCode:                 req.BlockErrorCode,
		EmailOnHit:                     req.EmailOnHit,
		AutoBanEnabled:                 req.AutoBanEnabled,
		BanThreshold:                   req.BanThreshold,
		ViolationWindowHours:           req.ViolationWindowHours,
		CyberPolicyExcludeFromBanCount: req.CyberPolicyExcludeFromBanCount,
		RetryCount:                     req.RetryCount,
		HitRetentionDays:               req.HitRetentionDays,
		NonHitRetentionDays:            req.NonHitRetentionDays,
		PreHashCheckEnabled:            req.PreHashCheckEnabled,
		BlockedKeywords:                req.BlockedKeywords,
		KeywordBlockingMode:            req.KeywordBlockingMode,
		ModelFilter:                    req.ModelFilter,
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, cfg)
}

func (h *ContentModerationHandler) TestAPIKeys(c *gin.Context) {
	var req contentModerationAPIKeyTestRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	result, err := h.service.TestAPIKeys(c.Request.Context(), service.TestContentModerationAPIKeysInput{
		AccessKeyID: req.AccessKeyID, AccessKeySecret: req.AccessKeySecret,
		ChannelID: req.ChannelID, Engine: req.Engine, Thresholds: req.Thresholds,
		APIKeys:   req.APIKeys,
		BaseURL:   req.BaseURL,
		Model:     req.Model,
		TimeoutMS: req.TimeoutMS,
		ProxyID:   req.ProxyID,
		Prompt:    req.Prompt,
		Images:    req.Images,
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, result)
}

func (h *ContentModerationHandler) GetStatus(c *gin.Context) {
	status, err := h.service.GetStatus(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, status)
}

func (h *ContentModerationHandler) ListLogs(c *gin.Context) {
	page, pageSize := response.ParsePagination(c)
	action := strings.TrimSpace(c.Query("action"))
	if action != "" && !isValidContentModerationAction(action) {
		response.BadRequest(c, "Invalid action")
		return
	}
	filter := service.ContentModerationLogFilter{
		Pagination: pagination.PaginationParams{
			Page:      page,
			PageSize:  pageSize,
			SortOrder: pagination.SortOrderDesc,
		},
		Result:    c.Query("result"),
		Action:    action,
		Endpoint:  c.Query("endpoint"),
		UserEmail: c.Query("user_email"),
		Search:    c.Query("search"),
	}
	if raw := strings.TrimSpace(c.Query("group_id")); raw != "" {
		groupID, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || groupID <= 0 {
			response.BadRequest(c, "Invalid group_id")
			return
		}
		filter.GroupID = &groupID
	}
	if raw := strings.TrimSpace(c.Query("from")); raw != "" {
		t, _, err := parseContentModerationDate(raw)
		if err != nil {
			response.BadRequest(c, "Invalid from")
			return
		}
		filter.From = &t
	}
	if raw := strings.TrimSpace(c.Query("to")); raw != "" {
		t, dateOnly, err := parseContentModerationDate(raw)
		if err != nil {
			response.BadRequest(c, "Invalid to")
			return
		}
		if dateOnly {
			t = t.Add(24*time.Hour - time.Nanosecond)
		}
		filter.To = &t
	}
	items, pageResult, err := h.service.ListLogs(c.Request.Context(), filter)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Paginated(c, items, pageResult.Total, pageResult.Page, pageResult.PageSize)
}

func (h *ContentModerationHandler) GetKeywordHitStats(c *gin.Context) {
	userPagination, err := parseContentModerationStatsPagination(c, "user")
	if err != nil {
		response.BadRequest(c, "Invalid user pagination")
		return
	}
	keywordPagination, err := parseContentModerationStatsPagination(c, "keyword")
	if err != nil {
		response.BadRequest(c, "Invalid keyword pagination")
		return
	}
	filter := service.ContentModerationKeywordStatsFilter{
		UserPagination:    userPagination,
		KeywordPagination: keywordPagination,
	}
	if raw := strings.TrimSpace(c.Query("from")); raw != "" {
		from, _, err := parseContentModerationDate(raw)
		if err != nil {
			response.BadRequest(c, "Invalid from")
			return
		}
		filter.From = &from
	}
	if raw := strings.TrimSpace(c.Query("to")); raw != "" {
		to, dateOnly, err := parseContentModerationDate(raw)
		if err != nil {
			response.BadRequest(c, "Invalid to")
			return
		}
		if dateOnly {
			to = to.Add(24*time.Hour - time.Nanosecond)
		}
		filter.To = &to
	}
	if filter.From != nil && filter.To != nil && filter.From.After(*filter.To) {
		response.BadRequest(c, "Invalid date range")
		return
	}
	stats, err := h.service.GetKeywordHitStats(c.Request.Context(), filter)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, stats)
}

func parseContentModerationStatsPagination(c *gin.Context, prefix string) (pagination.PaginationParams, error) {
	params := pagination.PaginationParams{
		Page:      1,
		PageSize:  20,
		SortOrder: pagination.SortOrderDesc,
	}
	if raw := strings.TrimSpace(c.Query(prefix + "_page")); raw != "" {
		page, err := strconv.Atoi(raw)
		if err != nil || page <= 0 {
			return pagination.PaginationParams{}, errors.New("invalid page")
		}
		params.Page = page
	}
	if raw := strings.TrimSpace(c.Query(prefix + "_page_size")); raw != "" {
		pageSize, err := strconv.Atoi(raw)
		if err != nil || pageSize <= 0 {
			return pagination.PaginationParams{}, errors.New("invalid page size")
		}
		params.PageSize = pageSize
	}
	return params, nil
}

func isValidContentModerationAction(action string) bool {
	switch action {
	case service.ContentModerationActionAllow,
		service.ContentModerationActionBlock,
		service.ContentModerationActionHashBlock,
		service.ContentModerationActionKeywordBlock,
		service.ContentModerationActionError,
		service.ContentModerationActionCyberPolicy,
		service.SecurityPolicyActionBlock,
		service.SecurityPolicyActionSessionBlock:
		return true
	default:
		return false
	}
}

func (h *ContentModerationHandler) GetCyberPolicyRequestAudit(c *gin.Context) {
	logID, err := strconv.ParseInt(strings.TrimSpace(c.Param("id")), 10, 64)
	if err != nil || logID <= 0 {
		response.BadRequest(c, "Invalid content moderation log id")
		return
	}
	item, err := h.service.GetCyberPolicyRequestAudit(c.Request.Context(), logID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, item)
}

func (h *ContentModerationHandler) UnbanUser(c *gin.Context) {
	userID, err := strconv.ParseInt(strings.TrimSpace(c.Param("user_id")), 10, 64)
	if err != nil || userID <= 0 {
		response.BadRequest(c, "Invalid user_id")
		return
	}
	result, err := h.service.UnbanUser(c.Request.Context(), userID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, result)
}

func (h *ContentModerationHandler) DeleteFlaggedHash(c *gin.Context) {
	var req contentModerationHashRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	result, err := h.service.DeleteFlaggedInputHash(c.Request.Context(), req.InputHash)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, result)
}

func (h *ContentModerationHandler) ClearFlaggedHashes(c *gin.Context) {
	result, err := h.service.ClearFlaggedInputHashes(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, result)
}

func parseContentModerationDate(raw string) (time.Time, bool, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, false, nil
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t, false, nil
	}
	t, err := time.Parse("2006-01-02", raw)
	return t, err == nil, err
}

var localRulesPreviewMemoryBudget = httputil.NewBodyMemoryBudget(64 << 20)

func (h *ContentModerationHandler) PreviewLocalRules(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 32<<20)
	ctx, release := httputil.WithRequestBodyMemoryBudget(c.Request.Context(), localRulesPreviewMemoryBudget)
	defer release()
	c.Request = c.Request.WithContext(ctx)
	body, err := httputil.ReadRequestBodyWithPrealloc(c.Request)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			response.Error(c, http.StatusRequestEntityTooLarge, "试测请求过大")
			return
		}
		if errors.Is(err, httputil.ErrRequestBodyMemoryBudget) {
			response.Error(c, http.StatusServiceUnavailable, "试测服务繁忙，请重试")
			return
		}
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	var req service.LocalRulesPreviewInput
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		response.BadRequest(c, "试测请求只允许一个JSON对象")
		return
	}
	result, err := service.PreviewLocalRules(req)
	if err != nil {
		response.BadRequest(c, err.Error())
		return
	}
	response.Success(c, result)
}

func (h *ContentModerationHandler) RecommendedLocalRules(c *gin.Context) {
	rules, err := service.GetRecommendedLocalRules()
	if err != nil {
		response.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	response.Success(c, rules)
}
