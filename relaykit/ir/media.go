package ir

import (
	"encoding/base64"
	"fmt"
	"image"
	"io"
	"strconv"
	"strings"

	"github.com/186526/new-api/relaykit/types"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// MediaItem deliberately has no payload, URL, file identifier or JSON path on the wire.
type MediaItem struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"`
	Source string `json:"source"`
	MIME   string `json:"mimeType,omitempty"`
	Bytes  int    `json:"bytes,omitempty"`
	Width  int    `json:"width,omitempty"`
	Height int    `json:"height,omitempty"`
	Tool   string `json:"toolName,omitempty"`
	Turn   int    `json:"turnIndex"`
	Remote bool   `json:"isRemote"`
	path   string
}

type ToolText struct {
	Text string `json:"text"`
	Path string `json:"-"`
}

type ContentIndex struct {
	Media []MediaItem
	Text  []ToolText
	route Route
	tools map[string]string
}

type contentLocation struct {
	path, role, tool string
	turn             int
}

func firstString(part gjson.Result, keys ...string) string {
	for _, key := range keys {
		if value := part.Get(key); value.Type == gjson.String {
			return value.String()
		}
	}
	return ""
}

func IndexContent(route Route, raw []byte) ContentIndex {
	index := ContentIndex{route: route, tools: map[string]string{}}
	path := wirePath(route, raw, "messages")
	messages := gjson.GetBytes(raw, path)
	if messages.IsArray() {
		messages.ForEach(func(position, message gjson.Result) bool {
			location := contentLocation{path: path + "." + position.String(), turn: int(position.Int()), role: message.Get("role").String()}
			index.message(location, message)
			return true
		})
	}
	system := wirePath(route, raw, "instructions")
	index.parts(contentLocation{path: system, role: "system"}, gjson.GetBytes(raw, system))
	return index
}

func (index *ContentIndex) message(location contentLocation, message gjson.Result) {
	switch location.role {
	case "tool", "function":
		location.role = "tool_result"
		location.tool = index.tools[message.Get("tool_call_id").String()]
	case "developer":
		location.role = "system"
	case "model":
		location.role = "assistant"
	case "":
		location.role = "user"
	}
	message.Get("tool_calls").ForEach(func(_, call gjson.Result) bool {
		index.tools[call.Get("id").String()] = call.Get("function.name").String()
		return true
	})
	member := contentMember(index.route)
	switch message.Get("type").String() {
	case "function_call":
		index.tools[message.Get("call_id").String()] = message.Get("name").String()
		return
	case "function_call_output":
		location.role = "tool_result"
		location.tool = index.tools[message.Get("call_id").String()]
		member = "output"
	}
	location.path += "." + member
	index.parts(location, message.Get(member))
}

func (index *ContentIndex) parts(location contentLocation, parts gjson.Result) {
	if parts.Type == gjson.String && location.role == "tool_result" {
		index.Text = append(index.Text, ToolText{Text: parts.String(), Path: location.path})
	}
	if !parts.IsArray() {
		return
	}
	parts.ForEach(func(position, part gjson.Result) bool {
		child := location
		child.path += "." + position.String()
		index.part(child, part)
		return true
	})
}

func (index *ContentIndex) part(location contentLocation, part gjson.Result) {
	switch part.Get("type").String() {
	case "tool_use":
		index.tools[part.Get("id").String()] = part.Get("name").String()
		return
	case "tool_result":
		if location.role == "tool_result" {
			return
		}
		location.role = "tool_result"
		location.tool = index.tools[part.Get("tool_use_id").String()]
		location.path += ".content"
		index.parts(location, part.Get("content"))
		return
	}
	if location.role != "tool_result" {
		for _, member := range []string{"functionResponse", "function_response"} {
			if response := part.Get(member); response.IsObject() {
				location.tool = response.Get("name").String()
				location.role = "tool_result"
				location.path += "." + member
				for _, key := range []string{"parts", "response.parts", "response.content", "response.output", "response.result"} {
					child := location
					child.path += "." + key
					index.parts(child, response.Get(key))
				}
				return
			}
		}
	}
	if location.role == "tool_result" && part.Get("text").Type == gjson.String {
		index.Text = append(index.Text, ToolText{Text: part.Get("text").String(), Path: location.path + ".text"})
	}
	item := MediaItem{path: location.path, Turn: location.turn, Source: location.role, Tool: location.tool}
	if item.read(part) {
		item.ID = "media-" + strconv.Itoa(len(index.Media)+1)
		index.Media = append(index.Media, item)
	}
}

