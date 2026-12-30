package requestplugin

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"image"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/186526/new-api/pluginkit"
	"github.com/tidwall/gjson"
)

// inlineMedia is one inline media string of a JSON body: a base64 data URL,
// or the data of a Claude base64 source, a Gemini inline data part or a chat
// input_audio part, whose mime type or audio format is a sibling member.
type inlineMedia struct {
	// path is the JSON Pointer of the media string.
	path string
	// mimePath is the JSON Pointer of the sibling mime type member; empty
	// for a data URL and for input_audio.
	mimePath string
	mime     string
	// data is the base64 payload.
	data string
	// filename is the sibling filename member of a chat or Responses file.
	filename string
	// audio marks input_audio data, whose format names its mime type.
	audio bool
}

// size is the decoded byte length of the payload.
func (m inlineMedia) size() int {
	return len(m.data)*3/4 - strings.Count(m.data[max(0, len(m.data)-2):], "=")
}

// dimensions reads the pixel size of an image from its header; zero when the
// media is not an image the host decodes.
func (m inlineMedia) dimensions() (int, int) {
	if !strings.HasPrefix(m.mime, "image/") {
		return 0, 0
	}
	config, _, err := image.DecodeConfig(base64.NewDecoder(base64.StdEncoding, strings.NewReader(m.data)))
	if err != nil {
		return 0, 0
	}
	return config.Width, config.Height
}

// scanMedia finds the inline media of a JSON body and returns the body with
// each media string replaced by "[media:N]", the view a stage hook reads.
func scanMedia(body []byte) ([]byte, []inlineMedia) {
	if !bytes.Contains(body, []byte("base64")) && !bytes.Contains(body, []byte("nlineData")) && !bytes.Contains(body, []byte("nline_data")) && !bytes.Contains(body, []byte("input_audio")) {
		return body, nil
	}
	var view bytes.Buffer
	view.Grow(len(body))
	var media []inlineMedia
	walkMedia(gjson.ParseBytes(body), "", "", &view, &media)
	if len(media) == 0 {
		return body, nil
	}
	return view.Bytes(), media
}

func walkMedia(value gjson.Result, pointer, key string, view *bytes.Buffer, media *[]inlineMedia) {
	switch {
	case value.IsObject():
		mimeMember := ""
		if value.Get("type").Str == "base64" && value.Get("media_type").Type == gjson.String {
			mimeMember = "media_type"
		} else if key == "inlineData" || key == "inline_data" {
			for _, name := range []string{"mimeType", "mime_type"} {
				if value.Get(name).Type == gjson.String {
					mimeMember = name
				}
			}
		} else if key == "input_audio" && value.Get("format").Type == gjson.String {
			mimeMember = "format"
		}
		view.WriteByte('{')
		first := true
		own := len(*media)
		filename := ""
		value.ForEach(func(name, member gjson.Result) bool {
			if !first {
				view.WriteByte(',')
			}
			first = false
			view.WriteString(name.Raw)
			view.WriteByte(':')
			memberPointer := pointer + "/" + escapePointer(name.String())
			if mimeMember != "" && name.String() == "data" && member.Type == gjson.String {
				item := inlineMedia{path: memberPointer, mimePath: pointer + "/" + mimeMember, mime: value.Get(mimeMember).Str, data: member.Str}
				if mimeMember == "format" {
					item.mimePath, item.mime, item.audio = "", "audio/"+strings.ToLower(item.mime), true
				}
				writePlaceholder(view, media, item)
				return true
			}
			if name.String() == "filename" && member.Type == gjson.String {
				filename = member.Str
			}
			walkMedia(member, memberPointer, name.String(), view, media)
			return true
		})
		view.WriteByte('}')
		// A file's name is a sibling of its data URL.
		for index := own; filename != "" && index < len(*media); index++ {
			if item := &(*media)[index]; strings.LastIndexByte(item.path, '/') == len(pointer) && strings.HasPrefix(item.path, pointer) {
				item.filename = filename
			}
		}
	case value.IsArray():
		view.WriteByte('[')
		index := 0
		value.ForEach(func(_, item gjson.Result) bool {
			if index > 0 {
				view.WriteByte(',')
			}
			walkMedia(item, fmt.Sprintf("%s/%d", pointer, index), "", view, media)
			index++
			return true
		})
		view.WriteByte(']')
	case value.Type == gjson.String:
		if header, data, found := strings.Cut(value.Str, ","); found && strings.HasPrefix(header, "data:") && strings.HasSuffix(header, ";base64") {
			mime, _, _ := strings.Cut(strings.TrimPrefix(header, "data:"), ";")
			writePlaceholder(view, media, inlineMedia{path: pointer, mime: mime, data: data})
			return
		}
		view.WriteString(value.Raw)
	default:
		view.WriteString(value.Raw)
	}
}

