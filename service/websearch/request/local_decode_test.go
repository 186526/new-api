package request

import (
	"bytes"
	"strings"
	"testing"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/text/encoding/htmlindex"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/transform"
)

// localUTF16Bytes writes the text as UTF-16 in the named byte order, which is what
// a plain-text or markdown document served from a Windows tool holds.
func localUTF16Bytes(text string, bigEndian bool) []byte {
	units := utf16.Encode([]rune(text))
	body := make([]byte, 0, 2*len(units)+2)
	if bigEndian {
		body = append(body, 0xFE, 0xFF)
	} else {
		body = append(body, 0xFF, 0xFE)
	}
	for _, unit := range units {
		if bigEndian {
			body = append(body, byte(unit>>8), byte(unit))
			continue
		}
		body = append(body, byte(unit), byte(unit>>8))
	}
	return body
}

// A text body carries no meta tag for a charset to sit in, so only the header and
// a byte order mark can name its encoding. A UTF-16 document read as UTF-8 is
// unreadable: every other byte is a zero.
func TestLocalTextDecodesAByteOrderMark(t *testing.T) {
	const text = "这是一份用 UTF-16 保存的说明。\n"
	for name, bigEndian := range map[string]bool{"little_endian": false, "big_endian": true} {
		t.Run(name, func(t *testing.T) {
			decoded := string(decodeLocalText(localUTF16Bytes(text, bigEndian), "text/plain"))
			if decoded != text {
				t.Errorf("decoded = %q, want %q", decoded, text)
			}
		})
	}
}

// A UTF-8 byte order mark is not text either, and a document that opens with one
// would otherwise start its answer with a stray character.
func TestLocalTextStripsAUTF8ByteOrderMark(t *testing.T) {
	body := append([]byte{0xEF, 0xBB, 0xBF}, []byte("A markdown document.\n")...)
	if decoded := string(decodeLocalText(body, "text/markdown")); decoded != "A markdown document.\n" {
		t.Errorf("decoded = %q, want the mark removed", decoded)
	}
}

// The header's charset is the only declaration a text body has, and it wins.
func TestLocalTextDecodesTheHeaderCharset(t *testing.T) {
	body := encodeGBK(t, "纯文本正文。\n")
	decoded := string(decodeLocalText(body, `text/plain; charset="gbk"`))
	if decoded != "纯文本正文。\n" {
		t.Errorf("decoded = %q, want the GBK body in UTF-8", decoded)
	}
}

// A text body that names no encoding is UTF-8, which is what the caller expects
// and what most of the web serves.
func TestLocalTextLeavesAnUndeclaredBodyAlone(t *testing.T) {
	body := []byte("没有声明编码的正文。\n")
	if decoded := string(decodeLocalText(body, "text/plain")); decoded != string(body) {
		t.Errorf("decoded = %q, want the body unchanged", decoded)
	}
}

// A page in UTF-16 has the same problem as a text body does, and the mark settles
// it before the header is read: a header naming gb18030 beside a UTF-16 mark would
// otherwise decode the body into mojibake.
func TestLocalHTMLDecodesAByteOrderMark(t *testing.T) {
	const page = "<html><body><p>正文。</p></body></html>"
	if decoded := string(decodeLocalHTML(localUTF16Bytes(page, false), "text/html; charset=gb18030")); decoded != page {
		t.Errorf("decoded = %q, want %q", decoded, page)
	}
}

// A portal writes its charset declaration after a stack of stylesheet links, an
// inline tracker and the comment its CMS stamps on the head, so the declaration
// of a real page sits well past the first kilobyte. Reading only that much found
// no declaration at all and decoded a GB2312 page as UTF-8.
func TestLocalHTMLFindsACharsetPastTheFirstKilobyte(t *testing.T) {
	const long = "这是页面的正文。"
	longHead := `<html><head><title>大江网</title>` +
		strings.Repeat(`<link rel="stylesheet" href="/static/app.css">`, 60) +
		`<meta http-equiv="content-type" content="text/html; charset=gb2312"></head>` +
		`<body><article><p>` + strings.Repeat(long, 40) + `</p></article></body></html>`
	body := encodeGBK(t, longHead)
	// The declaration is past the prescan's 1024 bytes and inside the 64 KiB
	// window. Both bounds are written as literal byte counts so that changing
	// localSniffCharsetBytes moves this test rather than moving the check with it.
	if index := bytes.Index(body, []byte("charset=gb2312")); index <= 1024 || index >= 64<<10 {
		t.Fatalf("the fixture's declaration is at byte %d, not past the first kilobyte and inside the sniff window", index)
	}

	decoded := string(decodeLocalHTML(body, "text/html"))
	if !strings.Contains(decoded, long) {
		t.Errorf("a GB2312 page whose meta tag sits past the first kilobyte was read as mojibake:\n%s", decoded[:200])
	}
}

