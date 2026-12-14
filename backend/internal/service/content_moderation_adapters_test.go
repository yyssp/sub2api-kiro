package service

import "testing"

func TestContentModerationProviderAdaptersRegistered(t *testing.T) {
	for engine, requiresAPIKey := range map[string]bool{
		ContentModerationEngineOpenAI:    true,
		ContentModerationEngineTypeSafe:  true,
		ContentModerationEngineQwen:      true,
		ContentModerationEngineQwenGuard: false,
		ContentModerationEngineBailian:   true,
		ContentModerationEngineAliyun:    true,
	} {
		adapter, ok := contentModerationProviderAdapters[engine]
		if !ok || adapter.call == nil {
			t.Errorf("provider %q has no protocol adapter", engine)
			continue
		}
		if adapter.requiresAPIKey != requiresAPIKey {
			t.Errorf("provider %q requiresAPIKey = %t, want %t", engine, adapter.requiresAPIKey, requiresAPIKey)
		}
	}
	if !moderationProviderSupportsImages(&ContentModerationConfig{Engine: ContentModerationEngineOpenAI}, []string{"https://example.test/image.png"}) {
		t.Error("OpenAI adapter should accept image inputs")
	}
	if moderationProviderSupportsImages(&ContentModerationConfig{Engine: ContentModerationEngineAliyun, Model: "query_security_check_pro"}, []string{"https://example.test/image.png"}) {
		t.Error("Aliyun adapter should only accept images for a supporting service")
	}
	for _, engine := range []string{"", "unknown-provider"} {
		if validModerationChannelEngine(engine) {
			t.Errorf("invalid channel engine %q was accepted", engine)
		}
	}
}
