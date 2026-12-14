package service

import (
	"context"
	"fmt"
	"slices"
)

// contentModerationProviderAdapter isolates each provider's request and
// response protocol from the shared channel scheduler and key rotation.
type contentModerationProviderAdapter struct {
	call               func(*ContentModerationService, context.Context, *ContentModerationConfig, string, any, *int) (*moderationAPIResult, error)
	requiresAPIKey     bool
	supportsImageInput func(*ContentModerationConfig, []string) bool
	defaultBaseURL     string
	defaultModel       string
	defaultRetryCount  int
}

var contentModerationProviderAdapters = map[string]contentModerationProviderAdapter{}

func registerContentModerationProvider(engine string, adapter contentModerationProviderAdapter) {
	if engine == "" || adapter.call == nil {
		panic("content moderation provider registration requires an engine and adapter")
	}
	if _, exists := contentModerationProviderAdapters[engine]; exists {
		panic("duplicate content moderation provider registration: " + engine)
	}
	contentModerationProviderAdapters[engine] = adapter
}

func init() {
	registerContentModerationProvider(ContentModerationEngineOpenAI, contentModerationProviderAdapter{
		call:               (*ContentModerationService).callOpenAIModeration,
		requiresAPIKey:     true,
		supportsImageInput: func(*ContentModerationConfig, []string) bool { return true },
		defaultBaseURL:     defaultContentModerationBaseURL,
		defaultModel:       defaultContentModerationModel,
		defaultRetryCount:  2,
	})
	registerContentModerationProvider(ContentModerationEngineTypeSafe, contentModerationProviderAdapter{
		call:              (*ContentModerationService).callTypeSafeModeration,
		requiresAPIKey:    true,
		defaultBaseURL:    "https://api.typesafe.ai",
		defaultModel:      "jev-latest",
		defaultRetryCount: 2,
	})
	registerContentModerationProvider(ContentModerationEngineQwen, contentModerationProviderAdapter{
		call:              (*ContentModerationService).callQwenModeration,
		requiresAPIKey:    true,
		defaultBaseURL:    "https://dashscope.aliyuncs.com/compatible-mode/v1",
		defaultModel:      "qwen-plus",
		defaultRetryCount: 2,
	})
	registerContentModerationProvider(ContentModerationEngineQwenGuard, contentModerationProviderAdapter{
		call:              (*ContentModerationService).callQwenModeration,
		requiresAPIKey:    false,
		defaultBaseURL:    "http://localhost:8000/v1",
		defaultModel:      "Qwen/Qwen3Guard-Gen-4B",
		defaultRetryCount: 2,
	})
	registerContentModerationProvider(ContentModerationEngineBailian, contentModerationProviderAdapter{
		call:              (*ContentModerationService).callQwenModeration,
		requiresAPIKey:    true,
		defaultBaseURL:    "https://dashscope.aliyuncs.com/compatible-mode/v1",
		defaultModel:      "qwen-plus",
		defaultRetryCount: 0,
	})
	registerContentModerationProvider(ContentModerationEngineAliyun, contentModerationProviderAdapter{
		call:           (*ContentModerationService).callAliyunGuardrail,
		requiresAPIKey: true,
		defaultBaseURL: "https://green-cip.cn-beijing.aliyuncs.com",
		defaultModel:   "query_security_check_pro",
		supportsImageInput: func(cfg *ContentModerationConfig, images []string) bool {
			return cfg.Model == aliyunGuardrailImageService && slices.IndexFunc(images, func(image string) bool { return !aliyunGuardrailImageURL(image) }) < 0
		},
	})
}

func (s *ContentModerationService) callModerationProvider(ctx context.Context, cfg *ContentModerationConfig, apiKey string, input any, httpStatus *int) (*moderationAPIResult, error) {
	engine := moderationEngine(cfg.Engine)
	adapter, ok := contentModerationProviderAdapters[engine]
	if !ok {
		return nil, fmt.Errorf("unsupported content moderation provider: %s", engine)
	}
	return adapter.call(s, ctx, cfg, apiKey, input, httpStatus)
}

func moderationProviderRequiresAPIKey(engine string) bool {
	adapter, ok := contentModerationProviderAdapters[moderationEngine(engine)]
	return !ok || adapter.requiresAPIKey
}

func moderationProviderRegistered(engine string) bool {
	_, ok := contentModerationProviderAdapters[engine]
	return ok
}

func moderationProviderSupportsImages(cfg *ContentModerationConfig, images []string) bool {
	if len(images) == 0 {
		return true
	}
	if cfg == nil {
		return false
	}
	adapter, ok := contentModerationProviderAdapters[moderationEngine(cfg.Engine)]
	return ok && adapter.supportsImageInput != nil && adapter.supportsImageInput(cfg, images)
}
