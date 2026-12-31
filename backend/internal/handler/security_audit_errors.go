package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/googleapi"
	"github.com/Wei-Shaw/sub2api/internal/securityaudit"
	"github.com/Wei-Shaw/sub2api/internal/service"
	coderws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
)

func (h *OpenAIGatewayHandler) openAISecurityAuditError(c *gin.Context, decision *securityaudit.Decision) {
	if decision == nil {
		return
	}
	markSecurityAuditSLAExcluded(c, decision)
	if isKeywordContentPolicyDecision(decision) {
		h.writeOpenAIContentPolicyError(c, securityAuditErrorCode(decision), securityAuditMessage(decision))
		return
	}
	if decision.Legacy != nil && decision.Legacy.Blocked {
		h.errorResponse(c, securityAuditStatus(decision), securityAuditErrorCode(decision), securityAuditMessage(decision))
		return
	}
	errType := "api_error"
	if decision.Kind == securityaudit.DecisionBlock {
		errType = "permission_error"
	}
	c.JSON(securityAuditStatus(decision), gin.H{"error": gin.H{
		"type": errType, "code": securityAuditErrorCode(decision), "message": securityAuditMessage(decision),
	}})
}

func (h *OpenAIGatewayHandler) writeOpenAIContentPolicyError(c *gin.Context, code, message string) {
	compactSSECommitted := service.StopOpenAICompactSSEKeepaliveCommitted(c)
	if compactSSECommitted {
		if _, ok := c.Writer.(http.Flusher); ok {
			service.MarkOpsStreamError(c, "invalid_request_error", message, http.StatusBadRequest)
			if writeResponsesContentPolicySSE(c, code, message) {
				return
			}
		}
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{
		"type": "invalid_request_error", "code": code, "message": message,
	}})
}

func (h *GatewayHandler) openAISecurityAuditError(c *gin.Context, decision *securityaudit.Decision) {
	if decision == nil {
		return
	}
	markSecurityAuditSLAExcluded(c, decision)
	if decision.Legacy != nil && decision.Legacy.Blocked {
		h.chatCompletionsErrorResponse(c, securityAuditStatus(decision), securityAuditErrorCode(decision), securityAuditMessage(decision))
		return
	}
	errType := "api_error"
	if decision.Kind == securityaudit.DecisionBlock {
		errType = "permission_error"
	}
	c.JSON(securityAuditStatus(decision), gin.H{"error": gin.H{
		"type": errType, "code": securityAuditErrorCode(decision), "message": securityAuditMessage(decision),
	}})
}

func (h *GatewayHandler) responsesSecurityAuditError(c *gin.Context, decision *securityaudit.Decision) {
	if decision == nil {
		return
	}
	markSecurityAuditSLAExcluded(c, decision)
	if decision.Legacy != nil && decision.Legacy.Blocked {
		h.responsesErrorResponse(c, securityAuditStatus(decision), securityAuditErrorCode(decision), securityAuditMessage(decision))
		return
	}
	c.JSON(securityAuditStatus(decision), gin.H{"error": gin.H{
		"type": "api_error", "code": securityAuditErrorCode(decision), "message": securityAuditMessage(decision),
	}})
}

func markAnthropicModerationStop(c *gin.Context, decision *securityaudit.Decision) {
	if decision.Kind != securityaudit.DecisionBlock || c.Writer.Written() {
		return
	}
	switch securityAuditStatus(decision) {
	case http.StatusBadRequest, http.StatusForbidden:
		c.Header("X-Should-Retry", "false")
		c.Header("X-Error-Source", "local")
		c.Header("X-Error-Code", "content_policy_violation")
	}
}

func (h *GatewayHandler) anthropicSecurityAuditError(c *gin.Context, decision *securityaudit.Decision) {
	if decision == nil {
		return
	}
	markAnthropicModerationStop(c, decision)
	markSecurityAuditSLAExcluded(c, decision)
	if decision.Legacy != nil && decision.Legacy.Blocked {
		h.errorResponse(c, securityAuditStatus(decision), securityAuditErrorCode(decision), securityAuditMessage(decision))
		return
	}
	errType := "api_error"
	if decision.Kind == securityaudit.DecisionBlock {
		errType = "permission_error"
	}
	c.JSON(securityAuditStatus(decision), gin.H{"type": "error", "error": gin.H{
		"type": errType, "code": securityAuditErrorCode(decision), "message": securityAuditMessage(decision),
	}})
}

func (h *OpenAIGatewayHandler) anthropicSecurityAuditError(c *gin.Context, decision *securityaudit.Decision) {
	if decision == nil {
		return
	}
	markAnthropicModerationStop(c, decision)
	markSecurityAuditSLAExcluded(c, decision)
	if decision.Legacy != nil && decision.Legacy.Blocked {
		h.anthropicErrorResponse(c, securityAuditStatus(decision), securityAuditErrorCode(decision), securityAuditMessage(decision))
		return
	}
	errType := "api_error"
	if decision.Kind == securityaudit.DecisionBlock {
		errType = "permission_error"
	}
	c.JSON(securityAuditStatus(decision), gin.H{"type": "error", "error": gin.H{
		"type": errType, "code": securityAuditErrorCode(decision), "message": securityAuditMessage(decision),
	}})
}

