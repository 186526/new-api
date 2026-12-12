package relay

import (
	"os"
	"testing"

	"github.com/QuantumNous/new-api/common"
)

// TestMain turns Redis off once for the whole package. Individual fixtures used
// to flip common.RedisEnabled around their own bodies, but a settlement
// goroutine (model.IncreaseUserQuota -> cacheIncrUserQuota) outlives the test
// that started it and reads the flag after the fixture restored it, which -race
// reports as a data race in whichever test runs next.
func TestMain(m *testing.M) {
	common.RedisEnabled = false
	os.Exit(m.Run())
}
