package requestplugin

import (
	"bytes"
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/186526/new-api/relaykit/types"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

func (writer *replyWriter) fields(data []byte, stream bool) []output {
	document := gjson.ParseBytes(data)
	var fields []output
	appendText := func(index int, path string, final bool) {
		if value := document.Get(path); value.Type == gjson.String {
			fields = append(fields, output{index: index, path: path, text: value.String(), final: final})
		}
	}
	switch writer.plan.client.Format {
	case string(types.RelayFormatOpenAI):
		for index, choice := range document.Get("choices").Array() {
			path := "choices." + strconv.Itoa(index)
			if stream {
				path += ".delta.content"
			} else {
				path += ".message.content"
			}
			appendText(int(choice.Get("index").Int()), path, choice.Get("finish_reason").String() != "")
		}
	case types.RelayFormatClaude:
		if stream {
			if document.Get("delta.type").String() == "text_delta" {
				appendText(int(document.Get("index").Int()), "delta.text", false)
			}
			if document.Get("content_block.type").String() == "text" {
				appendText(int(document.Get("index").Int()), "content_block.text", false)
			}
		} else {
			for index, block := range document.Get("content").Array() {
				if block.Get("type").String() == "text" {
					appendText(index, "content."+strconv.Itoa(index)+".text", true)
				}
			}
		}
	case types.RelayFormatGemini:
		for index, candidate := range document.Get("candidates").Array() {
			for partIndex, part := range candidate.Get("content.parts").Array() {
				if !part.Get("thought").Bool() {
					appendText(int(candidate.Get("index").Int()), "candidates."+strconv.Itoa(index)+".content.parts."+strconv.Itoa(partIndex)+".text", candidate.Get("finishReason").String() != "")
				}
			}
		}
	case types.RelayFormatOpenAIResponses:
		if stream && document.Get("type").String() == "response.output_text.delta" {
			key := [2]int{int(document.Get("output_index").Int()), int(document.Get("content_index").Int())}
			if _, exists := writer.parts[key]; !exists {
				writer.parts[key] = len(writer.parts)
			}
			appendText(writer.parts[key], "delta", false)
		} else if !stream {
			for index, item := range document.Get("output").Array() {
				for partIndex, part := range item.Get("content").Array() {
					if part.Get("type").String() == "output_text" {
						appendText(len(fields), "output."+strconv.Itoa(index)+".content."+strconv.Itoa(partIndex)+".text", true)
					}
				}
			}
		}
	}
	return fields
}

func (writer *replyWriter) writeSSE(data []byte) error {
	if len(writer.frame)+len(data) > maxFrame {
		writer.stop(false)
		return nil
	}
	writer.frame = append(writer.frame, data...)
	for len(writer.frame) > 0 && writer.plan.rejection == nil {
		end, size := bytes.Index(writer.frame, []byte("\n\n")), 2
		if crlf := bytes.Index(writer.frame, []byte("\r\n\r\n")); crlf >= 0 && (end < 0 || crlf < end) {
			end, size = crlf, 4
		}
		if end < 0 {
			break
		}
		event := writer.frame[:end+size]
		writer.frame = writer.frame[end+size:]
		if err := writer.event(event); err != nil {
			return err
		}
	}
	return nil
}

func (writer *replyWriter) event(event []byte) error {
	start := bytes.Index(event, []byte("data:"))
	if start < 0 {
		return writer.send(event)
	}
	prefix := event[:start]
	raw := bytes.TrimSpace(event[start+5:])
	if bytes.Equal(raw, []byte("[DONE]")) {
		if err := writer.drain(); err != nil || writer.plan.rejection != nil {
			return err
		}
		return writer.send(event)
	}
	if !gjson.ValidBytes(raw) {
		writer.stop(false)
		return nil
	}
	fields := writer.fields(raw, true)
	if len(fields) == 0 {
		if len(writer.pending) > 0 {
			if err := writer.drain(); err != nil || writer.plan.rejection != nil {
				return err
			}
		}
		return writer.repeat(prefix, raw)
	}
	patched := writer.check(raw, true, false)
	if writer.plan.rejection != nil {
		return nil
	}
	for _, field := range fields {
		delete(writer.pending, field.index)
		for _, target := range writer.filters {
			if target.held[field.index] != "" {
				writer.pending[field.index] = writer.delta(field)
				break
			}
		}
	}
	if bytes.Equal(raw, patched) {
		return writer.send(event)
	}
	return writer.sendEvent(prefix, patched)
}

func (writer *replyWriter) delta(field output) []byte {
	index := field.index
	var delta map[string]any
	switch writer.plan.client.Format {
	case string(types.RelayFormatOpenAI):
		delta = map[string]any{"object": "chat.completion.chunk", "choices": []any{map[string]any{"index": index, "delta": map[string]string{"content": ""}}}}
	case types.RelayFormatClaude:
		delta = map[string]any{"type": "content_block_delta", "index": index, "delta": map[string]string{"type": "text_delta", "text": ""}}
	case types.RelayFormatGemini:
		delta = map[string]any{"candidates": []any{map[string]any{"index": index, "content": map[string]any{"parts": []any{map[string]string{"text": ""}}}}}}
	case types.RelayFormatOpenAIResponses:
		for key, part := range writer.parts {
			if part == index {
				delta = map[string]any{"type": "response.output_text.delta", "output_index": key[0], "content_index": key[1], "delta": ""}
				break
			}
		}
	}
	raw, _ := json.Marshal(delta)
	return raw
}

func (writer *replyWriter) drain() error {
	for _, index := range slices.Sorted(maps.Keys(writer.pending)) {
		raw := writer.pending[index]
		delete(writer.pending, index)
		patched := writer.check(raw, true, true)
		if writer.plan.rejection != nil {
			return nil
		}
		prefix := ""
		if kind := gjson.GetBytes(raw, "type").String(); kind != "" {
			prefix = "event: " + kind + "\n"
		}
		if err := writer.sendEvent([]byte(prefix), patched); err != nil {
			return err
		}
	}
	return nil
}

func (writer *replyWriter) sendEvent(prefix, raw []byte) error {
	var frame bytes.Buffer
	frame.Write(prefix)
	frame.WriteString("data: ")
	frame.Write(raw)
	frame.WriteString("\n\n")
	return writer.send(frame.Bytes())
}

// Responses repeats output text in terminal and item events. Use the
// already-filtered text, never the unmasked upstream copy.
func (writer *replyWriter) repeat(prefix, raw []byte) error {
	if writer.plan.client.Format != types.RelayFormatOpenAIResponses {
		return writer.sendEvent(prefix, raw)
	}
	kind := gjson.GetBytes(raw, "type").String()
	outputIndex := int(gjson.GetBytes(raw, "output_index").Int())
	contentIndex := int(gjson.GetBytes(raw, "content_index").Int())
	for key, idx := range writer.parts {
		path := ""
		switch {
		case kind == "response.output_text.done" && key == [2]int{outputIndex, contentIndex}:
			path = "text"
		case kind == "response.content_part.done" && key == [2]int{outputIndex, contentIndex}:
			path = "part.text"
		case kind == "response.output_item.done" && key[0] == outputIndex:
			path = "item.content." + strconv.Itoa(key[1]) + ".text"
		case strings.HasPrefix(kind, "response.") && gjson.GetBytes(raw, "response.output").IsArray():
			path = "response.output." + strconv.Itoa(key[0]) + ".content." + strconv.Itoa(key[1]) + ".text"
		}
		if path != "" && writer.emitted[idx] != nil && gjson.GetBytes(raw, path).Exists() {
			var err error
			raw, err = sjson.SetBytes(raw, path, writer.emitted[idx].String())
			if err != nil {
				writer.stop(false)
				return nil
			}
		}
	}
	return writer.sendEvent(prefix, raw)
}
