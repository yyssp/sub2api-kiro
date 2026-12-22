package service

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/require"
)

type aliyunGuardrailTestTransport func(*http.Request) (*http.Response, error)

func (f aliyunGuardrailTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestContentModerationAliyunGuardrailSignsAndNormalizes(t *testing.T) {
	for _, tc := range []struct {
		name      string
		status    int
		body      string
		reason    string
		flagged   bool
		review    bool
		hardBlock bool
	}{
		{name: "pass", status: 200, body: `{"Code":200,"Data":{"Suggestion":"pass"}}`},
		{name: "watch", status: 200, body: `{"Code":200,"Data":{"Suggestion":"watch"}}`, review: true},
		{name: "block", status: 200, body: `{"Code":200,"Data":{"Suggestion":"block","Detail":[{"Label":"internal_label"}]}}`, flagged: true},
		{name: "mask", status: 200, body: `{"Code":200,"Data":{"Suggestion":"mask","Result":"internal_text"}}`, flagged: true, hardBlock: true},
		{name: "auth error", status: 403, body: `{"Message":"vendor-secret detail","RequestId":"vendor-request-id"}`, reason: "audit_authentication_failed"},
		{name: "business rate limit", status: 200, body: `{"Code":429,"Msg":"vendor-secret detail","RequestId":"vendor-request-id"}`, reason: "audit_provider_rate_limited"},
		{name: "unknown result", status: 200, body: `{"Code":200,"Data":{"Suggestion":"vendor-secret detail"}}`, reason: "audit_invalid_response"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := defaultContentModerationConfig()
			cfg.Engine = ContentModerationEngineAliyun
			cfg.applyEngineProfile(moderationEngineDefaults(cfg.Engine))
			svc := &ContentModerationService{httpClient: &http.Client{Transport: aliyunGuardrailTestTransport(func(req *http.Request) (*http.Response, error) {
				require.Equal(t, "green-cip.cn-beijing.aliyuncs.com", req.URL.Host)
				require.Equal(t, "/", req.URL.Path)
				require.Equal(t, http.MethodPost, req.Method)
				require.Equal(t, "MultiModalGuard", req.Header.Get("x-acs-action"))
				require.Equal(t, "2022-03-02", req.Header.Get("x-acs-version"))
				body, err := io.ReadAll(req.Body)
				require.NoError(t, err)
				digest := sha256.Sum256(body)
				payloadHash := hex.EncodeToString(digest[:])
				require.Equal(t, payloadHash, req.Header.Get("x-acs-content-sha256"))
				req.Body = io.NopCloser(strings.NewReader(string(body)))
				require.NoError(t, req.ParseForm())
				require.Equal(t, "query_security_check_pro", req.PostForm.Get("Service"))
				require.JSONEq(t, `{"content":"待审核的文字"}`, req.PostForm.Get("ServiceParameters"))

				names := []string{"content-type", "host", "x-acs-action", "x-acs-content-sha256", "x-acs-date", "x-acs-signature-nonce", "x-acs-version"}
				var headers strings.Builder
				for _, name := range names {
					value := req.Header.Get(name)
					if name == "host" {
						value = req.URL.Host
					}
					require.NotEmpty(t, value)
					_, _ = headers.WriteString(name + ":" + value + "\n")
				}
				signedHeaders := strings.Join(names, ";")
				canonical := sha256.Sum256([]byte("POST\n/\n\n" + headers.String() + "\n" + signedHeaders + "\n" + payloadHash))
				sign := hmac.New(sha256.New, []byte("TestSecret123"))
				_, _ = sign.Write([]byte("ACS3-HMAC-SHA256\n" + hex.EncodeToString(canonical[:])))
				require.Equal(t, "ACS3-HMAC-SHA256 Credential=TestAccess123,SignedHeaders="+signedHeaders+",Signature="+hex.EncodeToString(sign.Sum(nil)), req.Header.Get("Authorization"))
				return &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
			})}}
			var status int
			result, err := svc.callAliyunGuardrail(context.Background(), cfg, "TestAccess123:TestSecret123", "待审核的文字", &status)
			if tc.reason != "" {
				require.Error(t, err)
				require.NotContains(t, err.Error(), "vendor-")
				require.Equal(t, tc.reason, moderationFailureReason(err))
				if tc.reason == "audit_provider_rate_limited" {
					require.Equal(t, http.StatusTooManyRequests, status)
				}
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.flagged, result.Flagged)
			require.Equal(t, tc.hardBlock, result.requireBlock)
			require.Equal(t, tc.review, result.EngineMeta.ReviewSuggested)
			if tc.flagged {
				require.Equal(t, aliyunGuardrailRiskCategory, result.HighestCategory)
			}
		})
	}
}

