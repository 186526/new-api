package ir

import (
	"bytes"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"github.com/tidwall/gjson"
)

// DecisionMedia holds wire values outside the VM. The path is a JSON pointer,
// not an expression that the VM can edit to read another part of the body.
type DecisionMedia struct{ parts map[string]decisionPart }
type decisionPart struct{ view, raw string }

func DecisionHookBody(raw []byte) ([]byte, *DecisionMedia, error) {
	media := &DecisionMedia{parts: make(map[string]decisionPart)}
	body, err := media.transform(raw, false)
	return body, media, err
}

// HasRemote reports pending media checks without mistaking prose for URLs.
func (media *DecisionMedia) HasRemote() bool {
	for _, part := range media.parts {
		item := gjson.Parse(part.raw)
		if item.Type == gjson.String && remoteMediaURI(item.Str) {
			return true
		}
		for _, key := range []string{"url", "uri", "image_url", "image_url.url", "video_url", "file_url"} {
			if remoteMediaURI(item.Get(key).Str) {
				return true
			}
		}
	}
	return false
}

func remoteMediaURI(value string) bool {
	return strings.HasPrefix(value, "http://") || strings.HasPrefix(value, "https://")
}

func (media *DecisionMedia) Restore(raw []byte) ([]byte, error) {
	return media.transform(raw, true)
}

var errDecisionMedia = errors.New("cannot change decision media references")

type mediaWalk struct {
	media          *DecisionMedia
	restoring      bool
	found          map[string]bool
	referenceBytes int
	offset         int
	raw            []byte
	out            bytes.Buffer
}

func (media *DecisionMedia) transform(raw []byte, restoring bool) ([]byte, error) {
	if !json.Valid(raw) {
		return nil, errors.New("invalid decision JSON")
	}
	walk := mediaWalk{media: media, restoring: restoring, raw: raw}
	if restoring {
		walk.found = make(map[string]bool, len(media.parts))
	}
	if err := walk.visit(gjson.ParseBytes(raw), "", 0); err != nil {
		return nil, err
	}
	if restoring && len(walk.found) != len(media.parts) {
		return nil, errDecisionMedia
	}
	if walk.offset == 0 {
		return raw, nil
	}
	walk.out.Write(raw[walk.offset:])
	return walk.out.Bytes(), nil
}

func (walk *mediaWalk) visit(item gjson.Result, path string, depth int) error {
	if depth > 128 {
		return errors.New("decision Hook nesting limit exceeded")
	}
	kind := decisionMediaKind(item, path)
	if walk.restoring {
		if part, ok := walk.media.parts[path]; ok {
			if walk.found[path] || !equalValue([]byte(part.view), []byte(item.Raw)) {
				return errDecisionMedia
			}
			walk.replace(item, part.raw)
			walk.found[path] = true
			return nil
		}
		if kind != "" || strings.HasPrefix(item.Get("ref").String(), "decision:") {
			return errDecisionMedia
		}
	} else if kind != "" {
		if _, ok := walk.media.parts[path]; ok {
			return errDecisionMedia
		}
		ref := decisionReference(item, path, kind)
		walk.referenceBytes += len(ref)
		if walk.referenceBytes > 1<<20 {
			return errors.New("decision media references exceed 1 MiB")
		}
		walk.media.parts[path] = decisionPart{view: ref, raw: item.Raw}
		walk.replace(item, ref)
		return nil
	}
	if !item.IsObject() && !item.IsArray() {
		return nil
	}
	index := 0
	var problem error
	item.ForEach(func(key, child gjson.Result) bool {
		name := strings.ReplaceAll(strings.ReplaceAll(key.String(), "~", "~0"), "/", "~1")
		if !key.Exists() {
			name = strconv.Itoa(index)
		}
		problem = walk.visit(child, path+"/"+name, depth+1)
		index++
		return problem == nil
	})
	return problem
}

func (walk *mediaWalk) replace(item gjson.Result, next string) {
	walk.out.Write(walk.raw[walk.offset:item.Index])
	walk.out.WriteString(next)
	walk.offset = item.Index + len(item.Raw)
}

func decisionMediaKind(item gjson.Result, path string) string {
	if strings.HasPrefix(path, "/assets/") || strings.HasPrefix(path, "/images/") {
		return "image"
	}
	if !item.IsObject() {
		return ""
	}
	switch kind := item.Get("type").String(); kind {
	case "image", "input_image", "image_url", "audio", "input_audio", "video", "input_video", "document", "file", "input_file":
		return kind
	}
	if item.Get("image_url").Exists() || item.Get("data_base64").Exists() {
		return "image"
	}
	return ""
}

func decisionReference(item gjson.Result, path, kind string) string {
	ref := map[string]any{"type": kind, "ref": "decision:" + path}
	mime := item.Get("mime_type").String()
	if format := item.Get("format").String(); mime == "" && format != "" {
		mime = "image/" + format
	}
	data := item.Get("data_base64").String()
	if data == "" {
		data = item.Get("data").String()
	}
	uri := item.Get("image_url").String()
	if item.Type == gjson.String {
		uri = item.Str
	}
	if header, body, ok := strings.Cut(uri, ","); ok && strings.HasPrefix(header, "data:") {
		mime, _, _ = strings.Cut(header[5:], ";")
		data = body
	}
	if len(mime) <= 128 && strings.Contains(mime, "/") && !strings.ContainsAny(mime, ":;,\r\n") {
		ref["mime_type"] = mime
	}
	if data != "" {
		ref["byte_size"] = len(strings.TrimRight(data, "=")) * 6 / 8
	}
	encoded, _ := json.Marshal(ref)
	return string(encoded)
}
