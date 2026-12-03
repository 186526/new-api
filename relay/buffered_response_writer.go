package relay

import (
	"bytes"
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
)

// bufferedResponseWriter captures what a handler writes instead of sending it,
// so the caller can convert or inspect the answer before it reaches the client.
// A limit above zero caps the buffered body; zero leaves it unbounded.
type bufferedResponseWriter struct {
	gin.ResponseWriter
	buffer bytes.Buffer
	header http.Header
	status int
	size   int
	limit  int
}

func (w *bufferedResponseWriter) Header() http.Header               { return w.header }
func (w *bufferedResponseWriter) Status() int                       { return w.status }
func (w *bufferedResponseWriter) Size() int                         { return w.size }
func (w *bufferedResponseWriter) Written() bool                     { return w.size > 0 }
func (w *bufferedResponseWriter) WriteHeaderNow()                   {}
func (w *bufferedResponseWriter) Flush()                            {}
func (w *bufferedResponseWriter) WriteHeader(status int)            { w.status = status }
func (w *bufferedResponseWriter) Bytes() []byte                     { return w.buffer.Bytes() }
func (w *bufferedResponseWriter) WriteString(v string) (int, error) { return w.Write([]byte(v)) }
func (w *bufferedResponseWriter) Write(value []byte) (int, error) {
	if w.limit > 0 && len(value) > w.limit-w.size {
		return 0, errors.New("buffered reply exceeds the size limit")
	}
	written, err := w.buffer.Write(value)
	w.size += written
	return written, err
}

func newBufferedResponseWriter(underlying gin.ResponseWriter, limit int) *bufferedResponseWriter {
	return &bufferedResponseWriter{
		ResponseWriter: underlying,
		header:         make(http.Header),
		status:         http.StatusOK,
		limit:          limit,
	}
}
