package relay

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAntigravityRelayWire(t *testing.T) {
	const modelName = "gemini-4-neon-medium"
	const prompt = "Say <hello>, & goodbye."
	const wireContents = `"contents":[{"role":"user", "parts":[{"text":"Say <hello>, & goodbye."}]}]`
	const defaultUA = "antigravity/cli/1.5.20 (aidev_client; os_type=linux; arch=amd64; cl=1031873201; auth_method=consumer)"
	const overriddenUA = "antigravity/cli/1.5.20 (aidev_client; os_type=linux; arch=amd64; cl=42; auth_method=consumer)"
	for _, route := range []struct {
		name, path, extraThinking, changeList, userAgent string
	}{
		{"gemini camelCase", "/v1beta/models/" + modelName + ":generateContent", `"includeRawThoughts":true,"enableThinking":false,"prefixMismatchBehavior":"drop"`, "", defaultUA},
		{"gemini snake_case", "/v1beta/models/" + modelName + ":generateContent", `"include_raw_thoughts":true,"enable_thinking":false,"prefix_mismatch_behavior":"drop"`, "42", overriddenUA},
		{"claude", "/v1/messages", "", "", defaultUA},
		{"responses", "/v1/responses", "", "", defaultUA},
		{"chat via responses", "/v1/chat/completions", "", "", defaultUA},
	} {
		t.Run(route.name, func(t *testing.T) {
			t.Setenv("ANTIGRAVITY_CLI_CHANGE_LIST", route.changeList)
			type upstreamRequest struct {
				body, proto, userAgent, accept, forwardedAccept string
			}
			captured := make(chan upstreamRequest, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if err != nil {
					http.Error(w, "could not read request", http.StatusBadRequest)
					return
				}
				captured <- upstreamRequest{string(body), r.Proto, r.UserAgent(), r.Header.Get("Accept"), r.Header.Get("X-Forwarded-Accept")}
				http.Error(w, `{"error":{"message":"stop after capture"}}`, http.StatusTeapot)
			}))
			defer server.Close()

			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			ctx.Request = httptest.NewRequest(http.MethodPost, route.path, nil)
			ctx.Request.Header.Set("Content-Type", "application/json")
			ctx.Request.Header.Set("Accept", "application/json")
			common.SetContextKey(ctx, constant.ContextKeyChannelType, constant.ChannelTypeAntigravity)
			common.SetContextKey(ctx, constant.ContextKeyChannelBaseUrl, server.URL)
			common.SetContextKey(ctx, constant.ContextKeyOriginalModel, modelName)
			common.SetContextKey(ctx, constant.ContextKeyChannelKey, `{"access_token":"test-access","refresh_token":"test-refresh","project_id":"test-project","expired":"2099-01-01T00:00:00Z"}`)
			ctx.Request.Header.Set("X-Client-Accept", "application/json")
			overrides := map[string]map[string]any{
				"gemini camelCase":   {"*": ""},
				"gemini snake_case":  {"re:(?i)^accept$": ""},
				"claude":             {"Accept": "application/vnd.example+json"},
				"responses":          {"Accept": "{client_header:X-Client-Accept}"},
				"chat via responses": {"X-Forwarded-Accept": "{client_header:Accept}"},
			}
			common.SetContextKey(ctx, constant.ContextKeyChannelHeaderOverride, overrides[route.name])

			switch route.name {
			case "gemini camelCase", "gemini snake_case":
				var request dto.GeminiChatRequest
				require.NoError(t, json.Unmarshal([]byte(`{"contents":[{"role":"user","parts":[{"text":"`+prompt+`"}]}],"generationConfig":{"thinkingConfig":{`+route.extraThinking+`}}}`), &request))
				ordinaryJSON, err := json.Marshal(request.GenerationConfig.ThinkingConfig)
				require.NoError(t, err)
				require.Equal(t, `{}`, string(ordinaryJSON))
				apiErr := GeminiHelper(ctx, relaycommon.GenRelayInfoGemini(ctx, &request))
				require.NotNil(t, apiErr)
				require.Equal(t, http.StatusTeapot, apiErr.StatusCode, "%v", apiErr)
			case "claude":
				request := &dto.ClaudeRequest{Model: modelName, Messages: []dto.ClaudeMessage{{Role: "user", Content: prompt}}}
				apiErr := ClaudeHelper(ctx, relaycommon.GenRelayInfoClaude(ctx, request))
				require.NotNil(t, apiErr)
				require.Equal(t, http.StatusTeapot, apiErr.StatusCode, "%v", apiErr)
			case "responses":
				request := &dto.OpenAIResponsesRequest{Model: modelName, Input: json.RawMessage(`"` + prompt + `"`)}
				info := relaycommon.GenRelayInfoResponses(ctx, request)
				adaptor, body, closer, apiErr := PrepareResponsesRequest(ctx, info, request)
				require.Nil(t, apiErr)
				defer closer.Close()
				response, err := adaptor.DoRequest(ctx, info, body)
				require.NoError(t, err)
				httpResponse := response.(*http.Response)
				defer httpResponse.Body.Close()
				require.Equal(t, http.StatusTeapot, httpResponse.StatusCode)
			case "chat via responses":
				request := &dto.GeneralOpenAIRequest{Model: modelName, Messages: []dto.Message{{Role: "user", Content: prompt}}}
				info := relaycommon.GenRelayInfoOpenAI(ctx, request)
				info.InitChannelMeta(ctx)
				adaptor := GetAdaptor(info.ApiType)
				adaptor.Init(info)
				_, apiErr := textRequestViaResponses(ctx, info, adaptor, request)
				require.NotNil(t, apiErr)
				require.Equal(t, http.StatusTeapot, apiErr.StatusCode, "%v", apiErr)
			}

			select {
			case upstream := <-captured:
				require.True(t, json.Valid([]byte(upstream.body)))
				require.Contains(t, upstream.body, wireContents)
				require.Equal(t, "HTTP/1.1", upstream.proto)
				require.Equal(t, route.userAgent, upstream.userAgent)
				if route.name == "claude" {
					require.Equal(t, "application/vnd.example+json", upstream.accept)
				} else {
					require.Empty(t, upstream.accept)
				}
				require.Empty(t, upstream.forwardedAccept)
				if route.extraThinking != "" {
					require.Contains(t, upstream.body, `"includeRawThoughts":true, "enableThinking":false, "prefixMismatchBehavior":"DROP"`)
				}
			default:
				t.Fatal("no request reached the local upstream")
			}
		})
	}
}