func TestContentModerationAliyunGuardrailTransportFailureOmitsProviderDetails(t *testing.T) {
	cfg := defaultContentModerationConfig()
	cfg.Engine = ContentModerationEngineAliyun
	cfg.applyEngineProfile(moderationEngineDefaults(cfg.Engine))
	svc := &ContentModerationService{httpClient: &http.Client{Transport: aliyunGuardrailTestTransport(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("vendor-secret connection detail")
	})}}
	_, err := svc.callAliyunGuardrail(context.Background(), cfg, "TestAccess123:TestSecret123", "example", nil)
	require.ErrorIs(t, err, errGuardrailTransport)
	require.NotContains(t, err.Error(), "vendor-secret")
}

func TestContentModerationAliyunGuardrailInspectsLongTextAndOneImageURL(t *testing.T) {
	cfg := defaultContentModerationConfig()
	cfg.Engine = ContentModerationEngineAliyun
	cfg.applyEngineProfile(moderationEngineDefaults(cfg.Engine))
	cfg.Model = aliyunGuardrailImageService
	text := strings.Repeat("文", 2000) + "结束"
	calls := 0
	svc := &ContentModerationService{httpClient: &http.Client{Transport: aliyunGuardrailTestTransport(func(req *http.Request) (*http.Response, error) {
		require.NoError(t, req.ParseForm())
		var params struct {
			Content   string
			ImageURLs []string
		}
		require.NoError(t, json.Unmarshal([]byte(req.PostForm.Get("ServiceParameters")), &params))
		chunks, err := moderationChunks(text, aliyunGuardrailMaxRunes)
		require.NoError(t, err)
		require.Equal(t, chunks[calls], params.Content)
		require.LessOrEqual(t, utf8.RuneCountInString(params.Content), aliyunGuardrailMaxRunes)
		calls++
		if calls == 1 {
			require.Equal(t, []string{"https://example.com/review.png"}, params.ImageURLs)
		} else {
			require.Empty(t, params.ImageURLs)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"Code":200,"Data":{"Suggestion":"pass"}}`))}, nil
	})}}
	input := ContentModerationInput{Text: text, Images: []string{"https://example.com/review.png"}}
	_, err := svc.callAliyunGuardrail(context.Background(), cfg, "TestAccess123:TestSecret123", input.ModerationInput(), nil)
	require.NoError(t, err)
	require.Equal(t, 2, calls)
	input.Images[0] = "data:image/png;base64,AA=="
	_, err = svc.callAliyunGuardrail(context.Background(), cfg, "TestAccess123:TestSecret123", input.ModerationInput(), nil)
	require.ErrorIs(t, err, errGuardrailInputUnsupported)
	require.Equal(t, 2, calls)
}

func TestContentModerationAliyunGuardrailAuditsEveryChunkBeyondLegacyLimit(t *testing.T) {
	cfg := defaultContentModerationConfig()
	cfg.Engine = ContentModerationEngineAliyun
	cfg.applyEngineProfile(moderationEngineDefaults(cfg.Engine))
	text := strings.Repeat("x", aliyunGuardrailMaxRunes*70)
	expectedChunks, err := moderationChunks(text, aliyunGuardrailMaxRunes)
	require.NoError(t, err)
	require.Greater(t, len(expectedChunks), 64)
	calls := 0
	svc := &ContentModerationService{httpClient: &http.Client{Transport: aliyunGuardrailTestTransport(func(req *http.Request) (*http.Response, error) {
		require.NoError(t, req.ParseForm())
		var params struct{ Content string }
		require.NoError(t, json.Unmarshal([]byte(req.PostForm.Get("ServiceParameters")), &params))
		require.Equal(t, expectedChunks[calls], params.Content)
		require.LessOrEqual(t, utf8.RuneCountInString(params.Content), aliyunGuardrailMaxRunes)
		calls++
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"Code":200,"Data":{"Suggestion":"pass"}}`))}, nil
	})}}
	result, err := svc.callAliyunGuardrail(context.Background(), cfg, "TestAccess123:TestSecret123", text, nil)
	require.NoError(t, err)
	require.Equal(t, len(expectedChunks), calls)
	require.Equal(t, len(expectedChunks), result.EngineMeta.TotalChunks)
	require.Equal(t, len(expectedChunks), result.EngineMeta.InspectedChunks)
}

