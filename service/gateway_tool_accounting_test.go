package service

import (
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/gatewaypolicy"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestGatewayBudgetSelectedToolGroup(t *testing.T) {
	for _, parent := range []int{0, 200} {
		ctx := gatewayBudgetFixture(t, gatewaypolicy.Limit{Group: "original", Round: parent},
			gatewaypolicy.Limit{Group: "selected", Round: 60})
		chat, tool := budgetRelayInfo(), budgetRelayInfo()
		chat.Billing = &BillingSession{relayInfo: chat, funding: &WalletFunding{}}
		raw := []byte(`{"max_tokens":10}`)
		require.Nil(t, GuardGatewayBudgetPayload(ctx, chat, raw))
		tool.UsingGroup = "selected"
		tool.PriceData.UsePrice = true
		tool.PriceData.QuotaToPreConsume = 25
		search := &ServerSearchQuota{rounds: []textCharge{{summary: textQuotaSummary{Quota: 36}}}}
		require.NotNil(t, GuardGatewayBudgetTool(ctx.Copy(), chat, tool, search))
		tool.PriceData.QuotaToPreConsume = 0
		require.Nil(t, GuardGatewayBudgetTool(ctx.Copy(), chat, tool, search))
		require.NotNil(t, GuardGatewayBudgetPayload(ctx, chat, raw))
		chat.Billing.Refund(ctx)
	}
}

func TestGatewayBudgetFreeToolRequiresSharedScope(t *testing.T) {
	ctx := gatewayBudgetFixture(t, gatewaypolicy.Limit{Group: "selected", Session: 60})
	chat, tool := budgetRelayInfo(), budgetRelayInfo()
	chat.PriceData.FreeModel, chat.PriceData.GroupRatioInfo.GroupRatio, chat.PriceData.QuotaToPreConsume = true, 0, 0
	tool.PriceData, tool.UsingGroup = chat.PriceData, "selected"
	search := &ServerSearchQuota{}
	require.NotNil(t, GuardGatewayBudgetTool(ctx.Copy(), chat, tool, search))
	ctx.Set("gateway_scoped_session", "shared")
	common.RedisEnabled = false
	require.NotNil(t, GuardGatewayBudgetTool(ctx.Copy(), chat, tool, search))
	common.RedisEnabled = true
	require.Nil(t, GuardGatewayBudgetTool(ctx.Copy(), chat, tool, search))
	require.NotNil(t, chat.Billing)
	require.Zero(t, chat.Billing.GetPreConsumedQuota())
	chat.Billing.Refund(ctx)
}

func TestGatewayBudgetExternalInputPricing(t *testing.T) {
	info := budgetRelayInfo()
	raw := []byte(`{"previous_response_id":"remote","max_tokens":10}`)
	for _, expression := range []string{`len < 10 ? tier("fixed",fixed(0)) : tier("tokens", p * 5)`, `tier("fixed",fixed(0))`} {
		info.TieredBillingSnapshot = &billingexpr.BillingSnapshot{ExprString: expression, ExprHash: billingexpr.ExprHashString(expression), QuotaPerUnit: common.QuotaPerUnit, GroupRatio: 1}
		_, err := gatewayMaximum(info, raw)
		require.Equal(t, expression == `tier("fixed",fixed(0))`, err == nil)
	}
}

func TestGatewaySearchAccounting(t *testing.T) {
	for _, path := range []string{"backfill", "server"} {
		t.Run(path, func(t *testing.T) {
			truncate(t)
			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			ctx.Request = httptest.NewRequest("POST", "/v1/messages", nil)
			chat := budgetRelayInfo()
			chat.StartTime, chat.RelayFormat, chat.OriginModelName = time.Now(), types.RelayFormatClaude, "claude-test"
			chat.ChannelMeta = &relaycommon.ChannelMeta{ChannelId: 31}
			seedUser(t, chat.UserId, 500)
			seedChannel(t, 31)
			seedChannel(t, 32)
			require.Nil(t, PreConsumeBilling(ctx, 30, chat))
			usage := &dto.Usage{PromptTokens: 10, TotalTokens: 10}
			search := &ServerSearchQuota{}
			tool := &relaycommon.RelayInfo{OriginModelName: constant.ToolsSearchModel}
			search.AddTool(tool, 20, 32)
			search.AddCall(tool, ServerToolCall{Tool: "web_search", Channel: 32, Quota: 20})
			if path == "backfill" {
				common.SetContextKey(ctx, constant.ContextKeyClientSearchBackfill, search)
				PostTextConsumeQuota(ctx, chat, usage, nil)
			} else {
				require.NoError(t, search.AddRound(ctx, chat, usage))
				search.Post(ctx, chat)
			}
			require.Equal(t, 470, getUserQuota(t, chat.UserId))
			require.EqualValues(t, 10, getChannelUsedQuota(t, 31))
			require.EqualValues(t, 20, getChannelUsedQuota(t, 32))
			require.EqualValues(t, 1, countLogs(t))
			require.Equal(t, 30, getLastLog(t).Quota)
		})
	}
}
