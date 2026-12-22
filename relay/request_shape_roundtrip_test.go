package relay

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
)

// responsesUpstreamFixture is a complete Responses answer; the body under test
// is the request the pipeline sent, but the response has to convert cleanly so
// the round reports no error.
const responsesUpstreamFixture = `{"id":"resp_1","object":"response","status":"completed","model":"gpt-4o",
"output":[{"type":"message","id":"msg_1","role":"assistant","content":[{"type":"output_text","text":"ok"}]}],
"usage":{"input_tokens":3,"output_tokens":2,"total_tokens":5}}`

// legacyChatRequest is the round trip textRequestViaResponses ran on every
// Chat request before the shortcut: serialize the typed request, drop the
// members the channel disables, and decode the result. Keep it as the
// reference the shortcut is compared against, since that is exactly what
// production sent.
func legacyChatRequest(t *testing.T, request *dto.GeneralOpenAIRequest, info *relaycommon.RelayInfo) *dto.GeneralOpenAIRequest {
	t.Helper()
	chatJSON, err := common.Marshal(request)
	if err != nil {
		t.Fatalf("marshal chat request: %v", err)
	}
	chatJSON, err = relaycommon.RemoveDisabledFields(chatJSON, info.ChannelOtherSettings, info.ChannelSetting.PassThroughBodyEnabled, relaycommon.TargetRequestFieldsFor(info))
	if err != nil {
		t.Fatalf("remove disabled fields: %v", err)
	}
	var overriddenChatReq dto.GeneralOpenAIRequest
	if err := common.Unmarshal(chatJSON, &overriddenChatReq); err != nil {
		t.Fatalf("unmarshal chat request: %v", err)
	}
	return &overriddenChatReq
}

// chatResponsesContext is the context and relay info a Chat request reaches
// TextHelper with on an OpenAI channel that serves the Responses upgrade.
func chatResponsesContext(tb testing.TB, body string, settings dto.ChannelSettings, other dto.ChannelOtherSettings, baseURL string) (*gin.Context, *relaycommon.RelayInfo) {
	tb.Helper()
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	tb.Cleanup(func() { common.CleanupBodyStorage(c) })
	var request dto.GeneralOpenAIRequest
	if err := common.Unmarshal([]byte(body), &request); err != nil {
		tb.Fatalf("unmarshal chat request: %v", err)
	}
	common.SetContextKey(c, constant.ContextKeyOriginalModel, request.Model)
	common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeOpenAI)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, baseURL)
	common.SetContextKey(c, constant.ContextKeyChannelKey, "test-key")
	info := relaycommon.GenRelayInfoOpenAI(c, &request)
	info.InitChannelMeta(c)
	info.ChannelMeta.ChannelSetting = settings
	info.ChannelMeta.ChannelOtherSettings = other
	return c, info
}

