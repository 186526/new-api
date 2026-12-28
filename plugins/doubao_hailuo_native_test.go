package plugins_test

import (
	"testing"

	"github.com/186526/new-api/pkg/jsplugin"
	"github.com/stretchr/testify/require"
)

func nativeVideoRequest(t *testing.T, plugin *jsplugin.LoadedPlugin, decoder string, body map[string]any) map[string]any {
	t.Helper()
	input := map[string]any{"body": map[string]any{"kind": "json", "value": body}}
	intent, err := plugin.Engine.CallMember(t.Context(), "native", decoder, input)
	require.NoError(t, err)
	request := decodePluginValue(t, intent)["requestBody"]
	driver := map[string]any{"requestBody": request, "upstreamModel": body["model"], "model": body["model"], "baseUrl": "https://vendor.example"}
	descriptor, err := plugin.Engine.Call(t.Context(), "buildSubmitRequest", driver)
	require.NoError(t, err)
	require.Equal(t, decodePluginValue(t, body), decodePluginValue(t, descriptor)["body"])
	facts, err := plugin.Engine.Call(t.Context(), "extractUsage", driver)
	require.NoError(t, err)
	return decodePluginValue(t, facts)
}

func TestDoubaoNativeVideoOrderAndDuration(t *testing.T) {
	_, plugin := newDoubaoPlugin(t)
	content := []any{
		map[string]any{"type": "text", "text": "before"},
		map[string]any{"type": "image_url", "image_url": map[string]any{"url": "https://cdn.example/frame.png"}},
		map[string]any{"type": "text", "text": "after"},
	}
	for _, sample := range []struct {
		duration any
		seconds  float64
	}{
		{5.9, 5.9}, {"5", 5}, {true, 15}, {-1, 15},
	} {
		body := map[string]any{"model": "doubao-seedance-2-0-260128", "content": content, "duration": sample.duration, "resolution": "720p"}
		facts := nativeVideoRequest(t, plugin, "createTask", body)
		require.Equal(t, "720p", facts["resolution"])
		require.InDelta(t, sample.seconds*1280*720*24/1024, facts["tokens"], 1e-6)
	}
}

func TestDoubaoNativeTaskTerminalState(t *testing.T) {
	_, plugin := newDoubaoPlugin(t)
	task := map[string]any{"task_id": "public", "status": "FAILURE", "fail_reason": "deadline", "data": map[string]any{"id": "private", "status": "running"}}
	rendered, err := plugin.Engine.CallMember(t.Context(), "native", "taskStatus", map[string]any{}, task)
	require.NoError(t, err)
	require.Equal(t, map[string]any{"id": "public", "status": "failed", "error": map[string]any{"code": "InternalServiceError", "message": "deadline"}}, decodePluginValue(t, rendered))
}

func TestDoubaoNativeTaskStatusNames(t *testing.T) {
	_, plugin := newDoubaoPlugin(t)
	for input, expected := range map[string]string{"queued": "QUEUED", "running": "IN_PROGRESS", "pending": "UNKNOWN", "processing": "UNKNOWN"} {
		result, err := plugin.Engine.Call(t.Context(), "parseTaskResult", map[string]any{}, map[string]any{"status": input})
		require.NoError(t, err)
		require.Equal(t, expected, decodePluginValue(t, result)["status"], input)
	}
}

func TestDoubaoNativeInvalidFormat(t *testing.T) {
	registry, plugin := newDoubaoPlugin(t)
	_, err := decodeDoubaoImage(t, registry, plugin, map[string]any{"model": "doubao-seedream-4-0-250828", "prompt": "a cat", "response_format": "png"})
	require.ErrorContains(t, err, "response_format must be url or b64_json")
}

func TestHailuoNativeH3Billing(t *testing.T) {
	plugin := loadHailuoPlugin(t)
	content := []any{map[string]any{"type": "text", "text": "first frame"}}
	for _, sample := range []struct {
		model, resolution, tier string
	}{
		{"MiniMax-H3", "", "2K"},
		{"MiniMax-H3", "768p", "768P"},
		{"MiniMax-H3-Max", "2K", "768P"},
	} {
		body := map[string]any{"model": sample.model, "content": content}
		if sample.resolution != "" {
			body["resolution"] = sample.resolution
		}
		facts := nativeVideoRequest(t, plugin, "createH3Task", body)
		require.Equal(t, float64(15), facts["seconds"])
		require.Equal(t, sample.tier, facts["resolution"])
	}
}

func TestHailuoNativeV1Reservation(t *testing.T) {
	plugin := loadHailuoPlugin(t)
	for _, sample := range []struct {
		body map[string]any
		tier string
	}{
		{map[string]any{"model": "MiniMax-Hailuo-2.3", "prompt": "sunset", "resolution": "720P"}, "1080P"},
		{map[string]any{"model": "MiniMax-Hailuo-02", "first_frame_image": "frame.png", "resolution": "512p"}, "512P"},
		{map[string]any{"model": "MiniMax-Hailuo-02", "first_frame_image": "first.png", "last_frame_image": "last.png", "resolution": "512P"}, "1080P"},
	} {
		facts := nativeVideoRequest(t, plugin, "createTask", sample.body)
		require.Equal(t, float64(6), facts["seconds"])
		require.Equal(t, sample.tier, facts["resolution"])
	}
}

