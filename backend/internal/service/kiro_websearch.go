package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"unicode/utf8"

	kiropkg "github.com/Wei-Shaw/sub2api/internal/pkg/kiro"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

const kiroMaxWebSearchIterations = 5

var (
	errKiroWebSearchFallback = errors.New("kiro web search fallback")
	kiroWebSearchDescCache   sync.Map
)

type kiroWebSearchExecution struct {
	ResponseBody    []byte
	Usage           ClaudeUsage
	RequestID       string
	UpstreamHeaders http.Header
}

type kiroWebSearchHTTPError struct {
	Response *http.Response
}

type kiroWebSearchResponseError struct {
	Err             error
	StatusCode      int
	ResponseHeaders http.Header
	Message         string
	Kind            string
}

// Written by the pipe producer and read after the pipe closes with an error;
// closing the pipe provides the handoff synchronization.
type kiroWebSearchStreamAttribution struct {
	StatusCode int
	Kind       string
	Message    string
}

func (e *kiroWebSearchResponseError) Error() string {
	if e == nil || e.Err == nil {
		return "kiro web search response error"
	}
	return e.Err.Error()
}

func (e *kiroWebSearchResponseError) Unwrap() error {
	if e == nil || e.Err == nil {
		return nil
	}
	return e.Err
}

func appendKiroWebSearchStreamError(c *gin.Context, account *Account, responseErr *kiroWebSearchResponseError) {
	if responseErr == nil {
		return
	}
	kind := strings.TrimSpace(responseErr.Kind)
	if kind == "" {
		kind = "stream_error"
	}
	message := strings.TrimSpace(responseErr.Message)
	if message == "" {
		message = responseErr.Error()
	}
	if responseErr.StatusCode == http.StatusOK && responseErr.Kind == "response_parse_error" {
		message = "Kiro web search response parse failed: " + message
	}
	appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
		Platform:           account.Platform,
		AccountID:          account.ID,
		AccountName:        account.Name,
		UpstreamStatusCode: responseErr.StatusCode,
		UpstreamRequestID:  UpstreamRequestIDFromHeaders(account, responseErr.ResponseHeaders),
		Kind:               kind,
		Message:            sanitizeUpstreamErrorMessage(message),
	})
}

func replaceKiroUpstreamHeaders(dst, src http.Header) {
	if dst == nil {
		return
	}
	for key := range dst {
		delete(dst, key)
	}
	for key, values := range src {
		dst[key] = append([]string(nil), values...)
	}
}

type kiroStreamChunkCollector struct {
	chunks [][]byte
}

func (e *kiroWebSearchHTTPError) Error() string {
	if e == nil || e.Response == nil {
		return "kiro web search http error"
	}
	return fmt.Sprintf("kiro web search http error: %d", e.Response.StatusCode)
}

func (w *kiroStreamChunkCollector) Write(p []byte) (int, error) {
	if len(p) > 0 {
		w.chunks = append(w.chunks, append([]byte(nil), p...))
	}
	return len(p), nil
}

func bufferKiroAnthropicStream(ctx context.Context, body io.Reader, responseModel string, inputTokens int, requestCtx kiropkg.KiroRequestContext) ([][]byte, *kiropkg.StreamResult, error) {
	collector := &kiroStreamChunkCollector{}
	result, err := kiropkg.StreamEventStreamAsAnthropicWithContext(ctx, body, collector, responseModel, inputTokens, requestCtx)
	if err != nil {
		return nil, nil, err
	}
	return collector.chunks, result, nil
}

func writeSSEChunks(w io.Writer, chunks [][]byte) error {
	for _, chunk := range chunks {
		if len(chunk) == 0 {
			continue
		}
		if _, err := w.Write(chunk); err != nil {
			return err
		}
	}
	return nil
}

