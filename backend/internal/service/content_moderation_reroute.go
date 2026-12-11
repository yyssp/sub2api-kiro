package service

import (
	"context"
	"fmt"
	"slices"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

type ContentModerationRerouteTarget struct {
	GroupID int64 `json:"group_id,omitempty"`
}

func (target ContentModerationRerouteTarget) Valid() bool {
	return target.GroupID > 0
}

func (cfg *ContentModerationConfig) synchronous() bool {
	return cfg.Mode == ContentModerationModePreBlock || cfg.Mode == ContentModerationModeReroute
}

func (cfg *ContentModerationConfig) hasModerationCredentials() bool {
	return cfg.Engine == ContentModerationEngineQwenGuard || len(cfg.apiKeys()) > 0
}

func (cfg *ContentModerationConfig) rerouteTarget(input ContentModerationCheckInput) ContentModerationRerouteTarget {
	if cfg.Mode == ContentModerationModeReroute && !cfg.AllGroups && len(cfg.GroupIDs) > 0 && input.AllowReroute && !input.riskControlLogOnly &&
		cfg.Reroute.Valid() && !slices.Contains(cfg.GroupIDs, cfg.Reroute.GroupID) {
		return cfg.Reroute
	}
	return ContentModerationRerouteTarget{}
}

func (cfg *ContentModerationConfig) hitAction(input ContentModerationCheckInput, blockAction string) string {
	if cfg.rerouteTarget(input).Valid() {
		return ContentModerationActionReroute
	}
	return blockAction
}

func (s *ContentModerationService) validateRerouteScope(ctx context.Context, cfg *ContentModerationConfig) error {
	if cfg.AllGroups || len(cfg.GroupIDs) == 0 {
		return infraerrors.BadRequest("INVALID_MODERATION_REROUTE_SCOPE", "命中转移模式必须选择指定审核分组，不能启用全部分组")
	}
	if !cfg.Reroute.Valid() {
		return infraerrors.BadRequest("INVALID_MODERATION_REROUTE", "请选择转移目标分组")
	}
	if slices.Contains(cfg.GroupIDs, cfg.Reroute.GroupID) {
		return infraerrors.BadRequest("INVALID_MODERATION_REROUTE_SCOPE", "转移目标分组不能同时作为审核源分组")
	}
	target, err := s.ModerationRerouteGroup(ctx, cfg.Reroute.GroupID)
	if err != nil {
		return err
	}
	for _, sourceID := range cfg.GroupIDs {
		source, err := s.groupRepo.GetByIDLite(ctx, sourceID)
		if err != nil {
			return err
		}
		if source == nil || (source.Platform != target.Platform && source.Platform != PlatformComposite) {
			return infraerrors.BadRequest("INVALID_MODERATION_REROUTE_PLATFORM", "审核源分组与转移目标分组的平台必须兼容")
		}
	}
	return nil
}

func (s *ContentModerationService) ModerationRerouteGroup(ctx context.Context, groupID int64) (*Group, error) {
	if s == nil || s.groupRepo == nil {
		return nil, ErrGroupNotFound
	}
	group, err := s.groupRepo.GetByIDLite(ctx, groupID)
	if err != nil {
		return nil, err
	}
	if group == nil || !group.IsActive() || group.Platform == PlatformComposite {
		return nil, infraerrors.BadRequest("INVALID_MODERATION_REROUTE_GROUP", "请选择启用的单平台分组")
	}
	if group.SecurityPolicyEnabled {
		return nil, infraerrors.BadRequest("INVALID_MODERATION_REROUTE_GROUP", "启用分组安全拦截的分组不能作为转移目标")
	}
	return group, nil
}

type moderationRerouteContextKey struct{}

type moderationReroute struct {
	group *Group
}

func WithModerationReroute(ctx context.Context, group *Group) context.Context {
	return context.WithValue(ctx, moderationRerouteContextKey{}, moderationReroute{group: group})
}

func moderationRerouteFromContext(ctx context.Context) (moderationReroute, bool) {
	route, ok := ctx.Value(moderationRerouteContextKey{}).(moderationReroute)
	return route, ok && route.group != nil && route.group.ID > 0
}

func ModerationRerouteActive(ctx context.Context) bool {
	_, active := moderationRerouteFromContext(ctx)
	return active
}

func ModerationRerouteSessionKey(ctx context.Context, key string) string {
	if route, ok := moderationRerouteFromContext(ctx); ok && key != "" {
		return fmt.Sprintf("moderation:%d:%s", route.group.ID, key)
	}
	return key
}

func (target moderationReroute) includesAccount(account *Account) bool {
	if account == nil {
		return false
	}
	return (!target.group.RequirePrivacySet || account.IsPrivacySet()) &&
		openAIStickyAccountMatchesGroup(account, &target.group.ID)
}

func moderationRerouteAccounts(ctx context.Context, repo AccountRepository, platform string, mixed bool) ([]Account, bool, error) {
	target, active := moderationRerouteFromContext(ctx)
	if !active {
		return nil, false, nil
	}
	if repo == nil {
		return nil, true, ErrNoAvailableAccounts
	}
	platforms := []string{platform}
	if mixed {
		platforms = append(platforms, PlatformAntigravity)
	}
	accounts, err := repo.ListSchedulableByGroupIDAndPlatforms(ctx, target.group.ID, platforms)
	accounts = slices.DeleteFunc(accounts, func(account Account) bool {
		return !target.includesAccount(&account) || !slices.Contains(platforms, account.Platform) ||
			(mixed && account.Platform == PlatformAntigravity && !account.IsMixedSchedulingEnabled())
	})
	return accounts, true, err
}