func TestHailuoNativeErrorsByVersion(t *testing.T) {
	plugin := loadHailuoPlugin(t)
	failure := map[string]any{"httpStatus": 429, "message": "busy", "requestId": "request"}
	render := func(path string) map[string]any {
		result, err := plugin.Engine.CallMember(t.Context(), "native", "error", map[string]any{"path": path}, failure)
		require.NoError(t, err)
		return decodePluginValue(t, result)
	}
	require.Equal(t, map[string]any{"base_resp": map[string]any{"status_code": float64(429), "status_msg": "busy"}}, render("/hailuo/v1/video_generation"))
	require.Equal(t, map[string]any{
		"type": "error", "request_id": "request",
		"error": map[string]any{"type": "rate_limit_error", "message": "busy", "http_code": "429"},
	}, render("/hailuo/v2/video_generation"))
}

func TestHailuoH3AudioReference(t *testing.T) {
	plugin := loadHailuoPlugin(t)
	request := map[string]any{"prompt": "sunrise", "metadata": map[string]any{"reference_audio": "voice.mp3"}}
	driver := map[string]any{"requestBody": request, "upstreamModel": "MiniMax-H3", "baseUrl": "https://vendor.example"}
	result, err := plugin.Engine.Call(t.Context(), "buildSubmitRequest", driver)
	require.NoError(t, err)
	descriptor := decodePluginValue(t, result)
	require.Equal(t, "text_to_video", descriptor["action"])
	require.Equal(t, "adaptive", descriptor["body"].(map[string]any)["ratio"])
}

func TestHailuoNativeQueryRoutes(t *testing.T) {
	generation := jsplugin.DefaultRegistry.Generation()
	for _, sample := range []struct {
		path, param, renderer string
		query                 bool
	}{
		{"/hailuo/v1/query/video_generation", "task_id", "taskStatus", true},
		{"/hailuo/v1/files/retrieve", "file_id", "fileRetrieve", true},
		{"/hailuo/v1/query/video_generation/:task_id", "task_id", "taskStatus", false},
		{"/hailuo/v2/query/video_generation/:task_id", "task_id", "h3TaskStatus", false},
	} {
		t.Run(sample.path, func(t *testing.T) {
			binding, found := generation.LookupDeclaredRoute("GET", sample.path)
			require.True(t, found)
			require.Equal(t, "hailuo", binding.Plugin.Meta.Key)
			require.Equal(t, jsplugin.RouteTypeQuery, binding.Route.Type)
			require.Equal(t, sample.param, binding.Route.TaskIDParam)
			require.Equal(t, sample.query, binding.Route.TaskIDInQuery())
			require.Equal(t, sample.renderer, binding.Route.Render)
		})
	}
}

func TestHailuoPublicFileID(t *testing.T) {
	plugin := loadHailuoPlugin(t)
	task := map[string]any{"task_id": "public", "status": "SUCCESS", "data": map[string]any{"file_id": "private", "task_id": "private", "status": "Success"}}
	rendered, err := plugin.Engine.CallMember(t.Context(), "native", "taskStatus", map[string]any{}, task)
	require.NoError(t, err)
	require.Equal(t, "public", decodePluginValue(t, rendered)["file_id"])
	_, err = plugin.Engine.CallMember(t.Context(), "native", "fileRetrieve", map[string]any{}, task)
	require.ErrorContains(t, err, "artifact_not_found")
	url := "https://gateway.example/v1/tasks/public/artifacts/video/content"
	artifacts := map[string]any{"video": map[string]any{"url": url}}
	result, err := plugin.Engine.CallMember(t.Context(), "native", "fileRetrieve", map[string]any{"artifacts": artifacts}, task)
	require.NoError(t, err)
	file := decodePluginValue(t, result)["file"].(map[string]any)
	require.Equal(t, "public", file["file_id"])
	require.Equal(t, url, file["download_url"])
}

func TestDoubaoHailuoNativeOwnership(t *testing.T) {
	_, doubao := newDoubaoPlugin(t)
	hailuo := loadHailuoPlugin(t)
	for _, sample := range []struct {
		plugin         *jsplugin.LoadedPlugin
		model, decoder string
	}{
		{doubao, "doubao-seedance-2-0-260128", "createTask"},
		{hailuo, "MiniMax-H3", "createH3Task"},
		{hailuo, "MiniMax-Hailuo-02", "createTask"},
	} {
		t.Run(sample.model, func(t *testing.T) {
			vendor := map[string]any{"model": sample.model, "callback_url": "https://client.example/webhook", "content": []any{map[string]any{"type": "text", "text": "native"}}}
			payload := map[string]any{"kind": "json", "value": vendor}
			_, err := sample.plugin.Engine.CallMember(t.Context(), "native", sample.decoder, map[string]any{"body": payload})
			require.ErrorContains(t, err, "callback_url is not supported")
			payload["value"] = map[string]any{"model": sample.model, "prompt": "normal", "vendorBody": vendor}
			intent, err := sample.plugin.Engine.CallPath(t.Context(), "protocols", []string{"openai_video", "decodeRequest"}, map[string]any{"model": sample.model, "body": payload})
			require.NoError(t, err)
			require.NotContains(t, decodePluginValue(t, intent)["requestBody"], "vendorBody")
		})
	}
}
