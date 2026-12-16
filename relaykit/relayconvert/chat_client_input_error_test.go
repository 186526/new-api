package relayconvert

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	oaichat "github.com/QuantumNous/new-api/relaykit/relayconvert/internal/oai_chat"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/reasoning"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// chatConvertedLanes are the targets a Chat body is converted into. A native
// Chat channel forwards the client's bytes untouched, so no converter can
// reject them there and there is nothing to assert.
var chatConvertedLanes = []types.RelayFormat{
	types.RelayFormatClaude,
	types.RelayFormatGemini,
	types.RelayFormatOpenAIResponses,
}

// The registry decodes a Chat request's functions, tools, tool_choice,
// function_call and web_search_options before it hands the request to a target
// converter, and it returns that error ahead of the converter. A body it cannot
// decode is the client's own, so the error carries the client marker on every
// target: without it the host answers 500 for a request that no channel could
// have served.
func TestConvertRequestMarksUndecodableChatMembersAsClientErrors(t *testing.T) {
	for _, tc := range []struct {
		name    string
		payload string
		want    string
	}{
		{
			name:    "legacy functions of the wrong JSON type",
			payload: `{"model":"gpt-test","messages":[{"role":"user","content":"hi"}],"functions":123}`,
			want:    "invalid legacy functions",
		},
		{
			name:    "tool of a type that carries no native payload",
			payload: `{"model":"gpt-test","messages":[{"role":"user","content":"hi"}],"tools":[{"type":"web_search"}]}`,
			want:    `tools[0] has unsupported type "web_search" without a native payload`,
		},
		{
			name:    "tool whose custom payload is not an object",
			payload: `{"model":"gpt-test","messages":[{"role":"user","content":"hi"}],"tools":[{"type":"web_search","custom":123}]}`,
			want:    "tools[0]: ",
		},
		{
			name:    "tool_choice of the wrong JSON type",
			payload: `{"model":"gpt-test","messages":[{"role":"user","content":"hi"}],"tool_choice":123}`,
			want:    "invalid Chat tool_choice",
		},
		{
			name:    "function tool_choice without a name",
			payload: `{"model":"gpt-test","messages":[{"role":"user","content":"hi"}],"tool_choice":{"type":"function","function":{}}}`,
			want:    "Chat function tool_choice requires function.name",
		},
		{
			name:    "legacy function_call of the wrong JSON type",
			payload: `{"model":"gpt-test","messages":[{"role":"user","content":"hi"}],"function_call":123}`,
			want:    "invalid legacy function_call",
		},
		{
			name:    "legacy function_call without a name",
			payload: `{"model":"gpt-test","messages":[{"role":"user","content":"hi"}],"function_call":{"name":""}}`,
			want:    "legacy function_call requires name",
		},
		{
			name:    "tool_choice and legacy function_call together",
			payload: `{"model":"gpt-test","messages":[{"role":"user","content":"hi"}],"tool_choice":"auto","function_call":{"name":"lookup"}}`,
			want:    "tool_choice and legacy function_call cannot both be converted",
		},
		{
			name:    "web_search_options.user_location of the wrong JSON type",
			payload: `{"model":"gpt-test","messages":[{"role":"user","content":"hi"}],"web_search_options":{"user_location":123}}`,
			want:    "invalid web_search_options.user_location",
		},
	} {
		for _, target := range chatConvertedLanes {
			t.Run(tc.name+"/"+string(target), func(t *testing.T) {
				_, err := ConvertRequest(context.Background(), conversionTestInfo("gpt-test"), target, chatRequest(t, tc.payload))

				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.want)
				assert.True(t, reasoning.IsClientError(err),
					"the registry rejected the client's own bytes, so every target answers 400")
			})
		}
	}
}

