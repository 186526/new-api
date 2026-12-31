package decision

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
)

func (builder *wireBuilder) convertInput(value any) (any, error) {
	if literal, ok := value.(string); ok {
		if !builder.referencesImage(literal) {
			return literal, nil
		}
		parts, err := builder.splitImages(literal)
		if err != nil {
			return nil, err
		}
		return builder.emit(parts, false)
	}
	switch builder.Request.Protocol {
	case SystemOne:
		if len(builder.sourceAssets) > 0 || structuredMedia(value) {
			return nil, errors.New("cannot move images from structured state")
		}
		if builder.Target.Protocol == OpenAI && jsonEvidence(value) {
			return builder.emit([]part{{structured: value}}, false)
		}
		return builder.textJSON(value)
	case Gemini:
		parts, err := builder.readBlocks(value)
		if err != nil {
			return nil, err
		}
		return builder.emit(parts, false)
	default:
		messages, err := builder.messages(value.([]any))
		if err != nil {
			return nil, err
		}
		return builder.emit(messages, false)
	}
}

// An OpenAI input_json value is never an instruction to fetch a file.
// Several System One providers interpret nested media objects as content.
func structuredMedia(value any) bool {
	switch current := value.(type) {
	case []any:
		return slices.ContainsFunc(current, structuredMedia)
	case object:
		switch current["type"] {
		case "image_url", "input_image", "input_audio", "video_url", "input_video", "input_file":
			return true
		case "image", "audio", "video", "document", "file":
			if current["data"] != nil || current["url"] != nil || current["uri"] != nil || current["data_base64"] != nil {
				return true
			}
		}
		for _, child := range current {
			if structuredMedia(child) {
				return true
			}
		}
	}
	return false
}

func jsonEvidence(value any) bool {
	switch typed := value.(type) {
	case object:
		return true
	case []any:
		for _, item := range typed {
			if _, ok := item.(object); !ok {
				return false
			}
		}
		return true
	}
	return false
}
func (builder *wireBuilder) textJSON(value any) (string, error) {
	if err := builder.loss("stringify_structured_input", "input"); err != nil {
		return "", err
	}
	data, err := json.Marshal(value)
	return string(data), err
}
func (builder *wireBuilder) instructions(question DecisionQuestion) (any, error) {
	inst := rawValue(question.Instructions)
	if literal, ok := inst.(string); ok {
		if !builder.referencesImage(literal) {
			return literal, nil
		}
		parts, err := builder.splitImages(literal)
		if err != nil {
			return nil, err
		}
		return builder.emit(parts, true)
	}
	if inst == nil {
		return nil, errors.New("target requires question instructions")
	}
	if builder.Request.Protocol == OpenAI {
		parts, err := builder.readBlocks(inst)
		if err != nil {
			return nil, err
		}
		return builder.emit(parts, true)
	}
	if len(builder.sourceAssets) > 0 || structuredMedia(inst) {
		return nil, errors.New("cannot move images from structured instructions")
	}
	if builder.Target.Protocol == OpenAI && jsonEvidence(inst) {
		return builder.emit([]part{{structured: inst}}, true)
	}
	return builder.description(question.Index, inst)
}

func (builder *wireBuilder) messages(entries []any) ([]part, error) {
	if len(entries) == 0 {
		return nil, errors.New("empty messages")
	}
	first, _ := entries[0].(object)
	simple := len(entries) == 1 && first["role"] == "user" && (first["type"] == nil || first["type"] == "message")
	if !simple {
		if err := builder.loss("flatten_messages", "input"); err != nil {
			return nil, err
		}
	}
	var pieces []part
	for _, entry := range entries {
		msg, ok := entry.(object)
		if !ok {
			return nil, errors.New("invalid decision message")
		}
		if simple && !allowedFields(msg, "type", "role", "content") {
			return nil, errors.New("unsupported message extension")
		}
		content := msg["content"]
		if !simple {
			header := object{}
			for key, item := range msg {
				if key == "content" || key == "output" {
					content = item
					continue
				}
				header[key] = item
			}
			encoded, err := json.Marshal(header)
			if err != nil {
				return nil, err
			}
			pieces = append(pieces, part{text: "\n" + string(encoded) + "\n"})
			if content == nil {
				continue
			}
		}
		if literal, ok := content.(string); ok {
			pieces = append(pieces, part{text: literal})
			continue
		}
		blocks, err := builder.readBlocks(content)
		if err != nil {
			return nil, err
		}
		pieces = append(pieces, blocks...)
	}
	return pieces, nil
}