func writePlaceholder(view *bytes.Buffer, media *[]inlineMedia, item inlineMedia) {
	fmt.Fprintf(view, `"[media:%d]"`, len(*media))
	*media = append(*media, item)
}

func escapePointer(token string) string {
	return strings.ReplaceAll(strings.ReplaceAll(token, "~", "~0"), "/", "~1")
}

type attachments []inlineMedia

func textMime(mime string) bool {
	if strings.HasPrefix(mime, "text/") || strings.HasSuffix(mime, "+json") || strings.HasSuffix(mime, "+xml") {
		return true
	}
	switch mime {
	case "application/json", "application/xml", "application/yaml", "application/x-yaml", "application/toml",
		"application/x-toml", "application/javascript", "application/x-javascript", "application/ecmascript",
		"application/x-sh", "application/x-shellscript", "application/sql", "application/x-sql", "application/csv",
		"application/x-ndjson", "application/jsonl", "application/graphql", "application/x-tex", "application/x-latex",
		"application/x-python", "application/x-httpd-php":
		return true
	}
	return false
}
func mediaRef(index int) string {
	return "[media:" + strconv.Itoa(index) + "]"
}

// parseMediaRef returns N of "[media:N]".
func parseMediaRef(ref string) (int, bool) {
	digits, found := strings.CutPrefix(ref, "[media:")
	if !found {
		return 0, false
	}
	if digits, found = strings.CutSuffix(digits, "]"); !found || digits == "" || len(digits) > 6 {
		return 0, false
	}
	index, err := strconv.Atoi(digits)
	return index, err == nil && index >= 0 && strconv.Itoa(index) == digits
}

func cutUTF16(text string, limit int) string {
	units := 0
	for index, char := range text {
		width := 1
		if char > 0xFFFF {
			width = 2
		}
		if units+width > limit {
			return text[:index]
		}
		units += width
	}
	return text
}

func (items attachments) Attachments() []pluginkit.Attachment {
	result := make([]pluginkit.Attachment, 0, len(items))
	for index, item := range items {
		kind, _, _ := strings.Cut(item.mime, "/")
		switch kind {
		case "image", "audio", "video":
		default:
			kind = "other"
		}
		if textMime(item.mime) {
			kind = "document"
		}
		result = append(result, pluginkit.Attachment{Ref: mediaRef(index), Kind: kind, Mime: item.mime, Size: item.size(), Filename: item.filename, Path: item.path, Rewritable: textMime(item.mime)})
	}
	return result
}

func (items attachments) Media(ref string) (pluginkit.MediaInfo, bool) {
	index, ok := parseMediaRef(ref)
	if !ok || index >= len(items) {
		return pluginkit.MediaInfo{}, false
	}
	item := items.Attachments()[index]
	width, height := items[index].dimensions()
	return pluginkit.MediaInfo{Kind: item.Kind, Mime: item.Mime, Size: item.Size, Filename: item.Filename, Width: width, Height: height, Rewritable: item.Rewritable}, true
}

func (items attachments) MediaText(ctx context.Context, ref string, maxChars int) (pluginkit.MediaText, bool) {
	index, ok := parseMediaRef(ref)
	if !ok || index >= len(items) {
		return pluginkit.MediaText{}, false
	}
	item := items[index]
	if !textMime(item.mime) || item.size() > 1<<20 || ctx.Err() != nil {
		return pluginkit.MediaText{Unchecked: "unsupported"}, true
	}
	raw, err := base64.StdEncoding.DecodeString(item.data)
	if err != nil || !utf8.Valid(raw) {
		return pluginkit.MediaText{Unchecked: "invalid"}, true
	}
	text := cutUTF16(string(raw), maxChars)
	return pluginkit.MediaText{Text: text, Truncated: len(text) < len(raw)}, true
}

func (items attachments) FetchBody(string) (io.Reader, int64, error) {
	return nil, 0, errUnsafeEffect
}

func transformRequest(raw []byte) (pluginkit.TransformRequest, attachments) {
	view, items := scanMedia(raw)
	req := pluginkit.TransformRequest{Body: view, Headers: map[string]string{}, Summary: Summary(view)}
	for index, item := range items {
		width, height := item.dimensions()
		req.Media = append(req.Media, pluginkit.TransformMedia{Index: index, Path: item.path, MimeType: item.mime, Bytes: item.size(), Width: width, Height: height})
	}
	return req, items
}

// TransformRequest builds the same media-safe input for an editor preview
// and the live transform pipeline.
func TransformRequest(raw []byte) (pluginkit.TransformRequest, pluginkit.MediaSource) {
	return transformRequest(raw)
}
