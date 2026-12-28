package service

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/186526/new-api/common"
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/relaykit/types"
	"github.com/186526/new-api/setting/operation_setting"
	hosttypes "github.com/186526/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestEmptyFailurePreservesToolOnlyBilling(t *testing.T) {
	const tool = "partial_failure_tool"
	operation_setting.SetToolPriceForTest(tool, 4)
	t.Cleanup(func() { operation_setting.DeleteToolPriceForTest(tool) })
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	info := &relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{},
		StartTime:   time.Now(), IsStream: true, RelayFormat: types.RelayFormatClaude, OriginModelName: "claude-test",
		PriceData:          hosttypes.PriceData{ModelRatio: 1, GroupRatioInfo: hosttypes.GroupRatioInfo{GroupRatio: 1}},
		StreamStatus:       relaycommon.NewStreamStatus(),
		ResponsesUsageInfo: &relaycommon.ResponsesUsageInfo{BuiltInTools: map[string]*relaycommon.BuildInToolInfo{tool: {CallCount: 1}}},
	}
	info.StreamStatus.RequireProtocolTerminal()
	info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonEOF, nil)
	usage := &dto.Usage{PromptTokens: 10, TotalTokens: 10}
	toolPrice := common.QuotaFromFloat(4 * common.QuotaPerUnit / 1000)
	require.Equal(t, toolPrice+10, priceTextCharge(ctx, info, usage).summary.Quota)
	info.ChannelSetting.NoChargeEmptyFailure = true
	require.Equal(t, toolPrice, priceTextCharge(ctx, info, usage).summary.Quota)
	info.StreamStatus.MarkOutputDelivered()
	require.Equal(t, toolPrice+10, priceTextCharge(ctx, info, usage).summary.Quota)
}
