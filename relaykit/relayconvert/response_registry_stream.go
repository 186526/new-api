package relayconvert

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"

	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/relaykit/ir"
	"github.com/186526/new-api/relaykit/relayconvert/convmeta"
	oaichat "github.com/186526/new-api/relaykit/relayconvert/internal/oai_chat"
	"github.com/186526/new-api/relaykit/relayconvert/internal/toolconv"
	"github.com/186526/new-api/relaykit/types"
)

type conversionDiagnosticKey struct {
	code     string
	path     string
	severity types.ConversionDiagnosticSeverity
	from     types.RelayFormat
	to       types.RelayFormat
}

type ResponseStreamState struct {
	From      types.RelayFormat
	To        types.RelayFormat
	Converter string
	Quality   ResponseConverterQuality
	Steps     []ResponseStep

	specs              []ResponseConverterSpec
	stepStates         []any
	outcome            ir.Outcome
	pendingDiagnostics []types.ConversionDiagnostic
	seenDiagnostics    map[conversionDiagnosticKey]struct{}
	fallbackInfo       *convmeta.Values
}

type responseStreamUsageCarrier interface {
	StreamUsage() *dto.Usage
	SetStreamUsage(*dto.Usage)
}

func ConvertStreamResponse(c context.Context, info convmeta.Meta, target types.RelayFormat, response any) (*ResponseResult, error) {
	from, err := inferResponseRelayFormat(response)
	if err != nil {
		return nil, err
	}
	if target == "" {
		return nil, errors.New("target relay format is required")
	}
	if from == target {
		return &ResponseResult{
			Value:  response,
			Usage:  canonicalUsageFromResponse(response),
			From:   from,
			To:     target,
			Stream: true,
		}, nil
	}

	spec, ok := lookupResponseRoute(from, target)
	if !ok {
		return nil, fmt.Errorf("response converter from %s to %s is not registered", from, target)
	}
	return executeStatelessStreamResponseSpec(c, info, from, target, response, spec)
}

func NewResponseStreamState(from types.RelayFormat, target types.RelayFormat, options ResponseStreamOptions) (*ResponseStreamState, error) {
	if from == "" {
		return nil, errors.New("source relay format is required")
	}
	if target == "" {
		return nil, errors.New("target relay format is required")
	}
	if from == target {
		return &ResponseStreamState{
			From: from,
			To:   target,
		}, nil
	}

	spec, ok := lookupResponseRoute(from, target)
	if !ok {
		return nil, fmt.Errorf("response converter from %s to %s is not registered", from, target)
	}
	return newResponseStreamStateFromSpec(from, target, options, spec)
}

func NewResponseStreamStateByID(converter string, options ResponseStreamOptions) (*ResponseStreamState, error) {
	spec, ok := LookupResponseConverter(converter)
	if !ok {
		return nil, fmt.Errorf("response converter %q is not registered", strings.TrimSpace(converter))
	}
	return newResponseStreamStateFromSpec(spec.From, spec.To, options, spec)
}

func ConvertStreamResponseChunk(c context.Context, info convmeta.Meta, state *ResponseStreamState, response any) ([]ResponseResult, error) {
	if state == nil {
		return nil, errors.New("response stream state is required")
	}
	if event, ok := response.(*ir.Event); ok && event != nil {
		return convertIntermediateEvent(c, info, state, event)
	}
	if info == nil {
		if state.fallbackInfo == nil {
			state.fallbackInfo = &convmeta.Values{}
		}
		info = state.fallbackInfo
	}
	from, err := inferResponseRelayFormat(response)
	if err != nil {
		return nil, err
	}
	if from != state.From {
		return nil, fmt.Errorf("response stream converter %q expects %s response, got %s", state.Converter, state.From, from)
	}
	diagnostics := toolconv.InspectStreamResponse(state.From, state.To, response)
	state.rememberDiagnostics(diagnostics)
	if state.From == state.To {
		usage := canonicalUsageFromResponse(response)
		state.rememberUsage(usage)
		values := streamValuesFromAny(response)
		return responseStreamResults(state, values, usage, state.takeDiagnostics(len(values) > 0)), nil
	}

	values, usage, err := executeResponseStreamSteps(c, info, state, []any{response}, 0)
	if err != nil {
		return nil, err
	}
	state.rememberUsage(usage)
	return responseStreamResults(state, values, usage, state.takeDiagnostics(len(values) > 0)), nil
}

