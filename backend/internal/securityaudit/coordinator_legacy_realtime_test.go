package securityaudit

import (
	"context"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

type realtimeLegacySettings struct {
	service.SettingRepository
}

func (realtimeLegacySettings) GetMultiple(context.Context, []string) (map[string]string, error) {
	return map[string]string{
		service.SettingKeyRiskControlEnabled:      "true",
		service.SettingKeyContentModerationConfig: `{"enabled":true,"mode":"pre_block","keyword_blocking_mode":"keyword_and_api","protection":{"enabled":true,"failure_policy":"block","input_scope":"current_user"}}`,
	}, nil
}

func (s realtimeLegacySettings) GetValue(ctx context.Context, key string) (string, error) {
	values, err := s.GetMultiple(ctx, nil)
	return values[key], err
}

type realtimeLegacyRepository struct {
	service.ContentModerationRepository
}

func (*realtimeLegacyRepository) CreateLog(context.Context, *service.ContentModerationLog) error {
	return nil
}

func (*realtimeLegacyRepository) CleanupExpiredLogs(context.Context, time.Time, time.Time) (*service.ContentModerationCleanupResult, error) {
	return nil, nil
}

func TestLegacyAdapterRetainsRealtimeScopeThroughRequestClone(t *testing.T) {
	moderation := service.NewContentModerationService(realtimeLegacySettings{}, &realtimeLegacyRepository{}, nil, nil, nil, nil, nil, nil)
	adapter := NewLegacyModerationAdapter(moderation)
	request := Request{
		Protocol: service.ContentModerationProtocolOpenAIResponses,
		Provider: service.PlatformOpenAI,
		Body:     []byte(`{"instructions":"Session-only instructions"}`),
	}
	httpDecision, err := adapter.Check(context.Background(), request)
	require.NoError(t, err)
	require.True(t, httpDecision.Blocked)
	require.Equal(t, "moderation_input_incomplete", httpDecision.ErrorCode)
	request.RealtimeEvent = true
	cloned := request.Clone()
	require.True(t, cloned.RealtimeEvent)
	decision, err := adapter.Check(context.Background(), cloned)
	require.NoError(t, err)
	require.True(t, decision.Allowed)
	require.False(t, decision.Blocked)
}
