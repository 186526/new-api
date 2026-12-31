package decision

import (
	"bytes"
	"image"
	"strings"
)

func (batch *mediaBatch) bodyLimit() int {
	switch batch.target.Provider {
	case "inception":
		return min(requestLimit(), 20<<20)
	case "liquid":
		return min(requestLimit(), 4_500_000)
	}
	return requestLimit()
}

func (batch *mediaBatch) collectProviderImages() error {
	switch batch.target.Provider {
	case "inception", "perplexity", "baseten":
		if err := batch.collectImageParts(batch.doc["state"]); err != nil {
			return err
		}
		if batch.target.Provider == "inception" {
			questions, _ := batch.doc["questions"].(map[string]any)
			for _, entry := range questions {
				question, _ := entry.(map[string]any)
				if err := batch.collectImageParts(question["instructions"]); err != nil {
					return err
				}
			}
		}
	}
	raw, exists := batch.doc["images"]
	if !exists {
		return nil
	}
	images, ok := raw.([]any)
	if !ok {
		return invalidImage
	}
	switch batch.target.Provider {
	case "cloudflare":
		if len(images) > 32 {
			return ErrTooLarge
		}
	case "subq", "liquid":
		if len(images) > 16 {
			return ErrTooLarge
		}
	default:
		return invalidImage
	}
	for index, value := range images {
		uri, ok := value.(string)
		if !ok {
			item, ok := value.(map[string]any)
			if !ok {
				return invalidImage
			}
			mime, _ := item["mediaType"].(string)
			if batch.target.Provider == "liquid" || batch.target.Provider == "cloudflare" {
				mime, _ = item["content_type"].(string)
			}
			data, _ := item["base64"].(string)
			uri = "data:" + mime + ";base64," + data
			images[index] = uri
		}
		batch.collectRemote(uri)
	}
	return nil
}

func (batch *mediaBatch) collectRemote(uri string) {
	if !strings.HasPrefix(uri, "data:") {
		batch.remote = append(batch.remote, uri)
	}
}
func (batch *mediaBatch) collectImageParts(raw any) error {
	switch item := raw.(type) {
	case []any:
		for _, child := range item {
			if err := batch.collectImageParts(child); err != nil {
				return err
			}
		}
	case map[string]any:
		if item["type"] == "image_url" {
			ref, _ := item["image_url"].(map[string]any)
			uri, ok := ref["url"].(string)
			if !ok || uri == "" {
				return invalidImage
			}
			batch.collectRemote(uri)
			batch.parts = append(batch.parts, ref)
			return nil
		}
		for _, child := range item {
			if err := batch.collectImageParts(child); err != nil {
				return err
			}
		}
	}
	return nil
}

func (batch *mediaBatch) applyProviderImages(cache map[string]mediaImage) error {
	for _, item := range batch.parts {
		uri, err := batch.resolveProviderImage(item["url"].(string), cache)
		if err != nil {
			return err
		}
		item["url"] = uri
	}
	images, _ := batch.doc["images"].([]any)
	for index, value := range images {
		uri, err := batch.resolveProviderImage(value.(string), cache)
		if err != nil {
			return err
		}
		images[index] = uri
		if batch.target.Provider == "subq" {
			header, data, _ := strings.Cut(uri, ",")
			images[index] = map[string]any{"mediaType": strings.TrimSuffix(header[5:], ";base64"), "base64": data}
			batch.changed = true
		}
	}
	return nil
}

func (batch *mediaBatch) validateProviderImage(data []byte) error {
	if batch.total > batch.bodyLimit() {
		return ErrTooLarge
	}
	switch batch.target.Provider {
	case "cloudflare":
		if batch.total > 16<<20 {
			return ErrTooLarge
		}
	case "subq":
		if len(data) > 4<<20 || batch.total > 23<<20 {
			return ErrTooLarge
		}
	case "inception":
		if len(data) > 10<<20 {
			return ErrTooLarge
		}
	case "liquid", "perplexity":
		config, _, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil {
			return invalidImage
		}
		if batch.target.Provider == "liquid" {
			batch.patches += ((config.Width + 31) / 32) * ((config.Height + 31) / 32)
			if batch.patches > 10_000 || max(config.Width, config.Height) > 100*min(config.Width, config.Height) {
				return ErrTooLarge
			}
		} else if config.Width*config.Height > 2<<20 {
			return ErrTooLarge
		}
	}
	return nil
}