func FinalizeStreamResponse(c context.Context, info convmeta.Meta, state *ResponseStreamState) ([]ResponseResult, error) {
	if state == nil {
		return nil, errors.New("response stream state is required")
	}
	if info == nil && state.fallbackInfo != nil {
		info = state.fallbackInfo
	}
	if state.From == state.To {
		return nil, nil
	}

	if state.To == types.RelayFormatClaude && info != nil {
		claudeInfo := info.EnsureClaudeConvertInfo()
		if claudeInfo.Usage == nil {
			claudeInfo.Usage = state.Usage()
		}
	}

	values := make([]any, 0)
	var usage *dto.Usage
	for i, spec := range state.specs {
		// A closed tool can be delivered at EOF, but an open or malformed
		// Claude block must never become a Gemini function call.
		if source, ok := state.stepStates[i].(*ClaudeToChatStreamState); ok && source.HasIncompleteTool() && state.To == types.RelayFormatGemini {
			return nil, nil
		}
		finalValues, stepUsage, err := finalizeResponseStreamStep(c, info, spec, state.stepStates[i])
		if err != nil {
			return nil, err
		}
		if stepUsage != nil {
			usage = stepUsage
			state.rememberUsage(stepUsage)
		}
		if len(finalValues) == 0 {
			continue
		}
		current, currentUsage, err := executeResponseStreamSteps(c, info, state, finalValues, i+1)
		if err != nil {
			return nil, err
		}
		if currentUsage != nil {
			usage = currentUsage
			state.rememberUsage(currentUsage)
		}
		values = append(values, current...)
	}
	return responseStreamResults(state, values, usage, state.takeDiagnostics(len(values) > 0)), nil
}

func (s *ResponseStreamState) Usage() *dto.Usage {
	if s == nil {
		return nil
	}
	if s.outcome.Usage != nil {
		return s.outcome.Usage
	}
	for _, state := range s.stepStates {
		carrier, ok := state.(responseStreamUsageCarrier)
		if !ok {
			continue
		}
		if usage := carrier.StreamUsage(); usage != nil {
			return usage
		}
	}
	return nil
}

func (s *ResponseStreamState) SetUsage(usage *dto.Usage) {
	if s == nil || usage == nil {
		return
	}
	s.outcome.Usage = usage
	for _, state := range s.stepStates {
		if carrier, ok := state.(responseStreamUsageCarrier); ok {
			carrier.SetStreamUsage(usage)
		}
	}
}

// FailResponsesStream emits protocol-native terminal error events when the
// target is OpenAI Responses. It returns handled=false for other targets.
func (s *ResponseStreamState) FailResponsesStream(code string, message string, param string) ([]ResponseResult, bool) {
	if s == nil || s.To != types.RelayFormatOpenAIResponses {
		return nil, false
	}
	for _, state := range s.stepStates {
		if streamState, ok := state.(*ChatToResponsesStreamState); ok {
			events := streamState.Fail(code, message, param)
			return responseStreamResults(s, streamValuesFromAny(events), s.Usage(), s.takeDiagnostics(len(events) > 0)), true
		}
	}
	return nil, false
}

func (s *ResponseStreamState) UsageText() string {
	if s == nil {
		return ""
	}
	for _, state := range s.stepStates {
		switch typed := state.(type) {
		case interface{ UsageText() string }:
			if text := typed.UsageText(); text != "" {
				return text
			}
		}
	}
	return ""
}

// Diagnostics returns every conversion-loss diagnostic observed so far. This
// remains available even when a source event produces no target stream chunk.
func (s *ResponseStreamState) Diagnostics() []types.ConversionDiagnostic {
	if s == nil || len(s.outcome.Diagnostics) == 0 {
		return nil
	}
	return append([]types.ConversionDiagnostic{}, s.outcome.Diagnostics...)
}

func newResponseStreamStateFromSpec(from types.RelayFormat, target types.RelayFormat, options ResponseStreamOptions, spec ResponseConverterSpec) (*ResponseStreamState, error) {
	steps, err := expandResponseConverterSteps(spec)
	if err != nil {
		return nil, err
	}
	stepStates := make([]any, len(steps))
	resultSteps := make([]ResponseStep, 0, len(steps))
	for i, step := range steps {
		if step.NewStreamState != nil {
			stepStates[i] = step.NewStreamState(options)
			if gemini, ok := stepStates[i].(*oaichat.ChatToGeminiStreamState); ok {
				gemini.RequireToolFinish = from == types.RelayFormatClaude || from == types.RelayFormatOpenAIResponses
			}
		}
		resultSteps = append(resultSteps, ResponseStep{
			Converter: step.ID,
			From:      step.From,
			To:        step.To,
		})
	}
	return &ResponseStreamState{
		From:       from,
		To:         target,
		Converter:  spec.ID,
		Quality:    spec.Quality,
		Steps:      resultSteps,
		specs:      steps,
		stepStates: stepStates,
	}, nil
}