func writeAnthropicMessageStart(w io.Writer, msgID, model string, inputTokens int, cacheUsage *cacheEmulationUsage) error {
	if strings.TrimSpace(msgID) == "" {
		msgID = "msg_" + kiropkg.GenerateToolUseID()
	}
	if strings.TrimSpace(model) == "" {
		model = "kiro"
	}
	usage := map[string]any{
		"input_tokens":  inputTokens,
		"output_tokens": 0,
	}
	if cacheUsage != nil {
		usage["input_tokens"] = cacheUsage.InputTokens
		usage["cache_creation_input_tokens"] = cacheUsage.CacheCreationInputTokens
		usage["cache_read_input_tokens"] = cacheUsage.CacheReadInputTokens
	}
	payload, err := json.Marshal(map[string]any{
		"type": "message_start",
		"message": map[string]any{
			"id":            msgID,
			"type":          "message",
			"role":          "assistant",
			"model":         model,
			"content":       []any{},
			"stop_reason":   nil,
			"stop_sequence": nil,
			"usage":         usage,
		},
	})
	if err != nil {
		return err
	}
	_, err = io.WriteString(w, "event: message_start\ndata: "+string(payload)+"\n\n")
	return err
}

func (s *GatewayService) streamKiroWebSearchAsAnthropic(
	ctx context.Context, account *Account, anthropicBody []byte, mappedModel, requestModel, token string, inputTokens int, headers, upstreamHeaders http.Header, attribution *kiroWebSearchStreamAttribution, w io.Writer, plan *cacheEmulationPlan,
) error {
	query := kiropkg.ExtractSearchQuery(anthropicBody)
	if strings.TrimSpace(query) == "" {
		return errKiroWebSearchFallback
	}

	currentBody, err := kiropkg.ReplaceWebSearchToolDescription(anthropicBody)
	if err != nil {
		currentBody = anthropicBody
	}
	currentToolUseID := "srvtoolu_" + kiropkg.GenerateToolUseID()
	nextContentBlockIndex := 0
	if plan.directUsageScale() {
		inputTokens = 0
	}

	if err := writeAnthropicMessageStart(w, "", requestModel, inputTokens, plan.result()); err != nil {
		return err
	}
	// 每轮解析都带上与 message_start 相同的缓存模拟用量：最后一轮的 message_delta 会
	// 覆盖 input_tokens，缓存字段若缺失，网关会沿用 message_start 的缓存数，导致重复计费。
	streamCtx := kiropkg.KiroRequestContext{
		TrustUpstreamUsage:  plan.directUsageScale(),
		UpstreamModelID:     resolveKiroUpstreamModel(mappedModel),
		CacheEmulationUsage: plan.result().toKiroUsage(),
		TokenizerAlgorithm:  s.kiroMeteringAlgorithm(ctx),
	}

	for iteration := 0; iteration < kiroMaxWebSearchIterations; iteration++ {
		s.prefetchKiroWebSearchDescription(ctx, account, token)

		results, nextToken, mcpErr := s.callKiroWebSearchMCP(ctx, account, token, query)
		if strings.TrimSpace(nextToken) != "" {
			token = nextToken
		}
		if mcpErr != nil {
			results = kiropkg.NewWebSearchErrorResults(kiropkg.WebSearchErrorUnavailable)
			logKiroWebSearchFailure(account, query, mcpErr)
		}

		if err := writeSSEChunks(w, kiropkg.GenerateSearchIndicatorEvents(query, currentToolUseID, results, nextContentBlockIndex)); err != nil {
			return err
		}
		nextContentBlockIndex += 2

		currentBody, err = kiropkg.InjectToolResultsClaude(currentBody, currentToolUseID, query, results)
		if err != nil {
			return errKiroWebSearchFallback
		}

		// Every K1 call belongs to its own search round. Clear the previous
		// response's headers before starting a new attempt so a transport error
		// cannot be attributed to the preceding successful round.
		replaceKiroUpstreamHeaders(upstreamHeaders, nil)
		attribution.StatusCode = 0
		attribution.Kind = ""
		attribution.Message = ""
		resp, _, err := s.executeKiroUpstream(ctx, account, currentBody, mappedModel, requestModel, token, headers)
		if err != nil {
			attribution.Kind = "stream_error"
			attribution.Message = sanitizeUpstreamErrorMessage(err.Error())
			var failoverErr *UpstreamFailoverError
			if errors.As(err, &failoverErr) {
				attribution.StatusCode = failoverErr.StatusCode
				replaceKiroUpstreamHeaders(upstreamHeaders, failoverErr.ResponseHeaders)
				attribution.Message = strings.TrimSpace(extractUpstreamErrorMessage(failoverErr.ResponseBody))
				if attribution.Message == "" {
					attribution.Message = fmt.Sprintf("Kiro upstream request failed with status %d", failoverErr.StatusCode)
				}
				attribution.Message = sanitizeUpstreamErrorMessage(attribution.Message)
			}
			return err
		}
		replaceKiroUpstreamHeaders(upstreamHeaders, resp.Header)
		attribution.StatusCode = resp.StatusCode
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			responseBody, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
			_ = resp.Body.Close()
			attribution.Kind = "stream_error"
			attribution.Message = sanitizeUpstreamErrorMessage(strings.TrimSpace(extractUpstreamErrorMessage(responseBody)))
			if attribution.Message == "" {
				attribution.Message = fmt.Sprintf("Kiro web search upstream returned status %d", resp.StatusCode)
			}
			return &kiroWebSearchResponseError{
				Err:             fmt.Errorf("kiro web search upstream returned status %d", resp.StatusCode),
				StatusCode:      resp.StatusCode,
				ResponseHeaders: resp.Header.Clone(),
				Message:         attribution.Message,
				Kind:            "stream_error",
			}
		}
		chunks, _, streamErr := func() ([][]byte, *kiropkg.StreamResult, error) {
			defer func() { _ = resp.Body.Close() }()
			return bufferKiroAnthropicStream(ctx, resp.Body, requestModel, inputTokens, streamCtx)
		}()
		if streamErr != nil {
			var upstreamExc *kiropkg.KiroUpstreamException
			if errors.As(streamErr, &upstreamExc) {
				attribution.Kind = "stream_error"
				attribution.Message = upstreamExc.Error()
				logKiroUpstreamException(ctx, account, mappedModel, requestModel, upstreamExc, true)
				// This adapter already emitted a synthetic Anthropic message start.
				// Preserve the Kiro exception in-band so the common stream handler can
				// attach its partial usage to these raw upstream headers.
				_, writeErr := io.WriteString(w, kiroUpstreamExceptionSSE(upstreamExc))
				return writeErr
			}
			attribution.Kind = "response_parse_error"
			attribution.Message = streamErr.Error()
			return &kiroWebSearchResponseError{
				Err:             streamErr,
				StatusCode:      resp.StatusCode,
				ResponseHeaders: upstreamHeaders.Clone(),
				Kind:            "response_parse_error",
			}
		}

		analysis := kiropkg.AnalyzeBufferedStream(chunks)
		if analysis.HasWebSearchToolUse && strings.TrimSpace(analysis.WebSearchQuery) != "" && iteration+1 < kiroMaxWebSearchIterations {
			filtered := kiropkg.FilterChunksForClient(chunks, analysis.WebSearchToolUseIndex, nextContentBlockIndex)
			if err := writeSSEChunks(w, filtered); err != nil {
				return err
			}
			if maxIndex := kiropkg.MaxContentBlockIndex(filtered); maxIndex >= nextContentBlockIndex {
				nextContentBlockIndex = maxIndex + 1
			}
			query = analysis.WebSearchQuery
			if strings.TrimSpace(analysis.WebSearchToolUseID) == "" {
				currentToolUseID = "srvtoolu_" + kiropkg.GenerateToolUseID()
			} else {
				currentToolUseID = analysis.WebSearchToolUseID
			}
			continue
		}

		for _, chunk := range chunks {
			adjusted, shouldForward := kiropkg.AdjustSSEChunk(chunk, nextContentBlockIndex)
			if !shouldForward {
				continue
			}
			if _, err := w.Write(adjusted); err != nil {
				return err
			}
		}
		// Persist the cache prefix only after the final search iteration has
		// produced a complete successful response. Intermediate 2xx responses
		// are not client-visible completions and must not make a later request
		// report a cache read when the synthesized stream ultimately fails.
		plan.commit()
		return nil
	}

	return fmt.Errorf("kiro web search exceeded max iterations")
}

