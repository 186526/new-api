package decision

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/google/uuid"
)

func (builder *wireBuilder) prepareMedia(doc object) error {
	if builder.Request.Protocol == SystemOne {
		assets, exists := doc["assets"]
		if exists && assets != nil {
			var ok bool
			builder.sourceAssets, ok = assets.(object)
			if !ok || len(builder.sourceAssets) == 0 || len(builder.sourceAssets) > 1024 {
				return errors.New("invalid image asset count")
			}
			for key, value := range builder.sourceAssets {
				asset, ok := value.(object)
				if !ok || key == "" || (asset["type"] != nil && asset["type"] != "image") {
					return errors.New("invalid image asset")
				}
				if asset["url"] != nil && !builder.Target.AllowsMedia("remote") {
					return errors.New("remote decision media disabled")
				}
			}
		}
	}
	if builder.Request.Protocol == builder.Target.Protocol && !(builder.repackImages() && len(builder.sourceAssets) > 0) {
		if err := builder.inspect(doc[inputKey(builder.Request.Protocol)]); err != nil {
			return err
		}
		if builder.Request.Protocol == SystemOne {
			return builder.inspectQuestionAssets(doc)
		}
		return builder.inspect(doc["questions"])
	}
	if builder.Request.Protocol == SystemOne && builder.repackImages() && len(builder.sourceAssets) > 0 {
		if err := builder.inspectQuestionAssets(doc); err != nil {
			return err
		}
		if builder.imageCount > 0 {
			return errors.New("cannot move question images into shared input")
		}
		state, ok := doc["state"].(string)
		if !ok {
			return errors.New("cannot move images from structured state")
		}
		parts, err := builder.splitImages(state)
		if err != nil {
			return err
		}
		doc["state"], err = builder.emit(parts, false)
		delete(doc, "assets")
		return err
	}
	return nil
}

func (builder *wireBuilder) inspectQuestionAssets(doc object) error {
	for _, value := range doc["questions"].(object) {
		question := value.(object)
		for _, field := range []string{"instructions", "criteria"} {
			if err := builder.inspect(question[field]); err != nil {
				return err
			}
		}
	}
	return nil
}

