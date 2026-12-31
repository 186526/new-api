package hookjs

import (
	"encoding/json"
	"errors"
	"slices"

	"github.com/186526/new-api/relaykit/decision"
	"github.com/tidwall/gjson"
)

// ValidateDecisionTool accepts a text-only subset. This also rules out
// forwarding URLs, data retention options or provider tools on a child's key.
func ValidateDecisionTool(raw json.RawMessage) error {
	if len(raw) > MaxToolBytes {
		return errors.New("decision arguments exceed tool limit")
	}
	request, err := decision.Parse(decision.OpenAI, raw)
	if err != nil {
		return err
	}
	if !toolFields(raw, "input", "model", "questions") || gjson.ParseBytes(request.Input.Value).Type != gjson.String {
		return errors.New("expected a text decision")
	}
	if len(request.Questions) > 32 {
		return errors.New("too many decision questions")
	}
	// Envelope, usage counters (including cache detail), and response model.
	size := 768 + escapedLength(request.Model)
	for _, question := range request.Questions {
		bound, err := questionResponseBound(question)
		if err != nil {
			return err
		}
		size += bound
	}
	if size > MaxToolBytes {
		return errors.New("decision response may exceed tool limit")
	}
	return nil
}

func toolFields(raw []byte, names ...string) bool {
	valid := true
	gjson.ParseBytes(raw).ForEach(func(key, _ gjson.Result) bool {
		valid = slices.Contains(names, key.String())
		return valid
	})
	return valid
}

func escapedLength(value any) int {
	encoded, _ := json.Marshal(value)
	return len(encoded)
}

// Each bound includes punctuation, keys, and 24 bytes per finite number.
// Count the largest possible selected value as well as the full distribution.
func questionResponseBound(question decision.DecisionQuestion) (int, error) {
	if gjson.ParseBytes(question.Instructions).Type != gjson.String {
		return 0, errors.New("decision instructions must be text")
	}
	keys := []string{"name", "type", "instructions"}
	size := 192 + escapedLength(question.Name)
	switch question.Kind {
	case "choice":
		keys = append(keys, "choices")
		if len(question.Choices) > 32 {
			return 0, errors.New("too many decision choices")
		}
		longest := 0
		for _, option := range gjson.GetBytes(question.Raw, "choices").Array() {
			if !toolFields([]byte(option.Raw), "value", "description") {
				return 0, errors.New("unsupported choice fields")
			}
			length := escapedLength(option.Get("value").Value())
			longest = max(longest, length)
			size += 64 + length
		}
		size += longest
	case "score":
		keys = append(keys, "levels")
		for _, level := range question.Levels {
			if !toolFields(level, "label", "description") {
				return 0, errors.New("unsupported level fields")
			}
			size += 80 + escapedLength(gjson.GetBytes(level, "label").String())
		}
	case "predicate":
	default:
		return 0, errors.New("unsupported decision type")
	}
	if !toolFields(question.Raw, keys...) {
		return 0, errors.New("unsupported decision question fields")
	}
	return size, nil
}

func previewDecision(raw json.RawMessage) (json.RawMessage, error) {
	diagnostics := []string{}
	if err := ValidateDecisionTool(raw); err != nil {
		diagnostics = append(diagnostics, err.Error())
	}
	return json.Marshal(map[string]any{"skipped_in_preview": true, "valid": len(diagnostics) == 0, "diagnostics": diagnostics})
}

// Keep provider metadata, including billing account details, outside QuickJS.
func DecisionToolResult(raw []byte) (json.RawMessage, error) {
	var reply struct {
		Model   string `json:"model"`
		Answers []struct {
			Type          string   `json:"type"`
			Name          *string  `json:"name"`
			Choice        any      `json:"choice,omitempty"`
			Confidence    *float64 `json:"confidence,omitempty"`
			Probability   *float64 `json:"probability,omitempty"`
			Score         *float64 `json:"score,omitempty"`
			Probabilities []struct {
				Value       any     `json:"value"`
				Label       *string `json:"label,omitempty"`
				Probability float64 `json:"probability"`
			} `json:"probabilities,omitempty"`
		} `json:"answers"`
		Usage *struct {
			Input  int `json:"input_tokens"`
			Output int `json:"output_tokens"`
			Total  int `json:"total_tokens"`
		} `json:"usage,omitempty"`
	}
	if err := json.Unmarshal(raw, &reply); err != nil {
		return nil, err
	}
	if len(reply.Answers) == 0 {
		return nil, errors.New("missing decision answers")
	}
	return json.Marshal(reply)
}
