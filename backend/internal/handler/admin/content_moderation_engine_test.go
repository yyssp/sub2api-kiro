package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type moderationEngineSettings struct {
	service.SettingRepository
	value string
}

func (r *moderationEngineSettings) GetValue(context.Context, string) (string, error) {
	return r.value, nil
}
func (r *moderationEngineSettings) Set(_ context.Context, _ string, value string) error {
	r.value = value
	return nil
}

func TestContentModerationEngineHandlerRoundTrip(t *testing.T) {
	gin.SetMode(gin.TestMode)
	settings := &moderationEngineSettings{value: `{"api_keys":["legacy-secret"],"model":"omni-moderation-latest"}`}
	svc := service.NewContentModerationService(settings, nil, nil, nil, nil, nil, nil, nil)
	h := NewContentModerationHandler(svc)
	router := gin.New()
	router.PUT("/config", h.UpdateConfig)
	router.GET("/config", h.GetConfig)
	body := `{"engine":"typesafe","engine_configs":{"typesafe":{"base_url":"https://api.typesafe.ai","model":"jev-latest","api_keys":["new-secret"],"thresholds":{"sexual":0.91}}}}`
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(w, req)
	require.Equal(t, 200, w.Code)
	require.Contains(t, w.Body.String(), `"engine":"typesafe"`)
	require.Contains(t, w.Body.String(), `"sexual":0.91`)
	require.NotContains(t, w.Body.String(), "new-secret")
	require.NotContains(t, w.Body.String(), "legacy-secret")
	w = httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/config", nil))
	require.Equal(t, 200, w.Code)
	require.Contains(t, w.Body.String(), `"engine_configs"`)
	require.Contains(t, w.Body.String(), `"model":"jev-latest"`)
	require.Contains(t, settings.value, "legacy-secret")
	require.Contains(t, settings.value, "new-secret")
}

func TestContentModerationProtectionHandlerPersistsAndValidates(t *testing.T) {
	gin.SetMode(gin.TestMode)
	settings := &moderationEngineSettings{value: `{"api_keys":["existing-secret"]}`}
	svc := service.NewContentModerationService(settings, nil, nil, nil, nil, nil, nil, nil)
	h := NewContentModerationHandler(svc)
	router := gin.New()
	router.PUT("/config", h.UpdateConfig)
	router.GET("/config", h.GetConfig)
	put := func(body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPut, "/config", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(w, req)
		return w
	}
	w := put(`{"protection":{"enabled":true,"failure_policy":"block","non_retryable":true,"input_scopes":["current_user","tool_arguments"],"decode_base64":true,"cache_enabled":true,"semantic_rules":[{"id":"policy","instruction":"An explicit unsafe instruction is present.","threshold":0.85}]}}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var saved service.ContentModerationConfig
	require.NoError(t, json.Unmarshal([]byte(settings.value), &saved))
	require.True(t, saved.Protection.Enabled)
	require.Equal(t, "custom", saved.Protection.InputScope)
	require.Equal(t, []string{"current_user", "tool_arguments"}, saved.Protection.InputScopes)
	require.Len(t, saved.Protection.SemanticRules, 1)
	require.Equal(t, []string{"existing-secret"}, saved.APIKeys)
	w = httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/config", nil))
	require.Contains(t, w.Body.String(), `"input_scope":"custom"`)
	require.Contains(t, w.Body.String(), `"input_scopes":["current_user","tool_arguments"]`)
	require.Contains(t, w.Body.String(), `"threshold":0.85`)
	require.NotContains(t, w.Body.String(), "existing-secret")
	before := settings.value
	w = put(`{"protection":{"enabled":true,"input_scope":"unknown"}}`)
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Equal(t, before, settings.value)
	w = put(`{"protection":{"enabled":false}}`)
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"semantic_rules":[]`)
	require.NoError(t, json.Unmarshal([]byte(settings.value), &saved))
	require.False(t, saved.Protection.Enabled)
}
