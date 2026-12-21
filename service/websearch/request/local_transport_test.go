package request

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/service/websearch/abstract"
	"github.com/QuantumNous/new-api/setting/websearch_setting"
	"github.com/stretchr/testify/assert"
)

// localCappedPage builds a page whose article holds enough text to be capped,
// written so the cut lands inside a multi-byte character when the cut is made by
// byte: the body is all three-byte runes, and localExtractMaxChars is not a
// multiple of three.
func localCappedPage(paragraphs int) string {
	sentence := "这是一段用来测试截断的中文正文。"
	return `<html><body><article><h1>A page</h1><p>` +
		strings.Repeat(sentence, paragraphs) + `</p></article></body></html>`
}

// A capped page is cut on a rune boundary and says so. The cut used to be made by
// byte, which split a Chinese character in half and let the caller's JSON
// encoding write the replacement character; the answer also arrived as a prefix
// with nothing saying the document went on.
func TestLocalFetchCutsACappedPageOnARuneBoundary(t *testing.T) {
	// Roughly twice the cap in characters, so the cut bites.
	paragraphs := localExtractMaxChars/15 + 100
	got := fetchLocalPage(t, localCappedPage(paragraphs))

	if !utf8.ValidString(got) {
		t.Fatalf("the capped page is not valid UTF-8")
	}
	if strings.ContainsRune(got, utf8.RuneError) {
		t.Errorf("the cut left a replacement character in the answer")
	}
	if count := utf8.RuneCountInString(got); count > localExtractMaxChars+200 {
		t.Errorf("the answer holds %d runes, well past the %d cap", count, localExtractMaxChars)
	}
	if !strings.Contains(got, "truncated: the page holds ") {
		t.Errorf("the answer is a prefix with no truncation marker:\n%s", got[len(got)-200:])
	}
}

// The marker names the document's own length, so a reader can tell how much of
// the page is missing rather than only that something is.
func TestLocalFetchNamesTheTotalLengthOfACappedPage(t *testing.T) {
	paragraphs := localExtractMaxChars/15 + 200
	page := localCappedPage(paragraphs)
	got := fetchLocalPage(t, page)

	marker := "truncated: the page holds "
	index := strings.Index(got, marker)
	if index < 0 {
		t.Fatalf("no truncation marker in a capped answer")
	}
	rest := got[index+len(marker):]
	end := strings.IndexByte(rest, ' ')
	if end < 0 {
		t.Fatalf("the marker names no length: %q", rest)
	}
	total, err := strconv.Atoi(rest[:end])
	if err != nil {
		t.Fatalf("the marker's length %q is not a number: %v", rest[:end], err)
	}
	// The whole rendered page, marker excluded, is longer than the cap and shorter
	// than the cap plus one line of marker: the number is the page's own length.
	if total <= localExtractMaxChars {
		t.Errorf("marker says %d characters, which is not longer than the %d cap", total, localExtractMaxChars)
	}
}

// The link appendix is part of the bounded answer rather than text added after
// the bound was applied. A page over the cap used to arrive with the appendix
// pushed past the limit, which is a page longer than the extractor promises.
func TestLocalFetchKeepsTheAppendixInsideTheCap(t *testing.T) {
	body := strings.Repeat("This is the body of the page. ", localExtractMaxChars/30+500)
	// The appendix is asked for: a bare query now leaves the page's links out.
	var links strings.Builder
	for i := 0; i < 30; i++ {
		links.WriteString(`<a href="/entry/` + strconv.Itoa(i) + `/">Entry ` + strconv.Itoa(i) + `</a>`)
	}
	page := `<html><body><article><h1>A page</h1><p>` + body + `</p></article>` +
		`<aside class="sidebar">` + links.String() + `</aside></body></html>`

	got := fetchLocalPage(t, page)
	if count := utf8.RuneCountInString(got); count > localExtractMaxChars+200 {
		t.Errorf("the answer holds %d runes including its appendix, past the %d cap", count, localExtractMaxChars)
	}
	if !strings.Contains(got, "truncated: the page holds ") {
		t.Errorf("a page over the cap carries no truncation marker")
	}
	// The appendix is the page's only list of links. Joining it before the cap and
	// then cutting the joined text always removed it from a page over the bound, so
	// the answer arrived with no links at all.
	if !strings.Contains(got, "\n## Links\n") && !strings.Contains(got, "\n## Site navigation\n") {
		t.Errorf("a capped page lost its whole link appendix:\n%s", got[len(got)-300:])
	}
	if !strings.Contains(got, "(http://") {
		t.Errorf("a capped page carries no link target:\n%s", got[len(got)-300:])
	}
}

