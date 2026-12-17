package handler

import (
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

const shouldRetryResponseHeader = "X-Should-Retry"

func writeFailoverRetryHeaders(c *gin.Context, failoverErr *service.UpstreamFailoverError) {
	if c == nil || c.Writer == nil || failoverErr == nil {
		return
	}
	if failoverErr.ShouldSignalNoRetry() && service.StopOpenAICompactSSEKeepaliveCommitted(c) {
		return
	}
	if c.Writer.Written() {
		return
	}
	service.WriteUpstreamFailoverRetryHeaders(c, failoverErr)
}
