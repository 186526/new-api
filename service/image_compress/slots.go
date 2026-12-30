package image_compress

import (
	"strings"

	"github.com/186526/new-api/relaykit/types"
	"github.com/tidwall/gjson"
)

// locatedSlot pairs an image slot with the part node that contains it, so a
// caller can replace the whole part rather than only the image payload.
type locatedSlot struct {
	imageSlot
	node gjson.Result
}

func collectSlots(root gjson.Result, format types.RelayFormat, yield func(imageSlot) bool) {
	walkSlots(root, format, slotIndex{}, func(slot locatedSlot) bool { return yield(slot.imageSlot) })
}

// collectLocatedSlots visits every inline image and resolves the tool call that
// produced it. The native compression pass skips this lookup entirely.
func collectLocatedSlots(root gjson.Result, format types.RelayFormat, metadata bool) []locatedSlot {
	calls := slotIndex{tools: indexToolCalls(root, format), metadata: metadata}
	var located []locatedSlot
	walkSlots(root, format, calls, func(slot locatedSlot) bool {
		located = append(located, slot)
		return true
	})
	return located
}

type slotIndex struct {
	tools    map[string]imageOrigin
	metadata bool
}

// walkSlots visits every inline image in request order. With a call index, the
// origin carries the tool call that produced the image, so a replacement text
// can name the file the tool wrote.
func walkSlots(root gjson.Result, format types.RelayFormat, calls slotIndex, yield func(locatedSlot) bool) {
	emit := func(slot imageSlot, node gjson.Result, origin imageOrigin) bool {
		if slot.value.Type != gjson.String || slot.value.Str == "" {
			return true
		}
		slot.origin = origin
		return yield(locatedSlot{imageSlot: slot, node: node})
	}
	var walk func(gjson.Result, int, imageOrigin) bool
	walk = func(node gjson.Result, depth int, origin imageOrigin) bool {
		if depth > 64 {
			return true
		}
		if node.IsArray() {
			stopped := false
			node.ForEach(func(_, child gjson.Result) bool { stopped = !walk(child, depth+1, origin); return !stopped })
			return !stopped
		}
		if !node.IsObject() {
			return true
		}
		kind := node.Get("type").Str
		childOrigin := calls.toolOrigin(format, kind, node, origin)
		switch format {
		case types.RelayFormatOpenAI, types.RelayFormatOpenAIResponses:
			if kind == "image_url" || (format == types.RelayFormatOpenAIResponses && kind == "input_image") {
				image := node.Get("image_url")
				if image.IsObject() {
					image = image.Get("url")
				}
				return emit(imageSlot{value: image, style: "url"}, node, origin)
			}
		case types.RelayFormatClaude:
			if kind == "image" {
				source := node.Get("source")
				switch source.Get("type").Str {
				case "base64":
					if source.Get("media_type").Type != gjson.String {
						return true
					}
					return emit(imageSlot{value: source.Get("data"), media: source.Get("media_type")}, node, origin)
				case "url":
					return emit(imageSlot{value: source.Get("url"), source: source, style: "claude_url"}, node, origin)
				}
			}
		case types.RelayFormatGemini:
			for _, names := range [][2]string{{"inlineData", "mimeType"}, {"inline_data", "mime_type"}} {
				inline := node.Get(names[0])
				mime := inline.Get(names[1])
				if strings.HasPrefix(strings.ToLower(mime.Str), "image/") && !emit(imageSlot{value: inline.Get("data"), media: mime}, node, origin) {
					return false
				}
			}
		}
		var fields []string
		switch format {
		case types.RelayFormatOpenAI:
			fields = []string{"messages", "content"}
		case types.RelayFormatOpenAIResponses:
			fields = []string{"input", "content", "output"}
		case types.RelayFormatClaude:
			fields = []string{"system", "messages", "content"}
		case types.RelayFormatGemini:
			fields = []string{"requests", "request", "contents", "parts", "systemInstruction", "system_instruction", "functionResponse", "function_response"}
		}
		for _, field := range fields {
			child := node.Get(field)
			next := childOrigin
			if calls.metadata {
				switch field {
				case "messages", "contents", "input":
					if child.IsArray() {
						turn := 0
						stopped := false
						child.ForEach(func(_, message gjson.Result) bool {
							next.turn = turn
							turn++
							stopped = !walk(message, depth+1, next)
							return !stopped
						})
						if stopped {
							return false
						}
						continue
					}
				case "system", "systemInstruction", "system_instruction":
					next.source = "system"
				case "functionResponse", "function_response":
					next.source = "tool_result"
				}
			}
			if !walk(child, depth+1, next) {
				return false
			}
		}
		return true
	}
	walk(root, 0, imageOrigin{})
}

