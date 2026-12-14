package relay

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	"github.com/QuantumNous/new-api/relaykit/systemone"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBuildSystemOneRequestBodyPreservesUnknownFields(t *testing.T) {
	raw := []byte(`{
		"model":"jev-1.13",
		"state":{"ticket":"Checkout is broken."},
		"questions":{"is_bug":{"type":"noul","instructions":"Is this a defect?"}},
		"future_field":{"nested":true}
	}`)

	out, err := buildSystemOneRequestBody(raw, "jev-1.13", "oc/jev-1.13-free")
	require.NoError(t, err)

	var body map[string]any
	require.NoError(t, common.Unmarshal(out, &body))
	assert.Equal(t, "oc/jev-1.13-free", body["model"])
	require.Contains(t, body, "state")
	require.Contains(t, body, "questions")
	require.Contains(t, body, "future_field")

	state, ok := body["state"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "Checkout is broken.", state["ticket"])
}

func TestBuildSystemOneRequestBodyNoMappingKeepsRawBytes(t *testing.T) {
	raw := []byte(`{"model":"jev-1.13","state":"x","questions":{"q":{"type":"noul"}}}`)
	out, err := buildSystemOneRequestBody(raw, "jev-1.13", "jev-1.13")
	require.NoError(t, err)
	assert.Equal(t, raw, out)
}

func TestBuildSystemOneRequestBodyRejectsEmptyBody(t *testing.T) {
	_, err := buildSystemOneRequestBody(nil, "jev-1.13", "jev-1.13")
	require.Error(t, err)
}

func TestSystemOneUsageReadsUpstreamCounts(t *testing.T) {
	body := []byte(`{"model":"jev-1.13-free","answers":{"q":{"type":"noul","noul":0.89}},` +
		`"usage":{"input_tokens":274,"output_tokens":20,"cost":0}}`)

	usage := systemOneUsage(body)
	require.NotNil(t, usage)
	assert.Equal(t, 274, usage.PromptTokens)
	assert.Equal(t, 20, usage.CompletionTokens)
	assert.Equal(t, 294, usage.TotalTokens)
}

func TestSystemOneUsageWithoutCountsReturnsNil(t *testing.T) {
	assert.Nil(t, systemOneUsage([]byte(`{"answers":{}}`)))
	assert.Nil(t, systemOneUsage([]byte(`{"usage":{"input_tokens":0,"output_tokens":0}}`)))
	assert.Nil(t, systemOneUsage([]byte(`not json`)))
}

func TestRewriteSystemOneResponseUsesRequestedModelAndDropsAccountBlock(t *testing.T) {
	body := []byte(`{"model":"jev-1.13-free","answers":{"affordable":{"type":"noul","noul":0.99}},` +
		`"usage":{"input_tokens":397,"output_tokens":22,"cost":0,` +
		`"opencode":{"billing_source":"free","list_cost":0}}}`)

	rewritten := rewriteSystemOneResponse(body, "jev-1.13")

	var response map[string]any
	require.NoError(t, common.Unmarshal(rewritten, &response))
	assert.Equal(t, "jev-1.13", response["model"])

	usage, ok := response["usage"].(map[string]any)
	require.True(t, ok)
	require.NotContains(t, usage, "opencode")
	assert.EqualValues(t, 397, usage["input_tokens"])
	assert.EqualValues(t, 22, usage["output_tokens"])

	answers, ok := response["answers"].(map[string]any)
	require.True(t, ok)
	require.Contains(t, answers, "affordable")
}

func TestRewriteSystemOneResponseKeepsNonJSONBody(t *testing.T) {
	body := []byte(`not json`)
	assert.Equal(t, body, rewriteSystemOneResponse(body, "jev-1.13"))
}

func TestRewriteSystemOneResponseKeepsModelWhenRequestedNameMissing(t *testing.T) {
	rewritten := rewriteSystemOneResponse([]byte(`{"model":"jev-1.13-free"}`), "")

	var response map[string]any
	require.NoError(t, common.Unmarshal(rewritten, &response))
	assert.Equal(t, "jev-1.13-free", response["model"])
}