// A redirect moves the document somewhere else, and its relative links are
// relative to where it ended up. Resolving them against the address that was
// asked for pointed every one of them at the wrong directory.
func TestLocalFetchResolvesLinksAgainstTheFinalURL(t *testing.T) {
	page := `<html><body><article><h1>A page</h1>
<p>` + strings.Repeat("This is the body of the page. ", 30) + `</p>
<p><a href="details">The details</a></p>
<p><img src="picture.png" alt="A picture"></p>
</article></body></html>`
	mux := http.NewServeMux()
	mux.HandleFunc("/moved", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/docs/section/", http.StatusFound)
	})
	mux.HandleFunc("/docs/section/", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(page))
	})
	server := newStubServer(t, mux)
	t.Cleanup(server.Close)

	upstream, err := localRequesterFor(server).Fetch(context.Background(), abstract.ChannelContext{},
		Query{URL: server.URL + "/moved"})
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	body := string(upstream.Body)
	wantLink := server.URL + "/docs/section/details"
	if !strings.Contains(body, "]("+wantLink+")") {
		t.Errorf("the relative link is not resolved against the final URL %q:\n%s", wantLink, body)
	}
	wantImage := server.URL + "/docs/section/picture.png"
	if !strings.Contains(body, "]("+wantImage+")") {
		t.Errorf("the relative image is not resolved against the final URL %q:\n%s", wantImage, body)
	}
}

// The document title's site suffix is the final host's. A redirect onto another
// host left the suffix naming a site the page is not on, so the title was kept
// whole with its site name attached.
func TestLocalFetchDropsTheTitleSuffixOfTheFinalHost(t *testing.T) {
	// The stub listens on 127.0.0.1, so the suffix names that host rather than a
	// domain the test server cannot serve.
	page := `<html><head><title>A report - 127.0.0.1</title></head><body><article>
<h1>A report</h1><p>` + strings.Repeat("This is the body of the page. ", 30) + `</p>
</article></body></html>`
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/start" {
			http.Redirect(w, r, "/report", http.StatusMovedPermanently)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(page))
	})
	server := newStubServer(t, handler)
	t.Cleanup(server.Close)

	upstream, err := localRequesterFor(server).Fetch(context.Background(), abstract.ChannelContext{},
		Query{URL: server.URL + "/start"})
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if upstream.Title != "A report" {
		t.Errorf("Title = %q, want the page's own name with the site suffix dropped", upstream.Title)
	}
}

// A text document served with a declared charset is decoded with it. Reading the
// bytes as UTF-8 put mojibake in the answer wherever the page was not UTF-8.
func TestLocalFetchDecodesAPlainTextCharset(t *testing.T) {
	body := encodeGBK(t, "这是一份纯文本说明。\n第二行。\n")
	server := newStubServer(t, serveLocalPage(body, "text/plain; charset=gbk", nil))
	t.Cleanup(server.Close)

	upstream, err := localRequesterFor(server).Fetch(context.Background(), abstract.ChannelContext{},
		Query{URL: server.URL})
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if !strings.Contains(string(upstream.Body), "这是一份纯文本说明。") {
		t.Errorf("the declared charset was not decoded:\n%s", string(upstream.Body))
	}
}

// A markdown document is text too, and its charset is declared the same way.
func TestLocalFetchDecodesAMarkdownCharset(t *testing.T) {
	body := encodeGBK(t, "# 标题\n\n这是正文。\n")
	server := newStubServer(t, serveLocalPage(body, "text/markdown; charset=gbk", nil))
	t.Cleanup(server.Close)

	upstream, err := localRequesterFor(server).Fetch(context.Background(), abstract.ChannelContext{},
		Query{URL: server.URL})
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if !strings.Contains(string(upstream.Body), "这是正文。") {
		t.Errorf("the declared charset was not decoded:\n%s", string(upstream.Body))
	}
}