// TestChatRequestNeedsResponsesRoundTrip pins the two reasons a Chat request
// keeps the round trip, and the case the shortcut covers.
func TestChatRequestNeedsResponsesRoundTrip(t *testing.T) {
	conversion := &dto.ReasoningConversionState{Mode: "enabled", Effort: "high"}
	cases := []struct {
		name    string
		request *dto.GeneralOpenAIRequest
		info    *relaycommon.RelayInfo
		want    bool
	}{
		{"no request", nil, &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}}, true},
		{"no relay info", &dto.GeneralOpenAIRequest{}, nil, true},
		{
			name:    "a parameter override",
			request: &dto.GeneralOpenAIRequest{},
			info:    &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ParamOverride: map[string]any{"temperature": 0.2}}},
			want:    true,
		},
		{
			name:    "an in-process conversion state",
			request: &dto.GeneralOpenAIRequest{ReasoningConversion: conversion},
			info:    &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}},
			want:    true,
		},
		{
			name:    "a plain request",
			request: &dto.GeneralOpenAIRequest{},
			info:    &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}},
			want:    false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := chatRequestNeedsResponsesRoundTrip(tc.request, tc.info); got != tc.want {
				t.Fatalf("chatRequestNeedsResponsesRoundTrip = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestChatViaResponsesShortcutMatchesTheRoundTrip proves the bytes the shortcut
// sends are the bytes the round trip sent. Each case runs the same production
// pipeline twice: once from the request as parsed, and once from the request
// the old round trip produced. The upstream body must match byte for byte.
func TestChatViaResponsesShortcutMatchesTheRoundTrip(t *testing.T) {
	includeThoughts := false
	cases := []struct {
		name     string
		body     string
		settings dto.ChannelSettings
		other    dto.ChannelOtherSettings
		prepare  func(*dto.GeneralOpenAIRequest)
	}{
		{
			name: "plain string messages",
			body: `{"model":"gpt-4o","messages":[{"role":"system","content":"be brief"},{"role":"user","content":"hi"}]}`,
		},
		{
			name: "image content parts",
			body: `{"model":"gpt-4o","messages":[{"role":"user","content":[{"type":"text","text":"what is this"},{"type":"image_url","image_url":{"url":"https://example.com/a.png","detail":"high"}}]}]}`,
		},
		{
			name: "audio and file content parts",
			body: `{"model":"gpt-4o","messages":[{"role":"user","content":[{"type":"input_audio","input_audio":{"data":"UklGRg==","format":"wav"}},{"type":"file","file":{"filename":"notes.txt","file_data":"aGVsbG8="}}]}]}`,
		},
		{
			name: "tools and a forced tool choice",
			body: `{"model":"gpt-4o","messages":[{"role":"user","content":"weather?"}],"tools":[{"type":"function","function":{"name":"get_weather","description":"look it up","parameters":{"type":"object","properties":{"city":{"type":"string"}},"required":["city"]}}}],"tool_choice":{"type":"function","function":{"name":"get_weather"}},"parallel_tool_calls":false}`,
		},
		{
			name: "an assistant tool call and its output",
			body: `{"model":"gpt-4o","messages":[{"role":"user","content":"weather?"},{"role":"assistant","content":null,"tool_calls":[{"id":"call_1","type":"function","function":{"name":"get_weather","arguments":"{\"city\":\"Paris\"}"}}]},{"role":"tool","tool_call_id":"call_1","content":"sunny"}]}`,
		},
		{
			name:     "a channel system prompt is inserted first",
			body:     `{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`,
			settings: dto.ChannelSettings{SystemPrompt: "be terse"},
		},
		{
			name:     "a channel system prompt overrides the existing one",
			body:     `{"model":"gpt-4o","messages":[{"role":"system","content":"be verbose"},{"role":"user","content":[{"type":"text","text":"hi"}]}]}`,
			settings: dto.ChannelSettings{SystemPrompt: "be terse", SystemPromptOverride: true},
		},
		{
			// The Chat round trip dropped these before conversion; the shortcut
			// lets the converter carry them and the Responses filter drops them.
			name:  "filtered members survive to the Responses filter",
			body:  `{"model":"gpt-4o","service_tier":"auto","store":true,"safety_identifier":"u1","messages":[{"role":"user","content":"hi"}]}`,
			other: dto.ChannelOtherSettings{DisableStore: true},
		},
		{
			name: "stream options keep only what Responses understands",
			body: `{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}],"stream_options":{"include_usage":true,"include_obfuscation":true}}`,
		},
		{
			name: "thinking budget is dropped on a non-Qwen model",
			body: `{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}],"thinking_budget":4000}`,
		},
		{
			name: "thinking budget survives on a Qwen model",
			body: `{"model":"qwen-max","messages":[{"role":"user","content":"hi"}],"thinking_budget":4000}`,
		},
		{
			name: "a reasoning effort becomes a Responses reasoning object",
			body: `{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}],"reasoning_effort":"high"}`,
		},
		{
			name: "a reasoning budget picks the canonical effort",
			body: `{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}],"reasoning":{"max_tokens":4000}}`,
		},
		{
			name: "Kimi K3 tool loading keeps its content key out of the body",
			body: `{"model":"gpt-4o","messages":[{"role":"system","tools":[{"type":"function","function":{"name":"get_weather","parameters":{"type":"object"}}}],"content":null},{"role":"user","content":"hi"}]}`,
		},
		{
			// The conversion state is json:"-" and the converter reads it, so
			// dropping it would change the summary. Both sides round trip here.
			name: "a reasoning conversion state keeps the round trip",
			body: `{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}],"reasoning_effort":"high"}`,
			prepare: func(request *dto.GeneralOpenAIRequest) {
				request.ReasoningConversion = &dto.ReasoningConversionState{
					Mode:            "enabled",
					Effort:          "high",
					IncludeThoughts: &includeThoughts,
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			captured := make(chan []byte, 2)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				captured <- body
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(responsesUpstreamFixture))
			}))
			defer server.Close()

			newCtx, newInfo := chatResponsesContext(t, tc.body, tc.settings, tc.other, server.URL)
			if tc.prepare != nil {
				tc.prepare(newInfo.Request.(*dto.GeneralOpenAIRequest))
			}
			round := textRound{adaptor: adaptorFor(newInfo.ApiType), viaResponses: true}
			if _, apiErr := round.run(newCtx, newInfo, newInfo.Request.(*dto.GeneralOpenAIRequest)); apiErr != nil {
				t.Fatalf("shortcut run: %v", apiErr)
			}
			got := <-captured
			if newInfo.RequestShape.Plan != RequestShapeFullConversion {
				t.Fatalf("plan = %s (reasons %v), want %s", newInfo.RequestShape.Plan, newInfo.RequestShape.ReasonList(), RequestShapeFullConversion)
			}
			if !newInfo.RequestShape.Has(relaycommon.ShapeReasonCrossProtocol) || !newInfo.RequestShape.Has(relaycommon.ShapeReasonSerialized) {
				t.Fatalf("reasons = %v, want a serialized cross-protocol conversion", newInfo.RequestShape.ReasonList())
			}

			oldCtx, oldInfo := chatResponsesContext(t, tc.body, tc.settings, tc.other, server.URL)
			oldRequest := oldInfo.Request.(*dto.GeneralOpenAIRequest)
			if tc.prepare != nil {
				tc.prepare(oldRequest)
			}
			// Production applied the channel prompt before the round trip.
			applySystemPromptIfNeeded(oldCtx, oldInfo, oldRequest)
			legacy := legacyChatRequest(t, oldRequest, oldInfo)
			if _, apiErr := textRequestViaResponses(oldCtx, oldInfo, adaptorFor(oldInfo.ApiType), legacy); apiErr != nil {
				t.Fatalf("round trip run: %v", apiErr)
			}
			want := <-captured

			if !bytes.Equal(got, want) {
				t.Fatalf("shortcut body differs from the round trip:\nshortcut    = %s\nround trip  = %s", got, want)
			}
		})
	}
}