func googleSecurityAuditError(c *gin.Context, decision *securityaudit.Decision) {
	if decision == nil {
		return
	}
	markSecurityAuditSLAExcluded(c, decision)
	// Protected moderation uses request-scoped errors. Keep Google's numeric
	// status code while retaining the distinct audit code in ErrorInfo.reason.
	protected := decision.Legacy != nil && decision.Legacy.Blocked &&
		(decision.Legacy.ErrorCode == "moderation_unavailable" || decision.Legacy.ErrorCode == "moderation_input_incomplete" || decision.Legacy.ErrorCode == "content_policy_violation")
	if decision.Legacy != nil && decision.Legacy.Blocked && !protected {
		googleErrorWithType(c, securityAuditStatus(decision), securityAuditErrorCode(decision), "", securityAuditMessage(decision))
		return
	}
	errType := "api_error"
	if decision.Kind == securityaudit.DecisionBlock {
		errType = "permission_error"
	}
	service.SetOpsLocalErrorType(c, errType, securityAuditErrorCode(decision))
	status := securityAuditStatus(decision)
	googleStatus := googleapi.HTTPStatusToGoogleStatus(status)
	if status == http.StatusServiceUnavailable {
		googleStatus = "UNAVAILABLE"
	}
	requestID := ""
	if c != nil && c.Request != nil {
		requestID = contentModerationRequestID(c.Request.Context())
	}
	c.JSON(status, gin.H{"error": gin.H{
		"code": status, "message": securityAuditMessage(decision), "status": googleStatus,
		"details": []gin.H{{
			"@type":  "type.googleapis.com/google.rpc.ErrorInfo",
			"reason": securityAuditErrorCode(decision), "domain": "sub2api.securityaudit",
			"metadata": gin.H{"request_id": requestID},
		}},
	}})
}

func markSecurityAuditSLAExcluded(c *gin.Context, decision *securityaudit.Decision) {
	if decision == nil {
		return
	}
	category := service.OpsSLAExclusionCategorySecurityAudit
	if decision.Legacy != nil && decision.Legacy.Blocked {
		category = service.OpsSLAExclusionCategorySecurityAuditBlock
	} else {
		switch decision.Kind {
		case securityaudit.DecisionBlock:
			category = service.OpsSLAExclusionCategorySecurityAuditBlock
		case securityaudit.DecisionUnavailable:
			category = service.OpsSLAExclusionCategorySecurityAuditUnavailable
		case securityaudit.DecisionInvalid:
			category = service.OpsSLAExclusionCategorySecurityAuditInvalid
		}
	}
	service.MarkOpsSLAExcluded(c, category, securityAuditErrorCode(decision))
}

func writeSecurityAuditWSError(ctx context.Context, conn *coderws.Conn, decision *securityaudit.Decision) {
	if conn == nil || decision == nil {
		return
	}
	if decision.Legacy != nil && decision.Legacy.Blocked {
		legacy := decision.Legacy
		writeContentModerationWSError(ctx, conn, (legacyContentModerationDecision{legacy}).toService())
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	status := securityAuditStatus(decision)
	code := securityAuditErrorCode(decision)
	payload, err := json.Marshal(gin.H{
		"event_id": "evt_prompt_guard_rejected", "type": "error", "status": status,
		"error": gin.H{"type": "invalid_request_error", "code": code, "message": securityAuditMessage(decision)},
	})
	if err != nil {
		return
	}
	writeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	_ = conn.Write(writeCtx, coderws.MessageText, payload)
}

type legacyContentModerationDecision struct{ value *securityaudit.LegacyDecision }

func (d legacyContentModerationDecision) toService() *service.ContentModerationDecision {
	if d.value == nil {
		return nil
	}
	return &service.ContentModerationDecision{Allowed: d.value.Allowed, Blocked: d.value.Blocked, Flagged: d.value.Flagged, Message: d.value.Message, StatusCode: d.value.StatusCode, ErrorCode: d.value.ErrorCode, Action: d.value.Action}
}

func securityAuditWSCloseStatus(decision *securityaudit.Decision) coderws.StatusCode {
	if decision == nil {
		return coderws.StatusInternalError
	}
	if (decision.Legacy != nil && decision.Legacy.Blocked) ||
		decision.ClientMessage == keywordSessionBlockedClientMsg {
		return coderws.StatusPolicyViolation
	}
	if decision.Kind == securityaudit.DecisionBlock {
		return coderws.StatusCode(4403)
	}
	return coderws.StatusTryAgainLater
}

func securityAuditWSCloseReason(decision *securityaudit.Decision) string {
	if decision == nil {
		return securityaudit.ErrorCodeUnavailable
	}
	if decision.Legacy != nil && decision.Legacy.Blocked {
		message := strings.TrimSpace(decision.Legacy.Message)
		if message != "" {
			return message
		}
		return "content_policy_violation"
	}
	code := securityAuditErrorCode(decision)
	if code == "" {
		return securityaudit.ErrorCodeUnavailable
	}
	return code
}