// The sniff window has an upper bound, and a declaration past it is not the
// page's statement of its encoding. The two fixtures below write the same
// declaration just inside and just outside 64 KiB as literal byte counts rather
// than reading the constant, so the bound is pinned from both sides: shrinking
// the window below 64 KiB stops the inside page decoding, and growing it past
// 64 KiB makes the outside page decode, which its fixture forbids.
func TestLocalHTMLSniffWindowEndsAtSixtyFourKilobytes(t *testing.T) {
	const (
		text          = "这是页面的正文。"
		meta          = `<meta charset="gbk">`
		windowBytes   = 64 << 10
		insideOffset  = 65512 // the tag ends at 65532, four bytes before the window does
		outsideOffset = 65540 // the tag starts four bytes after the window ends
	)
	page := func(declarationOffset int) []byte {
		prefix := `<html><head>`
		padding := declarationOffset - len(prefix) - len(`<!--`) - len(`-->`)
		head := prefix + `<!--` + strings.Repeat("x", padding) + `-->` + meta + `</head>`
		return encodeGBK(t, head+`<body><p>`+strings.Repeat(text, 20)+`</p></body></html>`)
	}
	rawText := encodeGBK(t, text)

	inside := page(insideOffset)
	if index := bytes.Index(inside, []byte(meta)); index != insideOffset || index+len(meta) > windowBytes {
		t.Fatalf("the inside fixture's declaration is at byte %d, not at %d entirely inside the window", index, insideOffset)
	}
	decoded := string(decodeLocalHTML(inside, "text/html"))
	if !strings.Contains(decoded, text) || bytes.Contains([]byte(decoded), rawText) {
		t.Errorf("a declaration at byte %d, inside the window, was not applied: %q", insideOffset, decoded[:200])
	}

	outside := page(outsideOffset)
	if index := bytes.Index(outside, []byte(meta)); index != outsideOffset || index < windowBytes {
		t.Fatalf("the outside fixture's declaration is at byte %d, not at %d past the window", index, outsideOffset)
	}
	decoded = string(decodeLocalHTML(outside, "text/html"))
	if strings.Contains(decoded, text) || !bytes.Contains([]byte(decoded), rawText) {
		t.Errorf("a declaration at byte %d, past the window, was applied: %q", outsideOffset, decoded[:200])
	}
}

// A UTF-8 byte order mark in front of GBK bytes is a mis-saved file, not a
// statement about them: an editor that saves as "UTF-8 with BOM" writes the mark
// in front of whatever the bytes already were. Returning the body after the mark
// because of it answered the raw GBK bytes, which is what master decoded.
func TestLocalHTMLIgnoresAUTF8ByteOrderMarkInFrontOfGBKBytes(t *testing.T) {
	const text = "这是页面的正文。"
	page := `<html><body><p>` + text + `</p></body></html>`
	marked := func(body []byte) []byte {
		return append([]byte{0xEF, 0xBB, 0xBF}, body...)
	}

	// The header names the encoding, and it is the one the bytes follow.
	if decoded := string(decodeLocalHTML(marked(encodeGBK(t, page)), "text/html; charset=gbk")); decoded != page {
		t.Errorf("a marked GBK page declared gbk decoded to %q", decoded)
	}

	// The page's own meta tag is the only declaration, so the mark is not trusted
	// over it either.
	byMeta := `<html><head><meta charset="gbk"></head><body><p>` + text + `</p></body></html>`
	body := marked(encodeGBK(t, byMeta))
	if decoded := string(decodeLocalHTML(body, "text/html")); decoded != byMeta {
		t.Errorf("a marked GBK page whose meta tag says gbk decoded to %q", decoded)
	}

	// A mark in front of UTF-8 still says nothing the bytes do not, and it is not
	// the page's text.
	if decoded := string(decodeLocalHTML(marked([]byte(page)), "text/html")); decoded != page {
		t.Errorf("a marked UTF-8 page decoded to %q", decoded)
	}
	if decoded := string(decodeLocalHTML(marked([]byte(page)), "text/html; charset=gbk")); decoded != page {
		t.Errorf("a marked UTF-8 page declared gbk decoded to %q", decoded)
	}
}

// The text path reads the header the same way: a mark does not overrule the
// declaration, and it is never part of the answer.
func TestLocalTextIgnoresAUTF8ByteOrderMarkInFrontOfGBKBytes(t *testing.T) {
	const text = "纯文本正文。\n"
	body := append([]byte{0xEF, 0xBB, 0xBF}, encodeGBK(t, text)...)
	if decoded := string(decodeLocalText(body, "text/plain; charset=gbk")); decoded != text {
		t.Errorf("a marked GBK text body declared gbk decoded to %q", decoded)
	}
	// A UTF-8 mark in front of a UTF-8 body is stripped, and a declaration that does
	// not read the body does not turn the answer into its bytes.
	utf8Body := append([]byte{0xEF, 0xBB, 0xBF}, []byte(text)...)
	if decoded := string(decodeLocalText(utf8Body, "text/plain")); decoded != text {
		t.Errorf("a marked UTF-8 text body decoded to %q", decoded)
	}
	if decoded := string(decodeLocalText(utf8Body, "text/plain; charset=gbk")); decoded != text {
		t.Errorf("a marked UTF-8 text body declared gbk decoded to %q", decoded)
	}
}

