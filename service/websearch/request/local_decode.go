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
	// A byte order mark is the document's own machine-written statement of its
	// encoding, and a markup parser would read it as a stray character ahead of the
	// first tag. It settles UTF-16 the only way UTF-16 can be read: the zeros are
	// interleaved either way, so nothing else in the body tells the orders apart.
	if mark, name := localByteOrderMark(body); mark > 0 && name != "" {
		decoded, ok := localTranscode(body[mark:], name)
		if ok {
			return decoded
		}
	}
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

// decodeLocalText returns a plain-text body as UTF-8. A text/plain or
// text/markdown page has no markup for a meta tag to sit in, so only the
// Content-Type header and a byte order mark can name its encoding. A body
// naming neither is read as UTF-8, which is what the caller's context expects.
func decodeLocalText(body []byte, contentTypeHeader string) []byte {
	mark, name := localByteOrderMark(body)
	if mark > 0 {
		// A UTF-16 mark names the byte order the following bytes use. The mark
		// itself is not text, so it is left out of the transcode.
		body = body[mark:]
	} else {
		name = localCharsetFromHeader(contentTypeHeader)
	}
	decoded, ok := localTranscode(body, name)
	if !ok {
		return body
	}
	return decoded
}

// localByteOrderMark reports how many bytes a leading byte order mark takes and
// which encoding it names. UTF-16 is only ever recognized by its mark: two
// interleaved zeros read as text in either byte order, so nothing else in the
// body can tell the two apart.
func localByteOrderMark(body []byte) (int, string) {
	switch {
	case len(body) >= 3 && body[0] == 0xEF && body[1] == 0xBB && body[2] == 0xBF:
		return 3, ""
	case len(body) >= 2 && body[0] == 0xFF && body[1] == 0xFE:
		return 2, "utf-16le"
	case len(body) >= 2 && body[0] == 0xFE && body[1] == 0xFF:
		return 2, "utf-16be"
	}
	return 0, ""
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
