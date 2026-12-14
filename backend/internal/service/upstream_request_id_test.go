package service

import (
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestUpstreamRequestIDFromHeaders_UnconfiguredAccountRecordsNothing(t *testing.T) {
	h := http.Header{}
	h.Set("X-Client-Request-ID", "sub2api-client")
	h.Set("X-Request-ID", "sub2api-local")
	h.Set("X-Oneapi-Request-Id", "oneapi-1")
	h.Set("Request-Id", "req_official")
	h.Set("xai-request-id", "xai-1")
	h.Set("x-goog-request-id", "goog-1")

	require.Equal(t, "", UpstreamRequestIDFromHeaders(nil, h))
	for _, platform := range []string{PlatformAnthropic, PlatformOpenAI, PlatformGemini, PlatformAntigravity, PlatformGrok} {
		require.Equal(t, "", UpstreamRequestIDFromHeaders(&Account{Platform: platform}, h), platform)
	}
	blank := &Account{Platform: PlatformOpenAI, Extra: map[string]any{AccountExtraUpstreamRequestIDHeader: "   "}}
	require.Equal(t, "", UpstreamRequestIDFromHeaders(blank, h))
}

func TestUpstreamRequestIDFromHeaders_ReadsOnlyConfiguredHeader(t *testing.T) {
	account := &Account{
		Platform: PlatformOpenAI,
		Extra:    map[string]any{AccountExtraUpstreamRequestIDHeader: " x-oneapi-request-id "},
	}
	h := http.Header{}
	h.Set("X-Request-ID", "passthrough-from-real-upstream")
	require.Equal(t, "", UpstreamRequestIDFromHeaders(account, h))

	h.Set("X-Oneapi-Request-Id", " oneapi-2 ")
	require.Equal(t, "oneapi-2", UpstreamRequestIDFromHeaders(account, h))
	require.Equal(t, "", UpstreamRequestIDFromHeaders(account, nil))

	official := &Account{Platform: PlatformAnthropic, Extra: map[string]any{AccountExtraUpstreamRequestIDHeader: "request-id"}}
	only := http.Header{}
	only.Set("Request-Id", "req_official")
	require.Equal(t, "req_official", UpstreamRequestIDFromHeaders(official, only))
}

func TestUpstreamRequestIDFromHeaders_KiroTrustedDefaultAndExplicitOverride(t *testing.T) {
	h := http.Header{}
	h.Set("request-id", "k1-request-id")
	h.Set("anthropic-request-id", "k1-anthropic-request-id")
	h.Set("x-request-id", "unrelated-transport-id")
	h.Set("x-amzn-requestid", "unrelated-aws-request-id")

	kiro := &Account{Platform: PlatformKiro}
	require.Equal(t, "k1-request-id", UpstreamRequestIDFromHeaders(kiro, h),
		"K1 request-id is the primary usage correlation key")

	h.Del("request-id")
	require.Equal(t, "k1-anthropic-request-id", UpstreamRequestIDFromHeaders(kiro, h),
		"anthropic-request-id is the only trusted fallback")

	h.Del("anthropic-request-id")
	require.Equal(t, "unrelated-transport-id", UpstreamRequestIDFromHeaders(kiro, h),
		"legacy Kiro transport IDs remain a fallback when K1 Anthropic IDs are absent")
	h.Del("x-request-id")
	require.Equal(t, "unrelated-aws-request-id", UpstreamRequestIDFromHeaders(kiro, h),
		"direct AWS Kiro responses retain their legacy request ID fallback")
	h.Del("x-amzn-requestid")
	h.Del("x-amz-request-id")
	require.Empty(t, UpstreamRequestIDFromHeaders(kiro, h), "missing all supported headers stays empty")

	explicit := &Account{Platform: PlatformKiro, Extra: map[string]any{
		AccountExtraUpstreamRequestIDHeader: "X-Oneapi-Request-Id",
	}}
	h.Set("request-id", "k1-request-id")
	h.Set("anthropic-request-id", "k1-anthropic-request-id")
	h.Set("X-Oneapi-Request-Id", "explicit-account-request-id")
	require.Equal(t, "explicit-account-request-id", UpstreamRequestIDFromHeaders(explicit, h),
		"an explicit per-account header must win over the K1 default chain")

	h.Del("X-Oneapi-Request-Id")
	require.Empty(t, UpstreamRequestIDFromHeaders(explicit, h),
		"an explicit header remains authoritative when absent; do not silently switch identifiers")
}

func TestCompatUpstreamRequestIDPreservesNonKiroBehavior(t *testing.T) {
	h := http.Header{}
	h.Set("request-id", "official-other-id")
	h.Set("x-request-id", "legacy-compat-id")
	require.Equal(t, "legacy-compat-id", compatUpstreamRequestID(&Account{Platform: PlatformAnthropic}, h))
	require.Equal(t, "official-other-id", compatUpstreamRequestID(&Account{Platform: PlatformKiro}, h))
	configured := &Account{Platform: PlatformKiro, Extra: map[string]any{
		AccountExtraUpstreamRequestIDHeader: "X-K1-Correlation",
	}}
	h.Set("X-K1-Correlation", "configured-k1-id")
	require.Equal(t, "configured-k1-id", compatUpstreamRequestID(configured, h),
		"compat error attribution must honor the account's explicit usage header override")
}

func TestUsageUpstreamRequestIDPtr(t *testing.T) {
	account := &Account{Extra: map[string]any{AccountExtraUpstreamRequestIDHeader: "X-Request-ID"}}
	h := http.Header{}
	h.Set("X-Request-ID", strings.Repeat("a", 200))
	require.Nil(t, usageUpstreamRequestIDPtr(account, h, true))
	require.Nil(t, usageUpstreamRequestIDPtr(account, http.Header{}, false))
	require.Nil(t, usageUpstreamRequestIDPtr(nil, h, false))
	require.Nil(t, usageUpstreamRequestIDPtr(&Account{}, h, false))

	got := usageUpstreamRequestIDPtr(account, h, false)
	require.NotNil(t, got)
	require.Len(t, *got, maxUsageUpstreamRequestIDLen)
}

func TestUsageUpstreamRequestIDPtr_KiroAndWSBoundaries(t *testing.T) {
	h := http.Header{}
	h.Set("request-id", "kiro-official-request-id")

	got := usageUpstreamRequestIDPtr(&Account{Platform: PlatformKiro}, h, false)
	require.NotNil(t, got, "Kiro success usage should retain the trusted upstream request id")
	require.Equal(t, "kiro-official-request-id", *got)

	require.Nil(t, usageUpstreamRequestIDPtr(&Account{Platform: PlatformOpenAI}, h, false),
		"non-Kiro platforms must not infer IDs from arbitrary response headers")
	require.Nil(t, usageUpstreamRequestIDPtr(&Account{Platform: PlatformKiro}, h, true),
		"WS usage has no HTTP response-header correlation")
}

func TestValidateUpstreamRequestIDHeaderExtra(t *testing.T) {
	require.NoError(t, ValidateUpstreamRequestIDHeaderExtra(nil))
	require.NoError(t, ValidateUpstreamRequestIDHeaderExtra(map[string]any{}))

	blank := map[string]any{AccountExtraUpstreamRequestIDHeader: "   "}
	require.NoError(t, ValidateUpstreamRequestIDHeaderExtra(blank))
	_, present := blank[AccountExtraUpstreamRequestIDHeader]
	require.False(t, present, "blank header name must be removed")

	valid := map[string]any{AccountExtraUpstreamRequestIDHeader: " X-Oneapi-Request-Id "}
	require.NoError(t, ValidateUpstreamRequestIDHeaderExtra(valid))
	require.Equal(t, "X-Oneapi-Request-Id", valid[AccountExtraUpstreamRequestIDHeader])

	require.Error(t, ValidateUpstreamRequestIDHeaderExtra(map[string]any{AccountExtraUpstreamRequestIDHeader: 1}))
	require.Error(t, ValidateUpstreamRequestIDHeaderExtra(map[string]any{AccountExtraUpstreamRequestIDHeader: "X Request Id"}))
	require.Error(t, ValidateUpstreamRequestIDHeaderExtra(map[string]any{AccountExtraUpstreamRequestIDHeader: "X-Request-Id:"}))
	require.Error(t, ValidateUpstreamRequestIDHeaderExtra(map[string]any{AccountExtraUpstreamRequestIDHeader: strings.Repeat("x", 65)}))
}