// toolOrigin resolves the origin of the parts under a tool-result container.
// The container itself carries no image, only its children do.
func (calls slotIndex) toolOrigin(format types.RelayFormat, kind string, node gjson.Result, inherited imageOrigin) imageOrigin {
	if calls.tools == nil {
		return inherited
	}
	if calls.metadata {
		switch node.Get("role").Str {
		case "system", "developer":
			inherited.source = "system"
		case "assistant", "model":
			inherited.source = "assistant"
		case "tool", "function":
			inherited.source = "tool_result"
		case "user":
			inherited.source = "user"
		}
	}
	switch format {
	case types.RelayFormatOpenAIResponses:
		if kind == "function_call_output" {
			return calls.tools[node.Get("call_id").Str].asTool(inherited.turn)
		}
	case types.RelayFormatClaude:
		if kind == "tool_result" {
			return calls.tools[node.Get("tool_use_id").Str].asTool(inherited.turn)
		}
	case types.RelayFormatGemini:
		// A functionResponse node carries no "type"; it is recognisable by its
		// name and its nested parts.
		if node.Get("name").Str != "" && node.Get("parts").IsArray() {
			origin := imageOrigin{kind: "tool", tool: node.Get("name").Str, turn: inherited.turn}
			for _, key := range []string{"response", "args", "arguments"} {
				if origin.path == "" {
					origin.path = pathOfArguments(node.Get(key))
				}
			}
			return origin
		}
	}
	return inherited
}

func (origin imageOrigin) asTool(turn int) imageOrigin {
	origin.turn = turn
	origin.kind = "tool"
	return origin
}

// indexToolCalls maps a Responses call_id or a Claude tool_use id to the call
// that made it. Only those two formats pair a result with its call; Chat and
// Gemini results carry no reference back to it.
func indexToolCalls(root gjson.Result, format types.RelayFormat) map[string]imageOrigin {
	calls := make(map[string]imageOrigin)
	if format != types.RelayFormatOpenAIResponses && format != types.RelayFormatClaude {
		return calls
	}
	var scan func(gjson.Result, int)
	scan = func(node gjson.Result, depth int) {
		if depth > 64 {
			return
		}
		if node.IsArray() {
			node.ForEach(func(_, child gjson.Result) bool { scan(child, depth+1); return true })
			return
		}
		if !node.IsObject() {
			return
		}
		switch node.Get("type").Str {
		case "function_call":
			if id := node.Get("call_id").Str; id != "" {
				calls[id] = imageOrigin{kind: "tool", tool: node.Get("name").Str, path: pathOfArguments(node.Get("arguments"))}
			}
		case "tool_use":
			if id := node.Get("id").Str; id != "" {
				calls[id] = imageOrigin{kind: "tool", tool: node.Get("name").Str, path: pathOfArguments(node.Get("input"))}
			}
		}
		node.ForEach(func(_, child gjson.Result) bool {
			if child.IsObject() || child.IsArray() {
				scan(child, depth+1)
			}
			return true
		})
	}
	scan(root, 0)
	return calls
}

// pathKeys are tried in order; the first non-empty string names the file the
// tool wrote.
var pathKeys = []string{"path", "file_path", "image_path", "screenshot_path", "filename", "file"}

// pathOfArguments reads a path out of a tool call's arguments, which Responses
// carries as a JSON string and Claude as an already-decoded object.
func pathOfArguments(value gjson.Result) string {
	if value.Type == gjson.String {
		parsed := gjson.Parse(value.Str)
		if !parsed.IsObject() {
			return ""
		}
		value = parsed
	}
	if !value.IsObject() {
		return ""
	}
	for _, key := range pathKeys {
		if candidate := value.Get(key); candidate.Type == gjson.String && candidate.Str != "" {
			return candidate.Str
		}
	}
	return ""
}
