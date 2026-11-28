package relay

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestAntigravityRelayWire(t *testing.T) {
	const modelName = "gemini-4-neon-medium"
	const prompt = "Say <hello>, & goodbye."
	const wireContents = `"contents":[{"role":"user", "parts":[{"text":"Say <hello>, & goodbye."}]}]`
	const defaultUA = "antigravity/cli/1.5.19 (aidev_client; os_type=linux; arch=amd64; cl=1031513713; auth_method=consumer)"
	const overriddenUA = "antigravity/cli/1.5.19 (aidev_client; os_type=linux; arch=amd64; cl=42; auth_method=consumer)"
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

func TestAntigravityResponsesSchemaWire(t *testing.T) {
	for _, tc := range []struct {
		name, schema string
		typed        bool
	}{
		{"typed schema", `{"type":"object","properties":{"answer":{"type":"string"},"list":{"type":"array","items":{"anyOf":[{"type":"integer"},{"type":"null"}]}}}}`, true},
		{"raw schema", `{"type":"object", "properties":{"answer":{"type":"integer","const":9007199254740993}}, "required":["answer"]}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := captureAntigravityResponses(t, &dto.OpenAIResponsesRequest{
				Input: json.RawMessage(`"hello"`),
				Text:  json.RawMessage(`{"format":{"type":"json_schema","name":"result","schema":` + tc.schema + `}}`),
			})
			var envelope struct {
				Request struct {
					GenerationConfig struct {
						Typed json.RawMessage `json:"responseSchema"`
						Raw   json.RawMessage `json:"responseJsonSchema"`
					} `json:"generationConfig"`
				} `json:"request"`
			}
			require.NoError(t, json.Unmarshal(body, &envelope))
			config := envelope.Request.GenerationConfig
			if !tc.typed {
				require.Empty(t, config.Typed)
				require.Equal(t, tc.schema, string(config.Raw))
				return
			}
			require.Empty(t, config.Raw)
			require.JSONEq(t, `{"type":"OBJECT","properties":{"answer":{"type":"STRING"},"list":{"type":"ARRAY","items":{"anyOf":[{"type":"INTEGER"},{"type":"NULL"}]}}}}`, string(config.Typed))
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

func captureAntigravityResponses(t *testing.T, request *dto.OpenAIResponsesRequest) []byte {
	t.Helper()
	const modelName = "gemini-4-neon-medium"
	captured := make(chan []byte, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "could not read request", http.StatusBadRequest)
			return
		}
		captured <- body
		w.WriteHeader(http.StatusTeapot)
	}))
	defer server.Close()
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	ctx.Request.Header.Set("Content-Type", "application/json")
	common.SetContextKey(ctx, constant.ContextKeyChannelType, constant.ChannelTypeAntigravity)
	common.SetContextKey(ctx, constant.ContextKeyChannelBaseUrl, server.URL)
	common.SetContextKey(ctx, constant.ContextKeyOriginalModel, modelName)
	common.SetContextKey(ctx, constant.ContextKeyChannelKey, `{"access_token":"test-access","refresh_token":"test-refresh","project_id":"test-project","expired":"2099-01-01T00:00:00Z"}`)
	request.Model = modelName
	info := relaycommon.GenRelayInfoResponses(ctx, request)
	adaptor, body, closer, apiErr := PrepareResponsesRequest(ctx, info, request)
	require.Nil(t, apiErr)
	defer closer.Close()
	response, err := adaptor.DoRequest(ctx, info, body)
	require.NoError(t, err)
	httpResponse := response.(*http.Response)
	defer httpResponse.Body.Close()
	require.Equal(t, http.StatusTeapot, httpResponse.StatusCode)
	select {
	case wire := <-captured:
		return wire
	default:
		t.Fatal("no request reached the local upstream")
		return nil
	}
}