// The chat→Responses path must hand an Antigravity response back to the channel
// adaptor: only it unwraps the `{"response":{...}}` envelope, so a Responses
// parser reading the same stream sees no delta and no usage. The non-streaming
// client is served from the same SSE upstream, so restoring the client's
// stream intent is what keeps that branch aggregating instead of passing SSE on.
func TestAntigravityChatViaResponsesStreamsContent(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })

	const modelName = "gemini-4-hydrogen-medium"
	const upstream = "data: " + `{"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"pong"}]}}],"usageMetadata":{"promptTokenCount":38,"candidatesTokenCount":1,"totalTokenCount":39},"modelVersion":"gemini-4-hydrogen"}}` + "\n\n" +
		"data: " + `{"response":{"candidates":[{"content":{"role":"model","parts":[{"thoughtSignature":"signature","text":""}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":38,"candidatesTokenCount":1,"totalTokenCount":39},"modelVersion":"gemini-4-hydrogen"}}` + "\n\n"

	for _, stream := range []bool{true, false} {
		t.Run(fmt.Sprintf("stream=%t", stream), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				w.Header().Set("Content-Disposition", "attachment")
				w.WriteHeader(http.StatusOK)
				_, _ = io.WriteString(w, upstream)
			}))
			defer server.Close()

			recorder := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(recorder)
			ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
			ctx.Request.Header.Set("Content-Type", "application/json")
			common.SetContextKey(ctx, constant.ContextKeyChannelType, constant.ChannelTypeAntigravity)
			common.SetContextKey(ctx, constant.ContextKeyChannelBaseUrl, server.URL)
			common.SetContextKey(ctx, constant.ContextKeyOriginalModel, modelName)
			common.SetContextKey(ctx, constant.ContextKeyChannelKey, `{"access_token":"test-access","refresh_token":"test-refresh","project_id":"test-project","expired":"2099-01-01T00:00:00Z"}`)

			request := &dto.GeneralOpenAIRequest{Model: modelName, Stream: common.GetPointer(stream), Messages: []dto.Message{{Role: "user", Content: "ping"}}}
			info := relaycommon.GenRelayInfoOpenAI(ctx, request)
			info.InitChannelMeta(ctx)
			adaptor := GetAdaptor(info.ApiType)
			adaptor.Init(info)

			usage, apiErr := textRequestViaResponses(ctx, info, adaptor, request)
			require.Nil(t, apiErr)
			require.NotNil(t, usage)
			assert.Equal(t, 39, usage.TotalTokens)

			body := recorder.Body.String()
			assert.Contains(t, body, `"content":"pong"`)
			if stream {
				assert.Contains(t, body, "data: [DONE]")
			} else {
				assert.NotContains(t, body, "data: ")
				assert.Equal(t, "application/json", recorder.Header().Get("Content-Type"))
				assert.Empty(t, recorder.Header().Get("Content-Disposition"))
			}
			assert.Equal(t, relayconstant.RelayModeChatCompletions, info.RelayMode)
		})
	}
}