// A short page is searched where it already lies, and its own declaration is
// still the one that decodes it.
func TestLocalHTMLFindsACharsetInAShortPage(t *testing.T) {
	page := `<html><head><meta charset="gbk"></head><body><p>` +
		strings.Repeat("这是页面的正文。", 10) + `</p></body></html>`
	if decoded := string(decodeLocalHTML(encodeGBK(t, page), "text/html")); !strings.Contains(decoded, "这是页面的正文。") {
		t.Errorf("a short page's meta charset was not applied: %q", decoded)
	}
}

// The older declaration form writes its two attributes in either order, which is
// what the HTML prescan allows. A page whose own declaration comes after the
// stylesheets is read with it whichever order the CMS wrote it in.
func TestLocalHTMLReadsAMetaContentTypeInEitherAttributeOrder(t *testing.T) {
	for name, meta := range map[string]string{
		"http_equiv_first": `<meta http-equiv="Content-Type" content="text/html; charset=gb2312">`,
		"content_first":    `<meta content="text/html; charset=gb2312" http-equiv="Content-Type">`,
		"unquoted":         `<meta http-equiv=content-type content="text/html; charset=gb2312">`,
	} {
		t.Run(name, func(t *testing.T) {
			page := `<html><head>` + meta + `</head><body><p>` +
				strings.Repeat("这是页面的正文。", 10) + `</p></body></html>`
			decoded := string(decodeLocalHTML(encodeGBK(t, page), "text/html"))
			if !strings.Contains(decoded, "这是页面的正文。") {
				t.Errorf("the declaration %s was not read: %q", meta, decoded)
			}
		})
	}
}

// A <meta> that merely mentions a charset is not the page declaring one. A
// description or a keyword field is free text, and a pattern over the raw bytes
// read the word out of it: this page's own declaration says gbk, and the
// mention in its description says utf-8.
func TestLocalHTMLIgnoresACharsetMentionedInAnUnrelatedMetaTag(t *testing.T) {
	page := `<html><head>
<meta name="description" content="A page saved as charset=utf-8 when it was migrated">
<meta name="keywords" content="charset=utf-8">
<meta charset="gbk">
</head><body><p>` + strings.Repeat("这是页面的正文。", 10) + `</p></body></html>`

	decoded := string(decodeLocalHTML(encodeGBK(t, page), "text/html"))
	if !strings.Contains(decoded, "这是页面的正文。") {
		t.Errorf("a charset mentioned in a description was read as the page's encoding: %q", decoded)
	}
}

// A declaration the head has commented out is not the page's statement of its
// encoding. It sits inside the sniff window, and a pattern over the raw bytes read
// it ahead of the declaration the page actually made.
func TestLocalHTMLIgnoresACommentedOutCharset(t *testing.T) {
	page := `<html><head>
<!-- the previous template declared <meta charset="utf-8"> here -->
<meta charset="gbk">
</head><body><p>` + strings.Repeat("这是页面的正文。", 10) + `</p></body></html>`

	decoded := string(decodeLocalHTML(encodeGBK(t, page), "text/html"))
	if !strings.Contains(decoded, "这是页面的正文。") {
		t.Errorf("a commented-out declaration was read as the page's encoding: %q", decoded)
	}
}

// A declaration is a claim about the bytes, and a site that moved from GBK to
// UTF-8 keeps the old label in its configuration. Reading the body with the label
// turned a readable page into mojibake, so a body the declaration does not answer
// is read as the UTF-8 it already is.
//
// The two cases below are the ones that pull against each other. Both bodies are
// valid UTF-8 and both decode cleanly as GBK, so nothing in the decoder's output
// tells them apart: what separates them is which reading is written in the
// characters Chinese prose is made of.
func TestLocalHTMLKeepsABodyItsDeclarationCannotRead(t *testing.T) {
	const page = "<html><body><p>这是一份已经改用 UTF-8 的正文。</p></body></html>"
	for name, contentType := range map[string]string{
		"header": "text/html; charset=gbk",
		"none":   "text/html",
	} {
		t.Run(name, func(t *testing.T) {
			if decoded := string(decodeLocalHTML([]byte(page), contentType)); decoded != page {
				t.Errorf("a UTF-8 body declared as gbk was decoded into %q", decoded)
			}
		})
	}
	// The same page declaring itself gbk in its own meta tag is not decoded either:
	// the header names nothing, so the meta tag is the declaration that fails.
	declared := `<html><head><meta charset="gbk"></head><body><p>这是一份正文。</p></body></html>`
	if decoded := string(decodeLocalHTML([]byte(declared), "text/html")); decoded != declared {
		t.Errorf("a UTF-8 body whose meta tag says gbk was decoded into %q", decoded)
	}
}

