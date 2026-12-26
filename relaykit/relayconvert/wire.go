package relayconvert

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/ir"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/reasoning"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/tidwall/gjson"
)

// A caller with no edits can pass &ir.Request{Route: route, Raw: raw}. This
// path must also accept multipart and binary bodies without inspecting them.
func convertIntermediateRequest(ctx context.Context, info convmeta.Meta, target types.RelayFormat, source *ir.Request) (*RequestResult, error) {
	from := types.RelayFormat(source.Protocol)
	if from == "" || target == "" {
		return nil, fmt.Errorf("source and target protocols are required")
	}
	raw, err := source.Encode()
	if err != nil {
		return nil, err
	}
	result := &RequestResult{From: from, To: target, Diagnostics: source.Diagnostics}
	if from == target {
		result.Value = raw
		return result, nil
	}
	if source.Family != ir.Conversation || source.Operation != "generate" {
		return nil, fmt.Errorf("request converter from %s/%s to %s is not registered", source.Family, source.Operation, target)
	}
	native, err := nativeRequest(from)
	if err != nil {
		return nil, err
	}
	if err = kitutil.Unmarshal(raw, native); err != nil {
		return nil, reasoning.AsClientError(err)
	}
	unknown := unknownMembers(raw, native, from, target)
	if err = types.RejectConversionLoss(convmeta.OptionsOf(info).EffectiveToolLossPolicy(), unknown); err != nil {
		result.Diagnostics = append(slices.Clone(result.Diagnostics), unknown...)
		return result, err
	}
	result, err = ConvertRequest(ctx, info, target, native)
	if result != nil {
		result.Diagnostics = append(result.Diagnostics, source.Diagnostics...)
		result.Diagnostics = append(result.Diagnostics, unknown...)
	}
	return result, err
}

func nativeRequest(protocol types.RelayFormat) (dto.Request, error) {
	switch protocol {
	case types.RelayFormatOpenAI:
		return new(dto.GeneralOpenAIRequest), nil
	case types.RelayFormatOpenAIResponses:
		return new(dto.OpenAIResponsesRequest), nil
	case types.RelayFormatClaude:
		return new(dto.ClaudeRequest), nil
	case types.RelayFormatGemini:
		return new(dto.GeminiChatRequest), nil
	default:
		return nil, fmt.Errorf("unregistered conversation protocol %q", protocol)
	}
}

// Unknown top-level fields cannot be forwarded to a different protocol. Key
// order follows the wire; the diagnostic never includes the field's value.
func unknownMembers(raw json.RawMessage, native any, from, to types.RelayFormat) []types.ConversionDiagnostic {
	known := map[string]bool{}
	fields := reflect.TypeOf(native).Elem()
	for index := range fields.NumField() {
		field := fields.Field(index)
		key, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		if key != "" && key != "-" {
			known[strings.ToLower(key)] = true
		}
	}
	if from == types.RelayFormatGemini {
		known["system_instruction"] = true
		known["continuation_token"] = true
	}
	var diagnostics []types.ConversionDiagnostic
	gjson.ParseBytes(raw).ForEach(func(key, value gjson.Result) bool {
		if !known[strings.ToLower(key.String())] {
			diagnostics = append(diagnostics, types.ConversionDiagnostic{
				From: from, To: to, Code: "unknown_field_omitted", Path: key.String(),
				Severity: types.ConversionDiagnosticWarning, Message: "source extension is not represented in the target protocol",
			})
		}
		return true
	})
	return diagnostics
}

func convertIntermediateResponse(ctx context.Context, info convmeta.Meta, target types.RelayFormat, source *ir.Response) (*ResponseResult, error) {
	from := types.RelayFormat(source.Protocol)
	if from == "" || target == "" {
		return nil, fmt.Errorf("source and target protocols are required")
	}
	response := &ResponseResult{From: from, To: target, Usage: source.Usage, Diagnostics: source.Diagnostics}
	if from == target {
		response.Value = source.Raw
		return response, nil
	}
	if source.Family != ir.Conversation {
		return nil, fmt.Errorf("response converter from %s to %s is not registered", from, target)
	}
	native, err := nativeResponse(from, source.Raw, false)
	if err != nil {
		return nil, err
	}
	unknown := unknownMembers(source.Raw, native, from, target)
	if err := types.RejectConversionLoss(convmeta.OptionsOf(info).EffectiveToolLossPolicy(), unknown); err != nil {
		response.Diagnostics = append(slices.Clone(response.Diagnostics), unknown...)
		return response, err
	}
	result, err := ConvertResponse(ctx, info, target, native)
	if result != nil {
		result.Diagnostics = append(result.Diagnostics, source.Diagnostics...)
		result.Diagnostics = append(result.Diagnostics, unknown...)
	}
	return result, err
}

func convertIntermediateEvent(ctx context.Context, info convmeta.Meta, state *ResponseStreamState, event *ir.Event) ([]ResponseResult, error) {
	from := types.RelayFormat(event.Protocol)
	if from != state.From {
		return nil, fmt.Errorf("expected %s stream, got %s", state.From, from)
	}
	state.rememberDiagnostics(event.Diagnostics)
	if from == state.To {
		state.rememberUsage(event.Usage)
		return responseStreamResults(state, []any{event.Raw}, event.Usage, state.takeDiagnostics(true)), nil
	}
	if event.Family != ir.Conversation {
		return nil, fmt.Errorf("unsupported stream family %s", event.Family)
	}
	native, err := nativeResponse(from, event.Raw, true)
	if err != nil {
		return nil, err
	}
	unknown := unknownMembers(event.Raw, native, from, state.To)
	state.rememberDiagnostics(unknown)
	if err := types.RejectConversionLoss(convmeta.OptionsOf(info).EffectiveToolLossPolicy(), unknown); err != nil {
		return nil, err
	}
	return ConvertStreamResponseChunk(ctx, info, state, native)
}

func nativeResponse(protocol types.RelayFormat, raw json.RawMessage, stream bool) (any, error) {
	var native any
	switch protocol {
	case types.RelayFormatOpenAI:
		if stream {
			native = new(dto.ChatCompletionsStreamResponse)
		} else {
			native = new(dto.OpenAITextResponse)
		}
	case types.RelayFormatOpenAIResponses:
		if stream {
			native = new(dto.ResponsesStreamResponse)
		} else {
			native = new(dto.OpenAIResponsesResponse)
		}
	case types.RelayFormatClaude:
		native = new(dto.ClaudeResponse)
	case types.RelayFormatGemini:
		native = new(dto.GeminiChatResponse)
	default:
		return nil, fmt.Errorf("unregistered conversation protocol %q", protocol)
	}
	return native, kitutil.Unmarshal(raw, native)
}