// A document served as JSON, XML, a feed or a CSV is the document the caller
// asked for. Rejecting the type answered that the URL held nothing readable when
// the whole file was there.
func TestLocalFetchServesStructuredDocumentsAsText(t *testing.T) {
	cases := map[string]struct {
		contentType string
		body        string
		want        string
	}{
		"json":        {"application/json", `{"name":"a record","count":2}`, `"name":"a record"`},
		"json_suffix": {"application/problem+json", `{"title":"a problem"}`, `"title":"a problem"`},
		"xml":         {"application/xml", `<?xml version="1.0"?><root><item>a value</item></root>`, `<item>a value</item>`},
		"rss":         {"application/rss+xml", `<?xml version="1.0"?><rss><channel><title>A feed</title></channel></rss>`, `<title>A feed</title>`},
		"atom":        {"application/atom+xml", `<?xml version="1.0"?><feed><title>An atom feed</title></feed>`, `<title>An atom feed</title>`},
		"csv":         {"text/csv", "name,count\nfirst,1\n", "name,count"},
		"yaml":        {"application/yaml", "name: a record\ncount: 2\n", "name: a record"},
		"plain":       {"text/plain", "The plain text of the document.\n", "The plain text of the document."},
	}
	for name, fixture := range cases {
		t.Run(name, func(t *testing.T) {
			server := newStubServer(t, serveLocalPage([]byte(fixture.body), fixture.contentType, nil))
			t.Cleanup(server.Close)

			upstream, err := localRequesterFor(server).Fetch(context.Background(), abstract.ChannelContext{},
				Query{URL: server.URL})
			if err != nil {
				t.Fatalf("fetch: %v", err)
			}
			if !strings.Contains(string(upstream.Body), fixture.want) {
				t.Errorf("the %s body was not served as text:\n%s", fixture.contentType, string(upstream.Body))
			}
		})
	}
}

// A body the extractor cannot read is still refused, so an image or an archive
// is not written into the answer as bytes.
func TestLocalFetchRefusesABodyItCannotRead(t *testing.T) {
	server := newStubServer(t, serveLocalPage([]byte("%PDF-1.7 binary"), "application/pdf", nil))
	t.Cleanup(server.Close)

	_, err := localRequesterFor(server).Fetch(context.Background(), abstract.ChannelContext{},
		Query{URL: server.URL})
	if err == nil {
		t.Fatal("a PDF was served as a page")
	}
	if !strings.Contains(err.Error(), abstract.ErrUnsupportedContentType.Error()) {
		t.Errorf("error = %v, want ErrUnsupportedContentType", err)
	}
}

// A JSON document over the cap is capped like any other text, and its cut is on a
// rune boundary too: the wrapper re-encodes whatever it is handed.
func TestLocalFetchCapsAStructuredDocument(t *testing.T) {
	value := strings.Repeat("数值", localExtractMaxChars/2+100)
	server := newStubServer(t, serveLocalPage([]byte(`{"value":"`+value+`"}`), "application/json", nil))
	t.Cleanup(server.Close)

	upstream, err := localRequesterFor(server).Fetch(context.Background(), abstract.ChannelContext{},
		Query{URL: server.URL})
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	body := string(upstream.Body)
	if !utf8.ValidString(body) || strings.ContainsRune(body, utf8.RuneError) {
		t.Errorf("a capped JSON document was cut inside a character")
	}
	if !strings.Contains(body, "truncated: the page holds ") {
		t.Errorf("a capped JSON document carries no truncation marker")
	}
}