// The label 这是测试 read with the declaration it is given answers 杩欐槸娴嬭瘯: GBK
// accepts almost any byte pair, so the decoder reports nothing and the page comes
// back as characters no one writes. The body is the UTF-8 it already was.
func TestLocalHTMLRestoresAUTF8BodyMislabelledAsGBK(t *testing.T) {
	for name, text := range map[string]string{
		"four_characters":  "这是测试",
		"notice_label":     "系统通知",
		"full_sentence":    "系统繁忙，请稍后再试",
		"single_character": "好",
	} {
		t.Run(name, func(t *testing.T) {
			if !utf8.Valid([]byte(text)) {
				t.Fatalf("the fixture is not UTF-8")
			}
			// The declared reading has to differ from the text, or the fixture pins
			// nothing. Both of the rule's signals are shown here so the reader can
			// see which one this fixture exercises: a silent mislabel reports no
			// replacement character, a visible one does.
			declared, ok := localTranscode([]byte(text), "gbk")
			if !ok {
				t.Fatalf("the declared decoder did not answer")
			}
			if string(declared) == text {
				t.Fatalf("the GBK reading is the text itself, so the fixture pins nothing")
			}

			page := `<html><head><meta charset="gbk"></head><body><p>` + text + `</p></body></html>`
			if decoded := string(decodeLocalHTML([]byte(page), "text/html; charset=gbk")); decoded != page {
				t.Errorf("a UTF-8 page declared as gbk was decoded into %q", decoded)
			}
		})
	}
}

// A short body reaching the text path has the header as its only declaration, and
// the same mislabel is corrected the same way.
func TestLocalTextRestoresAUTF8BodyMislabelledAsGBK(t *testing.T) {
	for name, text := range map[string]string{
		"json_label":    `{"code":0,"msg":"系统通知"}`,
		"json_sentence": `{"code":0,"msg":"系统繁忙，请稍后再试"}`,
	} {
		t.Run(name, func(t *testing.T) {
			if decoded := string(decodeLocalText([]byte(text), "application/json; charset=gbk")); decoded != text {
				t.Errorf("a UTF-8 body declared as gbk was decoded into %q", decoded)
			}
		})
	}
}

// The other side of the same rule: a GBK body whose bytes happen to line up as
// UTF-8 is read with its declaration. 系统通知 is cf b5 cd b3 cd a8 d6 aa, which is
// a valid UTF-8 sequence, and the UTF-8 reading of it is ϵͳ֪ͨ. A rule keyed on
// validity alone answered that, and a short GBK label is a realistic page title or
// JSON message.
func TestLocalHTMLDecodesAShortBodyWhoseBytesReadAsUTF8(t *testing.T) {
	const label = "系统通知"
	page := `<html><head><meta charset="gbk"><title>` + label +
		`</title></head><body><p>` + label + `</p></body></html>`
	body := encodeGBK(t, page)
	if !utf8.Valid(body) {
		t.Fatalf("the fixture is not the valid UTF-8 this case is about")
	}

	decoded := string(decodeLocalHTML(body, "text/html; charset=gbk"))
	if !strings.Contains(decoded, label) {
		t.Errorf("a correctly labelled short GBK page was read as UTF-8: %q", decoded)
	}
	if strings.ContainsRune(decoded, 'ϵ') {
		t.Errorf("the answer holds the UTF-8 reading of the label: %q", decoded)
	}
}

// The same short body reaches the text path through a JSON content type, where the
// header is the only declaration there is.
func TestLocalTextDecodesAShortBodyWhoseBytesReadAsUTF8(t *testing.T) {
	const label = "系统通知"
	body := encodeGBK(t, `{"code":0,"msg":"`+label+`"}`)
	if !utf8.Valid(body) {
		t.Fatalf("the fixture is not the valid UTF-8 this case is about")
	}

	decoded := string(decodeLocalText(body, "application/json; charset=gbk"))
	if !strings.Contains(decoded, label) {
		t.Errorf("a correctly labelled short GBK body was read as UTF-8: %q", decoded)
	}
}

// A whole GBK page whose bytes are all valid UTF-8 is still a GBK page. The label
// 系统通知 is cf b5 cd b3 cd a8 d6 aa, which is valid UTF-8, so a body built by
// repeating it is 3,266 bytes of valid UTF-8 that a validity test answered as
// ϵͳ֪ͨ over and over. The long-body branch of the preference had no test at all
// before this one: the earlier fixture was built from lead bytes B0-B2, and every
// pair in that block is invalid UTF-8 on its own, so its own skip always fired.
func TestLocalHTMLDecodesALongBodyWhoseBytesReadAsUTF8(t *testing.T) {
	const label = "系统通知"
	const prose = 400
	page := `<html><head><meta charset="gbk"></head><body><p>` +
		strings.Repeat(label, prose) + `</p></body></html>`
	body := encodeGBK(t, page)
	if !utf8.Valid(body) {
		t.Fatalf("the fixture is not the valid UTF-8 this case is about")
	}
	// The raw reading is what the rule has to reject: it has to be the page's own
	// text in GBK, and the UTF-8 reading of the same bytes has to be the ϵͳ֪ͨ
	// shape rather than the label.
	declared, ok := localTranscode(body, "gbk")
	if !ok || string(declared) != page {
		t.Fatalf("the fixture does not decode back to the page as gbk")
	}
	if share, count := localCommonHanShare(string(body), localCommonHan()); count != 4*prose || share != 0 {
		t.Fatalf("the fixture's UTF-8 reading shares %.3f over %d characters, want 0.000 over %d",
			share, count, 4*prose)
	}

	decoded := string(decodeLocalHTML(body, "text/html; charset=gbk"))
	if decoded != page {
		t.Errorf("a long correctly labelled GBK page was read as UTF-8: %q", decoded[:min(120, len(decoded))])
	}
}