func (builder *wireBuilder) readBlocks(value any) ([]part, error) {
	blocks, ok := value.([]any)
	if !ok || len(blocks) == 0 {
		return nil, errors.New("missing decision content")
	}
	pieces := make([]part, 0, len(blocks))
	for _, value := range blocks {
		block, ok := value.(object)
		if !ok {
			return nil, errors.New("invalid decision block")
		}
		if _, hasCache := block["prompt_cache_breakpoint"]; hasCache {
			return nil, errors.New("cannot transfer explicit prompt cache control")
		}
		switch block["type"] {
		case "input_text", "text", "output_text":
			text, ok := block["text"].(string)
			if !ok {
				return nil, errors.New("invalid text block")
			}
			pieces = append(pieces, part{text: text})
		case "input_json":
			if !jsonEvidence(block["data"]) || builder.Target.Protocol == SystemOne && structuredMedia(block["data"]) {
				return nil, errors.New("invalid JSON block")
			}
			pieces = append(pieces, part{structured: block["data"]})
		case "input_image", "image":
			uri, err := imageURL(block)
			if err != nil {
				return nil, err
			}
			pieces = append(pieces, part{uri: uri})
		default:
			return nil, errors.New("unsupported decision content block")
		}
	}
	return pieces, nil
}

func imageURL(block object) (string, error) {
	if detail := block["detail"]; detail != nil && detail != "auto" {
		return "", errors.New("cannot represent explicit image detail")
	}
	if uri, ok := block["image_url"].(string); ok && uri != "" {
		return uri, nil
	}
	if data, ok := block["data"].(string); ok && data != "" {
		mime, _ := block["mime_type"].(string)
		return "data:" + mime + ";base64," + data, nil
	}
	if uri, ok := block["url"].(string); ok && uri != "" {
		return uri, nil
	}
	if uri, ok := block["uri"].(string); ok && uri != "" {
		return uri, nil
	}
	return "", errors.New("invalid image block")
}

func (builder *wireBuilder) emit(parts []part, instructions bool) (any, error) {
	if len(parts) == 1 && parts[0].uri == "" && parts[0].structured == nil {
		return parts[0].text, nil
	}
	if instructions && builder.Target.Protocol == Gemini {
		for _, item := range parts {
			if item.uri != "" {
				return nil, errors.New("Gemini question instructions require text")
			}
		}
		return builder.joinEvidence(parts, true)
	}
	if builder.Target.Protocol == SystemOne {
		if builder.imageParts() {
			for _, piece := range parts {
				if piece.uri != "" {
					return builder.emitImageParts(parts, instructions)
				}
			}
		}
		if len(parts) == 1 && parts[0].structured != nil {
			return parts[0].structured, nil
		}
		return builder.joinEvidence(parts, instructions)
	}
	items := make([]any, 0, len(parts))
	for _, piece := range parts {
		item, err := builder.contentPart(piece)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	if builder.Target.Protocol == OpenAI && !instructions {
		return []object{{"role": "user", "content": items}}, nil
	}

	return items, nil
}

func (builder *wireBuilder) contentPart(piece part) (any, error) {
	if piece.uri != "" {
		return builder.imagePart(piece.uri)
	}
	if builder.Target.Protocol == OpenAI {
		if piece.structured != nil {
			return object{"type": "input_json", "data": piece.structured}, nil
		}
		return object{"type": "input_text", "text": piece.text}, nil
	}
	text := piece.text
	if piece.structured != nil {
		encoded, err := builder.textJSON(piece.structured)
		if err != nil {
			return nil, err
		}
		text = encoded
	}
	return object{"type": "text", "text": text}, nil
}

func (builder *wireBuilder) joinEvidence(pieces []part, instructions bool) (string, error) {
	var text strings.Builder
	reordered := false
	for _, piece := range pieces {
		switch {
		case piece.uri != "":
			if builder.imagesFirst() && instructions {
				return "", errors.New("cannot move question images into shared input")
			}
			if builder.imagesFirst() && !reordered && text.Len() > 0 {
				if err := builder.loss("allow_image_reordering", "input"); err != nil {
					return "", err
				}
				reordered = true
			}
			marker, err := builder.imagePart(piece.uri)
			if err != nil {
				return "", err
			}
			text.WriteString(marker.(string))
		case piece.structured != nil:
			value, err := builder.textJSON(piece.structured)
			if err != nil {
				return "", err
			}
			text.WriteString(value)
		default:
			text.WriteString(piece.text)
		}
	}
	return text.String(), nil
}
