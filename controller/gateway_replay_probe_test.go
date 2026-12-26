package controller

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service/replay"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type probeFixtureTransport map[string]*httptest.Server

func (servers probeFixtureTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	server := servers[request.URL.Host]
	if server == nil {
		return nil, replay.ErrInvalid
	}
	endpoint, err := url.Parse(server.URL)
	if err != nil {
		return nil, err
	}
	local := request.Clone(request.Context())
	local.URL.Scheme, local.URL.Host = endpoint.Scheme, endpoint.Host
	return server.Client().Transport.RoundTrip(local)
}

func probeEvents(t *testing.T, protocol string, events ...string) replay.Result {
	t.Helper()
	stream := "data: " + strings.Join(events, "\n\ndata: ") + "\n\n"
	response := &http.Response{Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(stream))}
	result := replay.Result{Protocol: protocol, Terminal: "missing", DeclaredToolSchema: "input", DeclaredToolCount: 8}
	observeProbe(response, time.Now().Add(-time.Millisecond), &result)
	return result
}

func TestGatewayReplayStrictTerminals(t *testing.T) {
	for _, test := range []struct{ protocol, event string }{
		{"claude", `{"type":"message_delta","delta":{"stop_reason":"end_turn"}}`},
		{"openai", `{"choices":[{"delta":{"content":"answer"},"finish_reason":"stop"}]}`},
		{"openai_responses", `{"type":"response.output_text.done","text":"answer","status":"completed"}`},
		{"gemini", `{"candidates":[{"content":{"parts":[{"text":"answer"}]}}]}`},
	} {
		result := probeEvents(t, test.protocol, test.event)
		require.Equal(t, "terminal_missing", result.Error, test.protocol)
		require.Equal(t, "missing", result.Terminal, test.protocol)
	}
	require.Equal(t, "terminal_missing", probeEvents(t, "openai", `{"choices":[{"delta":{"content":"answer"}}]}`, "[DONE]").Error)
	require.Equal(t, "terminal_missing", probeEvents(t, "claude", `{"type":"message_delta","delta":{"stop_reason":"max_tokens"}}`, "[DONE]").Error)
	require.Equal(t, "limit", probeEvents(t, "claude", `{"type":"message_delta","delta":{"stop_reason":"max_tokens"}}`, `{"type":"message_stop"}`).Terminal)
}

func TestGatewayReplayReturnedToolShape(t *testing.T) {
	chat := probeEvents(t, "openai",
		`{"choices":[{"delta":{"role":"assistant","content":" "}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"random_chat","type":"function","function":{"name":"probe_fn_1","arguments":"{\"field_1\":"}}]}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"secret\"}"}}]},"finish_reason":"tool_calls"}]}`, "[DONE]")
	claude := probeEvents(t, "claude",
		`{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","name":"probe_fn_1","input":{}}}`,
		`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"field_1\":\"other\"}"}}`,
		`{"type":"message_delta","delta":{"stop_reason":"tool_use"}}`, `{"type":"message_stop"}`)
	responses := probeEvents(t, "openai_responses",
		`{"type":"response.output_item.added","output_index":0,"item":{"id":"arbitrary","type":"function_call","name":"probe_fn_1","arguments":""}}`,
		`{"type":"response.function_call_arguments.delta","output_index":0,"delta":"{\"field_1\":\"another\"}"}`,
		`{"type":"response.output_item.done","output_index":0,"item":{"type":"function_call","name":"probe_fn_1","arguments":"{\"field_1\":\"another\"}"}}`,
		`{"type":"response.completed","response":{"status":"completed","output":[{"type":"function_call","name":"probe_fn_1","arguments":"{\"field_1\":\"another\"}"}]}}`)
	gemini := probeEvents(t, "gemini", `{"candidates":[{"finishReason":"STOP","content":{"parts":[{"functionCall":{"name":"probe_fn_1","args":{"field_1":"different"}}}]}}]}`)
	for _, result := range []replay.Result{chat, claude, responses, gemini} {
		require.Empty(t, result.Error, result.Protocol)
		require.NotNil(t, result.TTFTMillis, result.Protocol)
		require.Equal(t, 8, result.DeclaredToolCount)
		require.Equal(t, "input", result.DeclaredToolSchema)
		require.Equal(t, 1, result.ToolCount, result.Protocol)
		require.Len(t, result.ToolSchema, 64)
		require.Equal(t, chat.ToolSchema, result.ToolSchema, result.Protocol)
		encoded, err := json.Marshal(result)
		require.NoError(t, err)
		require.NotContains(t, string(encoded), "secret")
		require.NotContains(t, string(encoded), "probe_fn_1")
	}
	other := probeEvents(t, "gemini", `{"candidates":[{"finishReason":"STOP","content":{"parts":[{"functionCall":{"name":"probe_fn_1","args":{"field_1":8}}},{"functionCall":{"name":"probe_fn_2","args":{}}}]}}]}`)
	require.Equal(t, 2, other.ToolCount)
	require.NotEqual(t, chat.ToolSchema, other.ToolSchema)
	require.Nil(t, probeEvents(t, "openai", `{"choices":[{"delta":{"role":"assistant","content":" "},"finish_reason":"stop"}]}`, "[DONE]").TTFTMillis)
}