func TestContentModerationAliyunGuardrailAggregatesBlockAcrossChunks(t *testing.T) {
	cfg := defaultContentModerationConfig()
	cfg.Engine = ContentModerationEngineAliyun
	cfg.applyEngineProfile(moderationEngineDefaults(cfg.Engine))
	text := strings.Repeat("x", aliyunGuardrailMaxRunes*2)
	expectedChunks, err := moderationChunks(text, aliyunGuardrailMaxRunes)
	require.NoError(t, err)
	calls := 0
	svc := &ContentModerationService{httpClient: &http.Client{Transport: aliyunGuardrailTestTransport(func(*http.Request) (*http.Response, error) {
		calls++
		suggestion := "pass"
		if calls == 2 {
			suggestion = "block"
		}
		body := `{"Code":200,"Data":{"Suggestion":"` + suggestion + `"}}`
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}}
	result, err := svc.callAliyunGuardrail(context.Background(), cfg, "TestAccess123:TestSecret123", text, nil)
	require.NoError(t, err)
	require.Equal(t, len(expectedChunks), calls)
	require.True(t, result.Flagged)
	require.Equal(t, aliyunGuardrailRiskCategory, result.HighestCategory)
}

func TestContentModerationAliyunGuardrailChannelCredentialsAreWriteOnly(t *testing.T) {
	cfg := defaultContentModerationConfig()
	svc := &ContentModerationService{}
	item := UpdateContentModerationChannelInput{
		ContentModerationChannelSettings: ContentModerationChannelSettings{
			ID: "aliyun", Name: "Guardrail", Engine: ContentModerationEngineAliyun, Enabled: true, Priority: 1, Weight: 1,
		},
		AccessKeyID: "TestAccess123", AccessKeySecret: "TestSecret123",
	}
	update := UpdateContentModerationRoutingInput{Enabled: true, Channels: []UpdateContentModerationChannelInput{item}}
	require.NoError(t, svc.updateModerationRouting(context.Background(), cfg, update))
	view, err := json.Marshal(cfg.moderationRoutingView())
	require.NoError(t, err)
	require.NotContains(t, string(view), "TestAccess123")
	require.NotContains(t, string(view), "TestSecret123")
	require.Contains(t, string(view), `"api_key_count":1`)
	update.Channels[0].AccessKeyID, update.Channels[0].AccessKeySecret = "", ""
	require.NoError(t, svc.updateModerationRouting(context.Background(), cfg, update))
	require.Equal(t, []string{"TestAccess123:TestSecret123"}, cfg.Routing.Channels[0].Profile.APIKeys)
	update.Channels[0].BaseURL = "https://green-cip.cn-beijing.aliyuncs.com.example.org"
	require.Error(t, svc.updateModerationRouting(context.Background(), cfg, update))
}

func TestContentModerationAliyunGuardrailMaskBlocksWithoutRerouting(t *testing.T) {
	cfg := defaultContentModerationConfig()
	cfg.Enabled = true
	cfg.Mode = ContentModerationModeReroute
	cfg.AllGroups = false
	cfg.GroupIDs = []int64{1}
	cfg.Reroute = ContentModerationRerouteTarget{GroupID: 2}
	profile := moderationEngineDefaults(ContentModerationEngineAliyun)
	profile.APIKeys = []string{"TestAccess123:TestSecret123"}
	cfg.Routing = &ContentModerationRoutingConfig{Enabled: true, Channels: []ContentModerationChannel{{
		ContentModerationChannelSettings: ContentModerationChannelSettings{
			ID: "aliyun", Name: "Guardrail", Engine: ContentModerationEngineAliyun, Enabled: true, Priority: 1, Weight: 1,
		},
		Profile: profile,
	}}}
	svc, repo := newContentModerationModelFilterTestService(t, cfg)
	svc.httpClient = &http.Client{Transport: aliyunGuardrailTestTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"Code":200,"Data":{"Suggestion":"mask","Detail":[{"Label":"vendor-label"}]}}`))}, nil
	})}
	groupID := int64(1)
	input := ContentModerationCheckInput{GroupID: &groupID, AllowReroute: true, Protocol: ContentModerationProtocolOpenAIChat,
		Body: []byte(`{"messages":[{"role":"user","content":"example input"}]}`)}
	decision, err := svc.Check(context.Background(), input)
	require.NoError(t, err)
	require.True(t, decision.Blocked)
	require.False(t, decision.Reroute.Valid())
	require.Equal(t, cfg.BlockMessage, decision.Message)
	log := requireContentModerationLogCount(t, repo, 1)[0]
	require.Equal(t, ContentModerationActionBlock, log.Action)
	require.Equal(t, aliyunGuardrailRiskCategory, log.HighestCategory)
}

func TestContentModerationAliyunGuardrailRateLimitFallsBackWithoutLeakingDetails(t *testing.T) {
	calls := 0
	cfg := defaultContentModerationConfig()
	cfg.Routing = &ContentModerationRoutingConfig{Enabled: true}
	primary := testModerationRoute("aliyun", ContentModerationEngineAliyun, 1, 1, 0, "TestAccess123:TestSecret123")
	defaults := moderationEngineDefaults(ContentModerationEngineAliyun)
	primary.config.BaseURL, primary.config.Model = defaults.BaseURL, defaults.Model
	secondary := testModerationRoute("backup", ContentModerationEngineOpenAI, 2, 1, 0, "backup-key")
	cfg.moderationRoutes = []*moderationRoute{primary, secondary}
	svc := &ContentModerationService{httpClient: &http.Client{Transport: aliyunGuardrailTestTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Hostname() == "green-cip.cn-beijing.aliyuncs.com" {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"Code":429,"Msg":"vendor-private message","RequestId":"vendor-private-id"}`))}, nil
		}
		calls++
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"model":"backup","results":[{"category_scores":{"sexual":0.1}}]}`))}, nil
	})}}
	result, err := svc.callModeration(context.Background(), cfg, "request text")
	require.NoError(t, err)
	require.Equal(t, "backup", result.EngineMeta.ChannelID)
	require.Equal(t, 1, calls)
	require.Positive(t, primary.state.cooldownUntil.Load())

	cfg.moderationRoutes = []*moderationRoute{primary}
	primary.state.cooldownUntil.Store(0)
	cfg.Enabled = true
	cfg.Protection.Enabled = true
	cfg.Protection.FailurePolicy = "block"
	requiredAudit := &ContentModerationService{httpClient: svc.httpClient, repo: &contentModerationTestRepo{}}
	decision := requiredAudit.checkSync(context.Background(), ContentModerationCheckInput{}, cfg, ContentModerationInput{Text: "request text"}, "", nil, true)
	require.True(t, decision.Blocked)
	require.Equal(t, "moderation_unavailable", decision.ErrorCode)
	require.NotContains(t, decision.Message, "vendor-private")
	require.NotContains(t, decision.Message, "aliyun")
}