// A body cut at the byte limit can end in half of a multi-byte character. That
// half is not a character in any encoding, so the cut is repaired before the
// charset decode's output reaches the caller's JSON encoder as U+FFFD.
//
// The repair runs after the decode rather than before it. Trimming the raw bytes
// shortened a body in another encoding, where the bytes the limit lands between are
// a whole character: a GBK body cut at 61 CE D2 lost D2 and decoded to a
// replacement character.
func TestLocalFetchCutsTheBodyOnACharacterBoundary(t *testing.T) {
	// The limit lands in the middle of the three bytes of "值".
	triple := []byte(strings.Repeat("a", 2) + "值")
	if got := localTrimPartialRune(triple[:3]); string(got) != "aa" {
		t.Errorf("a cut inside a character kept %q, want %q", string(got), "aa")
	}
	if got := localTrimPartialRune(triple); string(got) != string(triple) {
		t.Errorf("a complete character was cut: %q", string(got))
	}

	// The reader hands back the bytes the limit stopped at, whole: the trim is the
	// caller's, which knows the charset.
	body := strings.Repeat("值", 12) // 36 bytes, three bytes per character
	resp := &http.Response{Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}}
	read, err := readLocalBody(resp, 35)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if len(read) != 35 {
		t.Errorf("the read is %d bytes, want the 35 the limit allows", len(read))
	}

	// Cut at 35 bytes of a UTF-8 body and repaired, the answer is eleven whole
	// characters.
	if got := localTrimCappedBody(read, len(read), 35); len(got) != 33 || !utf8.Valid(got) {
		t.Errorf("the cut body repaired to %d bytes (%q), want 33", len(got), string(got))
	}

	// A body under the limit is read whole and left alone.
	resp = &http.Response{Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}}
	read, err = readLocalBody(resp, 64)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(read) != body {
		t.Errorf("a body under the limit was shortened: %q", string(read))
	}
	if got := localTrimCappedBody(read, len(read), 64); string(got) != body {
		t.Errorf("a body under the limit was trimmed: %q", string(got))
	}
}

// A GBK body is not UTF-8, and a byte that looks like half of a UTF-8 character
// can be a whole character in GBK. The trim used to run on the raw bytes before
// the charset decode, where GBK's "测" (B2 E2) reads as an incomplete UTF-8 run:
// at the byte limit the trim dropped E2 and the decode wrote a replacement
// character for B2.
//
// The cut is repaired after the decode instead, on a body that is UTF-8 by then,
// so a whole character of the page's own encoding survives.
func TestLocalFetchKeepsAGBKBodyWholeAtTheLimit(t *testing.T) {
	limit := int64(websearch_setting.Get().LocalFetchMaxBytes)
	if limit < 16 {
		t.Fatalf("the limit is %d bytes, too small for the fixture", limit)
	}
	// Exactly the limit, with "测" as the last character: the read stops on the
	// body's own end, not inside a character.
	encoded := append(bytes.Repeat([]byte{'a'}, int(limit)-2), encodeGBK(t, "测")...)
	if int64(len(encoded)) != limit {
		t.Fatalf("fixture is %d bytes, want %d", len(encoded), limit)
	}

	resp := &http.Response{Body: io.NopCloser(bytes.NewReader(encoded)), Header: http.Header{}}
	read, err := readLocalBody(resp, limit)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(read) != string(encoded) {
		t.Fatalf("the reader changed a body it did not cut")
	}

	decoded := string(localTrimCappedBody(decodeLocalText(read, "text/plain; charset=gbk"), len(read), limit))
	if strings.ContainsRune(decoded, utf8.RuneError) {
		t.Errorf("the decode left a replacement character where the page had a whole one")
	}
	if !strings.HasSuffix(decoded, "测") {
		t.Errorf("the last character of the GBK body was dropped")
	}
}

// An API description served as application/openapi+yaml is the document a reader
// asked for, and the +yaml suffix says so the same way +json and +xml do.
func TestLocalFetchServesAVendorYAMLDocument(t *testing.T) {
	server := newStubServer(t, serveLocalPage([]byte("openapi: 3.1.0\ninfo:\n  title: a service\n"), "application/openapi+yaml", nil))
	t.Cleanup(server.Close)

	upstream, err := localRequesterFor(server).Fetch(context.Background(), abstract.ChannelContext{}, Query{URL: server.URL})
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if !strings.Contains(string(upstream.Body), "openapi: 3.1.0") {
		t.Errorf("a +yaml document was not served as text: %q", string(upstream.Body))
	}
}

