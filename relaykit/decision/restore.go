package decision

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"

	"github.com/tidwall/gjson"
)

var errAnswer = errors.New("invalid decision answer")

// Restore uses the question slots captured for this attempt. The client never
// receives internal model names, temporary question keys, or account metadata.
func (conversion *Conversion) Restore(raw []byte) ([]byte, error) {
	usage, err := ParseUsage(conversion.Target.Protocol, raw)
	if err != nil {
		return nil, err
	}
	rawAnswers := gjson.GetBytes(raw, "answers")
	if rawAnswers.IsObject() && duplicateKeys(rawAnswers) {
		return nil, errAnswer
	}
	values, err := conversion.answerSlots(rawAnswers)
	if err != nil {
		return nil, err
	}
	named := object{}
	ordered := make([]any, 0, len(values))
	for index, value := range values {
		question := conversion.Request.Questions[index]
		restored, err := conversion.restoreOne(question, value)
		if err != nil {
			return nil, fmt.Errorf("answers[%d]: %w", index, err)
		}
		if conversion.Request.Protocol == OpenAI {
			ordered = append(ordered, restored)
		} else {
			named[*question.Name] = restored
		}
	}
	document := object{}
	if conversion.Request.Protocol == conversion.Target.Protocol {
		document = rawValue(raw).(object)
		delete(document, "opencode")
		if conversion.Request.Protocol == SystemOne {
			delete(document, "usage")
		}
	}
	document["model"] = conversion.Request.Model
	if conversion.Request.Protocol == OpenAI {
		document["answers"] = ordered
	} else {
		document["answers"] = named
	}
	if usage != nil && document["usage"] == nil {
		document["usage"] = usage.render(conversion.Request.Protocol)
	}
	return json.Marshal(document)
}

func (conversion *Conversion) answerSlots(answers gjson.Result) ([]gjson.Result, error) {
	if conversion.Target.Protocol == OpenAI {
		if !answers.IsArray() {
			return nil, errAnswer
		}
		slots := answers.Array()
		if len(slots) != len(conversion.Names) {
			return nil, errAnswer
		}
		for index, slot := range slots {
			if name := slot.Get("name"); name.Exists() && name.Str != conversion.Names[index] {
				return nil, errAnswer
			}
		}
		return slots, nil
	}
	if !answers.IsObject() {
		return nil, errAnswer
	}
	values := answers.Map()
	if len(values) != len(conversion.Names) {
		return nil, errAnswer
	}
	slots := make([]gjson.Result, len(values))
	for index, key := range conversion.Names {
		slot, ok := values[key]
		if !ok {
			return nil, errAnswer
		}
		slots[index] = slot
	}
	return slots, nil
}

func (conversion *Conversion) restoreOne(question DecisionQuestion, value gjson.Result) (any, error) {
	protocol := conversion.Request.Protocol
	kind := value.Get("type").Str
	if conversion.Target.Protocol == protocol && protocol == SystemOne {
		if !value.IsObject() && value.Type != gjson.String {
			return nil, errAnswer
		}
		return json.RawMessage(value.Raw), nil
	}
	if !value.IsObject() || duplicateKeys(value) {
		return nil, errAnswer
	}
	if conversion.Target.Protocol == protocol {
		return conversion.nativeAnswer(question, value)
	}
	result := object{"type": question.Kind}
	if protocol == OpenAI {
		result["name"] = question.Name
	}
	if kind == "refusal" {
		if protocol != OpenAI {
			return nil, ErrRefusal
		}
		result["type"] = "refusal"
		return result, nil
	}
	if question.Kind == "noul" || question.Kind == "predicate" {
		src, dst := "noul", "noul"
		if conversion.Target.Protocol == OpenAI {
			src = "probability"
			if kind != "predicate" {
				return nil, errAnswer
			}
		} else if kind != "noul" {
			return nil, errAnswer
		}
		if protocol == OpenAI {
			dst = "probability"
		}
		probability, err := bounded(value.Get(src), 1)
		if err != nil {
			return nil, err
		}
		result[dst] = probability
		if protocol == Gemini {
			result["confidence"] = max(probability, 1-probability)
		}
		return result, nil
	}
	if kind != question.Kind {
		return nil, errAnswer
	}
	answer, err := conversion.distribution(question, value)
	if err != nil {
		return nil, err
	}
	return result, renderDistribution(result, question, answer, protocol)
}

func (conversion *Conversion) nativeAnswer(question DecisionQuestion, value gjson.Result) (any, error) {
	kind := value.Get("type").Str
	if kind == "refusal" && conversion.Target.Protocol == OpenAI {
		return json.RawMessage(value.Raw), nil
	}
	if kind != question.Kind {
		return nil, errAnswer
	}
	var err error
	switch kind {
	case "predicate":
		_, err = bounded(value.Get("probability"), 1)
	case "noul":
		_, err = bounded(value.Get("noul"), 1)
	case "choice", "score":
		_, err = conversion.distribution(question, value)
	}
	if err != nil {
		return nil, err
	}
	if conversion.Target.Protocol == Gemini {
		if _, err = bounded(value.Get("confidence"), 1); err != nil {
			return nil, err
		}
	}
	return json.RawMessage(value.Raw), nil
}

