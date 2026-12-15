package request

import (
	"bytes"
	"mime"
	"regexp"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/html"
	"golang.org/x/text/encoding/htmlindex"
	"golang.org/x/text/transform"
)

// localSniffCharsetBytes is how much of the body is searched for a meta charset.
// The HTML prescan names 1024 bytes, but a portal writes its declaration after a
// stack of stylesheet links, an inline tracker and the comment its CMS stamps on
// the head, so the declaration of a real page sits well past that: a kilobyte
// window found no declaration at all on a page whose head runs to several. The
// window is a slice of the body, so a short page is searched where it already
// lies.
const localSniffCharsetBytes = 64 << 10

// localHeaderCharset reads the charset of a malformed Content-Type value, which
// mime.ParseMediaType refuses but a reader can still act on.
var localHeaderCharset = regexp.MustCompile(`(?i)charset\s*=\s*["']?\s*([a-zA-Z0-9_.:-]+)`)

// localMetaElementName is the element a charset declaration sits on.
var localMetaElementName = []byte("meta")

// decodeLocalHTML returns the page as UTF-8. A GBK or Big5 page parsed as UTF-8
// reads as mojibake, and the website itself is the only statement of its
// encoding there is.
//
// The declared charset is tried in the order the HTTP header then the page's own
// meta tag names it: people.com.cn answers with charset=gbk while its markup says
// utf-8, and the header is the one the bytes actually follow. A declaration is
// still only a claim, so the reading that applies is the first one that works, and
// a body nothing can read is returned as it arrived.
func decodeLocalHTML(body []byte, contentTypeHeader string) []byte {
	// A byte order mark is the document's own machine-written statement of its
	// encoding, and a markup parser would read it as a stray character ahead of the
	// first tag. It settles UTF-16 the only way UTF-16 can be read: the zeros are
	// interleaved either way, so nothing else in the body tells the orders apart.
	mark, name := localByteOrderMark(body)
	if mark > 0 {
		if name == "" {
			// A UTF-8 mark says the body is already what the parser wants, and the
			// mark itself is not the page's text.
			return body[mark:]
		}
		if decoded, ok := localTranscode(body[mark:], name); ok {
			return decoded
		}
	}
	if decoded, ok := localDecodeDeclared(body, localCharsetFromHeader(contentTypeHeader)); ok {
		return decoded
	}
	// The header's declaration could not be applied, so the page's meta tag is the
	// next statement of the encoding. The head is read only now: tokenizing it walks
	// up to 64 KiB, and a page the header already decoded needs no second opinion.
	if decoded, ok := localDecodeDeclared(body, localMetaCharset(body)); ok {
		return decoded
	}
	return body
}

// localMetaCharset reads the meta declaration of a page. It is a variable because
// the scan is skipped entirely when the header already settled the encoding, and
// only a test can see that a scan did not happen.
var localMetaCharset = localCharsetFromMeta

// localDecodeDeclared reads the body with one declared charset. Reporting false
// leaves the body to the next declaration, or to the caller as it arrived: the
// name may be missing, one the index does not hold, or a decoding these bytes do
// not answer.
//
// A declaration is a claim about the bytes, and a site that moved from GBK to
// UTF-8 keeps the old label in its configuration. That claim fails visibly: text
// already in UTF-8 is rarely a sequence of the declared encoding's own units, so
// the decoder answers what it cannot read with the replacement character, and a
// body this decoder cannot read — one that is valid UTF-8 as it stands — keeps the
// bytes it arrived with. A body the decoder does read is read with the
// declaration, which is what keeps a correctly labelled page whole: the bytes of a
// 7-bit encoding such as ISO-2022-JP are all below 0x80 and so are valid UTF-8 by
// construction, and a short GBK label such as 系统通知 (cf b5 cd b3 cd a8 d6 aa)
// likewise lines up as UTF-8, so a rule keyed on validity alone would answer such
// a page with raw escape sequences and ϵͳ֪ͨ.
//
// A declared UTF-16 is exempt from the fallback: its bytes are a stream of units
// whatever they hold, and a body the byte limit cut between two of them decodes
// to the page's text followed by a replacement character, which the caller's trim
// drops.
func localDecodeDeclared(body []byte, name string) ([]byte, bool) {
	// A body declared UTF-8 is already what the parser wants when it reads as
	// UTF-8. One that does not is left to the next declaration rather than
	// answered with bytes the caller cannot read.
	if localCharsetIsUTF8(name) {
		return body, utf8.Valid(body)
	}
	decoded, ok := localTranscode(body, name)
	if !ok {
		return nil, false
	}
	if bytes.Contains(decoded, localReplacementRune) && utf8.Valid(body) && !localCharsetIsUTF16(name) {
		return body, true
	}
	return decoded, true
}

