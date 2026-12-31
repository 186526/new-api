package decision

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/tidwall/gjson"
)

type object = map[string]any

// Parse retains the original object for native forwarding. Array positions,
// never user-controlled names, correlate questions with their answers.
func Parse(protocol string, raw []byte) (*DecisionRequest, error) {
	if !supported(protocol) {
		return nil, errors.New("unknown decision protocol")
	}
	if !utf8.Valid(raw) || !json.Valid(raw) {
		return nil, errors.New("invalid decision request")
	}
	document := gjson.ParseBytes(raw)
	if !document.IsObject() || duplicateKeys(document) {
		return nil, errors.New("invalid or duplicate decision fields")
	}
	model := document.Get("model")
	if model.Type != gjson.String || strings.TrimSpace(model.Str) == "" {
		return nil, errors.New("model is required")
	}
	input := document.Get(inputKey(protocol))
	if input.Type != gjson.String && !input.IsArray() && !(protocol == SystemOne && input.IsObject()) {
		return nil, errors.New("invalid decision input")
	}
	questions := document.Get("questions")
	if (protocol == OpenAI && !questions.IsArray()) || (protocol != OpenAI && !questions.IsObject()) {
		return nil, errors.New("invalid questions")
	}
	if questions.IsObject() && duplicateKeys(questions) {
		return nil, errors.New("duplicate question name")
	}
	if input.IsArray() && protocol != SystemOne {
		if err := validateInput(protocol, input); err != nil {
			return nil, err
		}
	}
	request := &DecisionRequest{Model: model.Str, Protocol: protocol, Raw: raw, Input: DecisionInput{Value: json.RawMessage(input.Raw)}}
	var problem error
	questions.ForEach(func(key, value gjson.Result) bool {
		index := len(request.Questions)
		if index >= questionLimit(protocol) {
			problem = errors.New("too many decision questions")
			return false
		}
		q, err := parseQuestion(protocol, key.Str, value, index)
		if err != nil {
			problem = fmt.Errorf("questions[%d]: %w", index, err)
			return false
		}
		request.Questions = append(request.Questions, q)
		return true
	})
	if problem != nil {
		return nil, problem
	}
	if len(request.Questions) == 0 {
		return nil, errors.New("questions must not be empty")
	}
	return request, nil
}

func supported(format string) bool {
	return format == OpenAI || format == Gemini || format == SystemOne
}
func inputKey(format string) string {
	if format == SystemOne {
		return "state"
	}
	return "input"
}
func questionLimit(format string) int {
	if format == OpenAI {
		return 400
	}
	if format == Gemini {
		return 1000
	}
	return 32768 // Bounded further by the provider context.
}
func duplicateKeys(item gjson.Result) bool {
	seen := map[string]bool{}
	duplicate := false
	item.ForEach(func(key, _ gjson.Result) bool {
		duplicate = seen[key.Str]
		seen[key.Str] = true
		return !duplicate
	})
	return duplicate
}
func parseQuestion(protocol, name string, element gjson.Result, index int) (DecisionQuestion, error) {
	var q DecisionQuestion
	if !element.IsObject() || duplicateKeys(element) {
		return q, errors.New("expected an object with unique keys")
	}
	q.Index = index
	q.Raw = json.RawMessage(element.Raw)
	q.Kind = element.Get("type").Str
	q.Instructions = json.RawMessage(element.Get("instructions").Raw)
	q.Criteria = json.RawMessage(element.Get("criteria").Raw)
	if protocol == OpenAI {
		if label := element.Get("name"); label.Exists() {
			if label.Type != gjson.String {
				return q, errors.New("invalid question name")
			}
			q.Name = &label.Str
		}
	} else {
		if protocol == Gemini && !geminiKey.MatchString(name) {
			return q, errors.New("invalid Gemini question id")
		}
		q.Name = &name
	}
	inst := element.Get("instructions")
	if (protocol == OpenAI && inst.Type != gjson.String && !inst.IsArray()) || (protocol == Gemini && inst.Type != gjson.String) {
		return q, errors.New("invalid instructions")
	}
	if protocol == SystemOne && inst.Exists() && inst.Type != gjson.Null && inst.Type != gjson.String && inst.Type != gjson.JSON {
		return q, errors.New("invalid instructions")
	}
	err := q.readCriteria(protocol, element)
	return q, err
}

