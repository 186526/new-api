package request

import (
	"bufio"
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"fmt"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/186526/new-api/service/websearch/abstract"

	"github.com/andybalholm/brotli"
)

// readLocalBody reads the response body up to limit bytes after undoing the
// Content-Encoding the fetch asked for. Go's transport only decompresses a
// response it negotiated itself, so a request that sets Accept-Encoding gets the
// compressed bytes. The limit is applied after decompression: capping the
// compressed size would stop a large page far short of its text.
//
// Decompression is bounded at both ends. The decoded limit is the page ceiling the
// caller asked for, and the wire ceiling stops a compressed body from being pulled
// in without end: a deflate stream of empty blocks expands to nothing while it
// consumes bytes, so the decoded limit alone does not bound what the decoder
// reads. The decoders are closed on every path, since a flate window is live
// memory until then.
func readLocalBody(resp *http.Response, limit int64) ([]byte, error) {
	budget := newLocalBodyBudget(limit)
	return budget.read(resp)
}

// The page and an optional download draw from the same wire and decoded limits.
type localBodyBudget struct {
	wire, decoded int64
}

func newLocalBodyBudget(limit int64) localBodyBudget {
	return localBodyBudget{wire: localMaxWireBytes(limit), decoded: limit}
}

func (budget *localBodyBudget) read(resp *http.Response) ([]byte, error) {
	wire := &io.LimitedReader{R: resp.Body, N: budget.wire}
	body, closers, err := localContentBody(resp, wire)
	if err != nil {
		return nil, err
	}
	defer localCloseDecoders(closers)
	// The limit is a byte count, so a body cut there can hold the first half of a
	// multi-byte character. The cut is repaired by the caller once the charset is
	// known: trimming here ran before the decode and shortened a body in another
	// encoding, where the same bytes are a whole character.
	content, err := io.ReadAll(io.LimitReader(body, budget.decoded))
	budget.wire = wire.N
	budget.decoded -= int64(len(content))
	return content, err
}

// localMaxEncodingLayers is the most Content-Encoding layers one response may
// name. A browser sends the body folded at most twice, and every layer is another
// full decode pass over the page: a response naming the same encoding a hundred
// times would otherwise make the fetch do that work a hundred times over.
const localMaxEncodingLayers = 4

// localMaxWireBytes is the ceiling on the compressed bytes read from the network
// for a page of limit decoded bytes. A page of text compresses well, so the ceiling
// only stops a body whose decoder consumes input without producing output.
func localMaxWireBytes(limit int64) int64 {
	if limit <= 0 {
		return 1 << 20
	}
	return 4*limit + 1<<20
}

// localContentEncodings splits a Content-Encoding value into its layers, in the
// order the server applied them. An absent or empty value names no encoding.
func localContentEncodings(header string) []string {
	var encodings []string
	for _, field := range strings.Split(header, ",") {
		if field = strings.TrimSpace(field); field != "" {
			encodings = append(encodings, field)
		}
	}
	return encodings
}

// localOpenDecoder opens one Content-Encoding layer. It is a variable so a test
// can watch the chain release the layers it opened, which a real decoder does not
// report.
var localOpenDecoder = localDecompress

// localContentBody wraps the response body with one decoder per Content-Encoding
// layer. The body's own reader is capped at the wire ceiling first, so the cap
// applies to what any decoder pulls through it. On failure the layers opened so
// far are released before the error is returned.
func localContentBody(resp *http.Response, body io.Reader) (io.Reader, []io.ReadCloser, error) {
	encodings := localContentEncodings(resp.Header.Get("Content-Encoding"))
	if len(encodings) > localMaxEncodingLayers {
		return nil, nil, fmt.Errorf("websearch: decode body: %d content encodings, at most %d are read",
			len(encodings), localMaxEncodingLayers)
	}
	closers := make([]io.ReadCloser, 0, len(encodings))
	// A response may name several encodings, each applied in turn; they are
	// undone from the last one backwards.
	for index := len(encodings) - 1; index >= 0; index-- {
		decoded, err := localOpenDecoder(encodings[index], body)
		if err != nil {
			localCloseDecoders(closers)
			return nil, nil, fmt.Errorf("websearch: decode %s body: %w", encodings[index], err)
		}
		closers = append(closers, decoded)
		body = decoded
	}
	return body, closers, nil
}

