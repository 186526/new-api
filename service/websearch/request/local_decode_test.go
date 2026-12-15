package request

import (
	"testing"
	"unicode/utf16"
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
