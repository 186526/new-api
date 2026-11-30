package request

import (
	"mime"
	"regexp"
	"strings"

	"golang.org/x/text/encoding/htmlindex"
	"golang.org/x/text/transform"
)

// localSniffCharsetBytes is how much of the body is read for a meta charset. The
// HTML standard puts the declaration in the first 1024 bytes.
const localSniffCharsetBytes = 1024

var (
	localMetaCharset     = regexp.MustCompile(`(?is)<meta[^>]+charset\s*=\s*["']?\s*([a-zA-Z0-9_.:-]+)`)
	localMetaContentType = regexp.MustCompile(`(?is)<meta[^>]+http-equiv\s*=\s*["']?content-type["']?[^>]*content\s*=\s*["'][^"']*charset\s*=\s*([a-zA-Z0-9_.:-]+)`)
	localHeaderCharset   = regexp.MustCompile(`(?i)charset\s*=\s*["']?\s*([a-zA-Z0-9_.:-]+)`)
)

// decodeLocalHTML returns the page as UTF-8. A GBK or Big5 page parsed as UTF-8
// reads as mojibake, and the website itself is the only statement of its
// encoding there is.
//
// The HTTP header wins over the page's own meta tag: people.com.cn answers with
// charset=gbk while its markup says utf-8, and the header is the one the bytes
// actually follow.
func decodeLocalHTML(body []byte, contentTypeHeader string) []byte {
	name := localCharsetFromHeader(contentTypeHeader)
	if name == "" {
		name = localCharsetFromMeta(body)
	}
	decoded, ok := localTranscode(body, name)
	if !ok {
		return body
	}
	return decoded
}

// localCharsetFromHeader reads the charset parameter of a Content-Type value.
func localCharsetFromHeader(contentTypeHeader string) string {
	if contentTypeHeader == "" {
		return ""
	}
	if _, params, err := mime.ParseMediaType(contentTypeHeader); err == nil {
		return strings.TrimSpace(params["charset"])
	}
	// A malformed header still names its charset well enough to act on.
	if match := localHeaderCharset.FindStringSubmatch(contentTypeHeader); match != nil {
		return match[1]
	}
	return ""
}

// localCharsetFromMeta reads the charset a page declares in its head. Both forms
// exist in the wild: <meta charset=gbk> and the older
// <meta http-equiv="content-type" content="text/html; charset=gbk">.
func localCharsetFromMeta(body []byte) string {
	head := body
	if len(head) > localSniffCharsetBytes {
		head = head[:localSniffCharsetBytes]
	}
	if match := localMetaContentType.FindSubmatch(head); match != nil {
		return string(match[1])
	}
	if match := localMetaCharset.FindSubmatch(head); match != nil {
		return string(match[1])
	}
	return ""
}

// localTranscode converts the body to UTF-8 with the named encoding. An empty
// name, an unknown one, and UTF-8 itself are all left alone: the bytes are
// already what the parser wants.
func localTranscode(body []byte, name string) ([]byte, bool) {
	name = strings.ToLower(strings.TrimSpace(name))
	if name == "" || name == "utf-8" || name == "utf8" || name == "unicode-1-1-utf-8" {
		return body, false
	}
	encoding, err := htmlindex.Get(name)
	if err != nil {
		return body, false
	}
	decoded, _, err := transform.Bytes(encoding.NewDecoder(), body)
	if err != nil {
		return body, false
	}
	return decoded, true
}
