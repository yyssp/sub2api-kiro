package service

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"strings"

	kiropkg "github.com/Wei-Shaw/sub2api/internal/pkg/kiro"
	"github.com/google/uuid"
)

// Kiro 默认 profileArn 常量（与 kiro.rs-admin 保持一致）。
// BuilderID 占位符：纯 BuilderID 账号没有真实 profile，上游 IDE 发送此占位符。
// Social 共享 ARN：Social 登录账号使用此共享 ARN。
const (
	kiroBuilderIDProfileARN = "arn:aws:codewhisperer:us-east-1:638616132270:profile/AAAACCCCXXXX"
	kiroSocialProfileARN    = "arn:aws:codewhisperer:us-east-1:699475941385:profile/EHGA3GRVQMUK"
)

// kiroIsPlaceholderProfileARN 判断给定 ARN 是否为 BuilderID 占位符（非真实可用的 profile）。
func kiroIsPlaceholderProfileARN(arn string) bool {
	return arn == kiroBuilderIDProfileARN
}

// kiroIsSocialLogin 判断账号是否为 Social 登录方式。
func kiroIsSocialLogin(account *Account) bool {
	if account == nil {
		return false
	}
	authMethod := strings.ToLower(strings.TrimSpace(account.GetCredential("auth_method")))
	return authMethod == "social"
}

// kiroDefaultProfileARN 返回凭据缺少显式 profileArn 时应使用的默认 ARN：
// Social 登录 → kiroSocialProfileARN，其余（BuilderID 等）→ kiroBuilderIDProfileARN。
func kiroDefaultProfileARN(account *Account) string {
	if kiroIsSocialLogin(account) {
		return kiroSocialProfileARN
	}
	return kiroBuilderIDProfileARN
}

// kiroAccountLacksEnterpriseProfile 判断账号是否不存在企业 profile。
//
// Builder ID（个人）与企业自建 IAM Identity Center 的 auth_method 都是 "idc"，
// 通过标准 start_url 区分，不依赖来源或登录方式元数据。
//
// 无企业 profile 的账号调用 ListAvailableProfiles 必然返回
// 403 AccessDeniedException: "AWS Builder ID is not supported for this operation."，
// 直接回填默认 ARN 即可，无需发起注定失败的请求。
//
// 仅当存在企业认证证据（auth_method=external_idp，或 idc 的 start_url
// 指向自建 IAM Identity Center）时才返回 false 去查询。
func kiroAccountLacksEnterpriseProfile(account *Account) bool {
	if account == nil {
		return false
	}
	authMethod := strings.ToLower(strings.TrimSpace(account.GetCredential("auth_method")))
	startURL := strings.TrimRight(strings.TrimSpace(account.GetCredential("start_url")), "/")
	switch authMethod {
	case "external_idp":
		return false
	case "social", "api_key", "apikey":
		return true
	case "idc":
		return startURL == "" || strings.EqualFold(startURL, strings.TrimRight(kiropkg.BuilderIDStartURL, "/"))
	}

	// Unknown or incomplete credentials must not trigger a profile endpoint
	// request that is known to fail. New account writes always persist
	// auth_method, so no metadata fallback is needed.
	return true
}

func buildKiroAccountKey(account *Account) string {
	if account == nil {
		return ""
	}
	return kiropkg.BuildAccountKey(
		account.GetCredential("client_id"),
		account.GetCredential("client_id_hash"),
		account.GetCredential("refresh_token"),
		account.GetCredential("profile_arn"),
		account.ID,
	)
}

func buildKiroMachineID(account *Account) string {
	if account == nil {
		return kiropkg.BuildMachineID("", "", "account:nil")
	}
	for _, key := range []string{"machine_id", "machineId"} {
		if machineID, ok := kiropkg.NormalizeMachineID(account.GetCredential(key)); ok {
			return machineID
		}
	}
	fallbackKey := buildKiroMachineIDFallbackKey(account)
	if account.Type == AccountTypeAPIKey {
		return kiropkg.BuildMachineID("", firstKiroCredential(account, "kiro_api_key", "kiroApiKey", "api_key"), fallbackKey)
	}
	return kiropkg.BuildMachineID(account.GetCredential("refresh_token"), "", fallbackKey)
}

func firstKiroCredential(account *Account, keys ...string) string {
	if account == nil {
		return ""
	}
	for _, key := range keys {
		if value := strings.TrimSpace(account.GetCredential(key)); value != "" {
			return value
		}
	}
	return ""
}

// ensureKiroMachineIDCredential 在凭证里固化当前生效的 machine_id。
//
// machine_id 未落库时由 refresh_token 派生；refresh 若轮换了 refresh_token，
// 设备指纹会随之漂移——同一账号像是换了一台设备，正是上游风控要找的模式。
// 必须在写入新凭证**之前**用旧凭证计算，保证固化的就是此前一直在用的指纹。
// 幂等：已有合法值时原样返回。
func ensureKiroMachineIDCredential(account *Account, creds map[string]any) map[string]any {
	if creds == nil {
		creds = make(map[string]any, 1)
	}
	for _, key := range []string{"machine_id", "machineId"} {
		if value, ok := creds[key].(string); ok {
			if _, valid := kiropkg.NormalizeMachineID(value); valid {
				return creds
			}
		}
	}
	creds["machine_id"] = buildKiroMachineID(account)
	return creds
}

