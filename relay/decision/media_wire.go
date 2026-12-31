package decision

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/textproto"
	"sort"
	"strings"

	kit "github.com/186526/new-api/relaykit/decision"
	"github.com/186526/new-api/relaykit/systemone"
)

type mediaBatch struct {
	target  kit.DecisionCapabilities
	doc     map[string]any
	assets  map[string]mediaImage
	remote  []string
	total   int
	parts   []map[string]any
	changed bool
	patches int
}

func (batch *mediaBatch) collect() error {
	if batch.target.Protocol == kit.Gemini {
		for _, item := range batch.geminiRemoteImages() {
			batch.remote = append(batch.remote, item["url"].(string))
		}
	}
	if batch.target.Protocol == kit.SystemOne {
		assets, _ := batch.doc["assets"].(map[string]any)
		for _, value := range assets {
			asset, ok := value.(map[string]any)
			if !ok || (asset["type"] != nil && asset["type"] != "image") {
				return invalidImage
			}
			if uri, ok := asset["url"].(string); ok {
				if _, inline := asset["data_base64"]; inline {
					return invalidImage
				}
				batch.remote = append(batch.remote, uri)
			}
		}
		return batch.collectProviderImages()
	}
	return nil
}

// OpenAI remote input_image blocks do not supply Gemini's required MIME.
// Native Gemini inputs have already supplied it and keep their original URI.
func (batch *mediaBatch) geminiRemoteImages() []map[string]any {
	var remote []map[string]any
	input, _ := batch.doc["input"].([]any)
	for _, block := range input {
		item, ok := block.(map[string]any)
		if !ok || item["type"] != "image" || item["mime_type"] != nil {
			continue
		}
		if uri, ok := item["url"].(string); ok && uri != "" {
			remote = append(remote, item)
		}
	}
	return remote
}

func (batch *mediaBatch) resolveGemini(cache map[string]mediaImage) error {
	for _, item := range batch.geminiRemoteImages() {
		media, ok := cache[item["url"].(string)]
		if !ok {
			return invalidImage
		}
		batch.total += base64.StdEncoding.EncodedLen(len(media.body))
		if batch.total > requestLimit() {
			return ErrTooLarge
		}
		delete(item, "url")
		item["data"] = base64.StdEncoding.EncodeToString(media.body)
		item["mime_type"] = media.mime
	}
	return nil
}

func (batch *mediaBatch) apply(ctx context.Context, cache map[string]mediaImage) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if batch.target.Protocol != kit.SystemOne {
		if batch.target.Protocol == kit.Gemini {
			if err := batch.resolveGemini(cache); err != nil {
				return err
			}
		}
		if err := validateMediaBlocks(batch.doc["input"]); err != nil {
			return err
		}
		return validateMediaBlocks(batch.doc["questions"])
	}
	assets, _ := batch.doc["assets"].(map[string]any)
	batch.assets = make(map[string]mediaImage, len(assets))
	for name, value := range assets {
		if err := ctx.Err(); err != nil {
			return err
		}
		asset := value.(map[string]any)
		media, err := batch.resolveAsset(asset, cache)
		if err != nil {
			return err
		}
		batch.assets[name] = media
	}
	return batch.applyProviderImages(cache)
}

func (batch *mediaBatch) resolveAsset(asset map[string]any, cache map[string]mediaImage) (mediaImage, error) {
	uri, remote := asset["url"].(string)
	media := cache[uri]
	if !remote {
		format, _ := asset["format"].(string)
		data, _ := asset["data_base64"].(string)
		var err error
		media, err = inlineImage(data, "image/"+format)
		if err != nil {
			return mediaImage{}, err
		}
	}
	if media.mime != "image/jpeg" && media.mime != "image/png" {
		return mediaImage{}, invalidImage
	}
	batch.total += len(media.body)
	if batch.total > requestLimit() {
		return mediaImage{}, ErrTooLarge
	}
	if remote {
		delete(asset, "url")
		asset["format"] = strings.TrimPrefix(media.mime, "image/")
		asset["data_base64"] = base64.StdEncoding.EncodeToString(media.body)
	}
	return media, nil
}

func (batch *mediaBatch) resolveProviderImage(uri string, cache map[string]mediaImage) (string, error) {
	media, remote := cache[uri]
	if !remote {
		var err error
		media, err = dataImage(uri)
		if err != nil {
			return "", err
		}
	}
	if media.mime != "image/jpeg" && media.mime != "image/png" && media.mime != "image/webp" && !(media.mime == "image/gif" && batch.target.Provider == "inception") {
		return "", invalidImage
	}
	batch.total += len(media.body)
	if err := batch.validateProviderImage(media.body); err != nil {
		return "", err
	}
	if remote {
		return "data:" + media.mime + ";base64," + base64.StdEncoding.EncodeToString(media.body), nil
	}
	return uri, nil
}

func validateMediaBlocks(value any) error {
	switch item := value.(type) {
	case []any:
		for _, part := range item {
			if err := validateMediaBlocks(part); err != nil {
				return err
			}
		}
	case map[string]any:
		switch item["type"] {
		case "input_json":
			return nil
		case "input_image":
			uri, _ := item["image_url"].(string)
			if strings.HasPrefix(uri, "data:") {
				_, err := dataImage(uri)
				return err
			}
		case "image":
			if data, ok := item["data"].(string); ok {
				mime, _ := item["mime_type"].(string)
				_, err := inlineImage(data, mime)
				return err
			}
		}
		for _, child := range item {
			if err := validateMediaBlocks(child); err != nil {
				return err
			}
		}
	}
	return nil
}

// TypeSafe multipart uses the request document first and one part per asset.
// Part names are generated locally; caller placeholders never enter headers.
func (batch *mediaBatch) multipart() ([]byte, string, error) {
	assets := batch.doc["assets"].(map[string]any)
	names := make([]string, 0, len(assets))
	for name := range assets {
		names = append(names, name)
	}
	sort.Strings(names)
	for index, name := range names {
		asset := assets[name].(map[string]any)
		delete(asset, "data_base64")
		delete(asset, "format")
		asset["part"] = fmt.Sprintf("image_%d", index)
	}
	var out bytes.Buffer
	writer := multipart.NewWriter(&out)
	request, err := createPart(writer, systemone.MultipartRequestPartName, "application/json")
	if err != nil {
		return nil, "", err
	}
	if err = json.NewEncoder(request).Encode(batch.doc); err != nil {
		return nil, "", err
	}
	if batch.total+out.Len() > requestLimit() {
		return nil, "", ErrTooLarge
	}
	for index, name := range names {
		media := batch.assets[name]
		part, err := createPart(writer, fmt.Sprintf("image_%d", index), media.mime)
		if err != nil {
			return nil, "", err
		}
		if _, err = part.Write(media.body); err != nil {
			return nil, "", err
		}
	}
	if err = writer.Close(); err != nil {
		return nil, "", err
	}
	return out.Bytes(), writer.FormDataContentType(), nil
}

func createPart(writer *multipart.Writer, name, mime string) (io.Writer, error) {
	header := textproto.MIMEHeader{}
	header.Set("Content-Disposition", fmt.Sprintf("form-data; name=%q", name))
	header.Set("Content-Type", mime)
	return writer.CreatePart(header)
}