// refusingDecisionWriter commits the headers, refuses the decision body the way
// a client that disconnected does, and accepts anything written after it so a
// frame appended to the application/json body would be visible.
type refusingDecisionWriter struct {
	*httptest.ResponseRecorder
	writes   int
	accepted strings.Builder
}

func (w *refusingDecisionWriter) Write(p []byte) (int, error) {
	w.writes++
	if w.writes == 1 {
		return 0, io.ErrClosedPipe
	}
	return w.accepted.Write(p)
}

func (w *refusingDecisionWriter) WriteString(s string) (int, error) { return w.Write([]byte(s)) }

func (w *refusingDecisionWriter) WriteHeaderNow() {}

func (w *refusingDecisionWriter) Status() int { return w.ResponseRecorder.Code }

func (w *refusingDecisionWriter) Size() int { return w.ResponseRecorder.Body.Len() }

func (w *refusingDecisionWriter) Written() bool { return w.ResponseRecorder.Code != 0 }

func (*refusingDecisionWriter) Flush() {}

func (*refusingDecisionWriter) CloseNotify() <-chan bool { return make(chan bool) }

func (*refusingDecisionWriter) Pusher() http.Pusher { return nil }

func (*refusingDecisionWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return nil, nil, errors.New("hijacking is not supported")
}

// TestSystemOneHelperReportsNoFailureWhenTheDecisionCannotBeWritten pins the
// result of a decision the upstream produced and billed but whose bytes never
// reached the client. The headers are committed before the body write, so
// returning an error here would make the controller count a healthy channel as
// a failed sample and append an SSE error frame to an application/json
// response. Both consequences follow from the nil result: the controller reads
// it as a success (service.MarkRequestPolicySuccess) and writeRelayErrorFrame
// only runs for a non-nil error. The frame itself is written by
// controller/relay.go, which imports this package, so the frame assertion here
// is that no second write was attempted on the body.
func TestSystemOneHelperReportsNoFailureWhenTheDecisionCannotBeWritten(t *testing.T) {
	initSystemOneBillingTest(t)

	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(writer, `{"model":"jev-upstream","answers":{"q":{"type":"noul","noul":0.9}},`+
			`"usage":{"input_tokens":11,"output_tokens":2}}`)
	}))
	t.Cleanup(upstream.Close)

	c, info, _ := prepareSystemOneBillingTest(t, upstream.URL, context.Background())
	body := &refusingDecisionWriter{ResponseRecorder: httptest.NewRecorder()}
	c.Writer = body

	apiErr := SystemOneHelper(c, info)

	require.Nil(t, apiErr, "a decision that was produced and billed is not a failed request")
	assert.Equal(t, http.StatusOK, body.ResponseRecorder.Code, "the upstream status was committed before the write")
	assert.Equal(t, 1, body.writes, "the handler wrote the body again after the write failed")
	assert.Empty(t, body.accepted.String(), "an SSE error frame was appended to the application/json body")
	assert.Equal(t, perfmetrics.OutcomeSuccess,
		perfmetrics.ClassifyRelayOutcome(context.Background(), info, apiErr),
		"a healthy channel was recorded as a failed sample")
}

// zstdStreamDecoderGoroutines counts the goroutines a zstd stream decoder
// started. A decoder with the default concurrency starts one reader and two
// block decoders, which outlive a read that is still waiting on the upstream.
func zstdStreamDecoderGoroutines() int {
	buffer := make([]byte, 1<<20)
	size := runtime.Stack(buffer, true)
	return strings.Count(string(buffer[:size]), "startStreamDecoder")
}

