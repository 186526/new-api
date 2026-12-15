package request

import (
	"strings"
	"testing"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/text/encoding/japanese"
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
	if index := strings.Index(longHead, "charset=gb2312"); index <= 1024 || index >= localSniffCharsetBytes {
		t.Fatalf("the fixture's declaration is at byte %d, not past the first kilobyte and inside the sniff window", index)
	}

	decoded := string(decodeLocalHTML(encodeGBK(t, longHead), "text/html"))
	if !strings.Contains(decoded, long) {
		t.Errorf("a GB2312 page whose meta tag sits past the first kilobyte was read as mojibake:\n%s", decoded[:200])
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
// turned a readable page into mojibake, so a declaration the bytes do not answer
// gives way to the bytes themselves.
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

// A short body in a two-byte encoding can line up as UTF-8 by accident: GBK's
// 系统通知 is cf b5 cd b3 cd a8 d6 aa, which is a valid UTF-8 sequence, and reading
// it as UTF-8 answers with ϵͳ֪ͨ because the declaration was discarded. The
// declaration that works is the one that is applied.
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

// A GBK text body carrying a declaration the decoder cannot apply is still
// decoded when the Content-Type names the encoding plainly. The fallback keeps a
// readable file readable rather than answering with its bytes.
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
