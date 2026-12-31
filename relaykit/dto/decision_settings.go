package dto

import (
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/186526/new-api/relaykit/types"
)

// DecisionSettings narrows the provider capabilities for this channel.
type DecisionSettings struct {
	Enabled          *bool    `json:"enabled,omitempty"`
	Provider         string   `json:"provider,omitempty"`
	Protocol         string   `json:"protocol,omitempty"`
	Path             string   `json:"path,omitempty"`
	Auth             string   `json:"auth,omitempty"`
	Region           string   `json:"region,omitempty"`
	Store            bool     `json:"store,omitempty"`
	AllowImages      bool     `json:"allow_images,omitempty"`
	AllowLongContext bool     `json:"allow_long_context,omitempty"`
	AllowWeb         bool     `json:"allow_web,omitempty"`
	Loss             []string `json:"loss,omitempty"`
	DecisionLimits
	Models map[string]DecisionLimits `json:"models,omitempty"`
}
type DecisionLimits struct {
	QuestionTypes []string `json:"question_types,omitempty"`
	Media         []string `json:"media,omitempty"`
	MaxQuestions  int      `json:"max_questions,omitempty"`
	MaxImages     int      `json:"max_images,omitempty"`
	Context       int      `json:"context,omitempty"`
}

// Validate checks administrator overrides before the channel becomes eligible.
func (settings *DecisionSettings) Validate() error {
	if settings == nil {
		return nil
	}
	switch settings.Protocol {
	case "", types.RelayFormatOpenAIDecisions, types.RelayFormatSystemOne, types.RelayFormatGeminiDecisions:
	default:
		return fmt.Errorf("invalid decision protocol")
	}
	switch settings.Auth {
	case "", "api-key", "bearer", "x-goog-api-key":
	default:
		return fmt.Errorf("invalid decision auth")
	}
	switch settings.Provider {
	case "", "inception", "liquid", "foundry", "baseten", "subq", "fireworks", "dynamo", "typesafe":
	default:
		return fmt.Errorf("invalid decision provider")
	}
	if path := settings.Path; path != "" {
		parsed, err := url.ParseRequestURI(path)
		if err != nil || !strings.HasPrefix(path, "/") || strings.HasPrefix(parsed.Path, "//") || strings.Contains(parsed.Path, "..") || strings.ContainsAny(parsed.Path, "?#\\ \t\r\n") || parsed.RawQuery != "" || parsed.ForceQuery {
			return fmt.Errorf("invalid decision path")
		}
	}
	if err := validateDecisionList("loss", settings.Loss, "flatten_messages", "stringify_structured_input", "stringify_descriptions", "allow_image_reordering", "omit_optional_metadata"); err != nil {
		return err
	}
	if err := settings.DecisionLimits.validate(); err != nil {
		return err
	}
	for model, limits := range settings.Models {
		if strings.TrimSpace(model) == "" || len(model) > 255 || strings.ContainsAny(model, ",\t\n\r") {
			return fmt.Errorf("invalid decision model name")
		}
		if err := limits.validate(); err != nil {
			return fmt.Errorf("decision model %s: %w", model, err)
		}
	}
	return nil
}

func (limits DecisionLimits) validate() error {
	if limits.MaxQuestions < 0 || limits.MaxImages < 0 || limits.Context < 0 {
		return fmt.Errorf("decision limits must be non-negative")
	}
	if err := validateDecisionList("media", limits.Media, "image", "audio", "video", "pdf", "document", "remote", "multipart"); err != nil {
		return err
	}
	return validateDecisionList("question_types", limits.QuestionTypes, "noul", "predicate", "choice", "score", "box", "locate", "order", "multiple", "multi_choice", "extract", "spans", "text", "number", "date", "time", "boxes", "times", "extract_text", "extract_number", "extract_date", "multi_extract_text", "multi_extract_number", "multi_extract_date")
}

func validateDecisionList(field string, values []string, allowed ...string) error {
	seen := map[string]bool{}
	for _, value := range values {
		if !slices.Contains(allowed, value) || seen[value] {
			return fmt.Errorf("invalid or duplicate decision %s value %q", field, value)
		}
		seen[value] = true
	}
	return nil
}
