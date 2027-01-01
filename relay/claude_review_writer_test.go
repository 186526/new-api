package relay

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/186526/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestClaudeReviewWriterJSONReadyBeforeFinish(t *testing.T) {
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	const original = `{"type":"message","content":[{"type":"text"}]}`
	const edited = `{"type":"message","content":[{"type":"text"}],"safeguard_results":[]}`
	writer := newClaudeReviewWriter(ctx.Writer, func(payload []byte) []byte {
		require.Equal(t, original, string(payload))
		return []byte(edited)
	})
	writer.Header().Set("Content-Type", "application/json; charset=utf-8")
	writer.Header().Set("Content-Length", strconv.Itoa(len(original)))
	writer.Header().Set("ETag", "unreviewed")
	writer.WriteHeader(http.StatusOK)
	for index := range len(original) {
		count, err := writer.WriteString(original[index : index+1])
		require.NoError(t, err)
		require.Equal(t, 1, count)
	}
	require.Equal(t, edited, recorder.Body.String())
	require.Empty(t, recorder.Header().Get("ETag"))
	require.Equal(t, strconv.Itoa(len(edited)), recorder.Header().Get("Content-Length"))
	require.NoError(t, writer.finish())
	require.Equal(t, edited, recorder.Body.String())
}

func TestClaudeReviewWriterSplitSSE(t *testing.T) {
	for _, delimiter := range []string{"\n", "\r\n"} {
		recorder := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(recorder)
		var received []string
		writer := newClaudeReviewWriter(ctx.Writer, func(payload []byte) []byte {
			received = append(received, string(payload))
			return bytes.Replace(payload, []byte("original"), []byte("reviewed"), 1)
		})
		writer.Header().Set("Content-Type", "text/event-stream")
		writer.Header().Set("Content-Length", "500")
		heartbeat := ": PING" + delimiter + delimiter
		_, err := writer.WriteString(heartbeat)
		require.NoError(t, err)
		writer.Flush()
		require.True(t, recorder.Flushed)
		require.Equal(t, heartbeat, recorder.Body.String())
		require.Empty(t, recorder.Header().Get("Content-Length"))
		input := strings.Join([]string{
			"event: future", "id: 5", `data:{"type":"future"}`, "",
			"event: message_delta", `data: {"type":"original"}`, "", "",
		}, delimiter)
		for _, part := range []byte(input) {
			count, err := writer.Write([]byte{part})
			require.NoError(t, err)
			require.Equal(t, 1, count)
			writer.Flush()
		}
		require.Equal(t, []string{`{"type":"future"}`, `{"type":"original"}`}, received)
		require.Equal(t, heartbeat+strings.Replace(input, "original", "reviewed", 1), recorder.Body.String())
		require.NoError(t, writer.finish())
	}
}

func TestClaudeReviewWriterBypass(t *testing.T) {
	for _, test := range []struct {
		name, mediaType, encoding, body string
		status                          int
	}{
		{"error", "application/json", "", `{"type":"error"}`, 400},
		{"compressed error", "application/json", "gzip", "not gzip", 500},
		{"server error", "text/event-stream", "", "event: error\ndata: {}\n\n", 200},
	} {
		t.Run(test.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(recorder)
			writer := newClaudeReviewWriter(ctx.Writer, func([]byte) []byte {
				t.Fatal("unexpected review")
				return nil
			})
			writer.Header().Set("Content-Type", test.mediaType)
			writer.Header().Set("Content-Encoding", test.encoding)
			writer.WriteHeader(test.status)
			for _, part := range []string{test.body[:1], test.body[1:]} {
				count, err := writer.WriteString(part)
				require.NoError(t, err)
				require.Equal(t, len(part), count)
			}
			require.NoError(t, writer.finish())
			require.NoError(t, writer.finish())
			require.Equal(t, test.body, recorder.Body.String())
			require.Equal(t, test.status, recorder.Code)
		})
	}
}

func TestClaudeReviewWriterMultilineData(t *testing.T) {
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	writer := newClaudeReviewWriter(ctx.Writer, func(payload []byte) []byte {
		require.JSONEq(t, `{"type":"message_delta","delta":{}}`, string(payload))
		return []byte(`{"type":"message_delta","delta":{"safeguard_results":[]}}`)
	})
	writer.Header().Set("Content-Type", "text/event-stream")
	_, err := writer.WriteString("event: message_delta\r\ndata: {\"type\":\"message_delta\",\r\nid: example\r\ndata:\"delta\":{}}\r\n\r\n")
	require.NoError(t, err)
	require.NoError(t, writer.finish())
	require.Equal(t, "event: message_delta\r\ndata: {\"type\":\"message_delta\",\"delta\":{\"safeguard_results\":[]}}\r\nid: example\r\n\r\n", recorder.Body.String())
}

func TestClaudeReviewWriterRejectsUnreviewableData(t *testing.T) {
	large := strings.Repeat(" ", claudeReviewBufferLimit)
	for _, test := range []struct {
		name, mediaType, encoding, body string
	}{
		{"compressed", "application/json", "gzip", "not gzip"},
		{"unfinished JSON", "", "", `{"type":`},
		{"unfinished event", "text/event-stream", "", "data: {}\n"},
		{"malformed", "text/event-stream", "", "data: invalid\n\n"},
		{"too large", "text/event-stream", "", "data: " + large + "{}\n\ndata: {}\n\n"},
		{"too large JSON", "application/json", "", large + "{}"},
	} {
		t.Run(test.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(recorder)
			writer := newClaudeReviewWriter(ctx.Writer, func([]byte) []byte {
				t.Fatal("unexpected review")
				return nil
			})
			writer.Header().Set("Content-Type", test.mediaType)
			writer.Header().Set("Content-Encoding", test.encoding)
			_, err := writer.WriteString(test.body)
			if err != nil {
				require.ErrorIs(t, writer.finish(), err)
			}
			require.Error(t, writer.finish())
			require.Empty(t, recorder.Body.String())
		})
	}
}

type reviewRefusingWriter struct {
	gin.ResponseWriter
	short bool
}

func (sink reviewRefusingWriter) Write(data []byte) (int, error) {
	if sink.short {
		return 1, nil
	}
	return sink.ResponseWriter.Write(data)
}

func (sink reviewRefusingWriter) FlushError() error { return io.ErrClosedPipe }

func TestClaudeReviewWriterReportsDeliveryErrors(t *testing.T) {
	for _, short := range []bool{true, false} {
		ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
		writer := newClaudeReviewWriter(reviewRefusingWriter{ResponseWriter: ctx.Writer, short: short}, bytes.Clone)
		writer.Header().Set("Content-Type", "text/event-stream")
		_, err := writer.WriteString("data: {}\n\n")
		want := io.ErrClosedPipe
		if short {
			want = io.ErrShortWrite
			require.ErrorIs(t, err, want)
		} else {
			require.NoError(t, err)
		}
		writer.Flush()
		require.ErrorIs(t, common.ResponseFlushError(writer), want)
		require.ErrorIs(t, writer.finish(), want)
		_, err = writer.WriteString("data: {}\n\n")
		require.ErrorIs(t, err, want)
	}
}
