package common

import (
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/relaykit/decision"
	"github.com/186526/new-api/relaykit/dto"
	"slices"
	"strings"
)

type DecisionTarget struct {
	Provider, Protocol, Path, Auth, BaseURL string
}

var decisionPresets = map[string]DecisionTarget{
	"typesafe":   {"typesafe", decision.SystemOne, "/v1/systemone", "bearer", "https://api.typesafe.ai"},
	"inception":  {"inception", decision.SystemOne, "/v1/decisions", "bearer", "https://api.inceptionlabs.ai"},
	"liquid":     {"liquid", decision.SystemOne, "/decisions/v1/systemone", "bearer", "https://api.liquid.ai"},
	"foundry":    {"foundry", decision.SystemOne, "/providers/microsoft/v1/systemone", "api-key", ""},
	"baseten":    {"baseten", decision.SystemOne, "/v1/systemone", "bearer", "https://inference.baseten.co"},
	"subq":       {"subq", decision.SystemOne, "/v1/systemone", "bearer", "https://api.subq.ai"},
	"fireworks":  {"fireworks", decision.OpenAI, "/inference/v1/decisions", "bearer", "https://api.fireworks.ai"},
	"dynamo":     {"dynamo", decision.SystemOne, "/v1/systemone", "bearer", ""},
	"openai":     {"openai", decision.OpenAI, "/v1/decisions", "bearer", ""},
	"openrouter": {"openrouter", decision.SystemOne, "/v1/decisions", "bearer", ""},
	"perplexity": {"perplexity", decision.SystemOne, "/v1/decisions", "bearer", ""},
	"gemini":     {"gemini", decision.Gemini, "/v1beta/decisions", "x-goog-api-key", ""},
	"vertex":     {"vertex", decision.Gemini, "/v1beta/decisions", "vertex", ""},
}

func DecisionProvider(kind int, name string) string {
	lower := strings.ToLower(name)
	jev := IsSystemOneModel(lower)
	switch kind {
	case constant.ChannelTypeTypeSafe:
		return "typesafe"
	case constant.ChannelTypeSystemOneCompatible:
		return "compatible"
	case constant.ChannelTypeOpenAI:
		if jev {
			return "typesafe"
		}
		return "openai"
	case constant.ChannelTypeVertexAi:
		return "vertex"
	case constant.ChannelTypeGemini:
		return "gemini"
	case constant.ChannelCloudflare:
		return "cloudflare"
	case constant.ChannelTypePerplexity:
		return "perplexity"
	case constant.ChannelTypeOpenRouter:
		return "openrouter"
	case constant.ChannelTypeVLLM:
		return "vllm"
	case constant.ChannelTypeNewAPI:
		return "newapi"
	case constant.ChannelTypeAdvancedCustom:
		return "advancedcustom"
	}
	return ""
}
func DecisionOnly(name string) bool {
	lower := strings.ToLower(name)
	return IsSystemOneModel(lower) || strings.Contains(lower, "/jev-") || strings.HasPrefix(lower, "clef-") || strings.Contains(lower, "/clef-") || strings.HasPrefix(lower, "gemini-decision-") || strings.Contains(lower, "mercury-decide") || strings.HasPrefix(lower, "pplx-decider-")
}
func KnownDecision(name string) bool {
	return DecisionOnly(name) || strings.HasPrefix(name, "gpt-6-luna") || strings.Contains(name, "/gpt-6-luna")
}
func LegacyDecisionTarget(kind int, name string, cfg *dto.DecisionSettings, internal bool) (DecisionTarget, bool) {
	if internal && kind == constant.ChannelTypeOpenAI && cfg == nil && !KnownDecision(name) {
		return decisionPresets["typesafe"], true
	}
	return ResolveDecisionTarget(kind, name, cfg)
}
func ResolveDecisionTarget(kind int, name string, cfg *dto.DecisionSettings) (DecisionTarget, bool) {
	provider := DecisionProvider(kind, name)
	if provider == "" || cfg != nil && cfg.Enabled != nil && !*cfg.Enabled {
		return DecisionTarget{}, false
	}
	if kind != constant.ChannelTypeTypeSafe && kind != constant.ChannelTypeSystemOneCompatible && !KnownDecision(name) {
		if cfg == nil {
			return DecisionTarget{}, false
		}
		if _, ok := cfg.Models[name]; !ok && (cfg.Enabled == nil || len(cfg.Models) > 0) {
			return DecisionTarget{}, false
		}
	}
	if kind == constant.ChannelTypeSystemOneCompatible && cfg != nil && cfg.Provider != "" {
		provider = cfg.Provider
	}
	target, ok := decisionPresets[provider]
	if !ok {
		target = DecisionTarget{Provider: provider, Protocol: decision.SystemOne, Auth: "bearer", Path: "/v1/systemone"}
		if strings.Contains(name, "gpt-6-luna") {
			target.Protocol = decision.OpenAI
			target.Path = "/v1/decisions"
		}
	}
	if cfg != nil {
		if cfg.Protocol != "" && target.Protocol != cfg.Protocol {
			target.Protocol = cfg.Protocol
			target.Path = map[string]string{decision.OpenAI: "/v1/decisions", decision.SystemOne: "/v1/systemone", decision.Gemini: "/v1beta/decisions"}[cfg.Protocol]
			if provider == "fireworks" {
				target.Path = "/inference" + target.Path
			}
		}
		if cfg.Path != "" {
			target.Path = cfg.Path
		}
		if cfg.Auth != "" {
			target.Auth = cfg.Auth
		}
	}
	return target, target.Path != "" && strings.HasPrefix(target.Path, "/") && !strings.ContainsAny(target.Path, "?#\\") && !strings.Contains(target.Path, "..")
}

func DecisionModelLimits(setting dto.ChannelSettings, name, actual string) dto.DecisionLimits {
	caps := dto.DecisionLimits{MaxImages: setting.ImageLimitForModel(actual, name)}
	cfg := setting.Decision
	if cfg == nil {
		return caps
	}
	for _, limits := range []dto.DecisionLimits{cfg.DecisionLimits, cfg.Models[name], cfg.Models[actual]} {
		caps.MaxQuestions = LowerDecisionLimit(caps.MaxQuestions, limits.MaxQuestions)
		caps.MaxImages = LowerDecisionLimit(caps.MaxImages, limits.MaxImages)
		caps.Context = LowerDecisionLimit(caps.Context, limits.Context)
		caps.QuestionTypes = decisionIntersection(caps.QuestionTypes, limits.QuestionTypes)
		caps.Media = decisionIntersection(caps.Media, limits.Media)
	}
	return caps
}
func LowerDecisionLimit(first, second int) int {
	if first == 0 || second == 0 {
		return max(first, second)
	}
	return min(first, second)
}
func decisionIntersection(current, next []string) []string {
	if len(next) == 0 {
		return current
	}
	if len(current) == 0 {
		return next
	}
	result := slices.DeleteFunc(slices.Clone(current), func(item string) bool { return !slices.Contains(next, item) })
	if len(result) == 0 {
		return []string{"none"}
	}
	return result
}