// A body cut at the byte limit in another encoding ends in an incomplete unit,
// and the charset decoder answers that unit with U+FFFD rather than an error: a
// UTF-16 body cut to an odd length, and a GBK body cut between the two bytes of a
// character, both decoded to the page's text followed by a replacement character.
// The trim runs after the decode, so it drops that character; the page's own text
// is what reaches the caller.
func TestLocalFetchCutsAnOddBodyOnAUnitBoundary(t *testing.T) {
	for name, fixture := range map[string]struct {
		body    []byte
		charset string
		want    string
	}{
		"utf16le_odd": {
			body:    []byte{0xFF, 0xFE, 0x61, 0x00, 0x62},
			charset: "text/plain; charset=utf-16le",
			want:    "a",
		},
		"utf16be_odd": {
			body:    []byte{0xFE, 0xFF, 0x00, 0x61, 0x00},
			charset: "text/plain; charset=utf-16be",
			want:    "a",
		},
		"gbk_half_a_character": {
			body:    append([]byte{'a'}, 0xB2),
			charset: "text/plain; charset=gbk",
			want:    "a",
		},
	} {
		t.Run(name, func(t *testing.T) {
			decoded := decodeLocalText(fixture.body, fixture.charset)
			got := string(localTrimCappedBody(decoded, len(fixture.body), int64(len(fixture.body))))
			if got != fixture.want {
				t.Errorf("the cut body decoded to %q, want %q", got, fixture.want)
			}
		})
	}

	// A whole character the page wrote is kept, and a body under the limit is not
	// trimmed at all: the trim only runs on a body the limit stopped.
	whole := []byte{0xFF, 0xFE, 0x61, 0x00, 0x62, 0x00}
	if got := string(localTrimCappedBody(decodeLocalText(whole, "text/plain; charset=utf-16le"), len(whole), int64(len(whole)))); got != "ab" {
		t.Errorf("a whole UTF-16 body decoded to %q, want %q", got, "ab")
	}
	short := []byte{0xFF, 0xFE, 0x61, 0x00, 0x62}
	if got := string(localTrimCappedBody(decodeLocalText(short, "text/plain; charset=utf-16le"), len(short), 64)); got != "a\uFFFD" {
		t.Errorf("a body under the limit was trimmed to %q", got)
	}
	// The replacement character is dropped from the tail only, since the decoder's
	// answer to a cut unit is a trailer. One the page wrote inside its text is
	// kept.
	page := []byte("a\uFFFDb")
	if got := string(localTrimCappedBody(page, len(page), int64(len(page)))); got != "a\uFFFDb" {
		t.Errorf("a replacement character inside the text was trimmed: %q", got)
	}
}

// The whole path agrees with the unit test: the read, the decode, the trim and
// the cap together hand back the page's own text, with no replacement character.
//
// The read limit is passed directly rather than taken from the settings, because
// the character cap is smaller than the shipped byte limit in characters: a UTF-16
// body the 2 MiB limit cut holds far more than localExtractMaxChars runes, so the
// cap would cut the tail away before the caller saw it and the test would pass
// with the trim removed.
func TestLocalFetchReadsACutUTF16BodyThroughTheFetch(t *testing.T) {
	limit := int64(5)
	// A BOM, one whole unit and the first byte of the next: the read stops at the
	// limit's own end while the last character is half written.
	body := []byte{0xFF, 0xFE, 0x61, 0x00, 0x62}
	server := newStubServer(t, serveLocalPage(body, "text/plain; charset=utf-16le", nil))
	t.Cleanup(server.Close)

	page, err := localRequesterFor(server).extract(context.Background(), server.URL, limit)
	if err != nil {
		t.Fatalf("extract: %v", err)
	}
	if strings.ContainsRune(page.Content, utf8.RuneError) {
		t.Errorf("the cut UTF-16 body arrived with a replacement character: %q", page.Content)
	}
	if page.Content != "a" {
		t.Errorf("the answer is %q, want the one whole character before the cut", page.Content)
	}
}

// localWireSlack is how far past the wire ceiling the decoders may buffer. A
// deflate reader fills a block at a time, so the read stops within one block of
// the ceiling rather than exactly on it; the ceiling's own purpose is to stop a
// body from being read without end, not to land on a byte.
const localWireSlack = 64 << 10

