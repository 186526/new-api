package minimax

import (
	"os"
	"testing"

	"github.com/gin-gonic/gin"
)

// TestMain pins the gin mode for the package. The tests run in parallel and
// build gin contexts, and gin's mode is a process global, so it is written once
// here before any test goroutine exists and never by a test.
func TestMain(m *testing.M) {
	gin.SetMode(gin.TestMode)
	os.Exit(m.Run())
}
