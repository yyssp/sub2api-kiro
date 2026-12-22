package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/require"
)

func TestModerationTextOnlyAliyunAudit(t *testing.T) {
	for _, exclude := range []bool{false, true} {
		name := "legacy"
		if exclude {
			name = "text_only"
		}
		t.Run(name, func(t *testing.T) {
			var calls []string
			svc, cfg := moderationReliabilityService(t, func(req *http.Request) (*http.Response, error) {
				require.NoError(t, req.ParseForm())
				require.Equal(t, "query_security_check_cb", req.PostForm.Get("Service"))
				var params map[string]any
				require.NoError(t, json.Unmarshal([]byte(req.PostForm.Get("ServiceParameters")), &params))
				require.Len(t, params, 1)
				chunk, ok := params["content"].(string)
				require.True(t, ok)
				require.LessOrEqual(t, utf8.RuneCountInString(chunk), aliyunGuardrailMaxRunes)
				require.NotContains(t, chunk, "IMAGE_MARKER")
				require.NotContains(t, chunk, "OLD_TEXT")
				calls = append(calls, chunk)
				if strings.Contains(chunk, "TAIL_MARKER") {
					return moderationTestSuggestion("block")
				}
				return moderationTestSuggestion("pass")
			})
			cfg.Protection.ExcludeImages = exclude
			cfg.Protection.FailurePolicy = "block"
			cfg.Protection.InputScopes = []string{"current_user", "system"}
			system := strings.Repeat("系", 2050)
			latest := strings.Repeat("文", 4500) + "TAIL_MARKER"
			input := protectedTestInput("")
			input.Body = []byte(`{"system":"` + system + `","messages":[{"role":"user","content":"OLD_TEXT"},{"role":"user","content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"IMAGE_MARKER"}},{"type":"text","text":"` + latest + `"},{"type":"image","source":{"type":"url","url":"https://example.org/IMAGE_MARKER"}}]}]}`)
			original := string(input.Body)
			d, err := svc.Check(t.Context(), input)
			require.NoError(t, err)
			require.Equal(t, original, string(input.Body))
			require.True(t, d.Blocked)
			if !exclude {
				require.Empty(t, calls)
				require.Equal(t, ContentModerationActionError, d.Action)
				return
			}
			require.True(t, d.Flagged)
			require.Equal(t, ContentModerationActionBlock, d.Action)
			content, _, err := protectedModerationInput(input, cfg)
			require.NoError(t, err)
			require.Equal(t, 2, content.skippedImages)
			require.Empty(t, content.Images)
			require.Equal(t, map[string]int{"current_user": utf8.RuneCountInString(latest), "system": 2050}, content.scopeRunes)
			want, err := moderationChunks(content.Text, aliyunGuardrailMaxRunes)
			require.NoError(t, err)
			require.Equal(t, want, calls)
			require.Greater(t, len(calls), 2)
		})
	}
}

func TestModerationTextOnlyImageFormats(t *testing.T) {
	cfg := protectedTestConfig()
	cfg.Protection.ExcludeImages = true
	cfg.Protection.InputScopes = []string{"current_user", "system", "tool_results"}
	many := strings.Repeat(`{"type":"image_url","image_url":{"url":"https://example.com/IMAGE_MARKER"}},`, 21)
	for _, tc := range []struct {
		protocol, body string
		skipped        int
	}{
		{ContentModerationProtocolOpenAIChat, `{"messages":[{"role":"user","content":[` + many + `{"type":"text","text":"TEXT_MARKER"}]}]}`, 21},
		{ContentModerationProtocolOpenAIResponses, `{"instructions":"TEXT_MARKER","input":[{"role":"user","content":[{"type":"input_image","file_id":"IMAGE_MARKER"}]}]}`, 1},
		{ContentModerationProtocolOpenAIResponses, `{"input":[{"type":"image_generation_call","result":"IMAGE_MARKER"},{"role":"user","content":"TEXT_MARKER"}]}`, 1},
		{ContentModerationProtocolOpenAIImages, `{"prompt":"TEXT_MARKER","images":["data:image/png;base64,IMAGE_MARKER"]}`, 1},
		{ContentModerationProtocolGemini, `{"contents":[{"role":"user","parts":[{"text":"TEXT_MARKER"},{"inlineData":{"mimeType":"image/png","data":"IMAGE_MARKER"}},{"file_data":{"mime_type":"image/jpeg","file_uri":"gs://bucket/IMAGE_MARKER"}}]}]}`, 2},
		{ContentModerationProtocolAnthropicMessages, `{"messages":[{"role":"user","content":[{"type":"tool_result","content":[{"type":"image","source":{"data":"IMAGE_MARKER"}},{"type":"text","text":"TEXT_MARKER"}]}]}]}`, 1},
	} {
		t.Run(tc.protocol, func(t *testing.T) {
			input := ContentModerationCheckInput{Protocol: tc.protocol, Body: []byte(tc.body)}
			content, _, err := protectedModerationInput(input, cfg)
			require.NoError(t, err)
			require.Empty(t, content.Images)
			require.Equal(t, tc.skipped, content.skippedImages)
			require.Contains(t, content.Text, "TEXT_MARKER")
			require.NotContains(t, content.Text, "IMAGE_MARKER")
			require.NotContains(t, cfg.moderationKeywordText(input.Protocol, input.Body), "IMAGE_MARKER")
		})
	}
}

