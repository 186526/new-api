package ir

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

func TestConversationHookKeepsUnknownMembersAndEditsText(t *testing.T) {
	for _, example := range []struct{ path, body, text, limit string }{
		{"/v1/chat/completions", `{"model":"old","messages":[{"role":"user","content":"hello","ext":3}],"max_completion_tokens":7,"extra":9007199254740993}`, "messages.0.content", "max_completion_tokens"},
		{"/v1/messages", `{"model":"old","messages":[{"role":"user","content":[{"type":"text","text":"hello","cache_control":{"type":"ephemeral"}}]}],"max_tokens":7,"extra":9007199254740993}`, "messages.0.content.0.text", "max_tokens"},
		{"/responses", `{"model":"old","input":[{"type":"function_call","call_id":"xyz"},{"role":"user","content":[{"type":"input_text","text":"hello"}]}],"max_output_tokens":7,"extra":9007199254740993}`, "input.1.content.0.text", "max_output_tokens"},
		{"/v1beta/models/g:generateContent", `{"contents":[{"role":"user","parts":[{"text":"hello"}]}],"generationConfig":{"maxOutputTokens":7},"extra":9007199254740993}`, "contents.0.parts.0.text", "generationConfig.maxOutputTokens"},
	} {
		t.Run(example.path, func(t *testing.T) {
			route := RouteForPath(example.path)
			raw := []byte("  " + example.body)
			view, err := HookView(route, raw)
			require.NoError(t, err)
			require.Equal(t, "hello", gjson.GetBytes(view, "messages.0.content").String())
			require.EqualValues(t, 7, gjson.GetBytes(view, "max_tokens").Int())
			identical, err := ApplyHookView(route, raw, view)
			require.NoError(t, err)
			require.Same(t, &raw[0], &identical[0])
			edited, err := sjson.SetBytes(view, "messages.0.content", "bye")
			require.NoError(t, err)
			edited, err = sjson.SetBytes(edited, "max_tokens", 3)
			require.NoError(t, err)
			result, err := ApplyHookView(route, raw, edited)
			require.NoError(t, err)
			require.Equal(t, "bye", gjson.GetBytes(result, example.text).String())
			require.EqualValues(t, 3, gjson.GetBytes(result, example.limit).Int())
			require.Equal(t, "9007199254740993", gjson.GetBytes(result, "extra").Raw)
			require.Equal(t, gjson.GetBytes(raw, "input.0").Raw, gjson.GetBytes(result, "input.0").Raw)
			require.Equal(t, gjson.GetBytes(raw, "messages.0.content.0.cache_control").Raw, gjson.GetBytes(result, "messages.0.content.0.cache_control").Raw)
		})
	}
}

func TestHookMediaReferencesAreBoundToTheOriginalRequest(t *testing.T) {
	source := []byte(`{"messages":[{"role":"user","content":[{"type":"text","text":"old"},{"type":"image_url","image_url":{"url":"data:image/jpeg;base64,AAAA"}}]}]}`)
	route := RouteForPath("/pg/chat/completions")
	view, err := HookView(route, source)
	require.NoError(t, err)
	require.NotContains(t, string(view), "AAAA")
	draft, err := sjson.SetBytes(view, "messages.0.content.0.text", "new")
	require.NoError(t, err)
	result, err := ApplyHookView(route, source, draft)
	require.NoError(t, err)
	require.Equal(t, "new", gjson.GetBytes(result, "messages.0.content.0.text").String())
	require.Equal(t, gjson.GetBytes(source, "messages.0.content.1").Raw, gjson.GetBytes(result, "messages.0.content.1").Raw)
	draft, err = sjson.SetBytes(view, "messages.0.content.1.ref", "messages.0.role")
	require.NoError(t, err)
	_, err = ApplyHookView(route, source, draft)
	require.ErrorContains(t, err, "invalid media reference")
}

func TestRouteFamilies(t *testing.T) {
	for path, family := range map[string]Family{
		"/v1/images/edits": Image, "/v1/audio/speech": Audio, "/v1/embeddings": Embedding,
		"/v1beta/models/test:batchEmbedContents": Embedding, "/v1/rerank": Rerank,
		"/v1/moderations": Moderation, "/v1/realtime": Realtime, "/v1/videos": Task,
		"/v1/batches": Task, "/v1/batches/job/output": Task,
		"/pg/systemone/v1/systemone": Decision, "/v1/tools/fetch": Tool,
		"/v1/tasks/generate": Task, "/v1beta/openai/chat/completions": Conversation, "/mcp": Tool,
	} {
		route := RouteForPath(path)
		require.Equal(t, family, route.Family, path)
		raw := []byte(`{"model":"m", "unknown":42}`)
		request, err := DecodeRequest(route, raw)
		require.NoError(t, err)
		encoded, err := request.Encode()
		require.NoError(t, err)
		require.Equal(t, json.RawMessage(raw), encoded)
		response, err := DecodeResponse(route, raw)
		require.NoError(t, err)
		require.NotNil(t, response.Body)
	}
	require.Empty(t, RouteForPath("/unknown"))
}

func TestHookDeletesAndAppendsWithoutDroppingToolItems(t *testing.T) {
	raw := []byte(`{"input":[{"role":"user","content":"hi"},{"type":"tool"},{"role":"assistant","content":"hey"}]}`)
	route := RouteForPath("/responses")
	request, err := DecodeRequest(route, raw)
	require.NoError(t, err)
	body := request.Body.(*ConversationRequest)
	body.Messages = body.Messages[:1]
	modified, err := request.Encode()
	require.NoError(t, err)
	require.JSONEq(t, `{"input":[{"role":"user","content":"hi"},{"type":"tool"}]}`, string(modified))
	response, err := DecodeResponse(RouteForPath("/v1/embeddings"), []byte(`  {"data":[{"embedding":[1,2]}]}`))
	require.NoError(t, err)
	require.JSONEq(t, `[{"embedding":[1,2]}]`, string(response.Body.(*EmbeddingResponse).Vectors))
}
