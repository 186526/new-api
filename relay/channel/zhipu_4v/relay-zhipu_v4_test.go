package zhipu_4v

import (
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The Chat body carries stop as a string, an array of strings, or an array
// decoded from JSON ([]any). Only the first two were narrowed, so a client that
// sent ["a","b"] lost every stop sequence on the way to the GLM endpoint, and
// the model kept generating past the intended stop token.
func TestRequestOpenAI2ZhipuNormalizesEveryStopShape(t *testing.T) {
	for _, tc := range []struct {
		name string
		stop any
		want []string
	}{
		{"string", "STOP", []string{"STOP"}},
		{"string slice", []string{"a", "b"}, []string{"a", "b"}},
		{"decoded json array", []any{"a", 2, "b"}, []string{"a", "b"}},
		{"absent", nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			converted := requestOpenAI2Zhipu(dto.GeneralOpenAIRequest{Stop: tc.stop})
			assert.Equal(t, tc.want, converted.Stop)
		})
	}
}

// The converted body is the same Chat request with the image data URLs
// unwrapped, so every member the client set has to survive: a message rebuilt
// field by field dropped name, reasoning_content, prefix and annotations.
func TestRequestOpenAI2ZhipuKeepsEveryMessageMember(t *testing.T) {
	name := "planner"
	reasoning := "weighing the options"
	request := dto.GeneralOpenAIRequest{Messages: []dto.Message{
		{
			Role:             "assistant",
			Content:          "first",
			Name:             &name,
			ReasoningContent: &reasoning,
			ToolCalls:        json.RawMessage(`[{"id":"call_1","type":"function","function":{"name":"f","arguments":"{}"}}]`),
			Annotations:      json.RawMessage(`[{"type":"url_citation"}]`),
		},
		{
			Role: "user",
			Content: []dto.MediaContent{
				{Type: dto.ContentTypeText, Text: "what is this"},
				{Type: dto.ContentTypeImageURL, ImageUrl: &dto.MessageImageUrl{Url: "data:image/png;base64,QUJD"}},
			},
		},
	}}

	converted := requestOpenAI2Zhipu(request)
	require.Len(t, converted.Messages, 2)

	assistant := converted.Messages[0]
	require.NotNil(t, assistant.Name)
	assert.Equal(t, "planner", *assistant.Name)
	require.NotNil(t, assistant.ReasoningContent)
	assert.Equal(t, "weighing the options", *assistant.ReasoningContent)
	assert.JSONEq(t, string(request.Messages[0].ToolCalls), string(assistant.ToolCalls))
	assert.JSONEq(t, string(request.Messages[0].Annotations), string(assistant.Annotations))

	image := converted.Messages[1].ParseContent()[1].GetImageMedia()
	require.NotNil(t, image)
	assert.Equal(t, "QUJD", image.Url, "the base64 payload is sent without its data URL prefix")
}

// A body decoded from JSON holds image_url as a map, and GetImageMedia then
// builds a fresh MessageImageUrl. The stripped data URL prefix has to reach the
// outgoing content in that shape too, not only when image_url is already typed.
func TestRequestOpenAI2ZhipuStripsDataURLFromDecodedImageURL(t *testing.T) {
	request := dto.GeneralOpenAIRequest{}
	require.NoError(t, json.Unmarshal([]byte(`{
		"model": "glm-4v",
		"messages": [{
			"role": "user",
			"content": [
				{"type": "text", "text": "what is this"},
				{"type": "image_url", "image_url": {"url": "data:image/png;base64,QUJD"}}
			]
		}]
	}`), &request))

	converted := requestOpenAI2Zhipu(request)

	image := converted.Messages[0].ParseContent()[1].GetImageMedia()
	require.NotNil(t, image)
	assert.Equal(t, "QUJD", image.Url)
}