func (s *GatewayService) executeKiroWebSearch(ctx context.Context, account *Account, group *Group, anthropicBody []byte, mappedModel, requestModel, token string, headers http.Header) (*kiroWebSearchExecution, error) {
	query := kiropkg.ExtractSearchQuery(anthropicBody)
	if strings.TrimSpace(query) == "" {
		return nil, errKiroWebSearchFallback
	}

	currentBody, err := kiropkg.ReplaceWebSearchToolDescription(anthropicBody)
	if err != nil {
		currentBody = anthropicBody
	}

	// Cache planning follows k1; billing keeps the metering estimate.
	inputTokens := 0
	if !kiroTrustUpstreamUsage(group) {
		inputTokens = estimateKiroInputTokens(ctx, s.kiroMeteringAlgorithm(ctx), anthropicBody)
	}
	currentToolUseID := "srvtoolu_" + kiropkg.GenerateToolUseID()
	searches := make([]kiropkg.SearchIndicator, 0, 2)
	requestID := ""
	var upstreamHeaders http.Header
	var cacheUsage *cacheEmulationUsage
	cacheUsageResolved := false

	for iteration := 0; iteration < kiroMaxWebSearchIterations; iteration++ {
		s.prefetchKiroWebSearchDescription(ctx, account, token)

		results, nextToken, mcpErr := s.callKiroWebSearchMCP(ctx, account, token, query)
		if strings.TrimSpace(nextToken) != "" {
			token = nextToken
		}
		if mcpErr != nil {
			results = kiropkg.NewWebSearchErrorResults(kiropkg.WebSearchErrorUnavailable)
			logKiroWebSearchFailure(account, query, mcpErr)
		}
		searches = append(searches, kiropkg.SearchIndicator{
			ToolUseID: currentToolUseID,
			Query:     query,
			Results:   results,
		})

		currentBody, err = kiropkg.InjectToolResultsClaude(currentBody, currentToolUseID, query, results)
		if err != nil {
			return nil, errKiroWebSearchFallback
		}

		resp, _, err := s.executeKiroUpstream(ctx, account, currentBody, mappedModel, requestModel, token, headers)
		if err != nil {
			return nil, err
		}
		upstreamHeaders = resp.Header.Clone()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, &kiroWebSearchHTTPError{Response: resp}
		}

		parseResult, parseErr := func() (*kiropkg.ParseResult, error) {
			defer func() { _ = resp.Body.Close() }()
			if !cacheUsageResolved {
				if !kiroTrustUpstreamUsage(group) {
					cacheUsage = s.buildCacheEmulationUsage(ctx, account, group, anthropicBody, mappedModel, estimateKiroInputTokensK1(anthropicBody))
				}
				cacheUsageResolved = true
			}
			return kiropkg.ParseNonStreamingEventStreamWithContext(resp.Body, requestModel, kiropkg.KiroRequestContext{
				TrustUpstreamUsage:   kiroTrustUpstreamUsage(group),
				CacheEmulationUsage:  cacheUsage.toKiroUsage(),
				EstimatedInputTokens: inputTokens,
				TokenizerAlgorithm:   s.kiroMeteringAlgorithm(ctx),
				UpstreamModelID:      resolveKiroUpstreamModel(mappedModel),
			})
		}()
		if parseErr != nil {
			return nil, &kiroWebSearchResponseError{
				Err:             parseErr,
				StatusCode:      resp.StatusCode,
				ResponseHeaders: upstreamHeaders.Clone(),
			}
		}
		if requestID == "" {
			requestID = buildKiroRequestID(resp)
		}
		// Web search may issue multiple model calls; the returned usage is from
		// the final successful response, so correlate it with that response's
		// headers. Keep RequestID's existing first-response behavior unchanged.

		nextToolUseID, nextQuery, hasNext := kiropkg.ExtractWebSearchToolUseFromResponse(parseResult.ResponseBody)
		if !hasNext || strings.TrimSpace(nextQuery) == "" || iteration+1 >= kiroMaxWebSearchIterations {
			finalBody, injectErr := kiropkg.InjectSearchIndicatorsInResponse(parseResult.ResponseBody, searches)
			if injectErr == nil {
				parseResult.ResponseBody = finalBody
			}
			return &kiroWebSearchExecution{
				ResponseBody:    parseResult.ResponseBody,
				Usage:           kiroUsageToClaude(parseResult.Usage, inputTokens),
				RequestID:       requestID,
				UpstreamHeaders: upstreamHeaders,
			}, nil
		}

		query = nextQuery
		if strings.TrimSpace(nextToolUseID) == "" {
			nextToolUseID = "srvtoolu_" + kiropkg.GenerateToolUseID()
		}
		currentToolUseID = nextToolUseID
	}

	return nil, fmt.Errorf("kiro web search exceeded max iterations")
}

