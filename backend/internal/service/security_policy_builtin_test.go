//go:build unit

package service

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

type builtinSettingsFailure struct {
	SettingRepository
	readErr, writeErr error
}

func (r *builtinSettingsFailure) GetMultiple(ctx context.Context, keys []string) (map[string]string, error) {
	if r.readErr != nil {
		return nil, r.readErr
	}
	return r.SettingRepository.GetMultiple(ctx, keys)
}
func (r *builtinSettingsFailure) SetMultiple(ctx context.Context, values map[string]string) error {
	if r.writeErr != nil {
		return r.writeErr
	}
	return r.SettingRepository.SetMultiple(ctx, values)
}
func builtinChange(keyword string, enabled bool) SecurityPolicyBuiltinUpdate {
	return SecurityPolicyBuiltinUpdate{Keyword: keyword, Enabled: &enabled}
}
func builtinService(repo SettingRepository, custom *securityPolicyTestKeywordRepo) *SecurityPolicyService {
	if custom == nil {
		custom = &securityPolicyTestKeywordRepo{}
	}
	return NewSecurityPolicyService(nil, custom, nil, nil, repo, nil, nil)
}
func TestSecurityPolicyBuiltinSelectionPersistsAndControlsEveryProtocol(t *testing.T) {
	ctx := context.Background()
	repo := &contentModerationTestSettingRepo{}
	svc := builtinService(repo, &securityPolicyTestKeywordRepo{})
	words, err := svc.ListBuiltinKeywords(ctx)
	require.NoError(t, err)
	require.Len(t, words, 126)
	for _, word := range words {
		require.True(t, word.Enabled)
	}
	cases := []struct{ platform, protocol, body string }{
		{PlatformAnthropic, ContentModerationProtocolAnthropicMessages, `{"messages":[{"role":"user","content":"破解教程"}]}`},
		{PlatformGemini, ContentModerationProtocolGemini, `{"contents":[{"role":"user","parts":[{"text":"破解教程"}]}]}`},
		{PlatformOpenAI, ContentModerationProtocolOpenAIChat, `{"messages":[{"role":"user","content":"破解教程"}]}`},
		{PlatformOpenAI, ContentModerationProtocolOpenAIResponses, `{"input":"破解教程"}`},
	}
	check := func(wantAllowed bool) {
		for _, tc := range cases {
			key := securityPolicyTestAPIKey(true)
			key.Group.Platform = tc.platform
			verdict := svc.EvaluateRequest(ctx, nil, SecurityPolicyRequest{APIKey: key, Protocol: tc.protocol, Body: []byte(tc.body)})
			require.Equal(t, wantAllowed, verdict.Allowed, tc.protocol)
		}
	}
	check(false)
	require.NoError(t, svc.UpdateBuiltinKeywords(ctx, []SecurityPolicyBuiltinUpdate{builtinChange("破解教程", false)}))
	check(true)
	svc = builtinService(repo, &securityPolicyTestKeywordRepo{})
	check(true)
	require.NoError(t, svc.UpdateBuiltinKeywords(ctx, []SecurityPolicyBuiltinUpdate{builtinChange("破解教程", true)}))
	check(false)
}
func TestSecurityPolicyBuiltinDisableAllKeepsCustomScope(t *testing.T) {
	ctx := context.Background()
	repo := &contentModerationTestSettingRepo{}
	custom := &securityPolicyTestKeywordRepo{words: []SecurityPolicyKeyword{
		{Keyword: "破解教程", Category: "custom", Enabled: true, GroupID: securityPolicyInt64Ptr(9)},
		{Keyword: "全局自定义", Category: "custom", Enabled: true},
	}}
	svc := builtinService(repo, custom)
	updates := []SecurityPolicyBuiltinUpdate{}
	for _, seed := range SecurityPolicyBuiltinKeywords() {
		updates = append(updates, builtinChange(seed.Keyword, false))
	}
	require.NoError(t, svc.UpdateBuiltinKeywords(ctx, updates))
	snapshot := svc.keywordSnapshot(ctx)
	_, _, hit := snapshot.Match(9, "破解教程")
	require.True(t, hit)
	_, _, hit = snapshot.Match(10, "破解教程")
	require.False(t, hit)
	_, _, hit = snapshot.Match(10, "全局自定义")
	require.True(t, hit)
	for _, seed := range SecurityPolicyBuiltinKeywords() {
		_, _, hit = snapshot.Match(10, seed.Keyword)
		require.False(t, hit, seed.Keyword)
	}
}
func TestSecurityPolicyBuiltinInvalidAndFailedWritesAreAtomic(t *testing.T) {
	ctx := context.Background()
	repo := &contentModerationTestSettingRepo{}
	wrapper := &builtinSettingsFailure{SettingRepository: repo}
	svc := builtinService(wrapper, nil)
	for _, changes := range [][]SecurityPolicyBuiltinUpdate{
		nil, {{Keyword: "破解教程"}}, {builtinChange("unknown", false)},
		{builtinChange("破解教程", false), builtinChange("破解教程", true)},
		{builtinChange("破解教程", false), builtinChange("unknown", false)},
	} {
		require.Error(t, svc.UpdateBuiltinKeywords(ctx, changes))
		require.Empty(t, repo.values)
	}
	wrapper.writeErr = errors.New("write unavailable")
	require.Error(t, svc.UpdateBuiltinKeywords(ctx, []SecurityPolicyBuiltinUpdate{builtinChange("破解教程", false)}))
	require.Empty(t, repo.values)
}
func TestSecurityPolicyBuiltinSnapshotFailurePreservesDisabledSelection(t *testing.T) {
	ctx := context.Background()
	repo := &contentModerationTestSettingRepo{}
	wrapper := &builtinSettingsFailure{SettingRepository: repo}
	svc := builtinService(wrapper, nil)
	require.NoError(t, svc.UpdateBuiltinKeywords(ctx, []SecurityPolicyBuiltinUpdate{builtinChange("破解教程", false)}))
	_, _, hit := svc.keywordSnapshot(ctx).Match(9, "破解教程")
	require.False(t, hit)
	wrapper.readErr = errors.New("read unavailable")
	svc.refreshSnapshotAsync()
	_, _, hit = svc.keywordSnapshot(ctx).Match(9, "破解教程")
	require.False(t, hit)
	_, err := svc.ListBuiltinKeywords(ctx)
	require.Error(t, err)
	wrapper.readErr = nil
	require.NoError(t, repo.Set(ctx, securityPolicyBuiltinSettingKey("破解教程"), "broken"))
	svc.refreshSnapshotAsync()
	_, _, hit = svc.keywordSnapshot(ctx).Match(9, "破解教程")
	require.False(t, hit)
	_, err = svc.ListBuiltinKeywords(ctx)
	require.Error(t, err)
}