// prepareKiroMachineIDForCreate 在建号时固化 Kiro 设备指纹。非 Kiro 平台原样返回。
func prepareKiroMachineIDForCreate(platform, accountType string, credentials map[string]any) map[string]any {
	if platform != PlatformKiro {
		return credentials
	}
	draft := &Account{Platform: platform, Type: accountType, Credentials: credentials}
	return ensureKiroMachineIDCredential(draft, credentials)
}

func buildKiroMachineIDFallbackKey(account *Account) string {
	if account == nil {
		return "account:nil"
	}
	if account.ID > 0 {
		return fmt.Sprintf("account:%d", account.ID)
	}
	for _, key := range []string{"client_id", "profile_arn"} {
		if value := strings.TrimSpace(account.GetCredential(key)); value != "" {
			return key + ":" + value
		}
	}
	if name := strings.TrimSpace(account.Name); name != "" {
		return "name:" + name
	}
	return "account:unknown"
}

func buildKiroRequestID(resp *http.Response) string {
	if resp == nil {
		return ""
	}
	// K1 v0.0.324 emits these Anthropic response headers from the same
	// request ID used by usage_records.id. Prefer them when present, while
	// retaining the legacy transport IDs for direct AWS Kiro responses.
	if requestID := strings.TrimSpace(resp.Header.Get("request-id")); requestID != "" {
		return requestID
	}
	if requestID := strings.TrimSpace(resp.Header.Get("anthropic-request-id")); requestID != "" {
		return requestID
	}
	if requestID := strings.TrimSpace(resp.Header.Get("x-request-id")); requestID != "" {
		return requestID
	}
	if requestID := strings.TrimSpace(resp.Header.Get("x-amzn-requestid")); requestID != "" {
		return requestID
	}
	return strings.TrimSpace(resp.Header.Get("x-amz-request-id"))
}

func copyKiroRequestIDHeaders(dst, src http.Header) {
	if dst == nil || src == nil {
		return
	}
	for _, name := range []string{"request-id", "anthropic-request-id", "x-request-id", "x-amzn-requestid", "x-amz-request-id"} {
		if value := strings.TrimSpace(src.Get(name)); value != "" {
			dst.Set(name, value)
		}
	}
}

// isKiroSuspendedBody 识别账号被封禁/锁定的响应体（临时封禁、永久封禁、锁号）。
//
// 上游的措辞不止大写枚举 SUSPENDED：还有 AccountSuspendedException、
// "user is suspended"、"account locked" 等，漏判会让被封账号按普通 403
// 反复参与调度。参考 2ue_kiro.rs provider.rs detect_risk_control_error。
func isKiroSuspendedBody(respBody []byte) bool {
	body := string(respBody)
	if strings.Contains(body, "SUSPENDED") || strings.Contains(body, "AccountSuspendedException") {
		return true
	}
	lower := strings.ToLower(body)
	for _, phrase := range kiroSuspendedPhrases {
		if strings.Contains(lower, phrase) {
			return true
		}
	}
	return false
}

var kiroSuspendedPhrases = [...]string{
	"temporarily suspended",
	"permanently suspended",
	"account suspended",
	"user is suspended",
	"user id is suspended",
	"account locked",
	"user locked",
	"locked account",
	"locked your account",
}

// isKiroAccountBlockedResponse 判断响应是否表示账号被封禁或锁定。
// 423 Locked 无论响应体如何都视为锁号。
func isKiroAccountBlockedResponse(statusCode int, respBody []byte) bool {
	if statusCode == http.StatusLocked {
		return true
	}
	return statusCode == http.StatusForbidden && isKiroSuspendedBody(respBody)
}

// isKiroTokenErrorBody 判断 403 是否是 access token 失效，命中才触发强制刷新。
//
// 只匹配与 token 相关的措辞：过去任一出现 "invalid"/"expired"/"token" 即判失效，
// 导致 profileArn 缺失（"User is not authorized to make this call"）、
// "invalid profile" 等与 token 无关的 403 也去打 OIDC 刷新，白白消耗刷新配额。
func isKiroTokenErrorBody(respBody []byte) bool {
	lower := strings.ToLower(string(respBody))
	if strings.Contains(lower, "bearer token") ||
		strings.Contains(lower, "expiredtoken") ||
		strings.Contains(lower, "invalidtoken") ||
		strings.Contains(lower, "unauthorizedexception") ||
		strings.Contains(lower, "unrecognizedclient") {
		return true
	}
	return strings.Contains(lower, "token") &&
		(strings.Contains(lower, "expired") || strings.Contains(lower, "invalid"))
}

func kiroProxyURL(account *Account) string {
	if account != nil && account.ProxyID != nil && account.Proxy != nil {
		return account.Proxy.URL()
	}
	return ""
}

