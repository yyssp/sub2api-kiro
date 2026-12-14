//go:build unit

package service

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	kiropkg "github.com/Wei-Shaw/sub2api/internal/pkg/kiro"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type kiroWebSearchUpstreamStep struct {
	response *http.Response
	err      error
}

type kiroWebSearchSequenceUpstream struct {
	steps    []kiroWebSearchUpstreamStep
	requests int
}

func (u *kiroWebSearchSequenceUpstream) Do(req *http.Request, proxyURL string, accountID int64, accountConcurrency int) (*http.Response, error) {
	return u.DoWithTLS(req, proxyURL, accountID, accountConcurrency, nil)
}

func (u *kiroWebSearchSequenceUpstream) DoWithTLS(_ *http.Request, _ string, _ int64, _ int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	u.requests++
	if len(u.steps) == 0 {
		return nil, errors.New("unexpected upstream request")
	}
	step := u.steps[0]
	u.steps = u.steps[1:]
	return step.response, step.err
}

// 流式联网搜索：最后一轮的结束事件要交给客户端，最终用量要和开头的缓存拆分一致。
// 之前 message_delta / message_stop 被一起过滤，网关判为 "missing terminal event"，请求必失败。
func TestKiroWebSearchStreamEndsWithMessageStopAndConsistentUsage(t *testing.T) {
	account := newKiroErrorReportingTestAccount()
	// 预置工具描述缓存，跳过 tools/list 预取，响应队列只需 MCP 搜索 + 上游生成两步。
	endpoint := kiropkg.BuildMcpEndpoint(kiroAPIRegion(account))
	kiroWebSearchDescCache.Store(endpoint, "Search the web.")
	t.Cleanup(func() { kiroWebSearchDescCache.Delete(endpoint) })

	var upstreamStream bytes.Buffer
	upstreamStream.Write(kiroChatTestEventStreamFrame(t, "assistantResponseEvent", map[string]any{
		"assistantResponseEvent": map[string]any{"content": "Go 1.26 was released in February."},
	}))
	// claude-sonnet-4.5 窗口 200k，1% → 上下文总量 2000。
	upstreamStream.Write(kiroChatTestEventStreamFrame(t, "contextUsageEvent", map[string]any{
		"contextUsageEvent": map[string]any{"contextUsagePercentage": 1.0},
	}))
	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"jsonrpc":"2.0","id":"web_search_1","result":{"content":[]}}`)),
		},
		{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/vnd.amazon.eventstream"}},
			Body:       io.NopCloser(bytes.NewReader(upstreamStream.Bytes())),
		},
	}}
	svc := newKiroErrorReportingTestService(upstream)
	body := []byte(`{"model":"claude-sonnet-4-5","max_tokens":1024,"stream":true,` +
		`"tools":[{"type":"web_search_20250305","name":"web_search","max_uses":8}],` +
		`"messages":[{"role":"user","content":"Perform a web search for the query: go release"}]}`)
	plan := &cacheEmulationPlan{usage: &cacheEmulationUsage{
		InputTokens: 20, CacheReadInputTokens: 70, CacheCreationInputTokens: 10,
	}}

	var out bytes.Buffer
	err := svc.streamKiroWebSearchAsAnthropic(context.Background(), account, body,
		"claude-sonnet-4-5", "claude-sonnet-4-5", "ksk_test", 100, http.Header{}, make(http.Header), &kiroWebSearchStreamAttribution{}, &out, plan)
	require.NoError(t, err)
	require.Len(t, upstream.requests, 2, "expected MCP search + one generation call")

	var types []string
	usage := &ClaudeUsage{}
	scanner := bufio.NewScanner(&out)
	scanner.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var event map[string]any
		require.NoError(t, json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &event))
		eventType, _ := event["type"].(string)
		types = append(types, eventType)
		mergeSSEUsagePatch(usage, svc.extractSSEUsagePatch(event))
	}
	require.NoError(t, scanner.Err())

	require.Equal(t, "message_start", types[0])
	require.Equal(t, "message_stop", types[len(types)-1], out.String())
	require.Equal(t, 1, countString(types, "message_start"))
	require.Equal(t, 1, countString(types, "message_delta"))
	require.Equal(t, 1, countString(types, "message_stop"))

	// 网关按 message_start + message_delta 合并后的计费用量：input + 缓存 = 上下文总量 − 本轮输出，
	// 缓存不能沿用 message_start 的原始数再叠加到全量 input 上。
	require.Positive(t, usage.OutputTokens)
	require.Positive(t, usage.CacheReadInputTokens)
	require.Equal(t, 2000-usage.OutputTokens,
		usage.InputTokens+usage.CacheReadInputTokens+usage.CacheCreationInputTokens)
}

func TestKiroWebSearchNonStreamingUsesFinalRoundHeadersForUsage(t *testing.T) {
	account := newKiroErrorReportingTestAccount()
	endpoint := kiropkg.BuildMcpEndpoint(kiroAPIRegion(account))
	kiroWebSearchDescCache.Store(endpoint, "Search the web.")
	t.Cleanup(func() { kiroWebSearchDescCache.Delete(endpoint) })

	firstRound := bytes.NewBuffer(nil)
	firstRound.Write(buildKiroEventStreamFrame(t, "toolUseEvent", map[string]any{
		"toolUseEvent": map[string]any{
			"toolUseId": "srvtoolu_round_one",
			"name":      "remote_web_search",
			"input":     `{"query":"second search"}`,
			"stop":      true,
		},
	}))
	firstRound.Write(buildKiroEventStreamFrame(t, "contextUsageEvent", map[string]any{
		"contextUsageEvent": map[string]any{"contextUsagePercentage": 1.0},
	}))
	firstRound.Write(buildKiroEventStreamFrame(t, "messageStopEvent", map[string]any{
		"messageStopEvent": map[string]any{"stop_reason": "tool_use"},
	}))

	finalRound := bytes.NewBuffer(nil)
	finalRound.Write(buildKiroEventStreamFrame(t, "assistantResponseEvent", map[string]any{
		"assistantResponseEvent": map[string]any{"content": "final answer"},
	}))
	finalRound.Write(buildKiroEventStreamFrame(t, "contextUsageEvent", map[string]any{
		"contextUsageEvent": map[string]any{"contextUsagePercentage": 1.0},
	}))
	finalRound.Write(buildKiroEventStreamFrame(t, "messageStopEvent", map[string]any{
		"messageStopEvent": map[string]any{"stop_reason": "end_turn"},
	}))

	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"jsonrpc":"2.0","id":"search-1","result":{"content":[]}}`))},
		{StatusCode: http.StatusOK, Header: http.Header{"Request-Id": []string{"k1-first-round-id"}}, Body: io.NopCloser(firstRound)},
		{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"jsonrpc":"2.0","id":"search-2","result":{"content":[]}}`))},
		{StatusCode: http.StatusOK, Header: http.Header{"Request-Id": []string{"k1-final-round-id"}}, Body: io.NopCloser(finalRound)},
	}}
	svc := newKiroErrorReportingTestService(upstream)
	body := []byte(`{"model":"claude-sonnet-4-5","max_tokens":1024,"stream":false,` +
		`"tools":[{"type":"web_search_20250305","name":"web_search","max_uses":8}],` +
		`"messages":[{"role":"user","content":"Perform a web search for the query: first search"}]}`)

	result, err := svc.executeKiroWebSearch(context.Background(), account, nil, body,
		"claude-sonnet-4-5", "claude-sonnet-4-5", "ksk_test", http.Header{})
	require.NoError(t, err)
	require.NotNil(t, result)
	require.Len(t, upstream.requests, 4, "two MCP searches and two K1 model calls")
	require.Equal(t, "k1-first-round-id", result.RequestID,
		"the pre-existing RequestID continues to identify the first successful K1 call")
	require.Equal(t, "k1-final-round-id", result.UpstreamHeaders.Get("request-id"),
		"usage must carry the headers from the final response that produced its tokens")
	id := usageUpstreamRequestIDPtr(account, result.UpstreamHeaders, false)
	require.NotNil(t, id)
	require.Equal(t, "k1-final-round-id", *id)
}

func TestKiroWebSearchStreamingUsesFinalRoundHeadersForUsage(t *testing.T) {
	account := newKiroErrorReportingTestAccount()
	endpoint := kiropkg.BuildMcpEndpoint(kiroAPIRegion(account))
	kiroWebSearchDescCache.Store(endpoint, "Search the web.")
	t.Cleanup(func() { kiroWebSearchDescCache.Delete(endpoint) })

	firstRound := bytes.NewBuffer(nil)
	firstRound.Write(buildKiroEventStreamFrame(t, "toolUseEvent", map[string]any{
		"toolUseEvent": map[string]any{
			"toolUseId": "srvtoolu_stream_round_one",
			"name":      "remote_web_search",
			"input":     `{"query":"second search"}`,
			"stop":      true,
		},
	}))
	firstRound.Write(buildKiroEventStreamFrame(t, "contextUsageEvent", map[string]any{
		"contextUsageEvent": map[string]any{"contextUsagePercentage": 1.0},
	}))
	firstRound.Write(buildKiroEventStreamFrame(t, "messageStopEvent", map[string]any{
		"messageStopEvent": map[string]any{"stop_reason": "tool_use"},
	}))

	finalRound := bytes.NewBuffer(nil)
	finalRound.Write(buildKiroEventStreamFrame(t, "assistantResponseEvent", map[string]any{
		"assistantResponseEvent": map[string]any{"content": "final streamed answer"},
	}))
	finalRound.Write(buildKiroEventStreamFrame(t, "contextUsageEvent", map[string]any{
		"contextUsageEvent": map[string]any{"contextUsagePercentage": 1.0},
	}))
	finalRound.Write(buildKiroEventStreamFrame(t, "messageStopEvent", map[string]any{
		"messageStopEvent": map[string]any{"stop_reason": "end_turn"},
	}))

	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"jsonrpc":"2.0","id":"search-1","result":{"content":[]}}`))},
		{StatusCode: http.StatusOK, Header: http.Header{"Request-Id": []string{"k1-stream-first-round-id"}}, Body: io.NopCloser(firstRound)},
		{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"jsonrpc":"2.0","id":"search-2","result":{"content":[]}}`))},
		{StatusCode: http.StatusOK, Header: http.Header{"Request-Id": []string{"k1-stream-final-round-id"}}, Body: io.NopCloser(finalRound)},
	}}
	svc := newKiroErrorReportingTestService(upstream)
	body := []byte(`{"model":"claude-sonnet-4-5","max_tokens":1024,"stream":true,` +
		`"tools":[{"type":"web_search_20250305","name":"web_search","max_uses":8}],` +
		`"messages":[{"role":"user","content":"Perform a web search for the query: first search"}]}`)
	parsed, err := ParseGatewayRequest(NewRequestBodyRef(body), PlatformAnthropic)
	require.NoError(t, err)
	c, rec := newKiroErrorReportingTestContext("/v1/messages", body)

	result, err := svc.forwardKiroMessages(context.Background(), c, account, parsed, time.Now())
	require.NoError(t, err)
	require.NotNil(t, result)
	require.Len(t, upstream.requests, 4, "two MCP searches and two K1 model calls")
	require.Equal(t, "k1-stream-final-round-id", result.UpstreamHeaders.Get("request-id"),
		"stream usage must retain the final successful K1 response headers")
	id := usageUpstreamRequestIDPtr(account, result.UpstreamHeaders, false)
	require.NotNil(t, id)
	require.Equal(t, "k1-stream-final-round-id", *id)
	require.NotEqual(t, "k1-stream-final-round-id", rec.Header().Get("request-id"),
		"the raw K1 request ID must not replace the client-facing Claude request ID")
	require.Contains(t, rec.Body.String(), "final streamed answer")
}

func TestKiroWebSearchStreamingRefusalKeepsFailingRoundHeadersOnPartialUsage(t *testing.T) {
	account := newKiroErrorReportingTestAccount()
	endpoint := kiropkg.BuildMcpEndpoint(kiroAPIRegion(account))
	kiroWebSearchDescCache.Store(endpoint, "Search the web.")
	t.Cleanup(func() { kiroWebSearchDescCache.Delete(endpoint) })

	firstRound := bytes.NewBuffer(nil)
	firstRound.Write(buildKiroEventStreamFrame(t, "toolUseEvent", map[string]any{
		"toolUseEvent": map[string]any{
			"toolUseId": "srvtoolu_refusal_round_one",
			"name":      "remote_web_search",
			"input":     `{"query":"second search"}`,
			"stop":      true,
		},
	}))
	firstRound.Write(buildKiroEventStreamFrame(t, "contextUsageEvent", map[string]any{
		"contextUsageEvent": map[string]any{"contextUsagePercentage": 1.0},
	}))
	firstRound.Write(buildKiroEventStreamFrame(t, "messageStopEvent", map[string]any{
		"messageStopEvent": map[string]any{"stop_reason": "tool_use"},
	}))

	refusedRound := bytes.NewBuffer(nil)
	refusedRound.Write(buildKiroEventStreamFrame(t, "assistantResponseEvent", map[string]any{
		"assistantResponseEvent": map[string]any{"content": "partial generated text"},
	}))
	refusedRound.Write(buildKiroEventStreamFrame(t, "contextUsageEvent", map[string]any{
		"contextUsageEvent": map[string]any{"contextUsagePercentage": 1.0},
	}))
	refusedRound.Write(buildKiroExceptionFrameForTest(t, "InternalServerException"))

	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"jsonrpc":"2.0","id":"search-1","result":{"content":[]}}`))},
		{StatusCode: http.StatusOK, Header: http.Header{"Request-Id": []string{"k1-first-round-id"}}, Body: io.NopCloser(firstRound)},
		{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"jsonrpc":"2.0","id":"search-2","result":{"content":[]}}`))},
		{StatusCode: http.StatusOK, Header: http.Header{"Request-Id": []string{"k1-refused-round-id"}}, Body: io.NopCloser(refusedRound)},
	}}
	svc := newKiroErrorReportingTestService(upstream)
	svc.rateLimitService = &RateLimitService{}
	body := []byte(`{"model":"claude-sonnet-4-5","max_tokens":1024,"stream":true,` +
		`"tools":[{"type":"web_search_20250305","name":"web_search","max_uses":8}],` +
		`"messages":[{"role":"user","content":"Perform a web search for the query: first search"}]}`)
	parsed, err := ParseGatewayRequest(NewRequestBodyRef(body), PlatformAnthropic)
	require.NoError(t, err)
	c, rec := newKiroErrorReportingTestContext("/v1/messages", body)

	result, err := svc.forwardKiroMessages(context.Background(), c, account, parsed, time.Now())
	require.Error(t, err)
	require.NotNil(t, result, "partial upstream usage must survive the SSE refusal")
	require.Len(t, upstream.requests, 4, "two MCP searches and two K1 model calls")
	require.Equal(t, "k1-refused-round-id", result.UpstreamHeaders.Get("request-id"),
		"the parse-failing current round, not the earlier successful round, owns the partial usage")
	id := usageUpstreamRequestIDPtr(account, result.UpstreamHeaders, false)
	require.NotNil(t, id)
	require.Equal(t, "k1-refused-round-id", *id)
	require.NotContains(t, rec.Body.String(), "message_stop",
		"the refused final K1 round must not be converted into a successful terminal response")
}

func TestKiroWebSearchStreamingParseErrorRetainsFailingRoundHeaders(t *testing.T) {
	account := newKiroErrorReportingTestAccount()
	endpoint := kiropkg.BuildMcpEndpoint(kiroAPIRegion(account))
	kiroWebSearchDescCache.Store(endpoint, "Search the web.")
	t.Cleanup(func() { kiroWebSearchDescCache.Delete(endpoint) })

	firstRound := bytes.NewBuffer(nil)
	firstRound.Write(buildKiroEventStreamFrame(t, "toolUseEvent", map[string]any{
		"toolUseEvent": map[string]any{
			"toolUseId": "srvtoolu_parse_error_round_one",
			"name":      "remote_web_search",
			"input":     `{"query":"second search"}`,
			"stop":      true,
		},
	}))
	firstRound.Write(buildKiroEventStreamFrame(t, "contextUsageEvent", map[string]any{
		"contextUsageEvent": map[string]any{"contextUsagePercentage": 1.0},
	}))
	firstRound.Write(buildKiroEventStreamFrame(t, "messageStopEvent", map[string]any{
		"messageStopEvent": map[string]any{"stop_reason": "tool_use"},
	}))
	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"jsonrpc":"2.0","id":"search-1","result":{"content":[]}}`))},
		{StatusCode: http.StatusOK, Header: http.Header{"Request-Id": []string{"k1-parse-first-round-id"}}, Body: io.NopCloser(firstRound)},
		{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"jsonrpc":"2.0","id":"search-2","result":{"content":[]}}`))},
		{StatusCode: http.StatusOK, Header: http.Header{"Request-Id": []string{"k1-parse-failed-round-id"}}, Body: io.NopCloser(bytes.NewReader([]byte{0, 0, 0}))},
	}}
	svc := newKiroErrorReportingTestService(upstream)
	body := []byte(`{"model":"claude-sonnet-4-5","max_tokens":1024,"stream":true,` +
		`"tools":[{"type":"web_search_20250305","name":"web_search","max_uses":8}],` +
		`"messages":[{"role":"user","content":"Perform a web search for the query: first search"}]}`)
	rawHeaders := make(http.Header)
	var out bytes.Buffer
	err := svc.streamKiroWebSearchAsAnthropic(context.Background(), account, body,
		"claude-sonnet-4-5", "claude-sonnet-4-5", "ksk_test", 10, http.Header{}, rawHeaders, &kiroWebSearchStreamAttribution{}, &out,
		&cacheEmulationPlan{usage: &cacheEmulationUsage{InputTokens: 10}})
	require.Error(t, err)
	var responseErr *kiroWebSearchResponseError
	require.ErrorAs(t, err, &responseErr)
	require.Len(t, upstream.requests, 4)
	require.Equal(t, "k1-parse-failed-round-id", responseErr.ResponseHeaders.Get("request-id"),
		"malformed SSE in a later round must retain that failing response's ID")
	require.Equal(t, "k1-parse-failed-round-id", rawHeaders.Get("request-id"))
	require.NotEqual(t, "k1-parse-first-round-id", rawHeaders.Get("request-id"))
}

func TestKiroWebSearchNonStreamingRefusalOpsUseFailingRoundRequestID(t *testing.T) {
	account := newKiroErrorReportingTestAccount()
	endpoint := kiropkg.BuildMcpEndpoint(kiroAPIRegion(account))
	kiroWebSearchDescCache.Store(endpoint, "Search the web.")
	t.Cleanup(func() { kiroWebSearchDescCache.Delete(endpoint) })

	firstRound := bytes.NewBuffer(nil)
	firstRound.Write(buildKiroEventStreamFrame(t, "toolUseEvent", map[string]any{
		"toolUseEvent": map[string]any{
			"toolUseId": "srvtoolu_nonstream_round_one",
			"name":      "remote_web_search",
			"input":     `{"query":"second search"}`,
			"stop":      true,
		},
	}))
	firstRound.Write(buildKiroEventStreamFrame(t, "contextUsageEvent", map[string]any{
		"contextUsageEvent": map[string]any{"contextUsagePercentage": 1.0},
	}))
	firstRound.Write(buildKiroEventStreamFrame(t, "messageStopEvent", map[string]any{
		"messageStopEvent": map[string]any{"stop_reason": "tool_use"},
	}))
	refusedRound := bytes.NewBuffer(nil)
	refusedRound.Write(buildKiroExceptionFrameForTest(t, "InternalServerException"))

	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"jsonrpc":"2.0","id":"search-1","result":{"content":[]}}`))},
		{StatusCode: http.StatusOK, Header: http.Header{"Request-Id": []string{"k1-nonstream-first-id"}}, Body: io.NopCloser(firstRound)},
		{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"jsonrpc":"2.0","id":"search-2","result":{"content":[]}}`))},
		{StatusCode: http.StatusOK, Header: http.Header{"Request-Id": []string{"k1-nonstream-refused-id"}}, Body: io.NopCloser(refusedRound)},
	}}
	svc := newKiroErrorReportingTestService(upstream)
	body := []byte(`{"model":"claude-sonnet-4-5","max_tokens":1024,` +
		`"tools":[{"type":"web_search_20250305","name":"web_search","max_uses":8}],` +
		`"messages":[{"role":"user","content":"Perform a web search for the query: first search"}]}`)
	parsed, err := ParseGatewayRequest(NewRequestBodyRef(body), PlatformAnthropic)
	require.NoError(t, err)
	c, _ := newKiroErrorReportingTestContext("/v1/messages", body)

	result, err := svc.forwardKiroMessages(context.Background(), c, account, parsed, time.Now())
	require.Nil(t, result)
	var failoverErr *UpstreamFailoverError
	require.ErrorAs(t, err, &failoverErr)
	require.Equal(t, "k1-nonstream-refused-id", failoverErr.ResponseHeaders.Get("request-id"),
		"the parse-failing current response headers must accompany the converted upstream exception")
	raw, ok := c.Get(OpsUpstreamErrorsKey)
	require.True(t, ok)
	events, ok := raw.([]*OpsUpstreamErrorEvent)
	require.True(t, ok)
	require.NotEmpty(t, events)
	require.Equal(t, "k1-nonstream-refused-id", events[len(events)-1].UpstreamRequestID)
}

func TestKiroWebSearchNonStreamingParseErrorOpsRetainsResponseStatus(t *testing.T) {
	account := newKiroErrorReportingTestAccount()
	endpoint := kiropkg.BuildMcpEndpoint(kiroAPIRegion(account))
	kiroWebSearchDescCache.Store(endpoint, "Search the web.")
	t.Cleanup(func() { kiroWebSearchDescCache.Delete(endpoint) })

	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"jsonrpc":"2.0","id":"search-1","result":{"content":[]}}`))},
		{StatusCode: http.StatusCreated, Header: http.Header{"Request-Id": []string{"k1-nonstream-parse-error-id"}}, Body: io.NopCloser(bytes.NewReader([]byte{0, 0, 0}))},
	}}
	svc := newKiroErrorReportingTestService(upstream)
	body := []byte(`{"model":"claude-sonnet-4-5","max_tokens":1024,` +
		`"tools":[{"type":"web_search_20250305","name":"web_search","max_uses":8}],` +
		`"messages":[{"role":"user","content":"Perform a web search for the query: first search"}]}`)
	parsed, err := ParseGatewayRequest(NewRequestBodyRef(body), PlatformAnthropic)
	require.NoError(t, err)
	c, _ := newKiroErrorReportingTestContext("/v1/messages", body)

	result, err := svc.forwardKiroMessages(context.Background(), c, account, parsed, time.Now())
	require.Nil(t, result)
	require.Error(t, err)
	raw, ok := c.Get(OpsUpstreamErrorsKey)
	require.True(t, ok)
	events, ok := raw.([]*OpsUpstreamErrorEvent)
	require.True(t, ok)
	require.Len(t, events, 1)
	require.Equal(t, http.StatusCreated, events[0].UpstreamStatusCode,
		"non-streaming WebSearch parse errors must retain the actual successful HTTP status")
	require.Equal(t, "k1-nonstream-parse-error-id", events[0].UpstreamRequestID)
}