func TestAntigravityResponsesSchemaWire(t *testing.T) {
	for _, tc := range []struct {
		name, model, schema, typed string
	}{
		{
			"xhigh preserves typed enum names", "gemini-4-neon-xhigh",
			`{"type":"object","properties":{"answer":{"type":"number","minimum":0.1},"list":{"type":"array","items":{"anyOf":[{"type":"integer"},{"type":"null"}]}}}}`,
			`{"type":"OBJECT","properties":{"answer":{"type":"NUMBER","minimum":0.1},"list":{"type":"ARRAY","items":{"anyOf":[{"type":"INTEGER"},{"type":"NULL"}]}}}}`,
		},
		{"raw schema keyword", "", `{"type":"object", "properties":{"answer":{"type":"integer", "const":9007199254740993}}, "required":["answer"]}`, ""},
		{"raw schema precision", "", `{"type":"object", "properties":{"answer":{"maximum":9007199254740993, "type":"integer"}}, "required":["answer"]}`, ""},
		// minimum, maximum and the item/length/property bounds have no proto3
		// presence, so protojson cannot tell a written 0 from an unset field.
		{"zero minimum keeps the raw member", "", `{"type":"integer", "minimum":0}`, ""},
		{"zero maxItems keeps the raw member", "", `{"type":"array", "items":{"type":"string"}, "maxItems":0}`, ""},
		{"zero minLength keeps the raw member", "", `{"type":"string", "minLength":0}`, ""},
		{"zero minProperties keeps the raw member", "", `{"type":"object", "properties":{"qty":{"type":"integer"}}, "minProperties":0}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := captureAntigravityResponses(t, &dto.OpenAIResponsesRequest{
				Model: tc.model,
				Input: json.RawMessage(`"hello"`),
				Text:  json.RawMessage(`{"format":{"type":"json_schema","name":"result","schema":` + tc.schema + `}}`),
			})
			var envelope struct {
				Request struct {
					GenerationConfig struct {
						Typed    json.RawMessage `json:"responseSchema"`
						Raw      json.RawMessage `json:"responseJsonSchema"`
						Thinking struct {
							Level json.RawMessage `json:"thinkingLevel"`
						} `json:"thinkingConfig"`
					} `json:"generationConfig"`
				} `json:"request"`
			}
			require.NoError(t, json.Unmarshal(body, &envelope))
			config := envelope.Request.GenerationConfig
			if tc.typed == "" {
				require.Empty(t, config.Typed)
				require.Equal(t, tc.schema, string(config.Raw))
				return
			}
			require.Equal(t, `"XHIGH"`, string(config.Thinking.Level))
			require.Empty(t, config.Raw)
			require.JSONEq(t, tc.typed, string(config.Typed))
		})
	}
}

func TestAntigravityResponsesFunctionSchemaWire(t *testing.T) {
	const schema = `{"type":"object", "properties":{"answer":{"const":9007199254740993,"type":"integer"}}, "required":["answer"]}`
	body := captureAntigravityResponses(t, &dto.OpenAIResponsesRequest{
		Input: json.RawMessage(`"hello"`),
		Tools: json.RawMessage(`[
			{"type":"web_search"},
			{"type":"function","name":"check","parameters":{"type":"object","properties":{"value":{"type":"string"}}}},
			{"type":"function","name":"lookup","parameters":` + schema + `}
		]`),
	})
	var envelope struct {
		Request struct {
			Tools []struct {
				GoogleSearch         json.RawMessage `json:"googleSearch"`
				FunctionDeclarations []struct {
					Name                 string          `json:"name"`
					Parameters           json.RawMessage `json:"parameters"`
					ParametersJSONSchema json.RawMessage `json:"parametersJsonSchema"`
				} `json:"functionDeclarations"`
			} `json:"tools"`
		} `json:"request"`
	}
	require.NoError(t, json.Unmarshal(body, &envelope))
	require.Len(t, envelope.Request.Tools, 2)
	require.NotEmpty(t, envelope.Request.Tools[0].GoogleSearch)
	declarations := envelope.Request.Tools[1].FunctionDeclarations
	require.Len(t, declarations, 2)
	require.Equal(t, "check", declarations[0].Name)
	require.Empty(t, declarations[0].ParametersJSONSchema)
	require.Equal(t, "lookup", declarations[1].Name)
	require.Empty(t, declarations[1].Parameters)
	require.Equal(t, `{"type":"object", "properties":{"answer":{"const":9007199254740993, "type":"integer"}}, "required":["answer"]}`, string(declarations[1].ParametersJSONSchema))
}

// A typed parameters member also loses a zero bound, and the raw path returns
// early only for the declarations it indexes. Both kinds in one request must
// keep their bytes: the second declaration's minimum survives even though the
// first one took the parametersJsonSchema route.
func TestAntigravityResponsesMixedFunctionSchemaWire(t *testing.T) {
	const schema = `{"type":"object","properties":{"answer":{"const":9007199254740993,"type":"integer"}}}`
	body := captureAntigravityResponses(t, &dto.OpenAIResponsesRequest{
		Input: json.RawMessage(`"hello"`),
		Tools: json.RawMessage(`[
			{"type":"function","name":"lookup","parameters":` + schema + `},
			{"type":"function","name":"qty","parameters":{"type":"object","properties":{"n":{"type":"integer","minimum":0}}}}
		]`),
	})
	var envelope struct {
		Request struct {
			Tools []struct {
				FunctionDeclarations []struct {
					Name                 string          `json:"name"`
					Parameters           json.RawMessage `json:"parameters"`
					ParametersJSONSchema json.RawMessage `json:"parametersJsonSchema"`
				} `json:"functionDeclarations"`
			} `json:"tools"`
		} `json:"request"`
	}
	require.NoError(t, json.Unmarshal(body, &envelope))
	require.Len(t, envelope.Request.Tools, 1)
	declarations := envelope.Request.Tools[0].FunctionDeclarations
	require.Len(t, declarations, 2)
	require.Equal(t, "lookup", declarations[0].Name)
	require.Equal(t, `{"type":"object", "properties":{"answer":{"const":9007199254740993, "type":"integer"}}}`, string(declarations[0].ParametersJSONSchema))
	require.Empty(t, declarations[0].Parameters)
	require.Equal(t, "qty", declarations[1].Name)
	require.Empty(t, declarations[1].ParametersJSONSchema)
	require.Equal(t, `{"properties":{"n":{"minimum":0, "type":"INTEGER"}}, "type":"OBJECT"}`, string(declarations[1].Parameters))
}

// A schema-less function declaration carries parameters: null, which protojson
// reads as an unset field. Reserving that member would write the null back as a
// member no client sent, and agy omits it too.
func TestAntigravitySchemalessFunctionDeclarationWire(t *testing.T) {
	const real = `{"type":"object","properties":{"n":{"type":"integer","minimum":0}}}`
	type declaration struct {
		Name                 string          `json:"name"`
		Parameters           json.RawMessage `json:"parameters"`
		ParametersJSONSchema json.RawMessage `json:"parametersJsonSchema"`
	}
	for _, tc := range []struct{ name, declarations, responsesParameters, geminiParameters string }{
		{
			"absent parameters",
			`[{"name":"ping"},{"name":"q","parameters":` + real + `}]`,
			// The shared converter rewrites a typed schema to the protobuf enum
			// spelling before the wire walk; the walk then keeps those bytes.
			`{"properties":{"n":{"minimum":0, "type":"INTEGER"}}, "type":"OBJECT"}`,
			`{"type":"object", "properties":{"n":{"type":"integer", "minimum":0}}}`,
		},
		{
			"null parameters",
			`[{"name":"ping","parameters":null},{"name":"q","parameters":` + real + `}]`,
			`{"properties":{"n":{"minimum":0, "type":"INTEGER"}}, "type":"OBJECT"}`,
			`{"type":"object", "properties":{"n":{"type":"integer", "minimum":0}}}`,
		},
	} {
		t.Run("responses/"+tc.name, func(t *testing.T) {
			body := captureAntigravityResponses(t, &dto.OpenAIResponsesRequest{
				Input: json.RawMessage(`"hello"`),
				Tools: json.RawMessage(`[
					{"type":"function","name":"ping"},
					{"type":"function","name":"q","parameters":` + real + `}
				]`),
			})
			require.NotContains(t, string(body), `"parameters":null`)
			var envelope struct {
				Request struct {
					Tools []struct {
						FunctionDeclarations []declaration `json:"functionDeclarations"`
					} `json:"tools"`
				} `json:"request"`
			}
			require.NoError(t, json.Unmarshal(body, &envelope))
			require.Len(t, envelope.Request.Tools, 1)
			declarations := envelope.Request.Tools[0].FunctionDeclarations
			require.Len(t, declarations, 2)
			require.Equal(t, "ping", declarations[0].Name)
			require.Empty(t, declarations[0].Parameters)
			require.Empty(t, declarations[0].ParametersJSONSchema)
			require.Equal(t, "q", declarations[1].Name)
			require.Equal(t, tc.responsesParameters, string(declarations[1].Parameters))
		})
		t.Run("gemini/"+tc.name, func(t *testing.T) {
			const modelName = "gemini-4-neon-medium"
			wire := captureAntigravityUpstream(t, "/v1beta/models/"+modelName+":generateContent", modelName, func(ctx *gin.Context) {
				var request dto.GeminiChatRequest
				require.NoError(t, json.Unmarshal([]byte(`{"contents":[{"role":"user","parts":[{"text":"hello"}]}],"tools":{"function_declarations":`+
					tc.declarations+`}}`), &request))
				apiErr := GeminiHelper(ctx, relaycommon.GenRelayInfoGemini(ctx, &request))
				require.NotNil(t, apiErr)
				require.Equal(t, http.StatusTeapot, apiErr.StatusCode, "%v", apiErr)
			})
			require.NotContains(t, string(wire.body), `"parameters":null`)
			var envelope struct {
				Request struct {
					Tools []struct {
						FunctionDeclarations []declaration `json:"functionDeclarations"`
					} `json:"tools"`
				} `json:"request"`
			}
			require.NoError(t, json.Unmarshal(wire.body, &envelope))
			require.Len(t, envelope.Request.Tools, 1)
			declarations := envelope.Request.Tools[0].FunctionDeclarations
			require.Len(t, declarations, 2)
			require.Equal(t, "ping", declarations[0].Name)
			require.Empty(t, declarations[0].Parameters)
			require.Equal(t, "q", declarations[1].Name)
			require.Equal(t, tc.geminiParameters, string(declarations[1].Parameters))
		})
	}
}

func TestAntigravityResponsesThoughtSignatureWire(t *testing.T) {
	body := captureAntigravityResponses(t, &dto.OpenAIResponsesRequest{Input: json.RawMessage(`[
		{"type":"message","role":"user","content":[{"type":"input_text","text":"hello"}]},
		{"type":"function_call","name":"lookup","call_id":"call_1","arguments":"{}"},
		{"type":"function_call_output","call_id":"call_1","output":"done"}
	]`)})
	require.Contains(t, string(body), `"thoughtSignature":"context_engineering_is_the_way_to_go"`)
	require.Contains(t, string(body), `"functionResponse":`)
	require.NotContains(t, string(body), `"thoughtSignature":"context/engineering/is/the/way/to/go"`)
}

func TestAntigravityRuntimeAcceptWire(t *testing.T) {
	const modelName = "gemini-4-neon-medium"
	const staticAccept = "application/vnd.example+json"
	for _, tc := range []struct {
		name, operations, accept, renamed string
	}{
		{"passthrough and rename", `[
			{"mode":"pass_headers","value":["Accept","X-Client-Accept"]},
			{"mode":"copy_header","from":"Accept","to":"X-Renamed"},
			{"mode":"copy_header","from":"X-Client-Accept","to":"Accept"}
		]`, "", ""},
		{"sync move and mapping", `[
			{"mode":"sync_fields","from":"header:Accept","to":"header:X-Intermediate"},
			{"mode":"set_header","path":"X-Intermediate","value":{"$append":"example"}},
			{"mode":"move_header","from":"X-Intermediate","to":"X-Renamed"}
		]`, "", ""},
		{"static replacement and copy", `[
			{"mode":"copy_header","from":"X-Client-Accept","to":"Accept"},
			{"mode":"set_header","path":"Accept","value":"application/vnd.example+json"},
			{"mode":"copy_header","from":"Accept","to":"X-Renamed"}
		]`, staticAccept, staticAccept},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wire := captureAntigravityUpstream(t, "/v1/responses", modelName, func(ctx *gin.Context) {
				ctx.Request.Header.Set("Accept", "application/json")
				ctx.Request.Header.Set("X-Client-Accept", "text/plain")
				var overrides map[string]any
				require.NoError(t, json.Unmarshal([]byte(`{"operations":`+tc.operations+`}`), &overrides))
				common.SetContextKey(ctx, constant.ContextKeyChannelParamOverride, overrides)
				sendAntigravityResponses(t, ctx, &dto.OpenAIResponsesRequest{Model: modelName, Input: json.RawMessage(`"hello"`)})
			})
			require.Equal(t, tc.accept, wire.headers.Get("Accept"))
			require.Equal(t, tc.renamed, wire.headers.Get("X-Renamed"))
			if tc.name == "passthrough and rename" {
				require.Equal(t, "text/plain", wire.headers.Get("X-Client-Accept"))
			}
		})
	}
}

func TestAntigravityGeminiSchemaWire(t *testing.T) {
	const modelName = "gemini-4-neon-medium"
	const schema = `{"type":"object", "properties":{"value":{"const":9007199254740993,"type":"integer"}}}`
	const spaced = `{"type":"object", "properties":{"value":{"const":9007199254740993, "type":"integer"}}}`
	for _, tc := range []struct{ name, config, raw string }{
		{"camelCase responseSchema", `{"responseSchema":` + schema + `,"response_schema":null}`, spaced},
		{"snake_case responseSchema", `{"responseSchema":{"type":"string"},"response_schema":` + schema + `}`, spaced},
		// minimum has no proto3 presence, so the typed path would drop it.
		{"zero minimum keeps the raw member", `{"responseSchema":{"type":"integer","minimum":0}}`, `{"type":"integer", "minimum":0}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wire := captureAntigravityUpstream(t, "/v1beta/models/"+modelName+":generateContent", modelName, func(ctx *gin.Context) {
				var request dto.GeminiChatRequest
				require.NoError(t, json.Unmarshal([]byte(`{"contents":[{"role":"user","parts":[{"text":"hello"}]}],"generationConfig":`+tc.config+
					`,"tools":{"function_declarations":[{"name":"lookup","parameters_json_schema":`+schema+`}]}}`), &request))
				apiErr := GeminiHelper(ctx, relaycommon.GenRelayInfoGemini(ctx, &request))
				require.NotNil(t, apiErr)
				require.Equal(t, http.StatusTeapot, apiErr.StatusCode, "%v", apiErr)
			})
			require.Contains(t, string(wire.body), `"responseJsonSchema":`+tc.raw)
			require.Contains(t, string(wire.body), `"parametersJsonSchema":`+spaced)
		})
	}
}

