package handler

import (
	"github.com/Wei-Shaw/sub2api/internal/securityaudit"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"go.uber.org/zap"
)

func canModerationRerouteRequest(body []byte) bool {
	for _, field := range []string{"previous_response_id", "cachedContent", "conversation"} {
		if value := gjson.GetBytes(body, field); value.Exists() {
			return false
		}
	}
	return true
}

func applyModerationReroute(c *gin.Context, reqLog *zap.Logger, decision *securityaudit.Decision, moderation *service.ContentModerationService, apiKey *service.APIKey, model string) *securityaudit.Decision {
	if decision == nil || decision.Legacy == nil || decision.AllowNextStage || !decision.Legacy.Reroute.Valid() {
		return decision
	}
	target := decision.Legacy.Reroute
	ctx := c.Request.Context()
	group, err := moderation.ModerationRerouteGroup(ctx, target.GroupID)
	if err != nil {
		if reqLog != nil {
			reqLog.Warn("content_moderation.reroute_group_unavailable", zap.Int64("target_group_id", target.GroupID), zap.Error(err))
		}
		return decision
	}
	platform := effectiveAPIKeyPlatform(c, apiKey)
	if forced, ok := middleware2.GetForcePlatformFromContext(c); ok && forced != "" {
		platform = forced
	}
	if group.Platform != platform || (group.ClaudeCodeOnly && !service.IsClaudeCodeClient(ctx)) ||
		!group.ModelAllowlist.Allows(clientRequestedModel(c, model)) {
		return decision
	}
	c.Request = c.Request.WithContext(service.WithModerationReroute(ctx, group))
	if reqLog != nil {
		reqLog.Info("content_moderation.reroute_selected", zap.Int64("target_group_id", target.GroupID))
	}
	allowed := *decision
	allowed.Kind = securityaudit.DecisionFlag
	allowed.AllowNextStage = true
	c.Set(securityAuditCompletedContextKey, true)
	return &allowed
}
