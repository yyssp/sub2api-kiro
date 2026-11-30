package service

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strconv"
	"strings"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

type SecurityPolicyBuiltinKeyword struct {
	Keyword  string `json:"keyword"`
	Category string `json:"category"`
	Enabled  bool   `json:"enabled"`
}

type SecurityPolicyBuiltinUpdate struct {
	Keyword string `json:"keyword"`
	Enabled *bool  `json:"enabled"`
}

func securityPolicyBuiltinSettingKey(keyword string) string {
	return fmt.Sprintf("security_policy_builtin_%x", sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(keyword)))))
}

func (s *SecurityPolicyService) ListBuiltinKeywords(ctx context.Context) ([]SecurityPolicyBuiltinKeyword, error) {
	seeds := SecurityPolicyBuiltinKeywords()
	keys := make([]string, 0, len(seeds))
	for _, seed := range seeds {
		keys = append(keys, securityPolicyBuiltinSettingKey(seed.Keyword))
	}
	values := map[string]string{}
	if s != nil && s.settingRepo != nil {
		var err error
		values, err = s.settingRepo.GetMultiple(ctx, keys)
		if err != nil {
			return nil, err
		}
	}
	result := make([]SecurityPolicyBuiltinKeyword, 0, len(seeds))
	for _, seed := range seeds {
		enabled := true
		if raw, exists := values[securityPolicyBuiltinSettingKey(seed.Keyword)]; exists {
			var err error
			enabled, err = strconv.ParseBool(raw)
			if err != nil {
				return nil, fmt.Errorf("invalid builtin keyword setting for %q", seed.Keyword)
			}
		}
		result = append(result, SecurityPolicyBuiltinKeyword{Keyword: seed.Keyword, Category: seed.Category, Enabled: enabled})
	}
	return result, nil
}

func (s *SecurityPolicyService) UpdateBuiltinKeywords(ctx context.Context, updates []SecurityPolicyBuiltinUpdate) error {
	if len(updates) == 0 || len(updates) > len(SecurityPolicyBuiltinKeywords()) {
		return infraerrors.BadRequest("INVALID_BUILTIN_KEYWORDS", fmt.Sprintf("provide between 1 and %d builtin keyword changes", len(SecurityPolicyBuiltinKeywords())))
	}
	known := make(map[string]bool)
	for _, seed := range SecurityPolicyBuiltinKeywords() {
		known[seed.Keyword] = true
	}
	values := make(map[string]string, len(updates))
	for _, update := range updates {
		if !known[update.Keyword] || update.Enabled == nil {
			return infraerrors.BadRequest("INVALID_BUILTIN_KEYWORDS", "each change requires a known builtin keyword and enabled boolean")
		}
		key := securityPolicyBuiltinSettingKey(update.Keyword)
		if _, exists := values[key]; exists {
			return infraerrors.BadRequest("INVALID_BUILTIN_KEYWORDS", "duplicate builtin keyword")
		}
		values[key] = strconv.FormatBool(*update.Enabled)
	}
	if s == nil || s.settingRepo == nil {
		return fmt.Errorf("builtin keyword settings unavailable")
	}
	s.builtinConfigMu.Lock()
	defer s.builtinConfigMu.Unlock()
	if err := s.settingRepo.SetMultiple(ctx, values); err != nil {
		return err
	}
	s.refreshSnapshotAsync()
	return nil
}