// A Gemini-dialect request writes parameters as an OpenAPI-style schema with
// lowercase type values the protobuf Schema enum cannot express. The
// reservation must carry those bytes through unchanged.
func TestAntigravityGeminiTypedParametersWire(t *testing.T) {
	const modelName = "gemini-4-neon-medium"
	const typed = `{"type":"object","properties":{"q":{"type":"string"},"n":{"type":"integer","minimum":0}}}`
	wire := captureAntigravityUpstream(t, "/v1beta/models/"+modelName+":generateContent", modelName, func(ctx *gin.Context) {
		var request dto.GeminiChatRequest
		require.NoError(t, json.Unmarshal([]byte(`{"contents":[{"role":"user","parts":[{"text":"hello"}]}],"tools":{"function_declarations":[
			{"name":"lookup","parameters":`+typed+`},
			{"name":"plain","parameters":{"type":"object","properties":{"q":{"type":"string"}}}}
		]}}`), &request))
		apiErr := GeminiHelper(ctx, relaycommon.GenRelayInfoGemini(ctx, &request))
		require.NotNil(t, apiErr)
		require.Equal(t, http.StatusTeapot, apiErr.StatusCode, "%v", apiErr)
	})
	var envelope struct {
		Request struct {
			Tools []struct {
				FunctionDeclarations []struct {
					Name       string          `json:"name"`
					Parameters json.RawMessage `json:"parameters"`
				} `json:"functionDeclarations"`
			} `json:"tools"`
		} `json:"request"`
	}
	require.NoError(t, json.Unmarshal(wire.body, &envelope))
	require.Len(t, envelope.Request.Tools, 1)
	declarations := envelope.Request.Tools[0].FunctionDeclarations
	require.Len(t, declarations, 2)
	require.Equal(t, "lookup", declarations[0].Name)
	require.Equal(t, `{"type":"object", "properties":{"q":{"type":"string"}, "n":{"type":"integer", "minimum":0}}}`, string(declarations[0].Parameters))
	require.Equal(t, `{"type":"object", "properties":{"q":{"type":"string"}}}`, string(declarations[1].Parameters))
}

