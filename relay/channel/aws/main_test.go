package aws

import (
	"os"
	"testing"

	"github.com/gin-gonic/gin"
)

// TestMain pins the gin mode for the package. gin's mode is a process global,
// so it is written once here before any test goroutine exists; a parallel test
// that wrote it would race with every sibling building a gin context.
func TestMain(m *testing.M) {
	gin.SetMode(gin.TestMode)
	os.Exit(m.Run())
}
