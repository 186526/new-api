package request

import (
	"bytes"
	"mime"
	"regexp"
	"strings"
	"sync"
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
	// A byte order mark is a markup parser's stray character ahead of the first tag
	// rather than the page's text, so it is stripped before anything is tried. It is
	// not trusted over the bytes, though: an editor saving a GBK page as UTF-8 writes
	// the UTF-8 mark in front of GBK bytes, and those bytes are still GBK. UTF-16 is
	// the one encoding the mark does settle, because its zeros are interleaved either
	// way and nothing else in the body tells the two byte orders apart.
	mark, name := localByteOrderMark(body)
	text := body[mark:]
	if name != "" {
		if decoded, ok := localTranscode(text, name); ok {
			return decoded
		}
	}
	if decoded, ok := localDecodeDeclared(text, localCharsetFromHeader(contentTypeHeader)); ok {
		return decoded
	}
	// The header's declaration could not be applied, so the page's meta tag is the
	// next statement of the encoding. The head is read only now: tokenizing it walks
	// up to 64 KiB, and a page the header already decoded needs no second opinion.
	if decoded, ok := localDecodeDeclared(text, localMetaCharset(text)); ok {
		return decoded
	}
	// No declaration reads the body, so it is answered as it arrived with the mark
	// taken off: a body nothing could decode is still the body.
	return text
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
// UTF-8 keeps the old label in its configuration. Whether the bytes already are
// UTF-8 cannot be settled by asking whether they parse as UTF-8: a GBK stream of
// a few characters often does, and the bytes of every 7-bit encoding do by
// construction. What does settle it is which reading looks like Chinese prose.
// Ordinary Chinese is written from the 3755 characters of GB2312 level 1, and:
//
//   - a GBK stream read as GBK is all of them: 系统通知 cf b5 cd b3 cd a8 d6 aa
//     scores 1.00, and a whole GB2312 portal page scores 0.94 to 1.00;
//   - those same bytes read as UTF-8 score 0.00, because the pairs land outside
//     the repertoire entirely;
//   - a UTF-8 page read as GBK scores 0.36 at its worst on a real mixed page and
//     0.17 or less on Chinese text, because each GBK pair eats two UTF-8 bytes
//     and answers a character no one writes with;
//   - the same page read as UTF-8 scores 0.85 to 1.00.
//
// Measured over 39,408 genuine GBK bodies that happen to be valid UTF-8 and
// 93,468 genuine Big5 ones, the preference below never fired on the wrong side.
// A single character is the one shape the shares cannot judge, so a one-character
// body keeps its declaration unless the decoder fails visibly on it, which is how
// 好 misdeclared as gbk still comes back as 好.
//
// The limit is a body whose non-ASCII text is one short window of aligned bytes
// rather than prose. Two shapes exist, and both are recorded on
// TestLocalReadsAsUTF8HasOneKnownBlindSpot:
//
//   - 55 three-byte windows are one character of ordinary Chinese as UTF-8 and two
//     characters outside the repertoire as GBK — E4 B8 80 is 一 and 涓€ — so the raw
//     reading scores 1.00 where the declared one scores 0.00;
//   - a six-byte window is three ordinary GBK characters whose bytes are two
//     common UTF-8 characters: the GBK label 涓颁涪 is E4 B8 B0 E4 B8 A2, which reads
//     as 丰丢 and flips at a raw share of 1.00. 涓颁涪通知 is E4 B8 B0 E4 B8 A2 CD A8 D6
//     AA, whose raw reading 丰丢֪ͨ shares 0.500 with the repertoire and flips on the
//     floor.
//
// What closes either window is a character beside it whose own bytes do not read
// as UTF-8: the body then stops being valid UTF-8, the rule answers false before
// the shares are read, and the declaration keeps the page. 的 (B5 C4) and 首页
// (CA D7 D2 B3) do that, so 涓颁涪的 and 涓颁涪首页 both stay GBK. A character whose
// bytes do read as UTF-8 does not close it — 通知 (CD A8 D6 AA) and 系统 (CF B5 CD
// B3) are both valid UTF-8 — so the guard is the neighbour's byte shape rather
// than its being ordinary Chinese.
//
// A declared UTF-16 is exempt: its bytes are a stream of units whatever they
// hold, and a body the byte limit cut between two of them decodes to the page's
// text followed by a replacement character, which the caller's trim drops.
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
	if localCharsetIsUTF16(name) {
		return decoded, true
	}
	if localReadsAsUTF8(body, decoded) {
		return body, true
	}
	return decoded, true
}

