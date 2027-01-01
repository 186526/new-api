package relay

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/186526/new-api/common"
	"github.com/gin-gonic/gin"
)

// Limit a single JSON document or SSE event, never the length of the stream.
const claudeReviewBufferLimit = 8 << 20

type claudeReviewWriter struct {
	gin.ResponseWriter
	rewrite     func([]byte) []byte
	pending     []byte
	stream      bool
	started     bool
	passthrough bool
	flushed     bool
	writeErr    error
}

func newClaudeReviewWriter(writer gin.ResponseWriter, rewrite func([]byte) []byte) *claudeReviewWriter {
	return &claudeReviewWriter{ResponseWriter: writer, rewrite: rewrite}
}

func (writer *claudeReviewWriter) Unwrap() http.ResponseWriter {
	return writer.ResponseWriter
}

func (writer *claudeReviewWriter) WriteHeader(status int) {
	if !writer.Written() {
		writer.passthrough = status != http.StatusOK
	}
	writer.ResponseWriter.WriteHeader(status)
}

func (writer *claudeReviewWriter) WriteHeaderNow() {
	writer.prepareHeaders()
	writer.ResponseWriter.WriteHeaderNow()
}

func (writer *claudeReviewWriter) prepareHeaders() {
	if writer.started {
		return
	}
	writer.started = true
	header := writer.Header()
	if writer.passthrough || writer.Status() != http.StatusOK {
		writer.passthrough = true
		return
	}
	mediaType := common.MediaTypeOf(header.Get("Content-Type"))
	writer.stream = mediaType == "text/event-stream"
	for _, encoding := range header.Values("Content-Encoding") {
		if encoding != "" && !strings.EqualFold(encoding, "identity") {
			writer.writeErr = errors.New("cannot review an encoded Claude response")
			return
		}
	}
	for _, key := range []string{"Content-Length", "ETag", "Content-MD5", "Digest", "Content-Digest", "Repr-Digest"} {
		header.Del(key)
	}
}

func (writer *claudeReviewWriter) WriteString(text string) (int, error) {
	return writer.Write([]byte(text))
}

func (writer *claudeReviewWriter) Write(data []byte) (int, error) {
	if writer.writeErr != nil || len(data) == 0 {
		return 0, writer.writeErr
	}
	writer.prepareHeaders()
	if writer.writeErr != nil {
		return 0, writer.writeErr
	}
	if writer.passthrough {
		return writer.send(data)
	}
	if writer.stream {
		return writer.writeSSE(data)
	}
	if len(data) > claudeReviewBufferLimit-len(writer.pending) {
		writer.writeErr = errors.New("Claude review document exceeds buffer limit")
		return 0, writer.writeErr
	}
	writer.pending = append(writer.pending, data...)
	if !bytes.HasSuffix(bytes.TrimSpace(data), []byte("}")) || !json.Valid(writer.pending) {
		return len(data), nil
	}
	// Some adapters settle immediately after Write, before the wrapper unwinds.
	result := writer.rewrite(writer.pending)
	writer.pending = nil
	writer.passthrough = true
	if !writer.Written() {
		writer.Header().Set("Content-Length", strconv.Itoa(len(result)))
	}
	if _, err := writer.send(result); err != nil {
		return 0, err
	}
	return len(data), nil
}

func (writer *claudeReviewWriter) send(data []byte) (int, error) {
	writer.flushed = false
	n, err := writer.ResponseWriter.Write(data)
	if err == nil && n != len(data) {
		err = io.ErrShortWrite
	}
	writer.writeErr = err
	return n, err
}

func (writer *claudeReviewWriter) writeSSE(data []byte) (int, error) {
	consumed := 0
	for len(data) > 0 {
		length := len(data)
		if newline := bytes.IndexByte(data, '\n'); newline >= 0 {
			length = newline + 1
		}
		if length > claudeReviewBufferLimit-len(writer.pending) {
			writer.writeErr = errors.New("Claude review event exceeds buffer limit")
			return consumed, writer.writeErr
		}
		writer.pending = append(writer.pending, data[:length]...)
		if reviewEventComplete(writer.pending) {
			event, err := writer.reviewEvent(writer.pending)
			writer.pending = writer.pending[:0]
			if err != nil {
				writer.writeErr = err
				return consumed, err
			}
			if _, err := writer.send(event); err != nil {
				return consumed, err
			}
		}
		consumed += length
		data = data[length:]
	}
	return consumed, nil
}

func reviewEventComplete(event []byte) bool {
	return bytes.HasSuffix(event, []byte("\n\n")) || bytes.HasSuffix(event, []byte("\n\r\n")) ||
		bytes.Equal(event, []byte("\n")) || bytes.Equal(event, []byte("\r\n"))
}

// Join data lines with LF as the SSE client does. Keep the usual single-line
// case on slices of the original frame, including its CRLF or LF terminator.
func (writer *claudeReviewWriter) reviewEvent(event []byte) ([]byte, error) {
	var start, end, offset int
	var combined bytes.Buffer
	var kind string
	for raw := range bytes.SplitSeq(event, []byte("\n")) {
		line := bytes.TrimSuffix(raw, []byte("\r"))
		if bytes.IndexByte(line, '\r') >= 0 {
			return nil, errors.New("invalid Claude review line ending")
		}
		if value, ok := bytes.CutPrefix(line, []byte("event:")); ok {
			kind = string(bytes.TrimPrefix(value, []byte(" ")))
		}
		if value, ok := bytes.CutPrefix(line, []byte("data:")); ok {
			value = bytes.TrimPrefix(value, []byte(" "))
			if start == 0 {
				end = offset + len(line)
				start = end - len(value)
			} else {
				if combined.Len() == 0 {
					combined.Write(event[start:end])
				}
				combined.WriteByte('\n')
				combined.Write(value)
			}
		}
		offset += len(raw) + 1
	}
	if start == 0 || kind == "error" {
		return event, nil
	}
	payload := event[start:end]
	if combined.Len() > 0 {
		payload = combined.Bytes()
	}
	if !json.Valid(payload) {
		return nil, errors.New("invalid Claude review event data")
	}
	updated := writer.rewrite(payload)
	if bytes.Equal(updated, payload) {
		return event, nil
	}
	suffix := event[end:]
	if combined.Len() > 0 {
		suffix = dropExtraReviewData(suffix)
	}
	return bytes.Join([][]byte{event[:start], updated, suffix}, nil), nil
}

// A rewritten payload is one compact JSON line. Keep all non-data fields.
func dropExtraReviewData(suffix []byte) []byte {
	result := make([]byte, 0, len(suffix))
	for line := range bytes.SplitAfterSeq(suffix, []byte("\n")) {
		if !bytes.HasPrefix(line, []byte("data:")) {
			result = append(result, line...)
		}
	}
	return result
}

func (writer *claudeReviewWriter) finish() error {
	if writer.writeErr == nil && len(writer.pending) > 0 {
		writer.writeErr = errors.New("unfinished Claude review response")
		writer.pending = nil
	}
	return writer.writeErr
}

func (writer *claudeReviewWriter) Flush() {
	_ = writer.FlushError()
}

// Keep partial events buffered across flushes. Complete events and keepalive
// comments are already at the downstream writer when the handler flushes.
func (writer *claudeReviewWriter) FlushError() error {
	if !writer.flushed && writer.writeErr == nil {
		writer.prepareHeaders()
		if writer.writeErr != nil {
			return writer.writeErr
		}
		writer.ResponseWriter.Flush()
		writer.flushed = true
		writer.writeErr = common.ResponseFlushError(writer.ResponseWriter)
	}
	return writer.writeErr
}
