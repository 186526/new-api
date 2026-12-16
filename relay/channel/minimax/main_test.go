package minimax

import (
	"os"
	"testing"

	"github.com/gin-gonic/gin"
)

// TestMain pins the gin mode for the package. The tests run in parallel and
// build gin contexts, and gin's mode is a process global, so it is set once
// here before any test goroutine exists; the remaining in-test calls are all on
// sequential tests and rewrite the same value.
func TestMain(m *testing.M) {
	gin.SetMode(gin.TestMode)
	os.Exit(m.Run())
}
