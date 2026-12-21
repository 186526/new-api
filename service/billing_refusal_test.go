package service

import (
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A refusal must report the balance the reservation draws from. Under region
// leases the wallet row keeps the whole unspent balance, so reporting it puts a
// non-zero number beside a refusal for lack of quota — the shape of a report
// that had the lease at zero and the wallet at ¥132.
func TestAWalletRefusalReportsTheLeaseNotTheWallet(t *testing.T) {
	truncate(t)
	seedUser(t, 7001, 5000000)

	server := miniredis.RunT(t)
	previousRDB, previousRedis := common.RDB, common.RedisEnabled
	previousRole, previousRegion, previousLease := common.ServerRole, common.Region, common.RegionLeaseEnabled
	common.RDB = redis.NewClient(&redis.Options{Addr: server.Addr()})
	common.RedisEnabled = true
	common.ServerRole = common.ServerRoleProxy
	common.Region = "rbx1"
	common.RegionLeaseEnabled = true
	t.Cleanup(func() {
		_ = common.RDB.Close()
		common.RDB, common.RedisEnabled = previousRDB, previousRedis
		common.ServerRole, common.Region, common.RegionLeaseEnabled = previousRole, previousRegion, previousLease
	})

	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)

	apiErr := insufficientWalletError(ctx, 7001)
	require.NotNil(t, apiErr)
	assert.Contains(t, apiErr.Error(), logger.FormatQuota(0),
		"the lease holds nothing, and the wallet's 5,000,000 must not be reported as spendable")
	assert.NotContains(t, apiErr.Error(), logger.FormatQuota(5000000))

	server.HSet("region:rbx1:user:"+strconv.Itoa(7001), "Available", "123")
	assert.Contains(t, insufficientWalletError(ctx, 7001).Error(), logger.FormatQuota(123))
}
