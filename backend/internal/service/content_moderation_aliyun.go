package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	openapi "github.com/alibabacloud-go/darabonba-openapi/v2/utils"
	"github.com/alibabacloud-go/tea/dara"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

const aliyunGuardrailMaxRunes = 2000
const aliyunGuardrailImageService = "text_img_security_check"
const aliyunGuardrailRiskCategory = "content_risk"

var aliyunGuardrailEndpointPattern = regexp.MustCompile(`^green-cip(?:-vpc)?\.[a-z0-9]+(?:-[a-z0-9]+)+\.aliyuncs\.com$`)
var aliyunGuardrailCredentialPattern = regexp.MustCompile(`^[A-Za-z0-9]{1,128}$`)
var errGuardrailInputUnsupported = errors.New("audit_input_not_supported")
var errGuardrailBadResponse = errors.New("audit_invalid_response")
var errGuardrailTransport = errors.New("audit_connection_failed")

func validateAliyunGuardrailEndpoint(raw string) error {
	endpoint, err := url.Parse(raw)
	if err != nil || endpoint.Scheme != "https" || endpoint.Host != endpoint.Hostname() ||
		!aliyunGuardrailEndpointPattern.MatchString(endpoint.Host) ||
		(endpoint.EscapedPath() != "" && endpoint.EscapedPath() != "/") ||
		endpoint.User != nil || endpoint.RawQuery != "" || endpoint.ForceQuery || endpoint.Fragment != "" {
		return infraerrors.BadRequest("INVALID_CONTENT_MODERATION_BASE_URL", "请填写审核服务的 HTTPS 地域端点")
	}
	return nil
}

func aliyunGuardrailServiceSupported(service string) bool {
	switch service {
	case "query_security_check", "query_security_check_pro", "query_security_check_cb", aliyunGuardrailImageService:
		return true
	default:
		return false
	}
}

func aliyunGuardrailKey(accessID, secret string) (string, error) {
	accessID, secret = strings.TrimSpace(accessID), strings.TrimSpace(secret)
	if accessID == "" && secret == "" {
		return "", nil
	}
	if !aliyunGuardrailCredentialPattern.MatchString(accessID) || !aliyunGuardrailCredentialPattern.MatchString(secret) {
		return "", infraerrors.BadRequest("INVALID_MODERATION_CREDENTIALS", "请同时填写有效的访问密钥 ID 和 Secret")
	}
	return accessID + ":" + secret, nil
}

func aliyunGuardrailImageURL(raw string) bool {
	imageURL, err := url.Parse(raw)
	return err == nil && (imageURL.Scheme == "https" || imageURL.Scheme == "http") &&
		imageURL.Hostname() != "" && imageURL.User == nil
}

func (s *ContentModerationService) callAliyunGuardrail(ctx context.Context, cfg *ContentModerationConfig, apiKey string, input any, httpStatus *int) (*moderationAPIResult, error) {
	if validateAliyunGuardrailEndpoint(cfg.BaseURL) != nil {
		return nil, errGuardrailTransport
	}
	accessID, secret, ok := strings.Cut(apiKey, ":")
	if !ok || !aliyunGuardrailCredentialPattern.MatchString(accessID) || !aliyunGuardrailCredentialPattern.MatchString(secret) {
		return nil, errNoModerationAPIKey
	}
	if !aliyunGuardrailServiceSupported(cfg.Model) {
		return nil, errGuardrailInputUnsupported
	}
	text, imageCount := typeSafeText(input)
	var imageURL string
	if imageCount > 0 {
		parts, ok := input.([]moderationAPIInputPart)
		if !ok || imageCount != 1 || cfg.Model != aliyunGuardrailImageService {
			return nil, errGuardrailInputUnsupported
		}
		for _, part := range parts {
			if part.Type == "image_url" && part.ImageURL != nil {
				imageURL = part.ImageURL.URL
			}
		}
		if !aliyunGuardrailImageURL(imageURL) {
			return nil, errGuardrailInputUnsupported
		}
	}
	if strings.TrimSpace(text) == "" && imageURL == "" {
		return nil, errGuardrailInputUnsupported
	}
	chunks, err := configuredModerationChunks(text, cfg.Protection)
	if err != nil {
		return nil, errGuardrailInputUnsupported
	}
	client, err := s.moderationHTTPClient(ctx, cfg)
	if err != nil {
		return nil, errGuardrailTransport
	}
	signedClient := *client
	signedClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	ctx, cancel := context.WithTimeout(ctx, time.Duration(cfg.TimeoutMS)*time.Millisecond)
	defer cancel()

	result := &moderationAPIResult{
		EngineMeta: &ContentModerationEngineMeta{Engine: cfg.Engine, Model: cfg.Model},
	}
	endpoint := strings.TrimRight(cfg.BaseURL, "/") + "/"
	result.EngineMeta.TotalChunks = len(chunks)
	for index, chunk := range chunks {
		params := struct {
			Content   string   `json:"content,omitempty"`
			ImageURLs []string `json:"imageUrls,omitempty"`
		}{Content: chunk}
		if imageURL != "" && index == 0 {
			params.ImageURLs = []string{imageURL}
		}
		raw, _ := json.Marshal(params)
		form := url.Values{"Service": {cfg.Model}, "ServiceParameters": {string(raw)}}
		suggestion, err := requestAliyunGuardrail(ctx, &signedClient, endpoint, accessID, secret, form.Encode(), httpStatus)
		if err != nil {
			if result.Flagged {
				result.requireBlock = true
				if httpStatus != nil {
					*httpStatus = http.StatusOK
				}
				return result, nil
			}
			return nil, err
		}
		result.EngineMeta.InspectedChunks = index + 1
		switch suggestion {
		case "watch":
			result.reviewSuggested = true
			result.EngineMeta.ReviewSuggested = true
		case "block", "mask":
			result.Flagged = true
			result.HighestCategory, result.HighestScore = aliyunGuardrailRiskCategory, 1
			result.CategoryScores = map[string]float64{aliyunGuardrailRiskCategory: 1}
			result.requireBlock = result.requireBlock || suggestion == "mask"
			if result.requireBlock {
				return result, nil
			}
		}
	}
	return result, nil
}

