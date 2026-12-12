package helper

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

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