// A correct declaration is not overruled by the bytes merely reading as UTF-8.
// This is the case the earlier fallback got wrong in the other direction: every
// byte of ISO-2022-JP is below 0x80, so the body is valid UTF-8 by construction and
// handing it to the parser as UTF-8 answers with the raw escape sequences the
// encoding uses.
func TestLocalHTMLDecodesASeventBitEncoding(t *testing.T) {
	const text = "システムメンテナンスのお知らせ"
	page := "<html><head><meta charset=\"iso-2022-jp\"><title>" + text +
		"</title></head><body><p>" + text + "</p></body></html>"
	body, err := japanese.ISO2022JP.NewEncoder().Bytes([]byte(page))
	if err != nil {
		t.Fatalf("encode iso-2022-jp: %v", err)
	}
	if !utf8.Valid(body) {
		t.Fatalf("the fixture is not the valid UTF-8 this case is about")
	}

	decoded := string(decodeLocalHTML(body, "text/html; charset=iso-2022-jp"))
	if !strings.Contains(decoded, text) {
		t.Errorf("a correctly labelled ISO-2022-JP page was read as UTF-8: %q", decoded)
	}
	if strings.Contains(decoded, "\x1b") {
		t.Errorf("the answer holds the encoding's escape sequences: %q", decoded)
	}
}

// The head is tokenized only when the header's declaration could not be applied.
// The scan walks up to 64 KiB, and a page the header already decoded paid for it
// on every fetch.
func TestLocalHTMLSkipsTheMetaScanWhenTheHeaderDecodes(t *testing.T) {
	original := localMetaCharset
	t.Cleanup(func() { localMetaCharset = original })
	scanned := 0
	localMetaCharset = func(body []byte) string {
		scanned++
		return original(body)
	}

	// The header names gbk and the body is in gbk, so the header settles it.
	body := encodeGBK(t, "<html><body><p>"+strings.Repeat("这是页面的正文。", 10)+"</p></body></html>")
	if decoded := string(decodeLocalHTML(body, "text/html; charset=gbk")); !strings.Contains(decoded, "这是页面的正文。") {
		t.Fatalf("a declared GBK body was not decoded: %q", decoded)
	}
	if scanned != 0 {
		t.Errorf("the head was tokenized %d times for a page the header decoded", scanned)
	}

	// A body already in UTF-8 needs no scan either: the header settles it and the
	// page keeps its bytes.
	const page = "<html><body><p>这是一份正文。</p></body></html>"
	if decoded := string(decodeLocalHTML([]byte(page), "text/html; charset=utf-8")); decoded != page {
		t.Fatalf("a UTF-8 page was changed: %q", decoded)
	}
	if scanned != 0 {
		t.Errorf("the head was tokenized %d times for a page the header decoded", scanned)
	}

	// A header naming a charset that does not fit the bytes leaves the decision to
	// the meta tag, and only then is the head read.
	scanned = 0
	byMeta := `<html><head><meta charset="gbk"></head><body><p>` +
		strings.Repeat("这是页面的正文。", 10) + `</p></body></html>`
	if decoded := string(decodeLocalHTML(encodeGBK(t, byMeta), "text/html; charset=bogus-charset")); !strings.Contains(decoded, "这是页面的正文。") {
		t.Fatalf("the meta tag did not decode the page: %q", decoded)
	}
	if scanned != 1 {
		t.Errorf("the head was tokenized %d times, want the one scan the failed header leaves", scanned)
	}
}

// A declared UTF-16 body of ASCII text is plain letters interleaved with NULs and
// no mark, which is valid UTF-8. The declaration is the only thing that tells
// those bytes from a UTF-8 document, so it is not overruled.
func TestLocalHTMLHonoursADeclaredUTF16WithoutAMark(t *testing.T) {
	text := "<html><body><p>plain text</p></body></html>"
	marked := localUTF16Bytes(text, false)
	body := marked[2:]
	if !utf8.Valid(body) {
		t.Fatalf("the fixture is not the valid UTF-8 the test needs")
	}
	if decoded := string(decodeLocalHTML(body, "text/html; charset=utf-16le")); decoded != text {
		t.Errorf("declared UTF-16 was read as UTF-8: %q", decoded)
	}
}

// A UTF-16 body the byte limit cut between two units decodes to its text followed
// by a replacement character, which is the decoder answering the cut rather than
// the page writing one. That is not a failed declaration, so a declared UTF-16 is
// not overruled by it: the earlier fallback read the bytes as UTF-8 and answered
// with NULs between the letters.
func TestLocalHTMLDoesNotOverruleADeclaredUTF16ThatEndsMidUnit(t *testing.T) {
	marked := localUTF16Bytes("ab", false)
	body := marked[2 : len(marked)-1]
	if !utf8.Valid(body) {
		t.Fatalf("the fixture is not the valid UTF-8 the test needs")
	}

	decoded := string(decodeLocalHTML(body, "text/html; charset=utf-16le"))
	if strings.ContainsRune(decoded, '\x00') {
		t.Errorf("a cut UTF-16 body was read as UTF-8: %q", decoded)
	}
	if trimmed := string(localTrimDecodedTail([]byte(decoded))); trimmed != "a" {
		t.Errorf("the cut UTF-16 body decoded to %q, want the one whole character", trimmed)
	}
}

