package handler

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/securityaudit"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

type rerouteGroupRepo struct {
	service.GroupRepository
	group *service.Group
}

func (repo rerouteGroupRepo) GetByIDLite(_ context.Context, id int64) (*service.Group, error) {
	if repo.group.ID != id {
		return nil, service.ErrGroupNotFound
	}
	return repo.group, nil
}

func TestSecurityAuditRerouteRechecksDestinationAndPreservesSource(t *testing.T) {
	source := &service.Group{ID: 1, Status: service.StatusActive, Platform: service.PlatformOpenAI}
	target := &service.Group{ID: 2, Status: service.StatusActive, Platform: service.PlatformOpenAI}
	apiKey := &service.APIKey{ID: 42, Group: source, GroupID: &source.ID}
	cfg := service.ContentModerationConfig{
		Enabled: true, Mode: service.ContentModerationModeReroute,
		GroupIDs: []int64{source.ID}, Reroute: service.ContentModerationRerouteTarget{GroupID: target.ID},
		BlockedKeywords: []string{"blocked"}, KeywordBlockingMode: service.ContentModerationKeywordModeKeywordOnly,
	}
	raw, err := json.Marshal(cfg)
	require.NoError(t, err)
	settings := &contentModerationHandlerSettingRepo{values: map[string]string{
		service.SettingKeyRiskControlEnabled:      "true",
		service.SettingKeyContentModerationConfig: string(raw),
	}}
	moderation := service.NewContentModerationService(settings, &contentModerationHandlerTestRepo{}, nil,
		rerouteGroupRepo{group: target}, nil, nil, nil, nil)
	h := &OpenAIGatewayHandler{
		contentModerationService: moderation,
		securityAuditCoordinator: securityaudit.NewCoordinator(securityaudit.NewLegacyModerationAdapter(moderation), nil),
	}
	subject := middleware2.AuthSubject{}
	request := keywordSessionAuditContext(t, "session")
	decision := h.checkReroutableSecurityAudit(request, nil, apiKey, subject, service.ContentModerationProtocolOpenAIResponses, "gpt-5",
		[]byte(`{"model":"gpt-5","input":"blocked"}`))
	require.True(t, decision.AllowNextStage)
	require.True(t, service.ModerationRerouteActive(request.Request.Context()))
	require.Equal(t, source.ID, *apiKey.GroupID)

	request = keywordSessionAuditContext(t, "continuation")
	decision = h.checkReroutableSecurityAudit(request, nil, apiKey, subject, service.ContentModerationProtocolOpenAIResponses, "gpt-5",
		[]byte(`{"model":"gpt-5","input":"blocked","previous_response_id":"resp_old"}`))
	require.False(t, decision.AllowNextStage)
	require.False(t, service.ModerationRerouteActive(request.Request.Context()))

	target.SecurityPolicyEnabled = true
	request = keywordSessionAuditContext(t, "new-session")
	decision = h.checkReroutableSecurityAudit(request, nil, apiKey, subject, service.ContentModerationProtocolOpenAIResponses, "gpt-5",
		[]byte(`{"model":"gpt-5","input":"blocked"}`))
	require.False(t, decision.AllowNextStage)
	require.False(t, service.ModerationRerouteActive(request.Request.Context()))
}
