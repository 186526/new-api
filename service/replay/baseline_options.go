package replay

import (
	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	"github.com/QuantumNous/new-api/relaykit/types"
)

// Only scalars resolved for this model cross the process boundary. In
// particular the runner never needs a channel, configuration file or database.
type baselineOptions struct {
	ClaudeThinking bool
	ClaudeBudget   float64
	ClaudeMax      *int
	GeminiThinking bool
	GeminiBudget   float64
	Signature      bool
	Reasoning      bool
	Imagine        bool
	JSONSchema     bool
	Safety         map[string]string
	ThinkingSuffix bool
	EffortTail     bool
	Cache          bool
	OpenRouter     bool
	LossPolicy     types.ConversionLossPolicy
}

func resolvedOptions(options *convmeta.Options, model string) baselineOptions {
	if options == nil {
		return baselineOptions{}
	}
	settings := baselineOptions{
		ClaudeThinking: options.Claude.ThinkingAdapterEnabled,
		ClaudeBudget:   options.Claude.ThinkingAdapterBudgetTokensPercentage,
		GeminiThinking: options.Gemini.ThinkingAdapterEnabled,
		GeminiBudget:   options.Gemini.ThinkingAdapterBudgetTokensPercentage,
		Signature:      options.Gemini.FunctionCallThoughtSignatureEnabled,
		Reasoning:      options.Gemini.ReplayReasoningAsThought,
		Imagine:        options.Gemini.SupportsImagineModel(model),
		JSONSchema:     options.Gemini.SupportsJSONSchemaModel(model),
		ThinkingSuffix: options.ShouldPreserveThinkingSuffix(model),
		EffortTail:     options.ShouldPreserveEffortTail(model),
		Cache:          options.CacheControlPassthrough,
		OpenRouter:     options.OpenRouterDialect,
		LossPolicy:     options.EffectiveToolLossPolicy(),
		Safety:         make(map[string]string),
	}
	if tokens, ok := options.Claude.DefaultMaxTokensFor(model); ok {
		settings.ClaudeMax = &tokens
	}
	for _, category := range []string{"HARM_CATEGORY_HARASSMENT", "HARM_CATEGORY_HATE_SPEECH", "HARM_CATEGORY_SEXUALLY_EXPLICIT", "HARM_CATEGORY_DANGEROUS_CONTENT"} {
		settings.Safety[category] = options.Gemini.SafetySettingFor(category)
	}
	return settings
}

func (settings baselineOptions) values() *convmeta.Options {
	options := &convmeta.Options{
		Claude: convmeta.ClaudeOptions{
			ThinkingAdapterEnabled:                settings.ClaudeThinking,
			ThinkingAdapterBudgetTokensPercentage: settings.ClaudeBudget,
		},
		Gemini: convmeta.GeminiOptions{
			ThinkingAdapterEnabled:                settings.GeminiThinking,
			ThinkingAdapterBudgetTokensPercentage: settings.GeminiBudget,
			FunctionCallThoughtSignatureEnabled:   settings.Signature,
			ReplayReasoningAsThought:              settings.Reasoning,
			SupportsImagine:                       func(string) bool { return settings.Imagine },
			SupportsJSONSchema:                    func(string) bool { return settings.JSONSchema },
			SafetySetting:                         func(category string) string { return settings.Safety[category] },
		},
		PreserveThinkingSuffix:  func(string) bool { return settings.ThinkingSuffix },
		PreserveEffortTail:      func(string) bool { return settings.EffortTail },
		ToolLossPolicy:          settings.LossPolicy,
		CacheControlPassthrough: settings.Cache,
		OpenRouterDialect:       settings.OpenRouter,
	}
	if settings.ClaudeMax != nil {
		options.Claude.DefaultMaxTokens = func(string) int { return *settings.ClaudeMax }
	}
	return options
}
