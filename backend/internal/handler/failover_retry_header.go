package handler

import (
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

const shouldRetryResponseHeader = "X-Should-Retry"

func writeFailoverRetryHeaders(c *gin.Context, failoverErr *service.UpstreamFailoverError) {
	if c == nil || c.Writer == nil || failoverErr == nil || c.Writer.Written() {
		return
	}
	if failoverErr.ShouldSignalNoRetry() &&
		!service.StopOpenAICompactSSEKeepaliveCommitted(c) {
		c.Header(shouldRetryResponseHeader, "false")
	}
	copyFailoverRetryAfter(c, failoverErr.ResponseHeaders)
}
