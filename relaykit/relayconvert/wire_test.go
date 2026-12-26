package relayconvert

import (
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/ir"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/require"
)

func TestIntermediateRequestPreservesNativeAndReportsLoss(t *testing.T) {
	raw := json.RawMessage(`  {"model":"base","messages":[{"role":"user","content":"hi"}],"vendor_extension":{"future":true}}`)
	source := &ir.Request{Route: ir.RouteForPath("/v1/chat/completions"), Raw: raw}
	native, err := ConvertRequest(t.Context(), nil, types.RelayFormatOpenAI, source)
	require.NoError(t, err)
	require.Same(t, &raw[0], &native.Value.(json.RawMessage)[0])
	typed, err := ir.DecodeRequest(source.Route, raw)
	require.NoError(t, err)
	typed.Model = "next"
	result, err := ConvertRequest(t.Context(), nil, types.RelayFormatOpenAIResponses, typed)
	require.NoError(t, err)
	require.Equal(t, "next", result.Value.(*dto.OpenAIResponsesRequest).Model)
	require.Len(t, result.Diagnostics, 1)
	require.Equal(t, "vendor_extension", result.Diagnostics[0].Path)
	strict := &convmeta.Values{Options: &convmeta.Options{ToolLossPolicy: types.ConversionLossPolicyStrict}}
	_, err = ConvertRequest(t.Context(), strict, types.RelayFormatOpenAIResponses, source)
	require.ErrorAs(t, err, new(*types.ConversionLossError))
}

func TestIntermediateResponseAndChunkReuseUsage(t *testing.T) {
	route := ir.RouteForPath("/v1/messages")
	source, err := ir.DecodeResponse(route, []byte(`{"id":"msg","type":"message","model":"m","role":"assistant","content":[{"type":"text","text":"hello"}],"usage":{"input_tokens":7,"output_tokens":3}}`))
	require.NoError(t, err)
	response, err := ConvertResponse(t.Context(), nil, types.RelayFormatOpenAI, source)
	require.NoError(t, err)
	require.Equal(t, "hello", response.Value.(*dto.OpenAITextResponse).Choices[0].Content)
	require.Equal(t, 7, response.Usage.PromptTokens)
	event, err := ir.DecodeEvent(route, []byte(`{"type":"message_delta","usage":{"output_tokens":6},"delta":{"stop_reason":"end_turn"}}`))
	require.NoError(t, err)
	state, err := NewResponseStreamState(types.RelayFormatClaude, types.RelayFormatClaude, ResponseStreamOptions{})
	require.NoError(t, err)
	frames, err := ConvertStreamResponseChunk(t.Context(), nil, state, event)
	require.NoError(t, err)
	require.Len(t, frames, 1)
	require.Equal(t, event.Raw, frames[0].Value)
	require.Equal(t, 6, state.Usage().CompletionTokens)
}

func TestEscapedAdditionalToolsAndHostedHistory(t *testing.T) {
	request := &dto.OpenAIResponsesRequest{Model: "m", Input: json.RawMessage(`[{"type":"additio\u006eal_tools","tools":[{"type":"function","name":"extra","parameters":{"type":"object"}}]},{"role":"user","content":"hello"},{"type":"web_search_call","id":"call"}]`)}
	result, err := ConvertRequest(t.Context(), nil, types.RelayFormatOpenAI, request)
	require.NoError(t, err)
	chat := result.Value.(*dto.GeneralOpenAIRequest)
	require.Len(t, chat.Tools, 1)
	require.Equal(t, "extra", chat.Tools[0].Function.Name)
	require.Len(t, chat.Messages, 1)
	require.Equal(t, "hello", chat.Messages[0].Content)
	require.Contains(t, string(request.Input), "web_search_call")
}

func TestIntermediateStrictResponseAndEventRejectUnknownFields(t *testing.T) {
	strict := &convmeta.Values{Options: &convmeta.Options{ToolLossPolicy: types.ConversionLossPolicyStrict}}
	route := ir.RouteForPath("/v1/messages")
	response, err := ir.DecodeResponse(route, []byte(`{"id":"message","type":"message","content":[],"vendor_extension":true}`))
	require.NoError(t, err)
	result, err := ConvertResponse(t.Context(), strict, types.RelayFormatOpenAI, response)
	require.ErrorAs(t, err, new(*types.ConversionLossError))
	require.Nil(t, result.Value)
	require.Equal(t, "vendor_extension", result.Diagnostics[0].Path)
	event, err := ir.DecodeEvent(route, []byte(`{"type":"message_stop","vendor_extension":true}`))
	require.NoError(t, err)
	state, err := NewResponseStreamState(types.RelayFormatClaude, types.RelayFormatOpenAI, ResponseStreamOptions{})
	require.NoError(t, err)
	results, err := ConvertStreamResponseChunk(t.Context(), strict, state, event)
	require.ErrorAs(t, err, new(*types.ConversionLossError))
	require.Empty(t, results)
	require.Equal(t, "vendor_extension", state.Diagnostics()[0].Path)
}

func TestIntermediatePassthroughPreservesOpaqueContent(t *testing.T) {
	route := ir.RouteForPath("/v1/chat/completions")
	raw := []byte(`{"choices":[{"delta":{"content":[{"type":"text","text":"hello"}]}}]}`)
	event, err := ir.DecodeEvent(route, raw)
	require.NoError(t, err)
	state, err := NewResponseStreamState(types.RelayFormatOpenAI, types.RelayFormatOpenAI, ResponseStreamOptions{})
	require.NoError(t, err)
	results, err := ConvertStreamResponseChunk(t.Context(), nil, state, event)
	require.NoError(t, err)
	require.Len(t, results, 1)
	require.Same(t, &raw[0], &results[0].Value.(json.RawMessage)[0])
}