func configuredModerationChunks(text string, protection ContentModerationProtectionConfig) ([]string, error) {
	if !protection.ChunkEnabled {
		return []string{text}, nil
	}
	if protection.ChunkRunes <= 0 {
		protection.ChunkRunes = aliyunGuardrailMaxRunes
	}
	return moderationChunks(text, protection.ChunkRunes)
}

func requestAliyunGuardrail(ctx context.Context, client *http.Client, endpoint, accessID, secret, body string, httpStatus *int) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(body))
	if err != nil {
		return "", errGuardrailTransport
	}
	digest := sha256.Sum256([]byte(body))
	payloadHash := hex.EncodeToString(digest[:])
	headers := map[string]*string{
		"host":                  dara.String(req.URL.Host),
		"content-type":          dara.String("application/x-www-form-urlencoded"),
		"x-acs-action":          dara.String("MultiModalGuard"),
		"x-acs-version":         dara.String("2022-03-02"),
		"x-acs-date":            openapi.GetTimestamp(),
		"x-acs-signature-nonce": openapi.GetNonce(),
		"x-acs-content-sha256":  dara.String(payloadHash),
	}
	signingRequest := &dara.Request{Method: dara.String(req.Method), Pathname: dara.String(req.URL.EscapedPath()), Headers: headers}
	for name, value := range headers {
		if name != "host" {
			req.Header.Set(name, dara.StringValue(value))
		}
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", dara.StringValue(openapi.GetAuthorization(
		signingRequest, dara.String("ACS3-HMAC-SHA256"), dara.String(payloadHash), dara.String(accessID), dara.String(secret),
	)))
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", errGuardrailTransport
	}
	defer func() { _ = resp.Body.Close() }()
	if httpStatus != nil {
		*httpStatus = resp.StatusCode
	}
	if resp.StatusCode != http.StatusOK {
		bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return "", aliyunGuardrailStatusErrorWithDetail(resp.StatusCode, resp.Header.Get("Retry-After"), string(bodyBytes))
	}
	var envelope struct {
		Code    int
		Message string
		Data    struct{ Suggestion string }
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&envelope); err != nil || envelope.Code == 0 {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", errGuardrailBadResponse
	}
	if envelope.Code != http.StatusOK {
		failure := aliyunGuardrailStatusErrorWithDetail(envelope.Code, resp.Header.Get("Retry-After"), envelope.Message)
		if httpStatus != nil {
			*httpStatus = failure.Status
		}
		return "", failure
	}
	switch envelope.Data.Suggestion {
	case "pass", "watch", "block", "mask":
		return envelope.Data.Suggestion, nil
	default:
		return "", errGuardrailBadResponse
	}
}

func aliyunGuardrailStatusError(status int, retryAfter string) *moderationProviderError {
	return aliyunGuardrailStatusErrorWithDetail(status, retryAfter, "")
}

func aliyunGuardrailStatusErrorWithDetail(status int, retryAfter, detail string) *moderationProviderError {
	detail = trimRunes(strings.TrimSpace(detail), 512)
	// Green returns user flow control as HTTP 400 with Code=Throttling.User.
	// Treat it as a rate limit so routing pauses this provider and strict
	// protection does not immediately create another burst of rejected calls.
	if strings.Contains(detail, "Throttling.User") || strings.Contains(detail, "Throttling") {
		status = http.StatusTooManyRequests
	}
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusBadRequest, http.StatusTooManyRequests, 529, http.StatusRequestEntityTooLarge:
		return &moderationProviderError{Status: status, RetryAfter: moderationRetryAfter(retryAfter, time.Now()), Detail: detail}
	default:
		return &moderationProviderError{Status: http.StatusServiceUnavailable, Detail: detail}
	}
}