// TestChatPassThroughRecordsPassThrough pins the one lane that forwards the
// client's bytes: the shape says so, and it is not claimed as a serialization.
func TestChatPassThroughRecordsPassThrough(t *testing.T) {
	const body = `{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`
	c, info := chatShapeContext(t, []byte(body), dto.ChannelSettings{PassThroughBodyEnabled: true})
	round := textRound{adaptor: GetAdaptor(info.ApiType), passThrough: true}
	reader, closer, apiErr := round.body(c, info, info.Request.(*dto.GeneralOpenAIRequest))
	if apiErr != nil {
		t.Fatalf("body: %v", apiErr)
	}
	if closer != nil {
		t.Cleanup(func() { _ = closer.Close() })
	}
	sent, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	if info.RequestShape.Plan != RequestShapeFullConversion || !info.RequestShape.Has(relaycommon.ShapeReasonPassThrough) {
		t.Fatalf("shape = %s %v, want a pass-through", info.RequestShape.Plan, info.RequestShape.ReasonList())
	}
	if info.RequestShape.Has(relaycommon.ShapeReasonSerialized) {
		t.Fatalf("reasons = %v, a pass-through does not serialize", info.RequestShape.ReasonList())
	}
	if string(sent) != body {
		t.Fatalf("body = %s, want the client's bytes %s", sent, body)
	}
}
