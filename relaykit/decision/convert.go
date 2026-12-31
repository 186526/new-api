package decision

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/186526/new-api/relaykit/types"
	"github.com/tidwall/sjson"
)

var (
	geminiKey = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	clefKey   = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,100}$`)
)

// Convert prepares one attempt. No state, including loss permissions or
// temporary names, is shared with a later attempt on another provider.
func Convert(req *DecisionRequest, target DecisionCapabilities) (*Conversion, error) {
	if req == nil || !supported(target.Protocol) {
		return nil, errors.New("missing decision request or unsupported target")
	}
	if target.Model == "" {
		target.Model = req.Model
	}
	conversion := &Conversion{Request: req, Target: target}
	limit := conversion.questionLimit()
	if target.MaxQuestions > 0 {
		limit = min(limit, target.MaxQuestions)
	}
	if len(req.Questions) > limit {
		return nil, errors.New("too many questions for target")
	}
	doc, ok := rawValue(req.Raw).(object)
	if !ok {
		return nil, errors.New("invalid decision document")
	}
	state := &wireBuilder{Conversion: conversion, assets: object{}, used: map[string]bool{}}
	if err := state.build(doc); err != nil {
		return nil, err
	}
	return conversion, nil
}

type wireBuilder struct {
	*Conversion
	assets       object
	sourceAssets object
	used         map[string]bool
	images       []string
	imageCount   int
	expanded     int
}

func (builder *wireBuilder) build(doc object) error {
	if err := builder.extensions(doc); err != nil {
		return err
	}
	doc["model"] = builder.Target.Model
	if err := builder.prepareMedia(doc); err != nil {
		return err
	}
	native := builder.Request.Protocol == builder.Target.Protocol
	if !native {
		value, err := builder.convertInput(doc[inputKey(builder.Request.Protocol)])
		if err != nil {
			return err
		}
		delete(doc, inputKey(builder.Request.Protocol))
		doc[inputKey(builder.Target.Protocol)] = value
		delete(doc, "assets")
	}
	if err := builder.buildQuestions(doc, native); err != nil {
		return err
	}
	if err := builder.finishMedia(doc); err != nil {
		return err
	}
	if native && !builder.clef() && builder.Target.Provider != "subq" && !(builder.repackImages() && len(builder.sourceAssets) > 0) {
		// Label-based providers assign tokens in insertion order. Re-encoding
		// as a Go map here would silently reorder options and JSON evidence.
		var err error
		builder.Body, err = sjson.SetBytes(builder.Request.Raw, "model", builder.Target.Model)
		return err
	}
	var err error
	builder.Body, err = json.Marshal(doc)
	return err
}

func (conversion *Conversion) clef() bool {
	return conversion.Target.Provider == "cloudflare" && strings.Contains(conversion.Target.Model, "clef")
}
func (conversion *Conversion) questionLimit() int {
	limit := questionLimit(conversion.Target.Protocol)
	switch conversion.Target.Provider {
	case "liquid", "dynamo":
		return min(limit, 128)
	case "vllm":
		return min(limit, 64)
	case "subq":
		return min(limit, 256)
	case "cloudflare":
		if conversion.clef() {
			return min(limit, 64)
		}
	case "perplexity":
		for _, question := range conversion.Request.Questions {
			if question.Kind == "locate" {
				return min(limit, 128)
			}
		}
	}
	return limit
}
func (conversion *Conversion) loss(policy, path string) error {
	code := "decision_" + policy
	if !slices.Contains(conversion.Target.Loss, policy) {
		return &types.ConversionLossError{Diagnostics: []types.ConversionDiagnostic{{
			Code: code, Path: path, Severity: types.ConversionDiagnosticError, Message: "conversion requires " + policy,
			From: types.RelayFormat(conversion.Request.Protocol), To: types.RelayFormat(conversion.Target.Protocol),
		}}}
	}
	conversion.Diagnostics = append(conversion.Diagnostics, DecisionDiagnostics{
		Code: code, Path: path, Policy: policy, Source: conversion.Request.Protocol, Target: conversion.Target.Protocol, Severity: "warning",
	})
	return nil
}

func (conversion *Conversion) extensions(doc object) error {
	provider := conversion.Target.Provider
	if mode, exists := doc["mode"]; exists {
		if mode != "web_grounding" || !conversion.Target.AllowWeb || provider != "perplexity" {
			return errors.New("unsupported or unauthorized decision mode")
		}
		if len(conversion.Request.Questions) > 100 {
			return errors.New("too many questions for web grounding")
		}
	}
	if provider == "subq" && !conversion.Target.Store {
		doc["store"] = false
	}
	if store, ok := doc["store"]; ok && store != false && !conversion.Target.Store {
		return errors.New("decision storage not authorized")
	}
	if conversion.Target.Protocol == conversion.Request.Protocol {
		return nil
	}
	for field := range doc {
		switch field {
		case "model", "questions":
			continue
		case "assets":
			if conversion.Request.Protocol == SystemOne {
				continue
			}
		case "metadata", "user":
			if err := conversion.loss("omit_optional_metadata", field); err != nil {
				return err
			}
			delete(doc, field)
			continue
		case "store":
			if provider == "subq" && doc[field] == false {
				continue
			}
		}
		if field != inputKey(conversion.Request.Protocol) {
			return errors.New("unsupported request extension")
		}
	}
	return nil
}

func (conversion *Conversion) key(q DecisionQuestion, used map[string]bool) string {
	original := ""
	if q.Name != nil {
		original = *q.Name
	}
	switch {
	case conversion.Target.Protocol == OpenAI:
		return original
	case used[original], q.Name == nil, conversion.clef() && !clefKey.MatchString(original), conversion.Target.Protocol == Gemini && !geminiKey.MatchString(original), original == "":
		original = "q_" + strconv.Itoa(q.Index)
		for collision := 1; used[original]; collision++ {
			original = "q_" + strconv.Itoa(q.Index) + "_" + strconv.Itoa(collision)
		}
	}
	used[original] = true
	return original
}

func (builder *wireBuilder) buildQuestions(doc object, native bool) error {
	named := object{}
	ordered := make([]object, 0, len(builder.Request.Questions))
	used := map[string]bool{}
	for _, question := range builder.Request.Questions {
		kind := question.Kind
		if kind == "predicate" {
			kind = "noul"
		}
		if !builder.accepts(kind) {
			return fmt.Errorf("unsupported question type at index %d", question.Index)
		}
		if err := builder.validateProviderQuestion(question); err != nil {
			return err
		}
		name := builder.key(question, used)
		if native && question.Name != nil && !builder.clef() {
			name = *question.Name
		}
		builder.Names = append(builder.Names, name)
		raw := rawValue(question.Raw).(object)
		if err := builder.validateChoiceFlags(question, raw); err != nil {
			return err
		}
		if !native {
			converted, err := builder.question(question, raw)
			if err != nil {
				return fmt.Errorf("questions[%d]: %w", question.Index, err)
			}
			raw = converted
		}
		if builder.Target.Protocol == OpenAI {
			ordered = append(ordered, raw)
		} else {
			named[name] = raw
		}
	}
	if builder.Target.Protocol == OpenAI {
		doc["questions"] = ordered
	} else {
		doc["questions"] = named
	}
	return nil
}

func (conversion *Conversion) validateProviderQuestion(question DecisionQuestion) error {
	provider := conversion.Target.Provider
	if conversion.clef() {
		if !present(question.Instructions) || rawValue(question.Instructions) == "" {
			return errors.New("Clef requires instructions")
		}
		if len(question.Choices) == 1 || len(question.Levels) == 1 {
			return errors.New("Clef requires at least two choices or score levels")
		}
		for _, choice := range question.Choices {
			if choice.Value == "" {
				return errors.New("Clef requires nonempty choice labels")
			}
		}
	}
	if provider == "fireworks" && len(question.Choices) > 208 {
		return errors.New("too many Fireworks choices")
	}
	if provider == "liquid" && len(question.Choices) == 1 {
		return errors.New("Liquid requires at least two choices")
	}
	if (provider == "liquid" || provider == "subq" || provider == "vllm") && len(question.Levels) == 1 {
		return errors.New("provider requires at least two score levels")
	}
	if question.Kind == "locate" && provider == "perplexity" && conversion.Request.Input.Value[0] != '"' {
		return errors.New("locate requires plain text state")
	}
	return nil
}

func (conversion *Conversion) validateChoiceFlags(question DecisionQuestion, raw object) error {
	enabled := ""
	for _, flag := range []string{"multiple", "order"} {
		value, present := raw[flag]
		if !present || value == false {
			continue
		}
		if value != true || enabled != "" || question.Kind != "choice" || conversion.Target.Provider != "liquid" || conversion.Request.Protocol != SystemOne || conversion.Target.Protocol != SystemOne {
			return errors.New("unsupported choice extension")
		}
		if len(conversion.Target.QuestionTypes) > 0 && !slices.Contains(conversion.Target.QuestionTypes, flag) {
			return errors.New("choice extension disabled")
		}
		enabled = flag
	}
	if top, present := raw["top"]; present && question.Kind == "choice" {
		count, err := strconv.Atoi(fmt.Sprint(top))
		if enabled != "order" || err != nil || count < 1 || count > len(question.Choices) {
			return errors.New("invalid ranked choice count")
		}
	}
	return nil
}

func (conversion *Conversion) accepts(kind string) bool {
	if len(conversion.Target.QuestionTypes) > 0 {
		if !slices.Contains(conversion.Target.QuestionTypes, kind) && !(kind == "noul" && slices.Contains(conversion.Target.QuestionTypes, "predicate")) {
			return false
		}
	}
	switch kind {
	case "choice", "score", "noul":
		return true
	}
	if conversion.Target.Protocol != SystemOne || conversion.Request.Protocol != SystemOne || conversion.clef() {
		return false
	}
	switch conversion.Target.Provider {
	case "typesafe":
		return kind == "box"
	case "perplexity":
		return kind == "locate"
	case "inception":
		return kind == "extract"
	case "subq", "vllm", "fireworks", "foundry", "baseten", "dynamo":
		return false
	case "openrouter":
		return kind == "box" || kind == "multi_choice" || strings.HasPrefix(kind, "extract_") || strings.HasPrefix(kind, "multi_extract_")
	case "liquid":
		return slices.Contains([]string{"text", "number", "date", "spans", "box", "boxes", "time", "times"}, kind)
	}
	return kind == "box" || len(conversion.Target.QuestionTypes) > 0
}

func (builder *wireBuilder) question(question DecisionQuestion, original object) (object, error) {
	if !allowedFields(original, "instructions", "type", "criteria", "choices", "levels", "name") {
		return nil, errors.New("unsupported question extension")
	}
	target := builder.Target.Protocol
	kind := question.Kind
	if kind == "predicate" {
		kind = "noul"
	}
	converted := object{"type": kind}
	if target == OpenAI {
		converted["name"] = *question.Name
	}
	inst, err := builder.instructions(question)
	if err != nil {
		return nil, err
	}
	if inst != nil {
		converted["instructions"] = inst
	}
	switch kind {
	case "choice":
		err = builder.convertChoices(question, converted)
	case "score":
		err = builder.convertLevels(question, converted)
	case "noul":
		err = builder.convertNoul(question, converted)
	default:
		return nil, errors.New("native-only question type")
	}
	return converted, err
}

func (builder *wireBuilder) convertNoul(question DecisionQuestion, out object) error {
	criteria := rawValue(question.Criteria)
	if builder.Target.Protocol == OpenAI {
		out["type"] = "predicate"
	}
	if criteria == nil {
		return nil
	}
	names, ok := criteria.(object)
	if !ok {
		return errors.New("invalid noul criteria")
	}
	if len(names) == 0 {
		return nil
	}
	if builder.Target.Protocol == OpenAI {
		return errors.New("predicate cannot express noul criteria")
	}
	converted := object{}
	for key, value := range names {
		if builder.Request.Protocol == Gemini {
			key = strings.TrimSuffix(key, "_description")
		}
		if key != "true" && key != "false" {
			return errors.New("invalid noul criteria key")
		}
		if builder.Target.Protocol == Gemini {
			key += "_description"
		}
		description, err := builder.description(question.Index, value)
		if err != nil {
			return err
		}
		converted[key] = description
	}
	out["criteria"] = converted
	return nil
}

func (builder *wireBuilder) description(index int, value any) (any, error) {
	if value == nil {
		return nil, nil
	}
	if structuredMedia(value) {
		return nil, errors.New("cannot stringify a media description")
	}
	if literal, ok := value.(string); ok {
		if builder.referencesImage(literal) {
			return nil, errors.New("image in description cannot be represented")
		}
		return literal, nil
	}
	if err := builder.loss("stringify_descriptions", fmt.Sprintf("questions[%d].criteria", index)); err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(value)
	return string(encoded), err
}

func (builder *wireBuilder) convertChoices(question DecisionQuestion, out object) error {
	target := builder.Target.Protocol
	if !validCount(target, len(question.Choices), 255) {
		return errors.New("unsupported number of choices")
	}
	named := object{}
	ordered := make([]object, 0, len(question.Choices))
	for _, choice := range question.Choices {
		description, err := builder.description(question.Index, rawValue(choice.Description))
		if err != nil {
			return err
		}
		if target == OpenAI {
			option := object{"value": choice.Value}
			if description != nil {
				option["description"] = description
			}
			ordered = append(ordered, option)
			continue
		}
		key := fmt.Sprint(choice.Value)
		if _, exists := named[key]; exists {
			return errors.New("choice values collide as strings")
		}
		if target == Gemini {
			if key == "" || utf8.RuneCountInString(key) > 128 {
				return errors.New("invalid Gemini choice id")
			}
			if description == nil {
				description = key
			}
		}
		named[key] = description
	}
	if target == OpenAI {
		out["choices"] = ordered
	} else {
		out["criteria"] = named
	}
	return nil
}

func (builder *wireBuilder) convertLevels(question DecisionQuestion, out object) error {
	target := builder.Target.Protocol
	if !validCount(target, len(question.Levels), levelLimit(target)) {
		return errors.New("unsupported score range")
	}
	if builder.Request.Protocol == Gemini {
		return errors.New("target cannot return Gemini score clustering confidence")
	}
	levels := []any{}
	for _, raw := range question.Levels {
		value := rawValue(raw)
		if builder.Request.Protocol == OpenAI {
			level := value.(object)
			if _, exists := level["description"]; !exists {
				value = level["label"]
			}
		}
		if target == OpenAI {
			label, err := builder.description(question.Index, value)
			if err != nil {
				return err
			}
			value = object{"label": label}
		}
		if target == Gemini {
			text, err := builder.description(question.Index, value)
			if err != nil {
				return err
			}
			if text == "" {
				return errors.New("empty Gemini score level")
			}
			value = text
		}
		levels = append(levels, value)
	}
	if target == OpenAI {
		out["levels"] = levels
	} else {
		out["criteria"] = levels
	}
	return nil
}