// localCharsetIsUTF8 reports whether the declared charset names UTF-8.
func localCharsetIsUTF8(name string) bool {
	return localCharsetCanonical(name) == "utf-8"
}

// localCharsetIsUTF16 reports whether the declared charset names UTF-16.
func localCharsetIsUTF16(name string) bool {
	return strings.HasPrefix(localCharsetCanonical(name), "utf-16")
}

// localCharsetCanonical names the encoding a charset label stands for, or an
// empty string for one the index does not hold.
func localCharsetCanonical(name string) string {
	encoding, err := htmlindex.Get(strings.TrimSpace(name))
	if err != nil {
		return ""
	}
	canonical, err := htmlindex.Name(encoding)
	if err != nil {
		return ""
	}
	return canonical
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
// <meta http-equiv="content-type" content="text/html; charset=gbk">, and the
// second one writes its two attributes in either order.
//
// The head is read with the HTML tokenizer rather than a pattern over the raw
// bytes, which is what makes the attribute order stop mattering: the old pattern
// required http-equiv to precede content, and it read the chars of a declaration
// the head had commented out. The tokenizer also skips comments, so a disabled
// <meta> is not the page's statement of anything.
func localCharsetFromMeta(body []byte) string {
	window := body
	if len(window) > localSniffCharsetBytes {
		window = window[:localSniffCharsetBytes]
	}
	tokenizer := html.NewTokenizer(bytes.NewReader(window))
	for {
		switch tokenizer.Next() {
		case html.ErrorToken:
			return ""
		case html.StartTagToken, html.SelfClosingTagToken:
			name, hasAttributes := tokenizer.TagName()
			if !hasAttributes || !bytes.EqualFold(name, localMetaElementName) {
				continue
			}
			if charset := localMetaTagCharset(tokenizer); charset != "" {
				return charset
			}
		}
	}
}

// localMetaTagCharset reads the charset one <meta> declares. The attribute form
// wins over the http-equiv form, as the HTML prescan orders them, and a meta tag
// that declares neither leaves the declaration to the next one.
func localMetaTagCharset(tokenizer *html.Tokenizer) string {
	var charset, httpEquiv, content string
	for {
		key, value, more := tokenizer.TagAttr()
		switch {
		case bytes.EqualFold(key, []byte("charset")):
			charset = string(value)
		case bytes.EqualFold(key, []byte("http-equiv")):
			httpEquiv = strings.TrimSpace(string(value))
		case bytes.EqualFold(key, []byte("content")):
			content = string(value)
		}
		if !more {
			break
		}
	}
	if charset = strings.TrimSpace(charset); charset != "" {
		return charset
	}
	if !strings.EqualFold(httpEquiv, "content-type") {
		return ""
	}
	if match := localHeaderCharset.FindStringSubmatch(content); match != nil {
		return match[1]
	}
	return ""
}

// decodeLocalText returns a plain-text body as UTF-8. A text/plain or
// text/markdown page has no markup for a meta tag to sit in, so only the
// Content-Type header and a byte order mark can name its encoding. A body naming
// neither is read as UTF-8, which is what the caller's context expects.
func decodeLocalText(body []byte, contentTypeHeader string) []byte {
	mark, name := localByteOrderMark(body)
	if mark > 0 {
		// A UTF-16 mark names the byte order the following bytes use. The mark
		// itself is not text, so it is left out of the transcode.
		body = body[mark:]
		if name == "" {
			// A UTF-8 mark says the body is already what the caller wants.
			return body
		}
		if decoded, ok := localTranscode(body, name); ok {
			return decoded
		}
		return body
	}
	headerCharset := localCharsetFromHeader(contentTypeHeader)
	// A text body has no meta tag, so the header is the only declaration there is
	// to weigh, and a declaration this body cannot be read with is answered by the
	// bytes as they arrived.
	if decoded, ok := localDecodeDeclared(body, headerCharset); ok {
		return decoded
	}
	return body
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
// already what the parser wants. Reporting false rather than the bytes lets the
// caller try the next declaration the response carries.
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