func TestGatewayReplayChatFields(t *testing.T) {
	const source = `{"messages":[{"role":"developer","content":"rules"},{"role":"user","content":"input"}],"max_tokens":999,"max_completion_tokens":999}`
	for _, name := range []string{"gpt-5-mini", "o3", "gpt-4o"} {
		raw, _ := probePayload([]byte(source), "session", &replay.Result{Protocol: "openai", Model: name}, constant.ChannelTypeOpenAI)
		body := gjson.ParseBytes(raw)
		limit, omitted := "max_completion_tokens", "max_tokens"
		if name == "gpt-4o" {
			limit, omitted = omitted, limit
		}
		require.EqualValues(t, 64, body.Get(limit).Int(), name)
		require.False(t, body.Get(omitted).Exists(), name)
		require.Equal(t, "false", body.Get("store").Raw)
		require.True(t, body.Get("stream_options.include_usage").Bool())
	}
	raw, _ := probePayload([]byte(source), "session", &replay.Result{Protocol: "openai", Model: "mistral-small-latest"}, constant.ChannelTypeMistral)
	body := gjson.ParseBytes(raw)
	require.False(t, body.Get("store").Exists())
	require.False(t, body.Get("stream_options").Exists())
	require.False(t, body.Get("max_completion_tokens").Exists())
	require.EqualValues(t, 64, body.Get("max_tokens").Int())
	require.NotEmpty(t, body.Get("prompt_cache_key").Str)
	require.Equal(t, "system", body.Get("messages.0.role").Str)
}

func TestGatewayReplayMistralToolHistory(t *testing.T) {
	const source = `{"tools":[{"type":"function","function":{"name":"lookup","parameters":{"type":"object"}}}],"messages":[
		{"role":"user","content":"query"},
		{"role":"assistant","content":"","tool_calls":[{"type":"function","id":"original","function":{"name":"lookup","arguments":"{}"}}]},
		{"role":"tool","tool_call_id":"original","content":"result"}]}`
	raw, _ := probePayload([]byte(source), "session", &replay.Result{Protocol: "openai", Model: "mistral-small-latest"}, constant.ChannelTypeMistral)
	body := gjson.ParseBytes(raw)
	require.Equal(t, "null", body.Get("messages.1.content").Raw)
	id := body.Get("messages.1.tool_calls.0.id").Str
	require.Regexp(t, "^[a-zA-Z0-9]{9}$", id)
	require.Equal(t, id, body.Get("messages.2.tool_call_id").Str)
}

func TestGatewayReplayIncompleteResponses(t *testing.T) {
	for _, test := range []struct{ reason, terminal, failure string }{
		{"max_output_tokens", "limit", ""},
		{"content_policy_violation", "filtered", ""},
		{"server_error", "failed", "upstream_failed"},
		{"", "failed", "upstream_failed"},
	} {
		body := `{"status":"incomplete","incomplete_details":{"reason":"` + test.reason + `"},"output":[{"type":"message","content":[{"type":"output_text","text":"partial"}]}]}`
		buffered := replay.Result{Protocol: "openai_responses"}
		observeProbe(&http.Response{Body: io.NopCloser(strings.NewReader(body))}, time.Now(), &buffered)
		stream := probeEvents(t, buffered.Protocol, `{"type":"response.incomplete","response":`+body+`}`)
		done := probeEvents(t, buffered.Protocol, `{"type":"response.done","response":`+body+`}`)
		for _, result := range []replay.Result{buffered, stream, done} {
			require.Equal(t, test.terminal, result.Terminal, test.reason)
			require.Equal(t, test.failure, result.Error, test.reason)
		}
		require.Nil(t, buffered.TTFTMillis)
	}
}

func TestGatewayReplayBufferedTiming(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		_, err := io.WriteString(writer, `{"choices":[{"message":{"content":"answer"},"finish_reason":"stop"}]}`)
		if err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	host := gatewayReplayHost{transport: probeFixtureTransport{"chat.invalid": server}}
	request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "https://chat.invalid", nil)
	require.NoError(t, err)
	result := replay.Result{Protocol: "openai", DeclaredToolCount: 1, DeclaredToolSchema: "input"}
	host.probeResponse(request, &result)
	require.Empty(t, result.Error)
	require.Equal(t, "completed", result.Terminal)
	require.NotNil(t, result.TotalMillis)
	require.Nil(t, result.TTFTMillis)
	require.Equal(t, 1, result.DeclaredToolCount)
	require.Equal(t, "input", result.DeclaredToolSchema)
	require.Zero(t, result.ToolCount)
	require.Empty(t, result.ToolSchema)
}