// A target converter reads more client members while it builds its body, and
// each rejection below is the client's own: the Gemini extra body object with
// every shape it checks inside that object, the arguments an assistant turn
// replays for a call the client recorded, the choice count and the model name
// the Responses converter refuses.
//
// The extra body checks are listed one by one because the same block holds a
// host-side failure, the marshal of the image config this host assembles, and a
// block-wide marker would have classified that one as the client's too.
//
// The Responses rows name their lane because that converter is the only one that
// reads a choice count or a model name; the other targets carry both members
// without reading them.
func TestConvertRequestMarksChatTargetRejectionsAsClientErrors(t *testing.T) {
	for _, tc := range []struct {
		name    string
		payload string
		want    string
		// targets narrows the row to the lanes whose converter reads it; an
		// empty list runs it on every lane a Chat body is converted for.
		targets []types.RelayFormat
	}{
		{
			name:    "extra body that is not an object",
			payload: `{"model":"gpt-test","messages":[{"role":"user","content":"hi"}],"extra_body":[1]}`,
			want:    "invalid extra body",
		},
		{
			name:    "camelCase thinkingConfig instead of thinking_config",
			payload: `{"model":"gpt-test","messages":[{"role":"user","content":"hi"}],"extra_body":{"google":{"thinkingConfig":{}}}}`,
			want:    "extra_body.google.thinkingConfig is not supported",
		},
		{
			name:    "camelCase thinkingBudget instead of thinking_budget",
			payload: `{"model":"gpt-test","messages":[{"role":"user","content":"hi"}],"extra_body":{"google":{"thinking_config":{"thinkingBudget":1}}}}`,
			want:    "extra_body.google.thinking_config.thinkingBudget is not supported",
		},
		{
			name:    "thinking_budget that is not an integer",
			payload: `{"model":"gpt-test","messages":[{"role":"user","content":"hi"}],"extra_body":{"google":{"thinking_config":{"thinking_budget":"big"}}}}`,
			want:    "extra_body.google.thinking_config.thinking_budget must be an integer",
		},
		{
			name:    "include_thoughts that is not a boolean",
			payload: `{"model":"gpt-test","messages":[{"role":"user","content":"hi"}],"extra_body":{"google":{"thinking_config":{"include_thoughts":"yes"}}}}`,
			want:    "extra_body.google.thinking_config.include_thoughts must be a boolean",
		},
		{
			name:    "thinking_level that is not a string",
			payload: `{"model":"gpt-test","messages":[{"role":"user","content":"hi"}],"extra_body":{"google":{"thinking_config":{"thinking_level":5}}}}`,
			want:    "extra_body.google.thinking_config.thinking_level must be a string",
		},
		{
			name:    "camelCase imageConfig instead of image_config",
			payload: `{"model":"gpt-test","messages":[{"role":"user","content":"hi"}],"extra_body":{"google":{"imageConfig":{}}}}`,
			want:    "extra_body.google.imageConfig is not supported",
		},
		{
			name:    "camelCase aspectRatio instead of aspect_ratio",
			payload: `{"model":"gpt-test","messages":[{"role":"user","content":"hi"}],"extra_body":{"google":{"image_config":{"aspectRatio":"1:1"}}}}`,
			want:    "extra_body.google.image_config.aspectRatio is not supported",
		},
		{
			name:    "camelCase imageSize instead of image_size",
			payload: `{"model":"gpt-test","messages":[{"role":"user","content":"hi"}],"extra_body":{"google":{"image_config":{"imageSize":"2K"}}}}`,
			want:    "extra_body.google.image_config.imageSize is not supported",
		},
		{
			name: "replayed tool call with arguments that are not JSON",
			payload: `{"model":"gpt-test","messages":[{"role":"user","content":"hi"},` +
				`{"role":"assistant","content":"","tool_calls":[{"id":"call_1","type":"function","function":{"name":"lookup","arguments":"{bad"}}]}]}`,
			want: "invalid arguments for function lookup",
		},
		{
			// Responses returns one choice from one request, so the converter
			// refuses the count the client asked for.
			name:    "more than one choice",
			payload: `{"model":"gpt-test","n":2,"messages":[{"role":"user","content":"hi"}]}`,
			want:    "n>1 is not supported in responses compatibility mode",
			targets: []types.RelayFormat{types.RelayFormatOpenAIResponses},
		},
		{
			name:    "empty model",
			payload: `{"model":"","messages":[{"role":"user","content":"hi"}]}`,
			want:    "model is required",
			targets: []types.RelayFormat{types.RelayFormatOpenAIResponses},
		},
	} {
		for _, target := range chatTargetLanes(tc.targets) {
			t.Run(tc.name+"/"+string(target), func(t *testing.T) {
				_, err := ConvertRequest(context.Background(), conversionTestInfo("gpt-test"), target, chatRequest(t, tc.payload))

				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.want)
				assert.True(t, reasoning.IsClientError(err),
					"the client's own body was rejected by the target, so the host answers 400")
			})
		}
	}
}

