package image_compress

import (
	"fmt"
	"hash/fnv"
	"strings"
)

// imageOrigin records the tool call an image came from, so its placeholder can
// name the file the tool produced. An empty path means the request carried no
// usable path for the image.
type imageOrigin struct {
	kind, tool, path string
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

// placeholderText expands the eviction template for one image. An empty
// template, or the built-in default, selects the built-in wording, which tells
// the model to re-read the source file when a path is known and otherwise
// tells it to ask for the image again.
func placeholderText(template string, slot imageSlot) string {
	if template == "" || template == DefaultEvictPlaceholder {
		template = DefaultEvictPlaceholder
		if slot.origin.path == "" {
			template = DefaultEvictPlaceholderWithoutPath
		}
	}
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