func (item *MediaItem) read(part gjson.Result) bool {
	var payload, url string
	switch part.Get("type").String() {
	case "image", "image_url", "input_image", "output_image":
		item.Kind = "image"
	case "audio", "input_audio", "audio_url":
		item.Kind = "audio"
	case "video", "video_url", "input_video":
		item.Kind = "video"
	case "document", "file", "input_file":
		item.Kind = "file"
	default:
		for _, key := range []string{"inlineData", "inline_data", "fileData", "file_data"} {
			if source := part.Get(key); source.IsObject() {
				item.Kind = "file"
				item.MIME = firstString(source, "mimeType", "mime_type")
				payload = source.Get("data").String()
				url = firstString(source, "fileUri", "file_uri")
				break
			}
		}
		if item.Kind == "" {
			return false
		}
	}
	if item.MIME == "" {
		item.MIME = firstString(part, "source.media_type", "mime_type", "mimeType")
	}
	if payload == "" && url == "" {
		payload = firstString(part, "source.data", "input_audio.data", "file.file_data", "file_data", "data")
		url = firstString(part, "image_url.url", "image_url", "source.url", "file_url", "video_url.url", "video_url", "audio_url.url", "audio_url", "url")
	}
	if strings.HasPrefix(url, "data:") {
		payload, url = url, ""
	}
	if strings.HasPrefix(payload, "data:") {
		header, data, _ := strings.Cut(payload, ",")
		item.MIME, _, _ = strings.Cut(strings.TrimPrefix(header, "data:"), ";")
		payload = data
	}
	if format := part.Get("input_audio.format").String(); format != "" {
		item.MIME = "audio/" + format
	}
	if item.Kind == "file" {
		switch category, _, _ := strings.Cut(strings.ToLower(item.MIME), "/"); category {
		case "image", "video", "audio":
			item.Kind = category
		}
	}
	item.Remote = url != "" || part.Get("file_id").Exists() || part.Get("file.file_id").Exists()
	if payload != "" {
		item.Bytes = len(strings.TrimRight(payload, "=")) * 3 / 4
		if item.Kind == "image" {
			reader := base64.NewDecoder(base64.StdEncoding, strings.NewReader(payload))
			if config, _, err := image.DecodeConfig(io.LimitReader(reader, 65536)); err == nil {
				item.Width, item.Height = config.Width, config.Height
			}
		}
	}
	return true
}

type MediaAction struct {
	Action string `json:"action"`
	Text   string `json:"text,omitempty"`
}

func (index ContentIndex) RewriteMedia(raw []byte, actions []MediaAction) ([]byte, error) {
	if len(actions) != len(index.Media) {
		return nil, fmt.Errorf("expected %d media decisions", len(index.Media))
	}
	// Array positions in earlier paths remain stable when later slots are deleted.
	for position := len(actions) - 1; position >= 0; position-- {
		item, decision := index.Media[position], actions[position]
		var err error
		switch decision.Action {
		case "default", "skip", "keep":
			continue
		case "drop":
			raw, err = sjson.DeleteBytes(raw, item.path)
		case "replace":
			text := map[string]string{"text": decision.Text}
			switch index.route.Protocol {
			case types.RelayFormatOpenAIResponses, types.RelayFormatOpenAIResponsesCompaction:
				text["type"] = "input_text"
				if item.Source == "assistant" {
					text["type"] = "output_text"
				}
			case types.RelayFormatGemini:
			default:
				text["type"] = "text"
			}
			raw, err = sjson.SetBytes(raw, item.path, text)
		default:
			return nil, fmt.Errorf("unknown media decision for %s", item.ID)
		}
		if err != nil {
			return nil, err
		}
	}
	return raw, nil
}
