package dubias

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestDubiasImageRequests(t *testing.T) {
	const model = "google/gemini-2.5-pro:free"
	const prompt = "Write 300 numbers"
	image, err := RenderPrompt(prompt)
	require.NoError(t, err)
	encoded := base64.StdEncoding.EncodeToString(image)
	url := "data:image/png;base64," + encoded
	for _, test := range []struct {
		protocol, path, tier string
		fields               map[string]string
	}{
		{"chat", "/pg/chat/completions", "priority", map[string]string{
			"messages.0.content.1.image_url.url": url, "messages.0.content.1.type": "image_url",
			"service_tier": "priority", "reasoning_effort": "high", "stream": "false",
		}},
		{"responses", "/pg/responses", "flex", map[string]string{
			"input.0.content.1.image_url": url, "input.0.content.1.type": "input_image",
			"service_tier": "flex", "reasoning.effort": "high", "store": "false", "stream": "false",
		}},
		{"messages", "/pg/messages", "fast", map[string]string{
			"messages.0.content.1.source.data": encoded, "messages.0.content.1.source.media_type": "image/png",
			"speed": "fast", "output_config.effort": "high", "thinking.type": "adaptive", "stream": "false",
		}},
		{"gemini", "/pg/v1beta/models/" + model + ":generateContent", "", map[string]string{
			"contents.0.parts.1.inlineData.data": encoded, "contents.0.parts.1.inlineData.mimeType": "image/png",
			"generationConfig.thinkingConfig.thinkingLevel": "HIGH",
		}},
	} {
		t.Run(test.protocol, func(t *testing.T) {
			options := Options{Protocol: test.protocol, Model: model, Image: true, Reasoning: "high", Tier: test.tier}
			require.True(t, options.Valid())
			request, err := options.Build(prompt, 300, image)
			require.NoError(t, err)
			require.Equal(t, test.path, request.Path)
			require.Equal(t, 300, request.Expected)
			require.NotContains(t, string(request.Body), prompt)
			require.Equal(t, 1, strings.Count(string(request.Body), encoded))
			for path, expected := range test.fields {
				require.Equal(t, expected, gjson.GetBytes(request.Body, path).String(), path)
			}
		})
	}
}

func TestDubiasProbeRequestsStayTextOnly(t *testing.T) {
	const prompt = "Reply with OK."
	for protocol, path := range map[string]string{
		"chat": "messages.0.content", "responses": "input.0.content",
		"messages": "messages.0.content", "gemini": "contents.0.parts.0.text",
	} {
		t.Run(protocol, func(t *testing.T) {
			options := Options{Model: "test", Protocol: protocol, Image: true, Reasoning: "low"}
			request, err := options.Build(prompt, 0, nil)
			require.NoError(t, err)
			body := gjson.ParseBytes(request.Body)
			require.Equal(t, prompt, body.Get(path).String())
			for _, field := range []string{"service_tier", "speed", "group", "tools"} {
				require.False(t, body.Get(field).Exists())
			}
			if protocol == "messages" {
				require.EqualValues(t, 16, body.Get("max_tokens").Int())
				require.False(t, body.Get("thinking").Exists())
				require.False(t, body.Get("output_config").Exists())
			}
		})
	}
}

func TestDubiasOptions(t *testing.T) {
	for _, budget := range []int{-1, 0, 24576} {
		options := Options{Model: "test", Protocol: "gemini", Budget: &budget}
		require.True(t, options.Valid())
		request, err := options.Build("question", 300, nil)
		require.NoError(t, err)
		thinking := gjson.GetBytes(request.Body, "generationConfig.thinkingConfig")
		require.True(t, thinking.Get("thinkingBudget").Exists())
		require.EqualValues(t, budget, thinking.Get("thinkingBudget").Int())
		require.False(t, thinking.Get("thinkingLevel").Exists())
	}
	for _, invalid := range []Options{
		{Model: "", Protocol: "chat"},
		{Model: strings.Repeat("x", 257), Protocol: "chat"},
		{Model: "new\nmodel", Protocol: "chat"},
		{Model: "test", Protocol: "custom"},
		{Model: "test", Protocol: "chat", Budget: new(1)},
		{Model: "test", Protocol: "chat", Tier: "fast"},
		{Model: "test", Protocol: "responses", Reasoning: "unknown"},
		{Model: "test", Protocol: "messages", Tier: "priority"},
		{Model: "test", Protocol: "messages", Reasoning: "xhigh"},
		{Model: "test", Protocol: "gemini", Budget: new(-2)},
		{Model: "test", Protocol: "gemini", Budget: new(24577)},
		{Model: "test", Protocol: "gemini", Budget: new(0), Reasoning: "low"},
	} {
		require.False(t, invalid.Valid(), "%+v", invalid)
	}
}