func (builder *wireBuilder) inspect(value any) error {
	switch current := value.(type) {
	case object:
		kind, _ := current["type"].(string)
		switch kind {
		case "image_url", "input_image", "image", "audio", "video", "document", "input_audio", "video_url":
			if !builder.Target.AllowsMedia("remote") && remoteBlock(current) {
				return errors.New("remote decision media disabled")
			}
			switch kind {
			case "image_url", "input_image":
				kind = "image"
			case "input_audio":
				kind = "audio"
			case "video_url":
				kind = "video"
			}
			return builder.consume(kind)
		case "input_json":
			if builder.Request.Protocol == OpenAI {
				return nil
			}
		}
		for _, child := range current {
			if err := builder.inspect(child); err != nil {
				return err
			}
		}
	case []any:
		for _, child := range current {
			if err := builder.inspect(child); err != nil {
				return err
			}
		}
	case string:
		for key := range builder.sourceAssets {
			count := strings.Count(current, key)
			if count > 0 {
				builder.used[key] = true
			}
			for range count {
				if err := builder.consume("image"); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func remoteBlock(block object) bool {
	for _, key := range []string{"image_url", "video_url", "url", "uri"} {
		source := block[key]
		if nested, ok := source.(object); ok {
			source = nested["url"]
		}
		if uri, ok := source.(string); ok && uri != "" && !strings.HasPrefix(uri, "data:") {
			return true
		}
	}
	return false
}

// An empty media list inherits the provider's defaults. Explicit lists
// narrow both content types and allowed transfer methods on every attempt.
func (target DecisionCapabilities) AllowsMedia(kind string) bool {
	return len(target.Media) == 0 || slices.Contains(target.Media, kind)
}

func (builder *wireBuilder) consume(kind string) error {
	if builder.Target.Provider == "fireworks" || builder.Target.Provider == "dynamo" {
		return errors.New("provider does not accept decision media")
	}
	if !builder.Target.AllowsMedia(kind) {
		return errors.New("unsupported decision media")
	}
	if kind == "image" {
		builder.imageCount++
		limit := builder.Target.MaxImages
		if hard := builder.providerImageLimit(); hard > 0 && (limit <= 0 || hard < limit) {
			limit = hard
		}
		if limit > 0 && builder.imageCount > limit {
			return fmt.Errorf("Total number of images (%d) exceeds the maximum allowed of %d. Request exceeds the context length limit; compact the conversation before retrying it.", builder.imageCount, limit)
		}
	}
	return nil
}

func (builder *wireBuilder) finishMedia(doc object) error {
	if len(builder.assets) > 0 {
		doc["assets"] = builder.assets
	}
	if len(builder.used) != len(builder.sourceAssets) {
		return errors.New("unused or unrepresentable media asset")
	}
	if builder.imagesFirst() {
		if len(builder.images) > 0 {
			if _, exists := doc["images"]; exists {
				return errors.New("ambiguous image order")
			}
			doc["images"] = builder.images
		} else if images, exists := doc["images"]; exists {
			values, ok := images.([]any)
			if !ok {
				return errors.New("invalid images")
			}
			for _, value := range values {
				if err := builder.consume("image"); err != nil {
					return err
				}
				if uri, ok := value.(string); ok && !strings.HasPrefix(uri, "data:") && !builder.Target.AllowsMedia("remote") {
					return errors.New("remote decision media disabled")
				}
				if !builder.clef() {
					continue
				}
				if literal, ok := value.(string); ok {
					builder.images = append(builder.images, literal)
					continue
				}
				if item, ok := value.(object); ok {
					mime, _ := item["content_type"].(string)
					data, _ := item["base64"].(string)
					if data != "" {
						builder.images = append(builder.images, "data:"+mime+";base64,"+data)
						continue
					}
				}
				return errors.New("expected a Cloudflare image data URL")
			}
		}
		if builder.clef() {
			return validateClefImages(builder.images)
		}
	}
	return nil
}

func validateClefImages(images []string) error {
	total := 0
	for _, uri := range images {
		if strings.HasPrefix(uri, "https://") || strings.HasPrefix(uri, "http://") {
			continue
		}
		header, data, ok := strings.Cut(uri, ",")
		if !ok || !slices.Contains([]string{"data:image/png;base64", "data:image/jpeg;base64", "data:image/webp;base64"}, header) {
			return errors.New("invalid Clef image format")
		}
		total += base64.StdEncoding.DecodedLen(len(data)) - len(data) + len(strings.TrimRight(data, "="))
		if total > 16<<20 {
			return errors.New("Clef image payload exceeds 16 MiB")
		}
	}
	return nil
}

func (builder *wireBuilder) referencesImage(text string) bool {
	for key := range builder.sourceAssets {
		if strings.Contains(text, key) {
			return true
		}
	}
	return false
}

type part struct {
	text       string
	uri        string
	structured any
}

func (builder *wireBuilder) splitImages(text string) ([]part, error) {
	var pieces []part
	for len(text) != 0 {
		next := len(text)
		marker := ""
		for key := range builder.sourceAssets {
			index := strings.Index(text, key)
			if index < 0 {
				continue
			}
			if index == next {
				return nil, errors.New("ambiguous image placeholder")
			}
			if index < next {
				next = index
				marker = key
			}
		}
		if next > 0 {
			pieces = append(pieces, part{text: text[:next]})
		}
		if marker == "" {
			break
		}
		if len(pieces) >= 2048 {
			return nil, errors.New("too many image placeholders")
		}
		builder.used[marker] = true
		uri, err := builder.assetURL(marker)
		if err != nil {
			return nil, err
		}
		pieces = append(pieces, part{uri: uri})
		text = text[next+len(marker):]
	}
	return pieces, nil
}

func (builder *wireBuilder) assetURL(marker string) (string, error) {
	item := builder.sourceAssets[marker].(object)
	format, _ := item["format"].(string)
	if format == "jpg" {
		format = "jpeg"
	}
	data, _ := item["data_base64"].(string)
	if (format != "png" && format != "jpeg" && !(format == "webp" && builder.clef())) || data == "" {
		return "", errors.New("unsupported image asset")
	}
	// Reusing one asset many times must not expand a small request without bound.
	builder.expanded += len(data) + 24
	if builder.expanded > 32<<20 {
		return "", errors.New("expanded image data exceeds 32 MiB")
	}
	return "data:image/" + format + ";base64," + data, nil
}

func (builder *wireBuilder) imagePart(uri string) (any, error) {
	header, data, inline := strings.Cut(uri, ",")
	inline = inline && strings.HasPrefix(header, "data:")
	mimeType := strings.TrimSuffix(strings.TrimPrefix(header, "data:"), ";base64")
	if inline {
		if data == "" || !strings.HasPrefix(mimeType, "image/") || !strings.HasSuffix(header, ";base64") {
			return nil, errors.New("invalid inline image")
		}
	} else {
		if !builder.Target.AllowsMedia("remote") {
			return nil, errors.New("remote decision media disabled")
		}
		parsed, err := url.Parse(uri)
		if err != nil || parsed.Host == "" || parsed.User != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") {
			return nil, errors.New("invalid remote image URL")
		}
	}
	if err := builder.consume("image"); err != nil {
		return nil, err
	}
	switch builder.Target.Protocol {
	case OpenAI:
		return object{"type": "input_image", "image_url": uri}, nil
	case Gemini:
		if inline {
			return object{"type": "image", "data": data, "mime_type": mimeType}, nil
		}
		return object{"type": "image", "url": uri}, nil
	}
	if builder.imageParts() {
		return object{"type": "image_url", "image_url": object{"url": uri}}, nil
	}
	if builder.imagesFirst() {
		builder.images = append(builder.images, uri)
		return "", nil
	}
	key := uuid.NewString()
	asset := object{"type": "image"}
	if inline {
		if mimeType != "image/png" && mimeType != "image/jpeg" {
			return nil, errors.New("unsupported System One image format")
		}
		asset["format"] = strings.TrimPrefix(mimeType, "image/")
		asset["data_base64"] = data
	} else {
		asset["url"] = uri
	}
	builder.assets[key] = asset
	return key, nil
}