// A body whose declared charset cannot be applied is retried with the other
// declaration the response carries. The header is written by a server that
// mislabels the page and the meta tag is what the page's own CMS wrote.
func TestLocalHTMLFallsBackToTheMetaCharset(t *testing.T) {
	page := `<html><head><meta charset="gbk"></head><body><p>` +
		strings.Repeat("这是页面的正文。", 10) + `</p></body></html>`
	decoded := string(decodeLocalHTML(encodeGBK(t, page), "text/html; charset=bogus-charset"))
	if !strings.Contains(decoded, "这是页面的正文。") {
		t.Errorf("an unknown header charset stopped the meta tag from decoding the page: %q", decoded)
	}
}

// A GBK body is decoded as GBK, which is the reading the declaration asks for and
// the one a reader needs.
func TestLocalHTMLDecodesADeclaredGBKBody(t *testing.T) {
	body := encodeGBK(t, "<html><body><p>这是页面的正文。</p></body></html>")
	decoded := string(decodeLocalHTML(body, "text/html; charset=gbk"))
	if !strings.Contains(decoded, "这是页面的正文。") {
		t.Errorf("a declared GBK body was not decoded: %q", decoded)
	}
}

// A GBK body carrying a declaration the decoder cannot apply is still decoded
// when the Content-Type names the encoding plainly. The fallback keeps a readable
// file readable rather than answering with its bytes.
func TestLocalTextFallsBackFromAnUnreadableDeclaration(t *testing.T) {
	// The Content-Type header already names gbk, so the declaration to fail is the
	// charset parameter's own spelling: a name the index does not hold.
	body := encodeGBK(t, "纯文本正文。\n")
	if decoded := string(decodeLocalText(body, `text/plain; charset="gbk"`)); decoded != "纯文本正文。\n" {
		t.Errorf("decoded = %q, want the GBK body in UTF-8", decoded)
	}
	// A body declared as gbk that is already UTF-8 keeps its bytes, for the reason
	// a page does.
	const text = "这是一份已经改用 UTF-8 的纯文本。\n"
	if decoded := string(decodeLocalText([]byte(text), "text/plain; charset=gbk")); decoded != text {
		t.Errorf("a UTF-8 text body declared as gbk was decoded into %q", decoded)
	}
}

// The rule that separates a UTF-8 body from a GBK one is measured over the two
// readings the body has. This pins the numbers rather than the outcomes: a body
// whose UTF-8 reading is written in the common characters and whose declared
// reading is not is taken as UTF-8, and a body whose declared reading is the one
// written in them keeps its declaration.
func TestLocalReadsAsUTF8ComparesTheTwoReadings(t *testing.T) {
	// The genuine GBK bytes of 系统通知, cf b5 cd b3 cd a8 d6 aa, are valid UTF-8 by
	// accident. Their GBK reading is the label and their UTF-8 reading is ϵͳ֪ͨ,
	// so the declaration is kept.
	gbkLabel := encodeGBK(t, "系统通知")
	if !utf8.Valid(gbkLabel) {
		t.Fatalf("the fixture is not the valid UTF-8 this case is about")
	}
	current, ok := localTranscode(gbkLabel, "gbk")
	if !ok {
		t.Fatalf("the fixture does not decode as gbk")
	}
	if localReadsAsUTF8(gbkLabel, current) {
		t.Errorf("the genuine GBK bytes cf b5 cd b3 cd a8 d6 aa were taken for UTF-8")
	}

	mislabelled, ok := localTranscode([]byte("这是测试"), "gbk")
	if !ok {
		t.Fatalf("the fixture does not decode as gbk")
	}
	if !localReadsAsUTF8([]byte("这是测试"), mislabelled) {
		t.Errorf("a UTF-8 body read as GBK was not taken back for UTF-8")
	}

	// A body that is not valid UTF-8 has no reading to prefer, whatever the share.
	if localReadsAsUTF8(encodeGBK(t, "这是页面的正文。"), []byte("这是页面的正文。")) {
		t.Errorf("a body that is not UTF-8 was taken for UTF-8")
	}

	// The shares the rule is keyed on, so a change to the repertoire or the
	// thresholds shows up here rather than as a wrong page somewhere else.
	common := localCommonHan()
	if len(common) != 3755 {
		t.Errorf("the common repertoire holds %d characters, want the 3755 of GB2312 level 1", len(common))
	}
	for name, probe := range map[string]struct {
		reading   string
		wantShare float64
	}{
		"gbk_label_as_gbk":     {"系统通知", 1},
		"gbk_label_as_utf8":    {"ϵͳ֪ͨ", 0},
		"utf8_label_as_utf8":   {"这是测试", 1},
		"utf8_label_as_gbk":    {"杩欐槸娴嬭瘯", 0},
		"utf8_sentence_as_gbk": {"绯荤粺绻佸繖锛岃绋嶅悗鍐嶈瘯", 0.067},
	} {
		share, _ := localCommonHanShare(probe.reading, common)
		if diff := share - probe.wantShare; diff > 0.01 || diff < -0.01 {
			t.Errorf("%s: %q scores %.3f, want %.3f", name, probe.reading, share, probe.wantShare)
		}
	}
}

