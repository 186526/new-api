package decision

import (
	"errors"
	"strings"
)

func (builder *wireBuilder) imagesFirst() bool {
	return builder.clef() || builder.Target.Provider == "liquid" || builder.Target.Provider == "subq"
}
func (builder *wireBuilder) imageParts() bool {
	switch builder.Target.Provider {
	case "inception", "baseten", "perplexity":
		return builder.Target.Protocol == SystemOne
	}
	return false
}
func (builder *wireBuilder) repackImages() bool { return builder.imagesFirst() || builder.imageParts() }
func (builder *wireBuilder) providerImageLimit() int {
	switch builder.Target.Provider {
	case "cloudflare":
		if builder.clef() {
			return 32
		}
	case "liquid", "subq", "inception", "baseten":
		return 16
	case "perplexity":
		if !strings.Contains(builder.Target.Model, "flash") {
			return 8
		}
	}
	return 0
}
func (builder *wireBuilder) emitImageParts(parts []part, instructions bool) (any, error) {
	if instructions && builder.Target.Provider != "inception" {
		return nil, errors.New("target cannot represent images in question instructions")
	}
	content := make([]any, 0, len(parts))
	for _, piece := range parts {
		switch {
		case piece.uri != "":
			value, err := builder.imagePart(piece.uri)
			if err != nil {
				return nil, err
			}
			content = append(content, value)
		case piece.structured != nil:
			if builder.Target.Provider == "baseten" {
				return nil, errors.New("cannot mix structured evidence with Baseten images")
			}
			content = append(content, piece.structured)
		case builder.Target.Provider == "baseten":
			content = append(content, object{"type": "text", "text": piece.text})
		default:
			content = append(content, piece.text)
		}
	}
	if builder.Target.Provider == "baseten" {
		return object{"messages": []object{{"role": "user", "content": content}}}, nil
	}
	return content, nil
}