// TestReadSystemOneUpstreamBodyDecodesZstdOnTheCallingGoroutine pins the
// decoder's concurrency of one. With the default, one response holds three
// decoder goroutines for as long as the upstream body is still arriving.
func TestReadSystemOneUpstreamBodyDecodesZstdOnTheCallingGoroutine(t *testing.T) {
	reader, writer := io.Pipe()
	response := &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: reader}
	response.Header.Set("Content-Encoding", "zstd")

	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = readSystemOneUpstreamBody(response)
	}()

	// The four magic bytes of a zstd frame are consumed before the decoder can
	// need more, and a decoder with the default concurrency spawns its stream
	// goroutines before it reads them, so a completed write means they are
	// running if the option is missing.
	_, err := writer.Write([]byte{0x28, 0xb5, 0x2f, 0xfd})
	require.NoError(t, err)
	assert.Equal(t, 0, zstdStreamDecoderGoroutines(),
		"the zstd response decoder started stream goroutines")

	_ = writer.CloseWithError(io.ErrClosedPipe)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the bounded read did not return after the upstream body ended")
	}
}

// countingBody reports how many bytes the reader pulled, so a ceiling on the
// arriving stream is observable by what it refuses to read rather than by the
// error alone.
type countingBody struct {
	reader io.Reader
	read   int64
}

func (b *countingBody) Read(p []byte) (int, error) {
	n, err := b.reader.Read(p)
	b.read += int64(n)
	return n, err
}

// skippableZstdFrames builds frames the zstd format lets a decoder skip
// wholesale. They carry no answer bytes, so only the ceiling on the arriving
// stream bounds how many of them are read; 64 MiB is twice the response
// ceiling of the contract.
func skippableZstdFrames(total int) []byte {
	const framePayload = 8 << 20
	frame := make([]byte, 8)
	frame[0], frame[1], frame[2], frame[3] = 0x50, 0x2a, 0x4d, 0x18
	size := uint32(framePayload)
	frame[4], frame[5], frame[6], frame[7] = byte(size), byte(size>>8), byte(size>>16), byte(size>>24)
	payload := make([]byte, framePayload)

	body := make([]byte, 0, (total/framePayload)*(len(frame)+len(payload)))
	for written := 0; written < total; written += len(frame) + len(payload) {
		body = append(body, frame...)
		body = append(body, payload...)
	}
	return body
}

// tailEOFReader reports io.EOF on the read that delivers the last byte instead
// of on a following empty read. Both shapes are legal for an io.Reader, and a
// chunked upstream body or a bufio-wrapped stream can hand back the end
// together with data, which is the read a ceiling must refuse.
type tailEOFReader struct{ data []byte }

func (r *tailEOFReader) Read(p []byte) (int, error) {
	if len(r.data) == 0 {
		return 0, io.EOF
	}
	n := copy(p, r.data)
	r.data = r.data[n:]
	if len(r.data) == 0 {
		return n, io.EOF
	}
	return n, nil
}

// TestCappedReaderRefusesTheReadThatSpendsTheLastByte pins the reader's answer
// when the read that spends the one-byte reserve also carries io.EOF. A body of
// maxResponseBytes+1 bytes ends on exactly that read, and the budget, not the
// error that marks the end, is what separates it from a body at the ceiling:
// answering io.EOF here reports the larger body as complete, so a decoder that
// finishes at the boundary never asks again and the extra byte is admitted.
func TestCappedReaderRefusesTheReadThatSpendsTheLastByte(t *testing.T) {
	const maxResponseBytes = systemone.MaxRequestBodyBytes
	reader := &cappedReader{
		reader:    &tailEOFReader{data: bytes.Repeat([]byte("x"), maxResponseBytes+1)},
		remaining: maxResponseBytes + 1,
	}

	_, err := reader.Read(make([]byte, maxResponseBytes+1))

	assert.ErrorIs(t, err, errSystemOneResponseTooLarge,
		"the read that spent the last reserve byte was accepted")
}

// TestCappedReaderEndsABodyAtTheCeilingOnEOF pins that a body of exactly
// maxResponseBytes still passes: it spends at most maxResponseBytes of the
// budget, so the reserve is never touched and the upstream's own EOF ends it
// unchanged.
func TestCappedReaderEndsABodyAtTheCeilingOnEOF(t *testing.T) {
	const maxResponseBytes = systemone.MaxRequestBodyBytes
	reader := &cappedReader{
		reader:    &tailEOFReader{data: bytes.Repeat([]byte("x"), maxResponseBytes)},
		remaining: maxResponseBytes + 1,
	}

	read, err := io.ReadAll(reader)

	require.NoError(t, err, "a body of exactly the ceiling was refused")
	assert.Len(t, read, maxResponseBytes, "a body of exactly the ceiling lost bytes")
	assert.Equal(t, int64(1), reader.remaining, "the reserve was spent on a body at the ceiling")
}

