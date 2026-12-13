package relay

import (
	"os"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
)

// TestMain gives the package the two process-wide settings every test shares.
// Redis is off because the package runs without a server, and the quota paths
// hand their cache update to a detached goroutine that outlives the request: a
// test that toggled the global in its cleanup would race with that read. This
// sets the package default once; relay_task_test.go and server_search_test.go
// still write common.RedisEnabled in per-test setup, which is now redundant.
func TestMain(m *testing.M) {
	gin.SetMode(gin.TestMode)
	common.RedisEnabled = false
	os.Exit(m.Run())
}