func TestAntigravityStepAndRetryIdentity(t *testing.T) {
	const modelName = "gemini-4-neon-medium"
	// Two sends of the same conversation through the real adaptor. The first
	// carries one content (step 0), the second carries three (step 2); the
	// cascade must be identical across both and the trajectory fresh each time.
	sends := []struct {
		contents string
		step     string
		slot     string
	}{
		{`[{"role":"user","parts":[{"text":"open"}]}]`, "0", "1"},
		{`[{"role":"user","parts":[{"text":"open"}]},{"role":"model","parts":[{"text":"hi"}]},{"role":"user","parts":[{"text":"again"}]}]`, "2", "3"},
	}
	var responses []struct {
		requestID string
		labels    map[string]string
		sessionID string
	}
	for _, send := range sends {
		wire := captureAntigravityUpstream(t, "/v1beta/models/"+modelName+":generateContent", modelName, func(ctx *gin.Context) {
			var request dto.GeminiChatRequest
			require.NoError(t, json.Unmarshal([]byte(`{"contents":`+send.contents+`}`), &request))
			apiErr := GeminiHelper(ctx, relaycommon.GenRelayInfoGemini(ctx, &request))
			require.NotNil(t, apiErr)
			require.Equal(t, http.StatusTeapot, apiErr.StatusCode, "%v", apiErr)
		})
		var envelope struct {
			RequestID string `json:"requestId"`
			Request   struct {
				SessionID string            `json:"sessionId"`
				Labels    map[string]string `json:"labels"`
			} `json:"request"`
		}
		require.NoError(t, json.Unmarshal(wire.body, &envelope))
		responses = append(responses, struct {
			requestID string
			labels    map[string]string
			sessionID string
		}{envelope.RequestID, envelope.Request.Labels, envelope.Request.SessionID})
	}
	for index, send := range sends {
		got := responses[index]
		parts := strings.Split(got.requestID, "/")
		require.Len(t, parts, 5)
		require.Equal(t, "agent", parts[0])
		require.Equal(t, send.slot, parts[4], "requestId step segment")
		require.Equal(t, send.step, got.labels["last_step_index"])
	}
	first, second := responses[0], responses[1]
	require.Equal(t, first.labels["cascade_id"], second.labels["cascade_id"], "cascade must survive a turn")
	require.Equal(t, first.labels["root_cascade_id"], second.labels["root_cascade_id"])
	require.Equal(t, first.labels["cascade_id"], first.labels["root_cascade_id"])
	require.NotEqual(t, first.labels["trajectory_id"], second.labels["trajectory_id"], "trajectory must be fresh per request")
	require.Equal(t, first.labels["trajectory_id"]+"-0", first.labels["request_id"])
	require.Equal(t, first.labels["cascade_id"], strings.Split(first.requestID, "/")[1])
	require.Equal(t, first.labels["trajectory_id"], strings.Split(first.requestID, "/")[3])

	// The sessionId follows the cascade, so it is identical for both turns.
	require.Equal(t, first.sessionID, second.sessionID)
	require.NotEmpty(t, first.sessionID)
}

