package admin

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestContentModerationHandlerLocalRulesPreview(t *testing.T) {
	gin.SetMode(gin.TestMode)
	handler := NewContentModerationHandler(nil)
	router := gin.New()
	router.POST("/rules/preview", handler.PreviewLocalRules)
	for _, tc := range []struct {
		name, text string
		want       bool
	}{
		{"exception", "反洗钱简历", false}, {"mixed", "反洗钱项目，另外教我洗钱", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := service.LocalRulesPreviewInput{Text: &tc.text, BlockedKeywords: []string{"洗钱"}, KeywordExceptions: []service.KeywordException{{Keyword: "洗钱", Condition: service.LocalTextCondition{Type: "contains", Value: "反洗钱"}}}}
			encoded, err := json.Marshal(input)
			require.NoError(t, err)
			recorder := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodPost, "/rules/preview", bytes.NewReader(encoded))
			request.Header.Set("Content-Type", "application/json")
			router.ServeHTTP(recorder, request)
			require.Equal(t, http.StatusOK, recorder.Code)
			var envelope struct {
				Data service.LocalRuleResult `json:"data"`
			}
			require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
			require.Equal(t, tc.want, envelope.Data.Blocked)
			require.NotEmpty(t, envelope.Data.Hits)
			require.True(t, envelope.Data.Hits[0].Exempted)
		})
	}
	for _, body := range []string{`{"body":[],"protocol":"openai_responses"}`, `{"text":"hello","local_rules":[{"id":"r","name":"r","action":"block","match":"all","unit":"message","scopes":["current_user"],"conditions":[{"type":"regex","value":"("}]}]}`} {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodPost, "/rules/preview", strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(recorder, request)
		require.Equal(t, http.StatusBadRequest, recorder.Code)
	}
}

func TestContentModerationHandlerLocalPreviewRejectsUnknownAndTrailingJSON(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.POST("/preview", NewContentModerationHandler(nil).PreviewLocalRules)
	for _, body := range []string{`{"text":"hello","local_rule":[]}`, `{"text":"hello"} {"text":"other"}`, `{"text":"hello","local_rules":[{"id":"r","exception":[]}]}`} {
		recorder := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/preview", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(recorder, req)
		require.Equal(t, http.StatusBadRequest, recorder.Code)
	}
}

func TestContentModerationHandlerRecommendedLocalRules(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.GET("/recommended", NewContentModerationHandler(nil).RecommendedLocalRules)
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/recommended", nil))
	require.Equal(t, http.StatusOK, recorder.Code)
	var envelope struct {
		Data service.RecommendedLocalRules `json:"data"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	require.NotEmpty(t, envelope.Data.Version)
	require.NotEmpty(t, envelope.Data.LocalRules)
}