func (s *GatewayService) prefetchKiroWebSearchDescription(ctx context.Context, account *Account, token string) {
	endpoint := kiropkg.BuildMcpEndpoint(kiroAPIRegion(account))
	if cached, ok := kiroWebSearchDescCache.Load(endpoint); ok {
		if desc, ok := cached.(string); ok && strings.TrimSpace(desc) != "" {
			kiropkg.SetCachedWebSearchDescription(desc)
		}
		return
	}

	reqBody, _ := json.Marshal(kiropkg.MCPRequest{
		ID:      "tools_list",
		JSONRPC: "2.0",
		Method:  "tools/list",
	})
	resp, _, err := s.doKiroMCPJSONRequest(ctx, account, endpoint, reqBody, token)
	if err != nil || resp == nil {
		return
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return
	}
	var result kiropkg.MCPResponse
	if err := json.Unmarshal(body, &result); err != nil || result.Result == nil {
		return
	}
	for _, tool := range result.Result.Tools {
		if strings.EqualFold(tool.Name, "web_search") && strings.TrimSpace(tool.Description) != "" {
			kiroWebSearchDescCache.Store(endpoint, tool.Description)
			kiropkg.SetCachedWebSearchDescription(tool.Description)
			return
		}
	}
}

func (s *GatewayService) callKiroWebSearchMCP(ctx context.Context, account *Account, token, query string) (*kiropkg.WebSearchResults, string, error) {
	reqBody, err := json.Marshal(buildKiroWebSearchMCPRequest(query))
	if err != nil {
		return nil, token, err
	}

	endpoint := kiropkg.BuildMcpEndpoint(kiroAPIRegion(account))
	resp, nextToken, err := s.doKiroMCPJSONRequest(ctx, account, endpoint, reqBody, token)
	if err != nil {
		return nil, nextToken, err
	}
	if resp == nil {
		return nil, nextToken, fmt.Errorf("kiro web search returned nil response")
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, nextToken, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, nextToken, fmt.Errorf("kiro mcp status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var parsed kiropkg.MCPResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, nextToken, err
	}
	if parsed.Error != nil {
		msg := "unknown error"
		if parsed.Error.Message != nil && strings.TrimSpace(*parsed.Error.Message) != "" {
			msg = strings.TrimSpace(*parsed.Error.Message)
		}
		code := 0
		if parsed.Error.Code != nil {
			code = *parsed.Error.Code
		}
		return nil, nextToken, fmt.Errorf("kiro mcp error %d: %s", code, msg)
	}

	return kiropkg.ParseSearchResults(&parsed), nextToken, nil
}

func buildKiroWebSearchMCPRequest(query string) kiropkg.MCPRequest {
	return kiropkg.MCPRequest{
		ID:      fmt.Sprintf("web_search_%s", kiropkg.GenerateToolUseID()),
		JSONRPC: "2.0",
		Method:  "tools/call",
		Params: map[string]any{
			"name": "web_search",
			"arguments": map[string]any{
				"query": query,
				"_meta": map[string]any{
					"_isValid":        true,
					"_activePath":     []string{"query"},
					"_completedPaths": [][]string{{"query"}},
				},
			},
		},
	}
}

func (s *GatewayService) doKiroMCPJSONRequest(ctx context.Context, account *Account, endpoint string, payload []byte, token string) (*http.Response, string, error) {
	currentToken := token
	accountKey := buildKiroAccountKey(account)
	proxyURL := kiroProxyURL(account)
	tlsProfile := s.tlsFPProfileService.ResolveTLSProfile(account)

	for attempt := 0; attempt < 3; attempt++ {
		if err := s.checkKiroCooldown(ctx, accountKey); err != nil {
			if failoverErr := asKiroCooldownFailoverError(err); failoverErr != nil {
				return nil, currentToken, failoverErr
			}
			return nil, currentToken, err
		}

		req, err := newKiroJSONRequest(ctx, endpoint, payload, currentToken, accountKey, buildKiroMachineID(account), "", account)
		if err != nil {
			return nil, currentToken, err
		}

		resp, err := s.httpUpstream.DoWithTLS(req, proxyURL, account.ID, account.Concurrency, tlsProfile)
		if err != nil {
			return nil, currentToken, err
		}

		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusLocked {
			respBody, readErr := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if readErr != nil {
				return nil, currentToken, readErr
			}
			if isKiroAccountBlockedResponse(resp.StatusCode, respBody) {
				if _, err := s.markKiroSuspended(ctx, accountKey); err != nil {
					return nil, currentToken, err
				}
				resp.Body = io.NopCloser(strings.NewReader(string(respBody)))
				return resp, currentToken, nil
			}
			if resp.StatusCode == http.StatusForbidden && !isKiroTokenErrorBody(respBody) {
				resp.Body = io.NopCloser(strings.NewReader(string(respBody)))
				return resp, currentToken, nil
			}
			if s.kiroTokenProvider == nil {
				resp.Body = io.NopCloser(strings.NewReader(string(respBody)))
				return resp, currentToken, nil
			}
			refreshedToken, refreshErr := s.kiroTokenProvider.ForceRefreshAccessToken(ctx, account)
			if refreshErr != nil {
				resp.Body = io.NopCloser(strings.NewReader(string(respBody)))
				return resp, currentToken, nil
			}
			currentToken = refreshedToken
			accountKey = buildKiroAccountKey(account)
			if sleepErr := sleepKiroRetry(ctx, attempt); sleepErr != nil {
				return nil, currentToken, sleepErr
			}
			continue
		}

		if resp.StatusCode == http.StatusTooManyRequests {
			if _, err := s.markKiro429WithRetryAfter(ctx, account.ID, accountKey, resp.Header); err != nil {
				_ = resp.Body.Close()
				return nil, currentToken, err
			}
		}
		if resp.StatusCode == http.StatusRequestTimeout || resp.StatusCode >= 500 {
			if attempt < 2 {
				_ = resp.Body.Close()
				if sleepErr := sleepKiroRetry(ctx, attempt); sleepErr != nil {
					return nil, currentToken, sleepErr
				}
				continue
			}
		}
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			if err := s.markKiroSuccess(ctx, account.ID, accountKey); err != nil {
				_ = resp.Body.Close()
				return nil, currentToken, err
			}
		}

		return resp, currentToken, nil
	}

	return nil, currentToken, fmt.Errorf("kiro mcp request retries exhausted")
}

// logKiroWebSearchFailure 记录搜索执行失败。失败会以 web_search_tool_result_error
// 告知模型，不再静默降级成"无结果"，这里补上服务端可观测性。
func logKiroWebSearchFailure(account *Account, query string, err error) {
	fields := []zap.Field{
		zap.Int("query_runes", utf8.RuneCountInString(query)),
		zap.String("error", sanitizeUpstreamErrorMessage(err.Error())),
	}
	if account != nil {
		fields = append(fields, zap.Int64("account_id", account.ID))
	}
	logger.L().Warn("kiro.web_search_failed", fields...)
}
