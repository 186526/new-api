package helper

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"

	"github.com/gin-gonic/gin"
)

// discardResponseWriter accepts every write and keeps nothing, so a benchmark
// measures the helper's own work instead of copying the frame into a recorder.
type discardResponseWriter struct {
	gin.ResponseWriter
	size int
}

func (w *discardResponseWriter) Write(p []byte) (int, error) {
	w.size += len(p)
	return len(p), nil
}

func (w *discardResponseWriter) WriteString(s string) (int, error) {
	w.size += len(s)
	return len(s), nil
}

func (w *discardResponseWriter) Flush() {}

// BenchmarkStringDataLargeFrame measures one forwarded chunk through the write
// path the OpenAI adaptor uses. A chunk an upstream sends can be a multi-megabyte
// image or audio delta, and the write helper must not parse it a second time.
func BenchmarkStringDataLargeFrame(b *testing.B) {
	gin.SetMode(gin.TestMode)
	payload := `{"id":"chunk","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"content":"` +
		strings.Repeat("x", 1<<20) + `"}}]}`
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	c.Writer = &discardResponseWriter{ResponseWriter: c.Writer}

	b.SetBytes(int64(len(payload)))
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if err := StringData(c, payload); err != nil {
			b.Fatal(err)
		}
	}
}

// claudeDeltaBenchContext is a stream context the Claude benchmarks write into.
func claudeDeltaBenchContext(b *testing.B) *gin.Context {
	b.Helper()
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	c.Writer = &discardResponseWriter{ResponseWriter: c.Writer}
	return c
}

// claudeDeltaBenchFrame is one content_block_delta of roughly a hundred bytes,
// the shape a Claude stream repeats for every token group.
const claudeDeltaBenchFrame = `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"a short piece of the answer"}}`

// BenchmarkClaudeChunkData measures one Claude delta frame through the write
// path. The frame reaches the client, so the write must not parse it to decide a
// failure that did not happen.
func BenchmarkClaudeChunkData(b *testing.B) {
	c := claudeDeltaBenchContext(b)
	resp := dto.ClaudeResponse{Type: "content_block_delta"}

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if err := ClaudeChunkData(c, resp, claudeDeltaBenchFrame); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkClaudeDeltaStream measures a whole stream of Claude delta frames, the
// cost a long answer pays per token group.
func BenchmarkClaudeDeltaStream(b *testing.B) {
	c := claudeDeltaBenchContext(b)
	resp := dto.ClaudeResponse{Type: "content_block_delta"}

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		for range 200 {
			if err := ClaudeChunkData(c, resp, claudeDeltaBenchFrame); err != nil {
				b.Fatal(err)
			}
		}
	}
}