// The decision band is narrow, so both of its edges are pinned here rather than
// left to prose. A body at exactly localPreferUTF8Share is taken back as UTF-8 and
// one just under it is not; a body of localPreferUTF8NonASCII characters is judged
// and one short of it is not. Moving either constant by any amount that changes a
// side of a boundary fails this test.
//
// The bodies are built rather than quoted: 亍 (E4 BA 8D) is valid UTF-8, sits
// outside the common repertoire, and its GBK reading 浜 is a character no page is
// written in, so a body made of it and 这是 holds the shares apart with the declared
// reading reporting no replacement character — the repertoire is the only signal
// in play.
func TestLocalReadsAsUTF8PinsTheThresholds(t *testing.T) {
	judged := func(text string) bool {
		t.Helper()
		body := []byte(text)
		if !utf8.Valid(body) {
			t.Fatalf("%q is not valid UTF-8", text)
		}
		declared, ok := localTranscode(body, "gbk")
		if !ok {
			t.Fatalf("%q does not decode as gbk", text)
		}
		if bytes.Contains(declared, localReplacementRune) {
			t.Fatalf("%q has a visible declaration failure, so it does not pin the share", text)
		}
		return localReadsAsUTF8(body, declared)
	}

	// 50 of 100 non-ASCII characters inside the repertoire: exactly the floor.
	atFloor := strings.Repeat("这是", 25) + strings.Repeat("亍", 50)
	if share, count := localCommonHanShare(atFloor, localCommonHan()); share != localPreferUTF8Share || count != 100 {
		t.Fatalf("the floor fixture scores %.4f over %d characters, want %.1f over 100", share, count, localPreferUTF8Share)
	}
	if !judged(atFloor) {
		t.Errorf("a body at exactly the share floor was not taken back as UTF-8, so the floor moved")
	}
	// 49 of 100: one character under it.
	underFloor := strings.Repeat("这是", 24) + "这" + strings.Repeat("亍", 51)
	if share, _ := localCommonHanShare(underFloor, localCommonHan()); share >= localPreferUTF8Share {
		t.Fatalf("the under-floor fixture scores %.4f, not below %.1f", share, localPreferUTF8Share)
	}
	if judged(underFloor) {
		t.Errorf("a body under the share floor was taken back as UTF-8, so the floor moved")
	}

	// One non-ASCII character is not judged: 一 is the window shape, and its GBK
	// reading 涓€ leaves the declaration in place.
	if share, count := localCommonHanShare("一", localCommonHan()); share != 1 || count != 1 {
		t.Fatalf("the one-character fixture scores %.3f over %d, want 1.000 over 1", share, count)
	}
	if judged("一") {
		t.Errorf("a one-character body was judged, so the character floor moved below %d", localPreferUTF8NonASCII)
	}
	// Two are, and with nothing else in the body to steer it.
	if share, count := localCommonHanShare("这是", localCommonHan()); share != 1 || count != 2 {
		t.Fatalf("the two-character fixture scores %.3f over %d, want 1.000 over 2", share, count)
	}
	if !judged("这是") {
		t.Errorf("a two-character body was not judged, so the character floor moved above %d", localPreferUTF8NonASCII)
	}

	// The same two sides through the decoder, so the constant's effect on the answer
	// is what is pinned rather than only on the helper.
	page := `<html><body><p>` + atFloor + `</p></body></html>`
	if decoded := string(decodeLocalHTML([]byte(page), "text/html; charset=gbk")); decoded != page {
		t.Errorf("the body at the share floor was decoded by its declaration: %q", decoded[:min(80, len(decoded))])
	}
	page = `<html><body><p>` + underFloor + `</p></body></html>`
	if decoded := string(decodeLocalHTML([]byte(page), "text/html; charset=gbk")); decoded == page {
		t.Errorf("the body under the share floor was taken back as UTF-8, so the floor moved")
	}
}

