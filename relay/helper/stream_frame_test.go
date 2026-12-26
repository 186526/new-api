package helper

import (
	"io"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestWriteStreamFramePreservesNewlines(t *testing.T) {
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Writer.Header().Set("Cache-Control", "private")
	require.NoError(t, WriteStreamFrame(ctx, "first\r\nsecond\nthird\r"))
	require.NoError(t, ResponseChunkData(ctx, dto.ResponsesStreamResponse{Type: "response.completed"}, "{}"))
	require.Equal(t, "data: first\\r\nsecond\nthird\\r\n\nevent: response.completed\ndata: {}\n\n", recorder.Body.String())
	require.True(t, recorder.Flushed)
	require.Equal(t, "private", recorder.Header().Get("Cache-Control"))
	require.Equal(t, "text/event-stream", recorder.Header().Get("Content-Type"))
}

type shortFrameWriter struct {
	gin.ResponseWriter
	failOn int
}

func (writer *shortFrameWriter) Write(data []byte) (int, error) {
	writer.failOn--
	if writer.failOn == 0 {
		return len(data) - 1, nil
	}
	return writer.ResponseWriter.Write(data)
}

func TestWriteStreamFrameRefusesShortWrite(t *testing.T) {
	for _, failOn := range []int{1, 2} {
		recorder := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(recorder)
		ctx.Writer = &shortFrameWriter{ResponseWriter: ctx.Writer, failOn: failOn}
		require.ErrorIs(t, WriteStreamFrame(ctx, "[DONE]"), io.ErrShortWrite)
		require.False(t, recorder.Flushed)
	}
}