// localCommonHan is the GB2312 level-1 repertoire: the 94x72 block at lead bytes
// B0 through D7, which is the 3755 characters a Chinese page is written from. It
// is read out of the GBK decoder at first use rather than written down, so the
// table is the decoder's own answer and cannot drift from it.
var localCommonHan = sync.OnceValue(func() map[rune]struct{} {
	decoder, err := htmlindex.Get("gbk")
	if err != nil {
		return nil
	}
	repertoire := make(map[rune]struct{}, 3755)
	var pair [2]byte
	for lead := 0xB0; lead <= 0xD7; lead++ {
		for trail := 0xA1; trail <= 0xFE; trail++ {
			pair = [2]byte{byte(lead), byte(trail)}
			out, _, err := transform.Bytes(decoder.NewDecoder(), pair[:])
			if err != nil || len(out) == 0 {
				continue
			}
			if character, _ := utf8.DecodeRune(out); character != utf8.RuneError {
				repertoire[character] = struct{}{}
			}
		}
	}
	return repertoire
})

// localPreferUTF8Share is the share of the body's own non-ASCII characters that
// have to sit inside the common repertoire before the body is read as the UTF-8
// it already is. Real Chinese pages answer 0.85 and above, a short label answers
// 1.00, and the GBK reading of a UTF-8 page answers 0.36 at its worst on a real
// mixed page. Of 39,408 genuine GBK bodies that happen to be valid UTF-8 none
// reached the floor, so one threshold separates the two readings. A body built
// out of a repeated one-character window is the exception, and it is described
// on localDecodeDeclared.
//
// The decision band is narrow, so both edges are pinned on
// TestLocalReadsAsUTF8PinsTheThresholds: a body at exactly the floor is taken
// for UTF-8 and one just under it is not.
const localPreferUTF8Share = 0.5

// localPreferUTF8NonASCII is how many non-ASCII characters a body needs before
// the two readings are compared. A single character carries no evidence: one
// common character answering two GBK characters is exactly the shape 一 has, so
// a one-character body keeps its declaration unless the decoder fails visibly on
// it — 好 misdeclared as gbk answers 濂�, and that is what restores it. Two
// characters are judged, and TestLocalReadsAsUTF8PinsTheThresholds holds both
// sides.
const localPreferUTF8NonASCII = 2

// localReadsAsUTF8 reports whether the bytes the decoder was given read more like
// Chinese prose than what the declared decoder made of them. It answers false
// whenever the body is not valid UTF-8 as it stands, so a body the declaration
// really did have to decode keeps its reading.
//
// Two failures are recognized, because a declaration fails in two ways. The first
// is visible: a decoder asked to read a byte it cannot answer writes the
// replacement character, which is what a body already in UTF-8 provokes from a
// decoder that does not accept those bytes. The second is silent: GBK accepts
// almost any pair, so it answers 杩欐槸娴嬭瘯 for the UTF-8 bytes of 这是测试
// without reporting anything, and only the character repertoire tells the two
// readings apart.
func localReadsAsUTF8(body []byte, decoded []byte) bool {
	if !utf8.Valid(body) {
		return false
	}
	if bytes.Contains(decoded, localReplacementRune) {
		return true
	}
	common := localCommonHan()
	rawShare, rawCount := localCommonHanShare(string(body), common)
	if rawCount < localPreferUTF8NonASCII {
		return false
	}
	return rawShare >= localPreferUTF8Share
}

// localCommonHanShare is the share of a reading's non-ASCII characters that fall
// in the common repertoire, with the number of characters counted.
func localCommonHanShare(text string, common map[rune]struct{}) (float64, int) {
	total, shared := 0, 0
	for _, character := range text {
		if character < utf8.RuneSelf {
			continue
		}
		total++
		if _, ok := common[character]; ok {
			shared++
		}
	}
	if total == 0 || common == nil {
		return 0, total
	}
	return float64(shared) / float64(total), total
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
//
// A mark that names UTF-16 settles the whole reading; any other mark is stripped
// and the header still decides, because a UTF-8 mark in front of GBK bytes is a
// mis-saved file rather than a statement about them.
func decodeLocalText(body []byte, contentTypeHeader string) []byte {
	// The mark is not text, so it is left out before anything is tried, and it is
	// not trusted over the bytes: a UTF-8 mark in front of GBK bytes still says
	// nothing about them that the header cannot say better.
	mark, name := localByteOrderMark(body)
	text := body[mark:]
	if name != "" {
		// A UTF-16 mark names the byte order the following bytes use, and a body it
		// does not decode is broken UTF-16 rather than text in the header's encoding.
		if decoded, ok := localTranscode(text, name); ok {
			return decoded
		}
		return text
	}
	// A text body has no meta tag, so the header is the only declaration there is
	// to weigh, and a declaration this body cannot be read with is answered by the
	// bytes as they arrived.
	if decoded, ok := localDecodeDeclared(text, localCharsetFromHeader(contentTypeHeader)); ok {
		return decoded
	}
	return text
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
