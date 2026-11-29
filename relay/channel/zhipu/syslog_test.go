package zhipu

import (
	"bytes"
	"testing"

	"github.com/gin-gonic/gin"
)

// captureSysLog redirects the server log for the duration of a test and
// returns the buffer the adaptor writes into.
func captureSysLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	previousWriter, previousErrorWriter := gin.DefaultWriter, gin.DefaultErrorWriter
	var output bytes.Buffer
	gin.DefaultWriter, gin.DefaultErrorWriter = &output, &output
	t.Cleanup(func() {
		gin.DefaultWriter, gin.DefaultErrorWriter = previousWriter, previousErrorWriter
	})
	return &output
}