// localCountingBody counts the bytes pulled from it, which is how a test sees how
// much of a compressed body the decoder actually asked for.
type localCountingBody struct {
	reader io.Reader
	read   int
}

func (b *localCountingBody) Read(buffer []byte) (int, error) {
	read, err := b.reader.Read(buffer)
	b.read += read
	return read, err
}

func (b *localCountingBody) Close() error { return nil }

// localEmptyDeflateStream writes n empty stored blocks followed by a final one:
// a valid raw deflate stream that expands to nothing at all. Its only cost is the
// input, which is what a decompression bomb spends.
func localEmptyDeflateStream(blocks int) []byte {
	stream := make([]byte, 0, 5*blocks+5)
	for index := 0; index < blocks; index++ {
		// BFINAL=0, BTYPE=00 (stored), padded to the byte, then LEN=0 and its
		// complement.
		stream = append(stream, 0x00, 0x00, 0x00, 0xFF, 0xFF)
	}
	return append(stream, 0x01, 0x00, 0x00, 0xFF, 0xFF)
}

// A stream that expands to nothing still costs its own input, so the decoded limit
// alone does not bound the work: the reader used to pull the whole body through a
// decoder that produced no byte to count. The wire ceiling stops the read.
func TestLocalReadBodyBoundsTheCompressedBytesItReads(t *testing.T) {
	const limit = int64(4096)
	ceiling := localMaxWireBytes(limit)
	// Ten times the ceiling, so a read that stops at it is unmistakable.
	body := &localCountingBody{reader: bytes.NewReader(localEmptyDeflateStream(int(10*ceiling/5) + 1))}
	resp := &http.Response{Body: body, Header: http.Header{"Content-Encoding": {"deflate"}}}

	started := time.Now()
	read, err := readLocalBody(resp, limit)
	elapsed := time.Since(started)
	if err == nil {
		t.Fatalf("a truncated deflate stream was read without an error (%d bytes)", len(read))
	}
	// The readers may buffer a block past the ceiling, which is a few kilobytes at
	// most; ten times the body would be the whole stream.
	if int64(body.read) > ceiling+localWireSlack {
		t.Errorf("the reader pulled %d compressed bytes, past the %d ceiling", body.read, ceiling+localWireSlack)
	}
	if len(read) != 0 {
		t.Errorf("a stream that expands to nothing produced %d bytes", len(read))
	}
	if elapsed > 5*time.Second {
		t.Errorf("the bounded read took %s", elapsed)
	}
}

// A response naming more layers than the fetch undoes is refused rather than
// decoded once per layer: each layer is another pass over the page.
//
// The body is genuinely folded once per declared layer. A body gzipped once and
// declared five times would be refused by the second layer's own header whatever
// the cap said, so the fixture would not pin the cap at all.
func TestLocalReadBodyRefusesTooManyEncodingLayers(t *testing.T) {
	const page = "<html><body>a page</body></html>"
	fold := func(layers int) []byte {
		folded := []byte(page)
		for layer := 0; layer < layers; layer++ {
			folded = localGzippedPage(t, string(folded))
		}
		return folded
	}
	declare := func(layers int) http.Header {
		return http.Header{"Content-Encoding": {strings.TrimSuffix(strings.Repeat("gzip, ", layers), ", ")}}
	}

	beyond := &http.Response{Body: io.NopCloser(bytes.NewReader(fold(localMaxEncodingLayers + 1))),
		Header: declare(localMaxEncodingLayers + 1)}
	if _, err := readLocalBody(beyond, 1<<20); err == nil {
		t.Fatalf("a body folded in %d layers was decoded", localMaxEncodingLayers+1)
	}

	// The same body one layer short of the cap decodes back to the page, which is
	// what makes the refusal above the cap's doing rather than the body's.
	within := &http.Response{Body: io.NopCloser(bytes.NewReader(fold(localMaxEncodingLayers))),
		Header: declare(localMaxEncodingLayers)}
	read, err := readLocalBody(within, 1<<20)
	if err != nil {
		t.Fatalf("a body folded in %d layers was refused: %v", localMaxEncodingLayers, err)
	}
	if string(read) != page {
		t.Fatalf("a body folded in %d layers decoded to %q", localMaxEncodingLayers, string(read))
	}
}