// The rule has one limit, recorded here so it is a known shape rather than a
// surprise. It is a body whose non-ASCII text is one short window of aligned bytes:
//
//   - 55 three-byte windows are one character of ordinary Chinese as UTF-8 and two
//     outside the repertoire as GBK. E4 B8 80 is 一 and 涓€; a body of 一一 in ASCII
//     markup is valid UTF-8 and reads as 涓€涓€.
//   - a six-byte window is three ordinary GBK characters whose bytes are two
//     common UTF-8 characters. The GBK label 涓颁涪 is E4 B8 B0 E4 B8 A2, which reads
//     as 丰丢.
//
// What closes a window is a neighbour whose own bytes do not read as UTF-8. 的 is
// B5 C4 and 首页 is CA D7 D2 B3, so 涓颁涪的 and 涓颁涪首页 stop being valid UTF-8. A
// neighbour whose bytes do read as UTF-8 does not close it: 通知 is CD A8 D6 AA, so
// 涓颁涪通知 stays valid UTF-8 and flips at a raw share of 0.500. The guard is the
// neighbour's byte shape, not its being ordinary Chinese.
func TestLocalReadsAsUTF8HasOneKnownBlindSpot(t *testing.T) {
	windows := localOneCharacterWindows(t)
	// The count is pinned so a change to the repertoire or to the GBK decoder
	// shows up as this number moving rather than as a silently wider blind spot.
	if len(windows) != 55 {
		t.Errorf("%d three-byte windows read as one common character and as two GBK ones, want 55", len(windows))
	}

	// The three-byte limit as it appears: markup of ASCII and a GBK body of 涓€涓€,
	// which is the UTF-8 bytes of 一一.
	page := `<html><head><meta charset="gbk"></head><body><p>涓€涓€</p></body></html>`
	body := encodeGBK(t, page)
	if !utf8.Valid(body) {
		t.Fatalf("the fixture is not the valid UTF-8 the blind spot needs")
	}
	if decoded := string(decodeLocalHTML(body, "text/html; charset=gbk")); !strings.Contains(decoded, "一一") {
		t.Fatalf("the blind spot no longer misreads the window: %q", decoded)
	}

	// The six-byte limit: the GBK label 涓颁涪 is three ordinary characters whose bytes
	// are the two common UTF-8 characters 丰丢, and the whole page is flipped.
	const sixByte = "涓颁涪"
	if window := encodeGBK(t, sixByte); !bytes.Equal(window, []byte{0xE4, 0xB8, 0xB0, 0xE4, 0xB8, 0xA2}) {
		t.Fatalf("the GBK bytes of %q are % x, not the six-byte window this case is about", sixByte, window)
	}
	page = `<html><head><meta charset="gbk"></head><body><p>` + sixByte + `</p></body></html>`
	body = encodeGBK(t, page)
	if !utf8.Valid(body) {
		t.Fatalf("the six-byte fixture is not valid UTF-8")
	}
	if decoded := string(decodeLocalHTML(body, "text/html; charset=gbk")); !strings.Contains(decoded, "丰丢") {
		t.Fatalf("the six-byte window no longer misreads: %q", decoded)
	}

	// A neighbour whose bytes do read as UTF-8 does not close the window: 通知 is
	// CD A8 D6 AA, the body stays valid UTF-8, and it flips on a raw share of 0.500.
	const besideLabel = "涓颁涪通知"
	besideBytes := encodeGBK(t, besideLabel)
	if !utf8.Valid(besideBytes) {
		t.Fatalf("%q is not valid UTF-8, so it does not exercise the limit", besideLabel)
	}
	declared, ok := localTranscode(besideBytes, "gbk")
	if !ok {
		t.Fatalf("%q does not decode as gbk", besideLabel)
	}
	if share, _ := localCommonHanShare(string(besideBytes), localCommonHan()); share != 0.5 {
		t.Fatalf("the raw reading of %q shares %.3f, want the 0.500 this case is about", besideLabel, share)
	}
	if !localReadsAsUTF8(besideBytes, declared) {
		t.Fatalf("a window beside a valid-UTF-8 label no longer flips, so the limit changed shape")
	}
	page = `<html><head><meta charset="gbk"></head><body><p>` + besideLabel + `</p></body></html>`
	if decoded := string(decodeLocalHTML(encodeGBK(t, page), "text/html; charset=gbk")); !strings.Contains(decoded, "丰丢֪ͨ") {
		t.Fatalf("a window beside a valid-UTF-8 label was not flipped: %q", decoded)
	}

	// A neighbour whose own bytes are not valid UTF-8 closes both windows. 的 is
	// B5 C4, so the body stops being valid UTF-8 and the rule answers with the
	// declaration whatever its shares would have said.
	for _, diluted := range []string{"版权所有 涓€涓€", "涓颁涪的", "涓颁涪首页"} {
		page := `<html><head><meta charset="gbk"></head><body><p>` + diluted + `</p></body></html>`
		body := encodeGBK(t, page)
		if utf8.Valid(body) {
			t.Errorf("%q is still valid UTF-8, so it does not exercise the guard", diluted)
			continue
		}
		if decoded := string(decodeLocalHTML(body, "text/html; charset=gbk")); !strings.Contains(decoded, diluted) {
			t.Errorf("a GBK page diluted by %q was read as UTF-8: %q", diluted, decoded)
		}
	}

}

// localOneCharacterWindows lists every three-byte sequence that is one character
// of the common repertoire as UTF-8 and decodes as GBK without a replacement
// character.
func localOneCharacterWindows(t *testing.T) []rune {
	t.Helper()
	decoder, err := htmlindex.Get("gbk")
	if err != nil {
		t.Fatalf("the gbk decoder is missing: %v", err)
	}
	common := localCommonHan()
	var window [3]byte
	found := make([]rune, 0)
	for first := 0x80; first <= 0xFF; first++ {
		for second := 0x00; second <= 0xFF; second++ {
			for third := 0x00; third <= 0xFF; third++ {
				window = [3]byte{byte(first), byte(second), byte(third)}
				character, size := utf8.DecodeRune(window[:])
				if size != len(window) || character == utf8.RuneError {
					continue
				}
				if _, ok := common[character]; !ok {
					continue
				}
				out, _, err := transform.Bytes(decoder.NewDecoder(), window[:])
				if err != nil || len(out) == 0 || bytes.Contains(out, localReplacementRune) {
					continue
				}
				if utf8.RuneCount(out) != 2 {
					continue
				}
				found = append(found, character)
			}
		}
	}
	return found
}