func executeResponseStreamSteps(c context.Context, info convmeta.Meta, state *ResponseStreamState, values []any, start int) ([]any, *dto.Usage, error) {
	current := values
	var usage *dto.Usage
	for i := start; i < len(state.specs); i++ {
		spec := state.specs[i]
		next := make([]any, 0)
		for _, value := range current {
			prepareResponseStreamInfo(info, spec)
			stepValues, stepUsage, err := executeResponseStreamStep(c, info, spec, state.stepStates[i], value)
			if err != nil {
				return nil, nil, err
			}
			if stepUsage != nil {
				usage = stepUsage
				state.rememberUsage(stepUsage)
			}
			next = append(next, stepValues...)
		}
		current = next
		if len(current) == 0 {
			return nil, usage, nil
		}
	}
	return current, usage, nil
}

func prepareResponseStreamInfo(info convmeta.Meta, spec ResponseConverterSpec) {
	if info == nil {
		return
	}
	if spec.From != types.RelayFormatOpenAI {
		return
	}
	if spec.To != types.RelayFormatClaude && spec.To != types.RelayFormatGemini {
		return
	}
	info.IncrSendResponseCount()
}

func executeResponseStreamStep(c context.Context, info convmeta.Meta, spec ResponseConverterSpec, state any, response any) ([]any, *dto.Usage, error) {
	if spec.ConvertStreamChunk != nil {
		return spec.ConvertStreamChunk(c, info, response, state)
	}
	if spec.ConvertStream == nil {
		return nil, nil, fmt.Errorf("response converter %q has no stream implementation", spec.ID)
	}
	value, usage, err := spec.ConvertStream(c, info, response)
	if err != nil {
		return nil, nil, err
	}
	return streamValuesFromAny(value), usage, nil
}

func finalizeResponseStreamStep(c context.Context, info convmeta.Meta, spec ResponseConverterSpec, state any) ([]any, *dto.Usage, error) {
	if spec.FinalizeStream == nil {
		return nil, nil, nil
	}
	return spec.FinalizeStream(c, info, state)
}

func (s *ResponseStreamState) rememberUsage(usage *dto.Usage) {
	if s != nil && usage != nil {
		s.outcome.Usage = dto.MergeUsageNonZero(s.outcome.Usage, usage)
	}
}

func (s *ResponseStreamState) rememberDiagnostics(diagnostics []types.ConversionDiagnostic) {
	if s == nil || len(diagnostics) == 0 {
		return
	}
	if s.seenDiagnostics == nil {
		s.seenDiagnostics = make(map[conversionDiagnosticKey]struct{})
	}
	for _, diagnostic := range diagnostics {
		key := conversionDiagnosticKey{
			code:     diagnostic.Code,
			path:     diagnostic.Path,
			severity: diagnostic.Severity,
			from:     diagnostic.From,
			to:       diagnostic.To,
		}
		if _, exists := s.seenDiagnostics[key]; exists {
			continue
		}
		s.seenDiagnostics[key] = struct{}{}
		s.outcome.Diagnostics = append(s.outcome.Diagnostics, diagnostic)
		s.pendingDiagnostics = append(s.pendingDiagnostics, diagnostic)
	}
}

func (s *ResponseStreamState) takeDiagnostics(hasOutput bool) []types.ConversionDiagnostic {
	if s == nil || !hasOutput || len(s.pendingDiagnostics) == 0 {
		return nil
	}
	diagnostics := append([]types.ConversionDiagnostic{}, s.pendingDiagnostics...)
	s.pendingDiagnostics = nil
	return diagnostics
}

func responseStreamResults(state *ResponseStreamState, values []any, usage *dto.Usage, diagnostics []types.ConversionDiagnostic) []ResponseResult {
	if state == nil || len(values) == 0 {
		return nil
	}
	results := make([]ResponseResult, 0, len(values))
	for index, value := range values {
		var resultDiagnostics []types.ConversionDiagnostic
		if index == 0 {
			resultDiagnostics = append(resultDiagnostics, diagnostics...)
		}
		results = append(results, ResponseResult{
			Value:       value,
			Usage:       usage,
			From:        state.From,
			To:          state.To,
			Converter:   state.Converter,
			Quality:     state.Quality,
			Steps:       append([]ResponseStep{}, state.Steps...),
			Stream:      true,
			Diagnostics: resultDiagnostics,
		})
	}
	return results
}

func streamValuesFromAny(value any) []any {
	if value == nil {
		return nil
	}
	rv := reflect.ValueOf(value)
	if rv.Kind() == reflect.Pointer && rv.IsNil() {
		return nil
	}
	if rv.Kind() != reflect.Slice && rv.Kind() != reflect.Array {
		return []any{value}
	}
	if rv.Type().Elem().Kind() == reflect.Uint8 {
		return []any{value}
	}
	values := make([]any, 0, rv.Len())
	for i := 0; i < rv.Len(); i++ {
		item := rv.Index(i)
		if item.Kind() == reflect.Pointer && item.IsNil() {
			continue
		}
		values = append(values, item.Interface())
	}
	return values
}