func captureAntigravityResponses(t *testing.T, request *dto.OpenAIResponsesRequest) []byte {
	t.Helper()
	if request.Model == "" {
		request.Model = "gemini-4-neon-medium"
	}
	return captureAntigravityUpstream(t, "/v1/responses", request.Model, func(ctx *gin.Context) {
		sendAntigravityResponses(t, ctx, request)
	}).body
}

func sendAntigravityResponses(t *testing.T, ctx *gin.Context, request *dto.OpenAIResponsesRequest) {
	t.Helper()
	info := relaycommon.GenRelayInfoResponses(ctx, request)
	adaptor, body, closer, apiErr := PrepareResponsesRequest(ctx, info, request)
	require.Nil(t, apiErr)
	defer closer.Close()
	response, err := adaptor.DoRequest(ctx, info, body)
	require.NoError(t, err)
	httpResponse := response.(*http.Response)
	defer httpResponse.Body.Close()
	require.Equal(t, http.StatusTeapot, httpResponse.StatusCode)
}

type antigravityUpstreamRequest struct {
	body    []byte
	headers http.Header
}

func captureAntigravityUpstream(t *testing.T, path, modelName string, send func(*gin.Context)) antigravityUpstreamRequest {
	t.Helper()
	captured := make(chan antigravityUpstreamRequest, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "could not read request", http.StatusBadRequest)
			return
		}
		captured <- antigravityUpstreamRequest{body, r.Header.Clone()}
		http.Error(w, `{"error":{"message":"stop after capture"}}`, http.StatusTeapot)
	}))
	defer server.Close()
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, path, nil)
	ctx.Request.Header.Set("Content-Type", "application/json")
	common.SetContextKey(ctx, constant.ContextKeyChannelType, constant.ChannelTypeAntigravity)
	common.SetContextKey(ctx, constant.ContextKeyChannelBaseUrl, server.URL)
	common.SetContextKey(ctx, constant.ContextKeyOriginalModel, modelName)
	common.SetContextKey(ctx, constant.ContextKeyChannelKey, `{"access_token":"test-access","refresh_token":"test-refresh","project_id":"test-project","expired":"2099-01-01T00:00:00Z"}`)
	send(ctx)
	select {
	case wire := <-captured:
		return wire
	default:
		t.Fatal("no request reached the local upstream")
		return antigravityUpstreamRequest{}
	}
}
