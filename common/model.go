package common

import "strings"

var (
	// OpenAIResponseOnlyModels is a list of models that are only available for OpenAI responses.
	OpenAIResponseOnlyModels = []string{
		"o3-pro",
		"o3-deep-research",
		"o4-mini-deep-research",
	}
	ImageGenerationModels = []string{
		"dall-e-3",
		"dall-e-2",
		"prefix:dall-e", // Deprecated upstream models; retained for compatible routes.
		"gpt-image-",
		"qwen-image",
		"z-image",
		"wan2.7-image-pro",
		"wan2.7-image",
		"wan2.6-image",
		"wan2.6-t2i",
		"wan2.5-t2i-preview",
		"wan2.2-t2i-flash",
		"wan2.2-t2i-plus",
		"wanx2.1-t2i-turbo",
		"wanx2.1-t2i-plus",
		"wanx2.0-t2i-turbo",
		"prefix:imagen-",
		"flux-",
		"flux.1-",
	}
	VideoGenerationModels = []string{
		// Veo submits through the task relay, which polls a long-running
		// operation; no text converter builds that body.
		"prefix:veo-",
	}
)

func IsOpenAIResponseOnlyModel(modelName string) bool {
	for _, m := range OpenAIResponseOnlyModels {
		if strings.Contains(modelName, m) {
			return true
		}
	}
	return false
}

func IsImageGenerationModel(modelName string) bool {
	return matchesModelName(modelName, ImageGenerationModels)
}

func IsVideoGenerationModel(modelName string) bool {
	return matchesModelName(modelName, VideoGenerationModels)
}

// matchesModelName reports whether modelName contains one of the patterns, or
// starts with one that the "prefix:" marker turns into a prefix rule. The
// patterns are lower case, so the name is folded first.
func matchesModelName(modelName string, patterns []string) bool {
	modelName = strings.ToLower(modelName)
	for _, pattern := range patterns {
		if prefix, ok := strings.CutPrefix(pattern, "prefix:"); ok {
			if strings.HasPrefix(modelName, prefix) {
				return true
			}
			continue
		}
		if strings.Contains(modelName, pattern) {
			return true
		}
	}
	return false
}