// localWatchDecoders replaces the decoder the chain opens with one that records
// every close, and reports what was closed. The real decoders are still used, so
// the body is decoded as it would be.
func localWatchDecoders(t *testing.T) func() []bool {
	t.Helper()
	original := localOpenDecoder
	var closed []bool
	t.Cleanup(func() { localOpenDecoder = original })
	localOpenDecoder = func(encoding string, body io.Reader) (io.ReadCloser, error) {
		decoded, err := original(encoding, body)
		if err != nil {
			return nil, err
		}
		closed = append(closed, false)
		index := len(closed) - 1
		return localWatchedDecoder{ReadCloser: decoded, onClose: func() { closed[index] = true }}, nil
	}
	return func() []bool { return closed }
}

// localWatchedDecoder reports its own close while reading through the decoder it
// wraps.
type localWatchedDecoder struct {
	io.ReadCloser
	onClose func()
}

func (d localWatchedDecoder) Close() error {
	d.onClose()
	return d.ReadCloser.Close()
}

// localGzippedPage gzips the page once.
func localGzippedPage(t *testing.T, page string) []byte {
	t.Helper()
	var gzipped bytes.Buffer
	writer := gzip.NewWriter(&gzipped)
	if _, err := writer.Write([]byte(page)); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return gzipped.Bytes()
}

// Every decoder the chain opens is closed again, on the read path and on the path
// that gives up partway. A flate window is live memory until its reader is closed,
// and the chain left them all open.
func TestLocalReadBodyClosesItsDecoders(t *testing.T) {
	page := strings.Repeat("a page of text. ", 100)
	// A body folded twice, so the chain holds two layers and both have to be
	// released.
	folded := localGzippedPage(t, string(localGzippedPage(t, page)))

	closed := localWatchDecoders(t)
	resp := &http.Response{
		Body:   io.NopCloser(bytes.NewReader(folded)),
		Header: http.Header{"Content-Encoding": {"gzip, gzip"}},
	}
	read, err := readLocalBody(resp, 1<<20)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(read) != page {
		t.Fatalf("the layered body was not decoded")
	}
	got := closed()
	if len(got) != 2 {
		t.Fatalf("the chain opened %d decoders for two layers", len(got))
	}
	for index, wasClosed := range got {
		if !wasClosed {
			t.Errorf("decoder %d was left open after the read", index)
		}
	}

	// A layer the chain cannot open releases what it already opened. The body is
	// gzipped and declared twice, with the inner name one no decoder holds.
	closed = localWatchDecoders(t)
	resp = &http.Response{
		Body:   io.NopCloser(bytes.NewReader(localGzippedPage(t, page))),
		Header: http.Header{"Content-Encoding": {"zstd, gzip"}},
	}
	if _, err := readLocalBody(resp, 1<<20); err == nil {
		t.Fatal("a body naming an encoding the fetch cannot read was decoded")
	}
	got = closed()
	if len(got) != 1 {
		t.Fatalf("the chain opened %d decoders before the failing layer", len(got))
	}
	if !got[0] {
		t.Error("the decoder opened before the failing layer was left open")
	}
}

// localRecordingCloser records that it was closed.
type localRecordingCloser struct {
	on func()
}

func (c localRecordingCloser) Read([]byte) (int, error) { return 0, io.EOF }
func (c localRecordingCloser) Close() error {
	c.on()
	return nil
}

// The chain is released outermost first: the layer opened last reads through the
// layers opened before it, so it is the first to go.
func TestLocalCloseDecodersReleasesOutermostFirst(t *testing.T) {
	var order []int
	localCloseDecoders([]io.ReadCloser{
		localRecordingCloser{on: func() { order = append(order, 0) }},
		localRecordingCloser{on: func() { order = append(order, 1) }},
		localRecordingCloser{on: func() { order = append(order, 2) }},
	})
	if len(order) != 3 || order[0] != 2 || order[1] != 1 || order[2] != 0 {
		t.Errorf("the decoders were closed in the order %v, want outermost first", order)
	}
}