func TestKiroWebSearchStreamingHTTPFailoversRecordActualStatusAndRequestID(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cases := []struct {
		name         string
		status       int
		responseBody string
		wantMessage  string
	}{
		{
			name:         "payment-required-message",
			status:       http.StatusPaymentRequired,
			responseBody: `{"message":"upstream quota exhausted","debug":"private-body-marker"}`,
			wantMessage:  "upstream quota exhausted",
		},
		{
			name:         "too-many-requests-message",
			status:       http.StatusTooManyRequests,
			responseBody: `{"error":{"message":"ThrottlingException: upstream rate limited"},"debug":"private-body-marker"}`,
			wantMessage:  "ThrottlingException: upstream rate limited",
		},
		{
			name:         "model-access-restricted-message",
			status:       http.StatusForbidden,
			responseBody: `{"error":{"message":"model_access_restricted: Your access to this model is restricted."},"debug":"private-body-marker"}`,
			wantMessage:  "model_access_restricted: Your access to this model is restricted.",
		},
		{
			name:         "content-filtered-message",
			status:       http.StatusBadRequest,
			responseBody: `{"message":"CONTENT_FILTERED: CYBER","debug":"private-body-marker"}`,
			wantMessage:  "CONTENT_FILTERED: CYBER",
		},
		{
			name:         "redacted-message",
			status:       http.StatusForbidden,
			responseBody: `{"error":{"message":"model_access_restricted: https://upstream.invalid/check?access_token=secret-value&client_secret=secret-value"},"debug":"private-body-marker"}`,
			wantMessage:  "model_access_restricted: https://upstream.invalid/check?access_token=***&client_secret=***",
		},
		{
			name:        "empty-http-body",
			status:      http.StatusTooManyRequests,
			wantMessage: "Kiro web search upstream returned status 429",
		},
		{
			name:        "empty-failover-body",
			status:      http.StatusPaymentRequired,
			wantMessage: "Kiro upstream request failed with status 402",
		},
		{
			name:         "unrecognized-body",
			status:       http.StatusTooManyRequests,
			responseBody: `{"debug":"private-body-marker"}`,
			wantMessage:  "Kiro web search upstream returned status 429",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			account := newKiroErrorReportingTestAccount()
			endpoint := kiropkg.BuildMcpEndpoint(kiroAPIRegion(account))
			kiroWebSearchDescCache.Store(endpoint, "Search the web.")
			t.Cleanup(func() { kiroWebSearchDescCache.Delete(endpoint) })

			requestID := "k1-websearch-" + tc.name
			upstream := &kiroWebSearchSequenceUpstream{steps: []kiroWebSearchUpstreamStep{
				{response: &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"jsonrpc":"2.0","id":"search-1","result":{"content":[]}}`))}},
				{response: &http.Response{
					StatusCode: tc.status,
					Header:     http.Header{"Request-Id": []string{requestID}},
					Body:       io.NopCloser(strings.NewReader(tc.responseBody)),
				}},
			}}
			svc := newKiroErrorReportingTestService(nil)
			svc.httpUpstream = upstream
			svc.rateLimitService = &RateLimitService{}
			body := []byte(`{"model":"claude-sonnet-4-5","max_tokens":1024,"stream":true,` +
				`"tools":[{"type":"web_search_20250305","name":"web_search","max_uses":8}],` +
				`"messages":[{"role":"user","content":"Perform a web search for the query: first search"}]}`)
			parsed, err := ParseGatewayRequest(NewRequestBodyRef(body), PlatformAnthropic)
			require.NoError(t, err)
			c, rec := newKiroErrorReportingTestContext("/v1/messages", body)

			_, err = svc.forwardKiroMessages(context.Background(), c, account, parsed, time.Now())
			require.Error(t, err)
			var failoverErr *UpstreamFailoverError
			require.NotErrorAs(t, err, &failoverErr, "the synthetic 200 stream has already started and must not switch accounts")
			require.Equal(t, 2, upstream.requests, "MCP succeeds and one K1 request fails")
			require.Contains(t, rec.Body.String(), "stream_read_error")
			raw, ok := c.Get(OpsUpstreamErrorsKey)
			require.True(t, ok)
			events, ok := raw.([]*OpsUpstreamErrorEvent)
			require.True(t, ok)
			require.Len(t, events, 1)
			require.Equal(t, tc.status, events[0].UpstreamStatusCode)
			require.Equal(t, requestID, events[0].UpstreamRequestID)
			require.Equal(t, "stream_error", events[0].Kind)
			require.Equal(t, tc.wantMessage, events[0].Message,
				"Ops must retain the extracted rejection reason, including for non-failover HTTP errors")
			require.Empty(t, events[0].Detail)
			require.Empty(t, events[0].UpstreamResponseBody)
			encodedEvents, err := json.Marshal(events)
			require.NoError(t, err)
			require.NotContains(t, string(encodedEvents), "private-body-marker", "do not record the complete upstream body")
			require.NotContains(t, string(encodedEvents), "secret-value", "Ops messages must redact sensitive query values")
		})
	}
}

func TestKiroWebSearchStreamingTransportFailureDoesNotReusePreviousRoundRequestID(t *testing.T) {
	gin.SetMode(gin.TestMode)
	account := newKiroErrorReportingTestAccount()
	endpoint := kiropkg.BuildMcpEndpoint(kiroAPIRegion(account))
	kiroWebSearchDescCache.Store(endpoint, "Search the web.")
	t.Cleanup(func() { kiroWebSearchDescCache.Delete(endpoint) })

	firstRound := bytes.NewBuffer(nil)
	firstRound.Write(buildKiroEventStreamFrame(t, "toolUseEvent", map[string]any{
		"toolUseEvent": map[string]any{
			"toolUseId": "srvtoolu_stale_request_id_round_one",
			"name":      "remote_web_search",
			"input":     `{"query":"second search"}`,
			"stop":      true,
		},
	}))
	firstRound.Write(buildKiroEventStreamFrame(t, "contextUsageEvent", map[string]any{
		"contextUsageEvent": map[string]any{"contextUsagePercentage": 1.0},
	}))
	firstRound.Write(buildKiroEventStreamFrame(t, "messageStopEvent", map[string]any{
		"messageStopEvent": map[string]any{"stop_reason": "tool_use"},
	}))
	upstream := &kiroWebSearchSequenceUpstream{steps: []kiroWebSearchUpstreamStep{
		{response: &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"jsonrpc":"2.0","id":"search-1","result":{"content":[]}}`))}},
		{response: &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Request-Id": []string{"k1-successful-first-round-id"}}, Body: io.NopCloser(firstRound)}},
		{response: &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"jsonrpc":"2.0","id":"search-2","result":{"content":[]}}`))}},
		{err: errors.New("synthetic transport failure")},
		{err: errors.New("synthetic transport failure")},
		{err: errors.New("synthetic transport failure")},
	}}
	svc := newKiroErrorReportingTestService(nil)
	svc.httpUpstream = upstream
	body := []byte(`{"model":"claude-sonnet-4-5","max_tokens":1024,"stream":true,` +
		`"tools":[{"type":"web_search_20250305","name":"web_search","max_uses":8}],` +
		`"messages":[{"role":"user","content":"Perform a web search for the query: first search"}]}`)
	parsed, err := ParseGatewayRequest(NewRequestBodyRef(body), PlatformAnthropic)
	require.NoError(t, err)
	c, _ := newKiroErrorReportingTestContext("/v1/messages", body)

	_, err = svc.forwardKiroMessages(context.Background(), c, account, parsed, time.Now())
	require.Error(t, err)
	var failoverErr *UpstreamFailoverError
	require.NotErrorAs(t, err, &failoverErr, "a mid-stream transport failure cannot trigger account failover")
	require.Equal(t, 6, upstream.requests, "first search round, second MCP lookup, and three transport attempts")
	raw, ok := c.Get(OpsUpstreamErrorsKey)
	require.True(t, ok)
	events, ok := raw.([]*OpsUpstreamErrorEvent)
	require.True(t, ok)
	require.Len(t, events, 1)
	require.Zero(t, events[0].UpstreamStatusCode)
	require.Empty(t, events[0].UpstreamRequestID, "an attempt without a response must not reuse the previous round's ID")
	require.Equal(t, "synthetic transport failure", events[0].Message)
}

func countString(items []string, want string) int {
	n := 0
	for _, item := range items {
		if item == want {
			n++
		}
	}
	return n
}
