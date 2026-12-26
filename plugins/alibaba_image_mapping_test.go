package plugins_test

import (
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestAlibabaImageModelMapping(t *testing.T) {
	plugin := newAlibabaPlugin(t)
	const declared, upstream = "qwen-image-3.0", "qwen/qwen-image-3.0"
	intent, err := decodeAlibabaImage(t, plugin, "generate", map[string]any{"model": declared, "prompt": "a cat", "n": 2, "size": "1024x1024"})
	require.NoError(t, err)
	request := intent["requestBody"].(map[string]any)
	body, facts, url := submitAlibabaRequest(t, plugin, upstream, request)
	assert.Equal(t, "https://dashscope.aliyuncs.com/api/v1/services/aigc/multimodal-generation/generation", url)
	assert.Equal(t, upstream, body["model"])
	assert.Equal(t, map[string]any{"image_count": float64(2), "output_image_type": "qima_output_1k", "input_image_count": float64(0)}, facts)

	// Synchronous submit parsing and legacy ratio settlement preserve the mapped image profile.
	submitCtx := map[string]any{"model": declared, "upstreamModel": upstream, "publicTaskId": "task_public", "requestBody": request}
	result := map[string]any{
		"output": map[string]any{"results": []any{map[string]any{"url": "https://cdn.example/cat.png"}}},
		"usage":  map[string]any{"output_image_count": 1, "output_image_type": "qima_output_2k", "input_image_count": 0},
	}
	parsed, err := plugin.Engine.Call(t.Context(), "parseSubmitResponse", submitCtx, map[string]any{"statusCode": 200, "body": result})
	require.NoError(t, err)
	parsedObj := alibabaObject(t, parsed)
	assert.Equal(t, "task_public", parsedObj["taskId"])
	assert.Equal(t, "SUCCESS", parsedObj["immediate"].(map[string]any)["status"])
	ratios, err := plugin.Engine.Call(t.Context(), "extractUsageOnSubmit", submitCtx, result)
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"image_count": float64(1)}, alibabaObject(t, ratios))

	// Completion only has the two stored model names, without the request.
	task := map[string]any{"model": declared, "upstreamModel": upstream}
	actual, err := plugin.Engine.Call(t.Context(), "extractUsageOnComplete", task, map[string]any{"status": "SUCCESS"}, result)
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"image_count": float64(1), "output_image_type": "qima_output_2k", "input_image_count": float64(0)}, alibabaObject(t, actual))

	// A known Wan video mapping takes precedence over the declared image model.
	videoDesc, err := plugin.Engine.Call(t.Context(), "buildSubmitRequest", map[string]any{
		"model": declared, "upstreamModel": "wan3.0-video", "baseUrl": "https://dashscope.aliyuncs.com", "apiKey": "key",
		"requestBody": map[string]any{"model": declared, "prompt": "a cat"},
	})
	require.NoError(t, err)
	assert.Equal(t, "https://dashscope.aliyuncs.com/api/v1/services/aigc/video-generation/video-synthesis", alibabaObject(t, videoDesc)["url"])

	for _, tc := range []struct {
		target  string
		count   int
		wantErr string
	}{
		{upstream, 7, "n must be an integer between 1 and 6"},
		{"qwen-image-plus", 2, "n must be 1 for this model"},
	} {
		_, err := plugin.Engine.Call(t.Context(), "buildSubmitRequest", map[string]any{
			"model": declared, "upstreamModel": tc.target, "requestBody": map[string]any{"model": declared, "prompt": "a cat", "n": tc.count},
		})
		require.ErrorContains(t, err, tc.wantErr)
	}
}