// An encoding the fetch never asked for is reported. Handing the bytes to the
// markup parser read a compressed body as binary and answered with whatever text
// the archive happened to contain.
func TestLocalFetchReportsAnUnknownContentEncoding(t *testing.T) {
	// zstd is what a server answers with when it ignores Accept-Encoding, and the
	// fetch has no decoder for it.
	page := `<html><body><article><h1>A page</h1><p>` +
		strings.Repeat("This is the body of the page. ", 30) + `</p></article></body></html>`
	body := append([]byte{0x28, 0xB5, 0x2F, 0xFD}, []byte(page)...)
	server := newStubServer(t, serveLocalPage(body, "text/html; charset=utf-8",
		map[string]string{"Content-Encoding": "zstd"}))
	t.Cleanup(server.Close)

	_, err := localRequesterFor(server).Fetch(context.Background(), abstract.ChannelContext{}, Query{URL: server.URL})
	if err == nil {
		t.Fatal("a zstd body was parsed as markup")
	}
	if !strings.Contains(err.Error(), "zstd") {
		t.Errorf("error = %v, want it to name the encoding", err)
	}
	if !errors.Is(err, abstract.ErrUnsupportedContentType) {
		t.Errorf("error = %v, want it classed as a body the fetcher cannot read", err)
	}
	if strings.Contains(err.Error(), "This is the body") {
		t.Errorf("error = %v carries the page", err)
	}
}

// A body folded in more than one encoding is undone layer by layer, and the
// result is the page rather than the last layer's bytes.
func TestLocalFetchDecodesALayeredBody(t *testing.T) {
	page := []byte(`<html><body><article><h1>Layered</h1><p>` +
		strings.Repeat("This is the body of the page. ", 30) + `</p></article></body></html>`)

	var deflated bytes.Buffer
	flateWriter, err := flate.NewWriter(&deflated, flate.DefaultCompression)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := flateWriter.Write(page); err != nil {
		t.Fatal(err)
	}
	if err := flateWriter.Close(); err != nil {
		t.Fatal(err)
	}
	var gzipped bytes.Buffer
	gzipWriter := gzip.NewWriter(&gzipped)
	if _, err := gzipWriter.Write(deflated.Bytes()); err != nil {
		t.Fatal(err)
	}
	if err := gzipWriter.Close(); err != nil {
		t.Fatal(err)
	}

	// The server applied deflate first and gzip over it, so the header names them
	// in that order and they are undone from the last one backwards.
	got := fetchLocalPageFrom(t, serveLocalPage(gzipped.Bytes(), "text/html; charset=utf-8",
		map[string]string{"Content-Encoding": "deflate, gzip"}))
	if !strings.Contains(got, "Layered") || !strings.Contains(got, "This is the body of the page.") {
		t.Errorf("a body folded twice was not decoded:\n%s", got)
	}
}

// A source file reached through a redirect to an address with no extension keeps
// its name, its language and its outline from the address asked for, because that
// is the only statement of what the file is; the address the fetch finished at is
// still the one it reports, since that is where the bytes came from.
func TestLocalFetchReportsTheAddressARedirectFinishedAt(t *testing.T) {
	source := "package sample\n\nfunc First() {\n\treturn\n}\n"
	mux := http.NewServeMux()
	mux.HandleFunc("/sample.go", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/download/abc123", http.StatusFound)
	})
	mux.HandleFunc("/download/abc123", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte(source))
	})
	server := newStubServer(t, mux)
	t.Cleanup(server.Close)

	upstream := fetchPage(t, server, Query{URL: server.URL + "/sample.go", MaxChars: 100})
	assert.Equal(t, server.URL+"/download/abc123", upstream.Meta.FinalURL,
		"the answer names the address asked for rather than the one the bytes came from")
	assert.Equal(t, "sample.go", upstream.Title, "the redirect dropped the file name")
	assert.Contains(t, string(upstream.Body), "Code outline (go")

	cached := fetchPage(t, server, Query{URL: server.URL + "/sample.go", MaxChars: 100})
	assert.True(t, cached.Cached)
	assert.Equal(t, server.URL+"/download/abc123", cached.Meta.FinalURL, "the cached answer lost the address it finished at")
}
