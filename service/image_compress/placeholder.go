package image_compress

import (
	"fmt"
	"hash/fnv"
	"strings"

	"github.com/tidwall/gjson"
)

// imageOrigin records the tool call an image came from, so its placeholder can
// name the file the tool produced. An empty path means the request carried no
// usable path for the image.
type imageOrigin struct {
	kind, tool, path string
	source           string
	turn             int
}

func (origin imageOrigin) describe() string {
	if origin.tool != "" {
		return "a " + origin.tool + " result"
	}
	if origin.kind == "tool" {
		return "an image a tool returned"
	}
	return "an image the user attached"
}

// evictionTemplate picks the template to expand. A template that names {path}
// cannot be honoured for an image whose request carried no path, because the
// placeholder would otherwise read "It is the file ; call view_image". Such an
// image falls back to the wording that asks for a re-attachment instead.
func evictionTemplate(template, path string) string {
	if template == "" {
		if path == "" {
			return DefaultEvictPlaceholderWithoutPath
		}
		return DefaultEvictPlaceholder
	}
	if path == "" && strings.Contains(template, "{path}") {
		return DefaultEvictPlaceholderWithoutPath
	}
	return template
}

// placeholderText expands the eviction template for one image. An empty
// template selects the built-in wording, which tells the model to re-read the
// source file when a path is known.
func placeholderText(template string, slot imageSlot) string {
	template = evictionTemplate(template, slot.origin.path)
	payload := base64Payload(slot.value.Str)
	return strings.NewReplacer(
		"{kind}", slot.origin.describe(),
		"{tool}", slot.origin.tool,
		"{path}", slot.origin.path,
		"{mb}", mb(payload),
		"{mime}", slot.mime(),
		"{id}", payloadID(payload),
	).Replace(template)
}

// RenderEvictPlaceholder expands an eviction template for one image carried as
// an inline data URL that no tool call points at. Callers that only have the
// image bytes, such as tests of an evicted request, can compare the stored text
// to what Evict produced without rebuilding the slot.
func RenderEvictPlaceholder(template, imageURL string) string {
	return placeholderText(template, imageSlot{value: gjson.Result{Type: gjson.String, Str: imageURL}})
}

// base64Payload returns the base64 text of an inline data URL, or the whole
// value when the image is not a data URL.
func base64Payload(value string) string {
	if at := strings.Index(value, "base64,"); at >= 0 {
		return value[at+len("base64,"):]
	}
	return value
}

func mb(payload string) string {
	return fmt.Sprintf("%.2f", float64(len(payload))/(1<<20))
}

func payloadID(payload string) string {
	digest := fnv.New32a()
	head := payload
	if len(head) > 4096 {
		head = head[:4096]
	}
	_, _ = digest.Write([]byte(head))
	return fmt.Sprintf("%08x", digest.Sum32())
}

func (slot imageSlot) mime() string {
	if slot.media.Str != "" {
		return strings.ToLower(slot.media.Str)
	}
	value := slot.value.Str
	if !strings.HasPrefix(value, "data:") {
		return ""
	}
	end := strings.IndexAny(value[len("data:"):], ";,")
	if end < 0 {
		return ""
	}
	return strings.ToLower(value[len("data:") : len("data:")+end])
}