// gzipStoredBody builds a gzip stream of exactly totalSize bytes around one
// answer. Stored blocks keep the payload verbatim, and the encoded length is
// measured and corrected rather than derived: the encoder's last block is
// shorter than a full one, so the length is not a closed formula.
func gzipStoredBody(t *testing.T, answer []byte, totalSize int) []byte {
	t.Helper()

	encode := func(decoded int) []byte {
		var buffer bytes.Buffer
		writer, err := gzip.NewWriterLevel(&buffer, gzip.NoCompression)
		require.NoError(t, err)
		_, err = writer.Write(answer)
		require.NoError(t, err)
		padding := bytes.Repeat([]byte(" "), 1<<10)
		for remaining := decoded - len(answer); remaining > 0; remaining -= min(remaining, len(padding)) {
			_, err := writer.Write(padding[:min(remaining, len(padding))])
			require.NoError(t, err)
		}
		require.NoError(t, writer.Close())
		return buffer.Bytes()
	}

	decoded := totalSize - 25
	body := encode(decoded)
	for attempt := 0; attempt < 4 && len(body) != totalSize; attempt++ {
		decoded += totalSize - len(body)
		body = encode(decoded)
	}
	require.Len(t, body, totalSize, "no payload length makes a gzip body of this size")
	return body
}

// TestReadSystemOneUpstreamBodyRefusesOneByteOverTheCeiling pins the arriving
// ceiling on a compressed body one byte over it. The decoded answer is small,
// so only the bound on the arriving stream can refuse the body, and a gzip
// stream can end on the very read that spends the reserve. A body of exactly
// the ceiling must still pass through the same path.
func TestReadSystemOneUpstreamBodyRefusesOneByteOverTheCeiling(t *testing.T) {
	const maxResponseBytes = systemone.MaxRequestBodyBytes
	answer := []byte(`{"model":"jev-1.13","answers":{"q":{"type":"noul","noul":0.9}}}`)

	readBody := func(body []byte) ([]byte, error) {
		response := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{},
			Body:       io.NopCloser(&tailEOFReader{data: body}),
		}
		response.Header.Set("Content-Encoding", "gzip")
		return readSystemOneUpstreamBody(response)
	}

	payload, err := readBody(gzipStoredBody(t, answer, maxResponseBytes+1))

	assert.ErrorIs(t, err, errSystemOneResponseTooLarge, "a compressed body one byte over the ceiling was accepted")
	assert.Nil(t, payload)

	payload, err = readBody(gzipStoredBody(t, answer, maxResponseBytes))

	require.NoError(t, err, "a compressed body of exactly the ceiling was refused")
	require.GreaterOrEqual(t, len(payload), len(answer))
	assert.Equal(t, answer, payload[:len(answer)], "the answer of a body at the ceiling did not decode")
}

// TestReadSystemOneUpstreamBodyBoundsTheArrivingStream pins the ceiling that
// applies before decompression. A zstd body can be arbitrarily longer than the
// answer it decodes to, and a decoder reads all of it before reporting the
// decoded size, so the arriving stream needs its own bound.
func TestReadSystemOneUpstreamBodyBoundsTheArrivingStream(t *testing.T) {
	body := &countingBody{reader: strings.NewReader(string(skippableZstdFrames(64 << 20)))}
	response := &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(body)}
	response.Header.Set("Content-Encoding", "zstd")

	_, err := readSystemOneUpstreamBody(response)

	require.Error(t, err, "a body twice the response ceiling was accepted")
	limit := int64(32<<20) + 64<<10
	assert.LessOrEqual(t, body.read, limit, "the decoder read past the ceiling on the arriving body")
}
