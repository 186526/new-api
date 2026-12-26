package relayconvert

import (
	"context"
	"fmt"
	"strings"

	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/relaykit/ir"
	"github.com/186526/new-api/relaykit/relayconvert/convmeta"
	"github.com/186526/new-api/relaykit/relayconvert/internal/toolconv"
	"github.com/186526/new-api/relaykit/types"
)

func executeResponseSpec(c context.Context, info convmeta.Meta, from types.RelayFormat, target types.RelayFormat, response any, spec ResponseConverterSpec) (*ResponseResult, error) {
	steps, err := expandResponseConverterSteps(spec)
	if err != nil {
		return nil, err
	}
	return executeResponseSteps(c, info, from, target, response, spec.ID, spec.Quality, steps)
}

func executeResponseSteps(c context.Context, info convmeta.Meta, from types.RelayFormat, target types.RelayFormat, response any, converter string, quality ResponseConverterQuality, specs []ResponseConverterSpec) (*ResponseResult, error) {
	outcome := ir.Outcome{Diagnostics: toolconv.InspectResponse(from, target, response)}
	current, hostedResponse, err := toolconv.ExtractHostedResponse(from, response)
	if err != nil {
		return nil, err
	}
	answer := ir.ConversationResponse{Hosted: hostedResponse}
	steps := make([]ResponseStep, 0, len(specs))
	for _, spec := range specs {
		var step ResponseStep
		var err error
		current, outcome.Usage, step, err = executeResponseStep(c, info, spec, current)
		if err != nil {
			return nil, err
		}
		steps = append(steps, step)
	}
	current, hostedDiagnostics, err := toolconv.AttachHostedResponse(target, current, answer.Hosted, convmeta.OptionsOf(info))
	if err != nil {
		return nil, err
	}
	outcome.Diagnostics = append(outcome.Diagnostics, hostedDiagnostics...)

	converters := make([]string, 0, len(steps))
	for _, step := range steps {
		converters = append(converters, step.Converter)
	}
	if converter == "" {
		converter = strings.Join(converters, ",")
	}
	return &ResponseResult{
		Value:       current,
		Usage:       outcome.Usage,
		From:        from,
		To:          target,
		Converter:   converter,
		Quality:     quality,
		Steps:       steps,
		Stream:      false,
		Diagnostics: outcome.Diagnostics,
	}, nil
}

func executeResponseStep(c context.Context, info convmeta.Meta, spec ResponseConverterSpec, response any) (any, *dto.Usage, ResponseStep, error) {
	if spec.Convert == nil {
		return nil, nil, ResponseStep{}, fmt.Errorf("response converter %q has no non-stream implementation", spec.ID)
	}

	value, usage, err := spec.Convert(c, info, response)
	if err != nil {
		return nil, nil, ResponseStep{}, err
	}
	return value, usage, ResponseStep{
		Converter: spec.ID,
		From:      spec.From,
		To:        spec.To,
	}, nil
}

func executeStatelessStreamResponseSpec(c context.Context, info convmeta.Meta, from types.RelayFormat, target types.RelayFormat, response any, spec ResponseConverterSpec) (*ResponseResult, error) {
	diagnostics := toolconv.InspectStreamResponse(from, target, response)
	steps, err := expandResponseConverterSteps(spec)
	if err != nil {
		return nil, err
	}
	current := response
	var usage *dto.Usage
	resultSteps := make([]ResponseStep, 0, len(steps))
	for _, step := range steps {
		if isNilResponse(current) {
			current = nil
			break
		}
		if step.ConvertStream == nil {
			return nil, fmt.Errorf("response converter %q has no stream implementation", step.ID)
		}
		var err error
		current, usage, err = step.ConvertStream(c, info, current)
		if err != nil {
			return nil, err
		}
		resultSteps = append(resultSteps, ResponseStep{
			Converter: step.ID,
			From:      step.From,
			To:        step.To,
		})
	}
	return &ResponseResult{
		Value:       current,
		Usage:       usage,
		From:        from,
		To:          target,
		Converter:   spec.ID,
		Quality:     spec.Quality,
		Steps:       resultSteps,
		Stream:      true,
		Diagnostics: diagnostics,
	}, nil
}
