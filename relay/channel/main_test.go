package channel

import (
	"os"
	"testing"

	"github.com/gin-gonic/gin"
)

// TestMain pins the gin mode for the package. Several tests run in parallel and
// build a gin context, and gin's mode is a process global: a test calling
// SetMode while a sibling reads it through CreateTestContext is a data race.
// Writing it once here, before any test goroutine exists, is the only write.
func TestMain(m *testing.M) {
	gin.SetMode(gin.TestMode)
	os.Exit(m.Run())
}