func TestGatewayReplayOnlyLocalFunctions(t *testing.T) {
	for _, tc := range []struct{ protocol, body, declaration, caller, reply string }{
		{"openai_responses", `{"input":[{"role":"user","content":"private"},{"type":"function_call","call_id":"private-id","name":"private-fn","arguments":"private"},{"type":"function_call_output","call_id":"private-id","output":"private"},{"type":"function_call_output","call_id":"missing","output":"private"},{"type":"web_search_call"}],"tools":[{"type":"function","name":"private-fn","parameters":{"type":"object"}},{"type":"web_search"},{"type":"function","name":"unsafe"},{"type":"mcp","server_url":"https://private.invalid"}],"store":true,"previous_response_id":"private","background":true}`,
			"tools.0.name", "input.1.name", "input.2.call_id"},
		{"gemini", `{"cachedContent":"private","systemInstruction":{"parts":[{"text":"private"}]},"contents":[{"role":"user","parts":[{"text":"private"},{"fileData":{"fileUri":"https://private.invalid"}}]},{"role":"model","parts":[{"functionCall":{"name":"private-fn","args":{"private":true}}}]},{"role":"user","parts":[{"functionResponse":{"name":"private-fn","response":{"private":"private"}}}]}],"tools":[{"functionDeclarations":[{"name":"private-fn","parameters":{"type":"OBJECT"}},{"name":"unsafe"}]},{"googleSearch":{}},{"codeExecution":{}}]}`,
			"tools.0.functionDeclarations.0.name", "contents.1.parts.0.functionCall.name", "contents.2.parts.0.functionResponse.id"},
	} {
		raw, path := probePayload([]byte(tc.body), "private-session", &replay.Result{Model: "deepseek-flash", Protocol: tc.protocol})
		require.NotEmpty(t, path)
		body := gjson.ParseBytes(raw)
		for _, forbidden := range []string{"private", "unsafe", "googleSearch", "codeExecution", "fileData", "cachedContent", "web_search", "previous_response_id", "background", "mcp", "cache_control"} {
			require.NotContains(t, string(raw), forbidden)
		}
		require.EqualValues(t, 1, body.Get("tools.#").Int())
		require.Equal(t, "probe_fn_1", body.Get(tc.declaration).Str)
		require.Equal(t, body.Get(tc.declaration).Str, body.Get(tc.caller).Str)
		require.NotEmpty(t, body.Get(tc.reply).Str)
		if tc.protocol == "gemini" {
			require.EqualValues(t, 1, body.Get("tools.0.functionDeclarations.#").Int())
			require.Equal(t, body.Get("contents.1.parts.0.functionCall.id").Str, body.Get(tc.reply).Str)
			require.False(t, body.Get("prompt_cache_key").Exists())
		} else {
			require.EqualValues(t, 3, body.Get("input.#").Int())
			require.Equal(t, body.Get("input.1.call_id").Str, body.Get(tc.reply).Str)
			require.NotEmpty(t, body.Get("prompt_cache_key").Str)
			require.Equal(t, "false", body.Get("store").Raw)
		}
	}
}

func TestGatewayReplayDestinations(t *testing.T) {
	for _, address := range []string{"https://127.0.0.1", "https://[::1]", "https://169.254.169.254", "https://fixture.invalid/../", "https://user@fixture.invalid", "https://fixture.invalid?redirect=1", "http://fixture.invalid"} {
		channel := model.Channel{Type: constant.ChannelTypeOpenAI, Key: "fixture", BaseURL: &address}
		require.Nil(t, probeRequest(t.Context(), &channel, "/v1/chat/completions", nil))
	}
	require.Error(t, probeNetwork(t.Context(), "tcp", "10.1.2.3:443", nil))
	require.Error(t, probeNetwork(t.Context(), "tcp", "[::1]:443", nil))
}

func TestGatewayReplayClaudeCacheLimit(t *testing.T) {
	const block = `{"role":"user","content":[{"type":"text","text":"private","cache_control":{"type":"ephemeral","ttl":"1h","extra":"private"}}]}`
	source := `{"messages":[` + strings.Repeat(block+",", 5) + block + `]}`
	body, _ := probePayload([]byte(source), "private", &replay.Result{Model: "deepseek-flash", Protocol: "claude"})
	require.Equal(t, 4, strings.Count(string(body), "cache_control"))
	require.NotContains(t, string(body), "private")
	require.NotContains(t, string(body), "1h")
	require.NotContains(t, string(body), "extra")
}