func (q *DecisionQuestion) readCriteria(protocol string, element gjson.Result) error {
	switch q.Kind {
	case "predicate":
		if protocol != OpenAI {
			return errors.New("predicate requires OpenAI Decisions")
		}
	case "noul":
		if protocol == OpenAI {
			return errors.New("noul requires named questions")
		}
		if present(q.Criteria) && q.Criteria[0] != '{' {
			return errors.New("invalid noul criteria")
		}
		if !present(q.Criteria) && !present(q.Instructions) {
			return errors.New("noul requires instructions or criteria")
		}
	case "choice":
		return q.readChoices(protocol, element)
	case "score":
		return q.readLevels(protocol, element)
	default:
		if protocol != SystemOne || q.Kind == "" {
			return errors.New("unsupported decision question")
		}
		// A named provider extension must also be enabled by the target.
	}
	return nil
}
func present(value json.RawMessage) bool {
	return len(value) > 0 && !bytes.Equal(value, []byte("null"))
}

func (q *DecisionQuestion) readChoices(protocol string, element gjson.Result) error {
	criteria := element.Get("criteria")
	if protocol == OpenAI {
		criteria = element.Get("choices")
	}
	if (protocol == OpenAI && !criteria.IsArray()) || (protocol != OpenAI && !criteria.IsObject()) {
		return errors.New("invalid choices")
	}
	seen := make(map[any]bool)
	valid := true
	criteria.ForEach(func(key, description gjson.Result) bool {
		var label any = key.Str
		if protocol == OpenAI {
			value := description.Get("value")
			if !description.IsObject() || duplicateKeys(description) || (value.Type != gjson.String && value.Type != gjson.True && value.Type != gjson.False) {
				valid = false
				return false
			}
			label = value.Value()
			description = description.Get("description")
		}
		if seen[label] || len(seen) >= 255 || !validChoiceDescription(protocol, key.Str, description) {
			valid = false
			return false
		}
		seen[label] = true
		q.Choices = append(q.Choices, Choice{Value: label, Description: json.RawMessage(description.Raw)})
		return true
	})
	if !valid || !validCount(protocol, len(q.Choices), 255) {
		return errors.New("invalid or duplicate choices")
	}
	return nil
}
func validChoiceDescription(protocol, name string, description gjson.Result) bool {
	switch protocol {
	case OpenAI:
		return !description.Exists() || description.Type == gjson.String
	case Gemini:
		return len(name) > 0 && utf8.RuneCountInString(name) <= 128 && description.Type == gjson.String
	default:
		return description.Type == gjson.Null || description.Type == gjson.String || description.Type == gjson.JSON
	}
}
func validCount(protocol string, count, upper int) bool {
	return count <= upper && (count >= 2 || protocol == SystemOne && count == 1)
}

func (q *DecisionQuestion) readLevels(protocol string, element gjson.Result) error {
	levels := element.Get("criteria")
	if protocol == OpenAI {
		levels = element.Get("levels")
	}
	if !levels.IsArray() {
		return errors.New("invalid score levels")
	}
	valid := true
	levels.ForEach(func(_, level gjson.Result) bool {
		switch protocol {
		case OpenAI:
			desc := level.Get("description")
			valid = level.IsObject() && !duplicateKeys(level) && level.Get("label").Type == gjson.String && (!desc.Exists() || desc.Type == gjson.String)
		case Gemini:
			valid = level.Type == gjson.String && level.Str != ""
		default:
			valid = level.Type == gjson.String || level.Type == gjson.JSON
		}
		if valid {
			q.Levels = append(q.Levels, json.RawMessage(level.Raw))
		}
		return valid && len(q.Levels) <= 255
	})
	if !valid || !validCount(protocol, len(q.Levels), levelLimit(protocol)) {
		return errors.New("invalid score levels")
	}
	return nil
}
func levelLimit(protocol string) int {
	if protocol == Gemini {
		return 255
	}
	return 10
}

func rawValue(value json.RawMessage) any {
	if !present(value) {
		return nil
	}
	var result any
	reader := json.NewDecoder(bytes.NewReader(value))
	reader.UseNumber()
	// All raw fields are sliced from a validated JSON document.
	if err := reader.Decode(&result); err != nil {
		return nil
	}
	return result
}

func allowedFields(value object, names ...string) bool {
	for name := range value {
		if !slices.Contains(names, name) {
			return false
		}
	}
	return true
}