// localCloseDecoders releases the decoders of a body, outermost first, which is
// the reverse of the order they were wrapped in: the last layer opened reads
// through the layers opened before it, so it is the first to go. A closed flate
// reader drops its window and dictionary instead of keeping them until the next
// collection.
func localCloseDecoders(closers []io.ReadCloser) {
	for index := len(closers) - 1; index >= 0; index-- {
		_ = closers[index].Close()
	}
}

// localTrimCappedBody repairs the cut on a decoded body. Only a body the limit
// actually stopped is cut: a shorter one was read whole and is left alone, which
// is why the trim runs after the decode rather than before it — the last bytes of
// a GBK body are a whole character, and trimming the raw bytes shortened a body
// that was not cut at all.
//
// Two cuts are repaired, because the caller reaches here after the body was
// decoded. A UTF-8 body still holds the bytes the limit stopped on, so the partial
// rune is dropped. A body in another encoding holds a replacement character where
// its last, incomplete unit was: the decoder substitutes rather than reports, so
// an odd-length UTF-16 body and a GBK body cut between "测"'s two bytes both
// decoded to "a" plus U+FFFD before this ran. That character is the decoder's
// answer to the cut rather than the page's text, so it is dropped too.
func localTrimCappedBody(decoded []byte, read int, limit int64) []byte {
	if int64(read) < limit {
		return decoded
	}
	return localTrimDecodedTail(localTrimPartialRune(decoded))
}

// localTrimPartialRune drops a byte sequence the byte limit cut in half. It runs
// on a body already decoded to UTF-8, so the incomplete tail is a character the
// limit split rather than one the page wrote.
func localTrimPartialRune(body []byte) []byte {
	for cut := 1; cut <= utf8.UTFMax && cut <= len(body); cut++ {
		tail := body[len(body)-cut:]
		if utf8.RuneStart(tail[0]) {
			if utf8.FullRune(tail) {
				return body
			}
			return body[:len(body)-cut]
		}
	}
	return body
}

// localReplacementRune is U+FFFD in UTF-8, which is what a charset decoder writes
// for a unit it cannot decode.
var localReplacementRune = []byte("\uFFFD")

// localTrimDecodedTail drops a trailing replacement character, the decoder's
// answer to a unit the limit cut. Only the tail is removed: one inside the text is
// the page's own.
func localTrimDecodedTail(decoded []byte) []byte {
	return bytes.TrimSuffix(decoded, localReplacementRune)
}

// localUnsupportedEncodingError reports a Content-Encoding the fetch has no
// decoder for. The bytes are left undecoded rather than handed on: a compressed
// body parsed as markup is binary in the answer, and the page's own text is not
// in it. It is classed as a body the fetcher cannot read, which is what a caller
// already answers for an image or an archive.
type localUnsupportedEncodingError struct {
	Encoding string
}

func (e localUnsupportedEncodingError) Error() string {
	return fmt.Sprintf("websearch: unsupported content type: the body is %q encoded and cannot be read", e.Encoding)
}

func (e localUnsupportedEncodingError) Unwrap() error { return abstract.ErrUnsupportedContentType }

// localDecompress wraps a reader with the decoder of one Content-Encoding. The
// caller closes what it gets back. An encoding the fetch asked for is decoded; one
// it did not ask for is reported, since nothing else can read those bytes.
func localDecompress(encoding string, body io.Reader) (io.ReadCloser, error) {
	switch name := strings.ToLower(strings.TrimSpace(encoding)); name {
	case "", "identity":
		return io.NopCloser(body), nil
	case "gzip", "x-gzip":
		return gzip.NewReader(body)
	case "deflate":
		// The header calls the encoding deflate, which the standard says is zlib
		// and which many servers still send as a raw stream. The two-byte zlib
		// header has to check out for the first reading; otherwise the bytes are
		// taken as raw deflate.
		buffered := bufio.NewReader(body)
		head, _ := buffered.Peek(2)
		if len(head) == 2 && head[0]&0x0f == 8 && (int(head[0])<<8|int(head[1]))%31 == 0 {
			return zlib.NewReader(buffered)
		}
		return flate.NewReader(buffered), nil
	case "br":
		// A brotli reader holds no resource to release, so its close is a no-op.
		return localBrotliReader{brotli.NewReader(body)}, nil
	default:
		return nil, localUnsupportedEncodingError{Encoding: name}
	}
}

// localBrotliReader gives the brotli reader the close every decoder in the chain
// offers, so the chain is closed the same way whichever encodings it holds.
type localBrotliReader struct {
	*brotli.Reader
}

func (localBrotliReader) Close() error { return nil }