// chatTargetLanes is the lanes a row runs on. A row without targets runs on the
// Gemini lane, whose converter reads the members the rows above name; the
// Responses rows name their own lane because it is the one that reads a choice
// count or a model name.
func chatTargetLanes(narrowed []types.RelayFormat) []types.RelayFormat {
	if len(narrowed) > 0 {
		return narrowed
	}
	return []types.RelayFormat{types.RelayFormatGemini}
}

// A function schema the Gemini converter cannot decode carries the client
// marker, as toolconv/encode.go marks the same class for the Responses target
// and the Claude target marks an object it cannot read (encode.go:578).
//
// The converter is called directly because every registry route clears the
// tools before it runs: executeRequestSteps extracts them first, each extractor
// nils the clone's Tools, and AttachRequest writes them into the converted body
// afterwards. That was checked on the single-step OpenAI to Gemini route and on
// the two-step Claude to Chat to Gemini route (text_converter_registry.go:148),
// where step one writes an empty tool list because the Claude extractor already
// cleared it. The production entry therefore covers the readable form of the
// same class instead: a schema the request decode accepts and the schema read
// rejects, through the undecodable-schema row in relay/chat_client_input_test.go.
func TestOpenAIChatToGeminiMarksUndecodableFunctionSchema(t *testing.T) {
	request := *chatRequest(t, `{"model":"gpt-test","messages":[{"role":"user","content":"hi"}],"tools":[{"type":"function","function":{"name":"lookup","parameters":{"type":"object"}}}]}`)
	request.Tools[0].Function.Parameters = json.RawMessage("{bad")

	_, err := oaichat.OpenAIChatRequestToGeminiGenerateContent(context.Background(), request, conversionTestInfo("gpt-test"))

	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid tool parameters")
	assert.True(t, reasoning.IsClientError(err),
		"the schema is the client's own bytes, so the host answers 400")
}

// A body every target can read must not carry the marker: the classification
// above would otherwise be true of any conversion failure at all.
func TestConvertRequestLeavesReadableChatBodyUnmarked(t *testing.T) {
	payload := `{"model":"gpt-test","messages":[{"role":"user","content":"hi"},{"role":"assistant","content":"hello"}],` +
		`"tools":[{"type":"function","function":{"name":"lookup","parameters":{"type":"object"}}}],"tool_choice":"auto"}`

	for _, target := range chatConvertedLanes {
		t.Run(string(target), func(t *testing.T) {
			_, err := ConvertRequest(context.Background(), conversionTestInfo("gpt-test"), target, chatRequest(t, payload))
			require.NoError(t, err)
		})
	}
}

// An image the client embedded can only be read from the body, so a read
// failure is the client's: no retry of the same bytes can make them readable.
// A URL source is a resource outside the request whose fetch can fail for a
// while, so the same request may succeed later and the failure is attributed to
// the relay rather than to the client's bytes.
//
// The two are told apart by types.FileSource alone, which is what the marker
// follows; the table below fixes that split on both sides, for each target that
// reads media while it converts. The Claude and Gemini targets both resolve the
// image parts of a message, so a body must not land on a different status just
// because the request was routed to one target rather than the other.
func TestConvertRequestSplitsChatMediaReadFailureBySource(t *testing.T) {
	useChatMediaResolver(t, MediaResolver{
		GetBase64Data: func(c context.Context, source types.FileSource, reason ...string) (string, string, error) {
			if source.IsURL() {
				return "", "", fmt.Errorf("fixture: %s is unreachable", source.GetIdentifier())
			}
			return "", "", fmt.Errorf("fixture: inline image is unreadable")
		},
		DecodeBase64FileData: func(base64String string) (string, string, error) {
			return "", "", fmt.Errorf("fixture: markdown image data is not base64")
		},
	})

	for _, tc := range []struct {
		name      string
		payload   string
		want      string
		clientErr bool
		// targets narrows the row to the targets that read it; an empty list
		// runs it on every target that resolves media.
		targets []types.RelayFormat
	}{
		{
			name:      "markdown data URL the Gemini target decodes itself",
			payload:   `{"model":"gpt-test","messages":[{"role":"user","content":"see ![a](data:image/png;base64,broken)"}]}`,
			want:      "decode markdown base64 image data failed",
			clientErr: true,
			targets:   []types.RelayFormat{types.RelayFormatGemini},
		},
		{
			name:      "inline image in the body",
			payload:   `{"model":"gpt-test","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"data:image/png;base64,aGVsbG8="}}]}]}`,
			want:      "get file data from 'base64:",
			clientErr: true,
		},
		{
			name:      "image behind an external URL",
			payload:   `{"model":"gpt-test","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"http://127.0.0.1:1/a.png"}}]}]}`,
			want:      "is unreachable",
			clientErr: false,
		},
	} {
		for _, target := range chatMediaLanes(tc.targets) {
			t.Run(tc.name+"/"+string(target), func(t *testing.T) {
				_, err := ConvertRequest(context.Background(), conversionTestInfo("gpt-test"), target, chatRequest(t, tc.payload))

				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.want)
				assert.Equal(t, tc.clientErr, reasoning.IsClientError(err),
					"the marker follows where the bytes came from: the body is the client's, a fetch outside it is not")
			})
		}
	}
}