// isKiroDirectModeAccount 判断账号是否走 Kiro 直连 AWS 模式。
// - OAuth 账号:直连 AWS(q.{region}.amazonaws.com 或 KRS),走 forwardKiroMessages。
// - API Key 账号:
//   - base_url 为空 → 直连 AWS(ksk_ + tokentype: API_KEY),走 forwardKiroMessages。
//   - base_url 非空 → 外部 Anthropic 兼容中转,返回 false,落回通用 buildUpstreamRequest
//     反代路径(请求 {base_url}/v1/messages,发 x-api-key),作为分组兜底/灾备账号。
func isKiroDirectModeAccount(account *Account) bool {
	if account == nil || account.Platform != PlatformKiro {
		return false
	}
	if account.Type == AccountTypeOAuth {
		return true
	}
	if account.Type == AccountTypeAPIKey {
		return strings.TrimSpace(account.GetCredential("base_url")) == ""
	}
	return false
}

func kiroAPIRegion(account *Account) string {
	if account == nil {
		return kiroDefaultRegion
	}
	region := strings.TrimSpace(account.GetCredential("api_region"))
	if region == "" {
		region = kiroDefaultRegion
	}
	return region
}

func applyKiroConditionalHeaders(req *http.Request, account *Account) {
	if req == nil || account == nil {
		return
	}
	if account.Type == AccountTypeAPIKey {
		req.Header["TokenType"] = []string{"API_KEY"}
		return
	}
	if strings.EqualFold(strings.TrimSpace(account.GetCredential("auth_method")), "external_idp") {
		req.Header.Set("TokenType", "EXTERNAL_IDP")
	}
}

func resolveKiroPayloadProfileArn(account *Account) string {
	if account == nil {
		return ""
	}
	return strings.TrimSpace(account.GetCredential("profile_arn"))
}

// kiroResolveProfileArnForKRS 返回 KRS endpoint 所需的 profileArn。
// KRS endpoint（runtime.us-east-1.kiro.dev）强制要求 profileArn，
// 凭据无值时 fallback 到默认 ARN（Social → Social ARN，其余 → BuilderID 占位符）。
func kiroResolveProfileArnForKRS(account *Account) string {
	arn := resolveKiroPayloadProfileArn(account)
	if arn != "" {
		return arn
	}
	return kiroDefaultProfileARN(account)
}

// kiroResolveRequestProfileArn 返回直连 AWS 请求（getUsageLimits /
// generateAssistantResponse，Q 与 KRS 端点）应携带的 profileArn。
//
// 上游现在对所有端点强制要求 profileArn：缺失 → 403 "User is not authorized to
// make this call."（或 getUsageLimits 的 400 "profileArn is required"）。
// API Key 凭据没有 profile 概念（与 kiroResolveAndPersistProfileArn 一致），返回空；
// 其余账号走 kiroResolveProfileArnForKRS（凭据真实 ARN > Social ARN > Builder ID 占位符）。
func kiroResolveRequestProfileArn(account *Account) string {
	if account != nil && account.Type == AccountTypeAPIKey {
		return ""
	}
	return kiroResolveProfileArnForKRS(account)
}

func newKiroJSONRequest(ctx context.Context, endpointURL string, payload []byte, token, accountKey, machineID, amzTarget string, account *Account) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpointURL, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "*/*")
	req.Header.Set("Authorization", "Bearer "+token)
	// KRS endpoint 用 Kiro IDE 实际 UA 格式 ("KiroIDE <version> <machineId>")；
	// AWS Q endpoint 继续用 AWS SDK 风格 UA。按 URL 区分以避免再加一个参数。
	if endpointURL == kiroKRSEndpointURL {
		req.Header.Set("User-Agent", kiropkg.BuildKiroIDERuntimeUserAgent(accountKey, machineID))
	} else {
		req.Header.Set("User-Agent", kiropkg.BuildRuntimeUserAgent(accountKey, machineID))
	}
	req.Header.Set("X-Amz-User-Agent", kiropkg.BuildRuntimeAmzUserAgent(accountKey, machineID))
	req.Header.Set("x-amzn-kiro-agent-mode", "vibe")
	req.Header.Set("x-amzn-codewhisperer-optout", "true")
	req.Header.Set("Amz-Sdk-Request", "attempt=1; max=3")
	req.Header.Set("Amz-Sdk-Invocation-Id", uuid.NewString())
	if amzTarget != "" {
		req.Header.Set("X-Amz-Target", amzTarget)
	}
	if account != nil {
		profileArn := resolveKiroPayloadProfileArn(account)
		if profileArn == "" && endpointURL == kiroKRSEndpointURL {
			profileArn = kiroResolveProfileArnForKRS(account)
		}
		if profileArn != "" {
			req.Header.Set("x-amzn-kiro-profile-arn", profileArn)
		}
	}
	applyKiroConditionalHeaders(req, account)
	return req, nil
}

func cloneKiroCredentials(creds map[string]any) map[string]any {
	out := make(map[string]any, len(creds)+1)
	for k, v := range creds {
		out[k] = v
	}
	return out
}