func TestModerationTextOnlyEmptyFaultsAndLocalRules(t *testing.T) {
	cfg := protectedTestConfig()
	cfg.Protection.InputScopes = []string{"current_user"}
	cfg.Protection.ExcludeImages = true
	cfg.LocalRules = []LocalContentRule{{ID: "local", Name: "local", Action: "block", Scopes: []string{"current_user"}, Match: "any", Unit: "message", Conditions: []LocalTextCondition{{Type: "contains", Value: "LOCAL_MARKER"}}}}
	svc := localRulesService(t, cfg)
	svc.httpClient = &http.Client{Transport: aliyunGuardrailTestTransport(func(*http.Request) (*http.Response, error) {
		t.Fatal("unexpected remote call")
		return nil, nil
	})}
	for _, tc := range []struct{ body, action string }{
		{`{"messages":[{"role":"user","content":"LOCAL_MARKER"},{"role":"user","content":[{"type":"image","source":{"type":"base64","data":"AA==","media_type":"image/png"}}]}]}`, ContentModerationActionAllow},
		{`{"messages":[{"role":"user","content":[{"type":"image","source":{"type":"url","url":"https://example.org/a.png"}},{"type":"text","text":"LOCAL_MARKER"}]}]}`, ContentModerationActionKeywordBlock},
		{`{"messages":[{"role":"user","content":[{"type":"image"},{"type":"input_audio"}]}]}`, ContentModerationActionError},
		{`{"messages":[]}`, ContentModerationActionError},
		{`{"messages":`, ContentModerationActionError},
	} {
		input := protectedTestInput("")
		input.Body = []byte(tc.body)
		d, err := svc.Check(t.Context(), input)
		require.NoError(t, err)
		require.Equal(t, tc.action, d.Action)
		require.Equal(t, tc.action != ContentModerationActionAllow, d.Blocked)
	}
}

func TestModerationConfiguredDecodingForLongText(t *testing.T) {
	cfg := protectedTestConfig()
	cfg.Protection.MaxEncodedBytes = 4 * 1024 * 1024
	cfg.Protection.ExcludeImages = true
	cfg.Protection.InputScopes = []string{"current_user"}
	raw := strings.Repeat("ordinary text ", 160000)
	encoded := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("decoded text ", 18000) + "DECODED_TAIL"))
	input := protectedTestInput(raw + "\n" + encoded)
	content, n, err := protectedModerationInput(input, cfg)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	require.Contains(t, content.Text, raw)
	require.Contains(t, content.Text, "DECODED_TAIL")
	cfg.Protection.MaxEncodedBytes = defaultModerationEncodedBytes
	_, _, err = protectedModerationInput(input, cfg)
	require.ErrorContains(t, err, "encoded_inspection_limit")
	short := base64.StdEncoding.EncodeToString([]byte("ordinary short decoded text for long requests"))
	_, _, n, err = cfg.Protection.decodedSegments(raw + "\n" + short)
	require.NoError(t, err)
	require.Equal(t, 1, n)
}

func TestModerationLimiterClassifiesTotalDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, tc := range []struct {
			wait   int
			reason string
		}{{2000, "audit_timeout"}, {100, "audit_capacity_exceeded"}} {
			cfg := protectedTestConfig()
			cfg.Protection.RequestsPerMinute = 1
			cfg.Protection.QueueWaitMS = tc.wait
			svc := &ContentModerationService{}
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			release, err := svc.acquireModerationPermit(ctx, cfg)
			require.NoError(t, err)
			release()
			_, err = svc.acquireModerationPermit(ctx, cfg)
			require.Equal(t, tc.reason, moderationFailureReason(err))
			cancel()
		}
	})
}