// chatMediaLanes is the targets that resolve a Chat message's media parts: the
// Claude target builds an image block from them and the Gemini target an
// inlineData part.
func chatMediaLanes(narrowed []types.RelayFormat) []types.RelayFormat {
	if len(narrowed) > 0 {
		return narrowed
	}
	return []types.RelayFormat{types.RelayFormatClaude, types.RelayFormatGemini}
}

// The resolver reports a malformed inline body through its own wrapping, so the
// classification cannot rely on that wrapper staying generic: it also looks for
// base64.CorruptInputError in the chain. That only works while the converter
// wraps the resolver's error with %w, which is what this test pins.
func TestConvertRequestKeepsChatMediaDecodeErrorInTheChain(t *testing.T) {
	useChatMediaResolver(t, MediaResolver{
		GetBase64Data: func(c context.Context, source types.FileSource, reason ...string) (string, string, error) {
			return "", "", fmt.Errorf("could not load %s: %w", source.GetIdentifier(), base64.CorruptInputError(3))
		},
		DecodeBase64FileData: func(base64String string) (string, string, error) {
			return "", "", base64.CorruptInputError(3)
		},
	})

	_, err := ConvertRequest(context.Background(), conversionTestInfo("gpt-test"), types.RelayFormatClaude,
		chatRequest(t, `{"model":"gpt-test","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"data:image/png;base64,!!!notbase64"}}]}]}`))

	require.Error(t, err)
	var corrupt base64.CorruptInputError
	assert.ErrorAs(t, err, &corrupt, "the converter's wrapping must keep the decode failure reachable")
}

// A MIME type the target cannot accept is what the client declared in the body,
// so it answers 400 on the lane that refuses it.
func TestConvertRequestMarksUnsupportedChatMediaMimeType(t *testing.T) {
	useChatMediaResolver(t, MediaResolver{
		GetBase64Data: func(c context.Context, source types.FileSource, reason ...string) (string, string, error) {
			return "aGVsbG8=", "image/svg+xml", nil
		},
		DecodeBase64FileData: func(base64String string) (string, string, error) {
			return "aGVsbG8=", "image/svg+xml", nil
		},
	})

	_, err := ConvertRequest(context.Background(), conversionTestInfo("gpt-test"), types.RelayFormatGemini,
		chatRequest(t, `{"model":"gpt-test","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"data:image/svg+xml;base64,PHN2Zy8+"}}]}]}`))

	require.Error(t, err)
	assert.Contains(t, err.Error(), "mime type is not supported by Gemini")
	assert.True(t, reasoning.IsClientError(err),
		"the client chose the media type, so the host answers 400")
}

// chatRequest decodes a payload the way the host decodes the client's body.
func chatRequest(t *testing.T, payload string) *dto.GeneralOpenAIRequest {
	t.Helper()
	var request dto.GeneralOpenAIRequest
	require.NoError(t, kitutil.Unmarshal([]byte(payload), &request))
	return &request
}

// useChatMediaResolver swaps the package media resolver for one test and puts
// back the deterministic resolver TestMain installs. The resolver is a
// package-level global, so a test that swaps it must not run in parallel.
func useChatMediaResolver(t *testing.T, resolver MediaResolver) {
	t.Helper()
	SetMediaResolver(resolver)
	t.Cleanup(func() {
		SetMediaResolver(MediaResolver{
			GetBase64Data: func(c context.Context, source types.FileSource, reason ...string) (string, string, error) {
				return "aGVsbG8=", "image/png", nil
			},
			DecodeBase64FileData: func(base64String string) (string, string, error) {
				return "aGVsbG8=", "image/png", nil
			},
		})
	})
}