func bounded(value gjson.Result, limit float64) (float64, error) {
	if value.Type != gjson.Number || value.Num < 0 || value.Num > limit || math.IsNaN(value.Num) || math.IsInf(value.Num, 0) {
		return 0, errAnswer
	}
	return value.Num, nil
}

func (conversion *Conversion) distribution(question DecisionQuestion, value gjson.Result) (DecisionAnswer, error) {
	var answer DecisionAnswer
	answer.Kind = question.Kind
	distribution, err := readDistribution(value.Get("probabilities"), conversion.Target.Protocol)
	if err != nil {
		return answer, err
	}
	sourceOpenAI := conversion.Target.Protocol == OpenAI
	size := len(question.Choices) + len(question.Levels)
	if len(distribution) != size {
		return answer, errAnswer
	}
	highest, total := 0.0, 0.0
	for index := range size {
		key := probabilityKey(question, index, sourceOpenAI)
		probability, ok := distribution[key]
		if !ok {
			return answer, errAnswer
		}
		total += probability
		highest = max(highest, probability)
		answer.Probabilities = append(answer.Probabilities, probability)
	}
	if math.Abs(total-1) > 0.01 {
		return answer, errAnswer
	}
	if question.Kind == "choice" {
		answer.Choice = selectedChoice(question, value.Get("choice"), sourceOpenAI)
		if answer.Choice == nil {
			return answer, errAnswer
		}
	} else {
		score, err := bounded(value.Get("score"), float64(size-1))
		if err != nil {
			return answer, err
		}
		answer.Score = &score
	}
	if conversion.Request.Protocol == Gemini && answer.Kind == "choice" {
		answer.Confidence = &highest
	} else {
		confidence, err := bounded(value.Get("confidence"), 1)
		if err != nil {
			return answer, err
		}
		answer.Confidence = &confidence
	}
	return answer, nil
}

func probabilityKey(question DecisionQuestion, index int, openAI bool) any {
	if question.Kind == "score" {
		if openAI {
			return float64(index)
		}
		return strconv.Itoa(index)
	}
	if openAI {
		return question.Choices[index].Value
	}
	return fmt.Sprint(question.Choices[index].Value)
}
func selectedChoice(question DecisionQuestion, selected gjson.Result, openAI bool) any {
	if selected.Type != gjson.String && selected.Type != gjson.True && selected.Type != gjson.False {
		return nil
	}
	for index, option := range question.Choices {
		if probabilityKey(question, index, openAI) == selected.Value() {
			return option.Value
		}
	}
	return nil
}
func readDistribution(values gjson.Result, protocol string) (map[any]float64, error) {
	if protocol == OpenAI && !values.IsArray() || protocol != OpenAI && !values.IsObject() {
		return nil, errAnswer
	}
	probabilities := map[any]float64{}
	valid := true
	values.ForEach(func(key, value gjson.Result) bool {
		if protocol == OpenAI {
			key = value.Get("value")
			value = value.Get("probability")
		}
		if key.Type == gjson.JSON || key.Type == gjson.Null {
			valid = false
			return false
		}
		label := key.Value()
		_, present := probabilities[label]
		probability, err := bounded(value, 1)
		if present || err != nil {
			valid = false
			return false
		}
		probabilities[label] = probability
		return true
	})
	if !valid {
		return nil, errAnswer
	}
	return probabilities, nil
}

func renderDistribution(result object, question DecisionQuestion, answer DecisionAnswer, protocol string) error {
	result["confidence"] = answer.Confidence
	if question.Kind == "score" {
		result["score"] = answer.Score
	} else {
		result["choice"] = answer.Choice
	}
	if protocol == OpenAI {
		ordered := make([]object, len(answer.Probabilities))
		for index, prob := range answer.Probabilities {
			item := object{"value": probabilityKey(question, index, true), "probability": prob}
			if question.Kind == "score" {
				item["label"] = gjson.GetBytes(question.Levels[index], "label").Str
			}
			ordered[index] = item
		}
		result["probabilities"] = ordered
		return nil
	}
	named, legend := object{}, object{}
	for index, prob := range answer.Probabilities {
		label := probabilityKey(question, index, false).(string)
		named[label] = prob
		if question.Kind == "score" {
			legend[label] = question.Levels[index]
		}
	}
	result["probabilities"] = named
	if question.Kind == "score" {
		result["legend"] = legend
	}
	return nil
}
