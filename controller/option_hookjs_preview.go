package controller

import (
	"encoding/json"

	"github.com/186526/new-api/pkg/hookjs"
	"github.com/186526/new-api/relay/helper"
	"github.com/186526/new-api/relaykit/ir"
	"github.com/186526/new-api/service/image_compress"
	"github.com/tidwall/gjson"
)

func resolveLifecyclePreview(name string, input, decision json.RawMessage) (any, error) {
	switch name {
	case "reasoning":
		return helper.PreviewReasoning(input, decision)
	case "imageCompression", "imageEviction":
		return image_compress.PreviewPolicy(name, input, decision)
	case "media", "toolResult":
		if !gjson.ParseBytes(decision).IsArray() || len(gjson.ParseBytes(decision).Array()) != len(gjson.GetBytes(input, "items").Array()) {
			return nil, hookjs.ErrInvalidResult
		}
	}
	return decision, nil
}

func lifecycleInput(request hookJSTestRequest) (json.RawMessage, error) {
	if request.Mode != "media" && request.Mode != "toolResult" || gjson.GetBytes(request.Body, "items").IsArray() {
		return request.Body, nil
	}
	route := ir.RouteForPath(request.Path)
	if gjson.GetBytes(request.Body, "contents").IsArray() {
		route = ir.RouteForPath("/v1beta/models/example:generateContent")
	}
	if gjson.GetBytes(request.Body, "input").IsArray() {
		route = ir.RouteForPath("/v1/responses")
	}
	index := ir.IndexContent(route, request.Body)
	if request.Mode == "media" {
		return json.Marshal(map[string]any{"items": append([]ir.MediaItem{}, index.Media...)})
	}
	items := make([]map[string]string, len(index.Text))
	for position, item := range index.Text {
		items[position] = map[string]string{"model": request.Model, "group": request.Group, "text": item.Text}
	}
	return json.Marshal(map[string]any{"items": items})
}
