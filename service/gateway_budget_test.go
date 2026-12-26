package service

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service/gatewaybudget"
	"github.com/QuantumNous/new-api/setting/gatewaypolicy"
	hosttypes "github.com/QuantumNous/new-api/types"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/require"
)

func gatewayBudgetFixture(t *testing.T, limits ...gatewaypolicy.Limit) *gin.Context {
	t.Helper()
	server := miniredis.RunT(t)
	oldClient, enabled, policy := common.RDB, common.RedisEnabled, gatewaypolicy.Get()
	common.RDB = redis.NewClient(&redis.Options{Addr: server.Addr()})
	common.RedisEnabled = true
	gatewaypolicy.Publish(gatewaypolicy.Policy{Enabled: true, Limits: limits})
	t.Cleanup(func() {
		gatewaypolicy.Publish(policy)
		_ = common.RDB.Close()
		common.RDB, common.RedisEnabled = oldClient, enabled
	})
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
	c.Set("group", "original")
	c.Set("token_id", 27)
	c.Set(common.RequestIdKey, "main")
	return c
}

func budgetRelayInfo() *relaycommon.RelayInfo {
	info := &relaycommon.RelayInfo{
		UserId: 7431, TokenId: 27, RequestId: "main", IsPlayground: true, ForcePreConsume: true,
		Request:   &dto.GeneralOpenAIRequest{Model: "budget", MaxTokens: common.GetPointer(uint(10))},
		PriceData: hosttypes.PriceData{ModelRatio: 1, CompletionRatio: 2, QuotaToPreConsume: 10, GroupRatioInfo: hosttypes.GroupRatioInfo{GroupRatio: 1}},
	}
	info.UserSetting.BillingPreference = "wallet_only"
	return info
}

func TestGatewayBudgetChildWithoutLimits(t *testing.T) {
	parent := gatewayBudgetFixture(t)
	first, second := parent.Copy(), parent.Copy()
	BeginGatewayBudgetChild(first)
	BeginGatewayBudgetChild(second)
	require.Equal(t, "main", parent.GetString(common.RequestIdKey))
	require.NotEmpty(t, first.GetString(common.RequestIdKey))
	require.NotEqual(t, "main", first.GetString(common.RequestIdKey))
	require.NotEqual(t, first.GetString(common.RequestIdKey), second.GetString(common.RequestIdKey))
}

func TestGatewayBudgetFreeToPaidSubscription(t *testing.T) {
	setupSubscriptionSettleTables(t)
	seedUser(t, 7431, 500)
	c := gatewayBudgetFixture(t, gatewaypolicy.Limit{Round: 100})
	info := budgetRelayInfo()
	info.UserSetting.BillingPreference = "subscription_only"
	info.PriceData.FreeModel = true
	info.PriceData.GroupRatioInfo.GroupRatio = 0
	info.PriceData.QuotaToPreConsume = 0
	info.TieredBillingSnapshot = &billingexpr.BillingSnapshot{BillingMode: "tiered_expr", EstimatedQuotaBeforeGroup: 20}
	require.Nil(t, PreConsumeGatewayBilling(c, info, []byte(`{"max_tokens":10}`)))
	hold := info.Billing.(*BillingSession).budget
	info.PriceData.GroupRatioInfo.GroupRatio = 1
	require.NotNil(t, PrepareTieredBillingForSelectedGroup(c, info))
	require.Equal(t, 500, getUserQuota(t, info.UserId))
	sub := seedSubscriptionPlanAndInstance(t, info.UserId, 100, 0, false, time.Hour)
	require.Nil(t, PrepareTieredBillingForSelectedGroup(c, info))
	require.Same(t, hold, info.Billing.(*BillingSession).budget)
	require.Equal(t, BillingSourceSubscription, info.BillingSource)
	require.Equal(t, int64(20), getSubscriptionUsed(t, sub.Id))
	require.NoError(t, info.Billing.Settle(15))
	require.Equal(t, int64(15), getSubscriptionUsed(t, sub.Id))
	require.Equal(t, 500, getUserQuota(t, info.UserId))
}

type budgetRefundGate struct {
	WalletFunding
	entered, release chan struct{}
	err              error
}

func (gate *budgetRefundGate) Refund() error {
	close(gate.entered)
	<-gate.release
	return gate.err
}

func TestGatewayBudgetPendingRefund(t *testing.T) {
	c := gatewayBudgetFixture(t, gatewaypolicy.Limit{Round: 100})
	info := budgetRelayInfo()
	scope := gatewayScope(c, info)
	hold := &gatewayHold{reservation: gatewaybudget.New(common.RDB, scope)}
	require.NoError(t, hold.reserve(t.Context(), 60))
	funding := &budgetRefundGate{entered: make(chan struct{}), release: make(chan struct{}), err: model.ErrWalletQuotaLimitExceeded}
	session := &BillingSession{relayInfo: info, budget: hold, funding: funding, preConsumedQuota: 10, tokenConsumed: 10}
	session.Refund(c)
	select {
	case <-funding.entered:
	case <-time.After(time.Second):
		close(funding.release)
		t.Fatal("refund did not start")
	}
	session.Refund(c)
	scope.Request = "probe"
	probe := gatewaybudget.New(common.RDB, scope)
	_, pendingErr := probe.Reserve(t.Context(), 100)
	close(funding.release)
	_, done := model.WaitDetachedQuotaWork(2 * time.Second)
	require.True(t, done)
	require.ErrorIs(t, pendingErr, gatewaybudget.ErrLimit)
	_, err := probe.Reserve(t.Context(), 91)
	require.ErrorIs(t, err, gatewaybudget.ErrLimit)
	_, err = probe.Reserve(t.Context(), 90)
	require.NoError(t, err)
}

func TestGatewayBudgetPartialSubscriptionRefund(t *testing.T) {
	setupSubscriptionSettleTables(t)
	c := gatewayBudgetFixture(t, gatewaypolicy.Limit{Round: 100})
	info := budgetRelayInfo()
	info.UserSetting.BillingPreference = "subscription_only"
	sub := seedSubscriptionPlanAndInstance(t, info.UserId, 100, 0, false, time.Hour)
	require.Nil(t, PreConsumeGatewayBilling(c, info, []byte(`{"max_tokens":10}`)))
	require.NoError(t, info.Billing.ReserveBeforeSubmit(25))
	require.Equal(t, int64(25), getSubscriptionUsed(t, sub.Id))
	// Losing the original receipt prevents a base refund but not the extra credit.
	require.NoError(t, model.DB.Where("request_id = ?", info.RequestId).Delete(&model.SubscriptionPreConsumeRecord{}).Error)
	info.Billing.Refund(c)
	_, done := model.WaitDetachedQuotaWork(3 * time.Second)
	require.True(t, done)
	require.Equal(t, int64(10), getSubscriptionUsed(t, sub.Id))
	scope := gatewayScope(c, info)
	scope.Request = "second"
	probe := gatewaybudget.New(common.RDB, scope)
	_, err := probe.Reserve(t.Context(), 91)
	require.ErrorIs(t, err, gatewaybudget.ErrLimit)
	_, err = probe.Reserve(t.Context(), 90)
	require.NoError(t, err)
}

func TestGatewayBudgetTransientRedis(t *testing.T) {
	setupSubscriptionSettleTables(t)
	c := gatewayBudgetFixture(t, gatewaypolicy.Limit{Round: 100})
	info := budgetRelayInfo()
	info.ChannelMeta = &relaycommon.ChannelMeta{}
	info.StartTime = time.Now()
	info.OriginModelName = "budget"
	seedUser(t, info.UserId, 500)
	info.UserSetting.BillingPreference = "subscription_only"
	sub := seedSubscriptionPlanAndInstance(t, info.UserId, 100, 0, false, time.Hour)
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr(), MaxRetries: -1})
	t.Cleanup(func() { _ = client.Close() })
	scope := gatewayScope(c, info)
	hold := &gatewayHold{reservation: gatewaybudget.New(client, scope)}
	require.NoError(t, hold.reserve(t.Context(), 60))
	require.Nil(t, PreConsumeBilling(c, 10, info))
	info.Billing.(*BillingSession).budget = hold
	server.SetError("ERR temporary")
	timer := time.AfterFunc(40*time.Millisecond, func() { server.SetError("") })
	defer timer.Stop()
	PostTextConsumeQuota(c, info, &dto.Usage{PromptTokens: 25, TotalTokens: 25}, nil)
	log := getLastLog(t)
	require.NotNil(t, log)
	require.Equal(t, 25, log.Quota)
	require.Equal(t, info.RequestId, log.RequestId)
	require.NoError(t, info.Billing.Settle(42))
	require.Equal(t, int64(25), getSubscriptionUsed(t, sub.Id))
	scope.Request = "probe"
	_, err := gatewaybudget.New(client, scope).Reserve(t.Context(), 75)
	require.NoError(t, err)
}

func TestGatewayBudgetScopeCombinesGroupsAndToken(t *testing.T) {
	c := gatewayBudgetFixture(t, gatewaypolicy.Limit{Group: "original", Round: 80, Session: 300},
		gatewaypolicy.Limit{Group: "hook", Round: 100, Session: 240}, gatewaypolicy.Limit{TokenID: 27, Session: 200},
		gatewaypolicy.Limit{Group: "selected", TokenID: 27, Round: 60}, gatewaypolicy.Limit{Group: "selected", TokenID: 28, Round: 1})
	c.Set("gateway_scoped_session", "session")
	CaptureGatewayBudget(c)
	c.Set("group", "hook")
	c.Set("gateway_scoped_session", "replacement")
	c.Set("token_id", 28)
	CaptureGatewayBudget(c)
	require.Equal(t, gatewaybudget.Limits{Round: 80, Session: 200}, gatewayScope(c, nil).Limits)
	c.Set("auto_group", "selected")
	child := c.Copy()
	BeginGatewayBudgetChild(child)
	scoped := gatewayScope(child, nil)
	require.Equal(t, gatewaybudget.Limits{Round: 60, Session: 200}, scoped.Limits)
	require.Equal(t, "session", scoped.Session)
	require.Equal(t, "main", scoped.Round)
	require.NotEqual(t, "main", scoped.Request)
	require.Equal(t, scoped.Request, child.GetString(common.RequestIdKey))
	require.Equal(t, "main", c.GetString(common.RequestIdKey))
}

func TestGatewayBudgetRefusesMissingPrerequisites(t *testing.T) {
	c := gatewayBudgetFixture(t, gatewaypolicy.Limit{Session: 200})
	_, refusal := GatewayBudgetInput(c, budgetRelayInfo())
	require.NotNil(t, refusal)
	require.Equal(t, 400, refusal.StatusCode)
	c = gatewayBudgetFixture(t, gatewaypolicy.Limit{Round: 100})
	_, refusal = GatewayBudgetInput(c, budgetRelayInfo())
	require.Nil(t, refusal)
	common.RedisEnabled = false
	_, refusal = GatewayBudgetInput(c, budgetRelayInfo())
	require.NotNil(t, refusal)
	require.Equal(t, 503, refusal.StatusCode)
	c = gatewayBudgetFixture(t, gatewaypolicy.Limit{Group: "other", Session: 100})
	raw, refusal := GatewayBudgetInput(c, budgetRelayInfo())
	require.Nil(t, refusal)
	require.Nil(t, raw)
}

func TestGatewayBudgetMaximum(t *testing.T) {
	info := budgetRelayInfo()
	raw := []byte(`{"max_tokens":10,"max_completion_tokens":30,"n":2}`)
	amount, err := gatewayMaximum(info, raw)
	require.NoError(t, err)
	require.Equal(t, len(raw)+120, amount)
	for _, raw := range []string{`{}`, `{"max_tokens":1.2}`, `{"max_tokens":0}`, `{"max_tokens":2147483647}`, `{"max_tokens":99,"n":2147483647}`, `{"max_tokens":10,"previous_response_id":"remote"}`, `{"max_tokens":10,"input":[{"type":"input_image"}]}`} {
		_, err = gatewayMaximum(info, []byte(raw))
		require.Error(t, err, raw)
	}
	tool, err := gatewayMaximum(info, []byte(`{"max_tokens":1,"tools":[{"type":"web_search"}]}`))
	require.NoError(t, err)
	require.Greater(t, tool, amount)
	expr := `tier("request",fixed(0.01))`
	info.TieredBillingSnapshot = &billingexpr.BillingSnapshot{ExprString: expr, ExprHash: billingexpr.ExprHashString(expr), QuotaPerUnit: 500000, GroupRatio: 1}
	fixed, err := gatewayMaximum(info, []byte("{}"))
	require.NoError(t, err)
	require.Equal(t, 5000, fixed)
}

func TestGatewayBudgetChannelScriptKeepsPricedModel(t *testing.T) {
	ctx := gatewayBudgetFixture(t, gatewaypolicy.Limit{Round: 200})
	info := budgetRelayInfo()
	original := GatewayTarget{Body: []byte(`{"model":"mapped","max_tokens":20}`)}
	updated := GatewayTarget{Body: []byte(`{"model":"mapped","max_tokens":30}`)}
	require.Nil(t, GuardGatewayHookModel(ctx, info, original, updated))
	changed := GatewayTarget{Body: []byte(`{"model":"other","max_tokens":20}`)}
	require.NotNil(t, GuardGatewayHookModel(ctx, info, original, changed))
	original = GatewayTarget{Path: "/v1beta/models/demo:generateContent"}
	changed = GatewayTarget{Path: "/v1beta/models/other:generateContent"}
	require.NotNil(t, GuardGatewayHookModel(ctx, info, original, changed))
}

func TestGatewayBudgetFinalBodyAndChildShareRound(t *testing.T) {
	c := gatewayBudgetFixture(t, gatewaypolicy.Limit{Round: 120, Session: 180})
	c.Set("gateway_scoped_session", "scope")
	info := budgetRelayInfo()
	info.Billing = &BillingSession{relayInfo: info, funding: &WalletFunding{}}
	raw := `{"max_tokens":20}`
	request, err := http.NewRequestWithContext(c.Request.Context(), "POST", "https://example.invalid", strings.NewReader(raw))
	require.NoError(t, err)
	for range 2 {
		require.Nil(t, GuardGatewayBudgetHTTP(c, info, request))
	}
	sent, err := io.ReadAll(request.Body)
	require.NoError(t, err)
	require.Equal(t, raw, string(sent))
	require.NotNil(t, GuardGatewayBudgetPayload(c, info, []byte(`{"max_tokens":200}`)))
	child := c.Copy()
	BeginGatewayBudgetChild(child)
	childInfo := budgetRelayInfo()
	childInfo.Billing = &BillingSession{relayInfo: childInfo, funding: &WalletFunding{}}
	require.NotNil(t, GuardGatewayBudgetPayload(child, childInfo, []byte(`{"max_tokens":30}`)))
	require.Nil(t, GuardGatewayBudgetPayload(child, childInfo, []byte(raw)))
	childInfo.Billing.Refund(child)
	require.Nil(t, GuardGatewayBudgetPayload(c, info, []byte(`{"max_tokens":40}`)))
	canceled, cancel := context.WithCancel(c.Request.Context())
	cancel()
	c.Request = c.Request.WithContext(canceled)
	info.Billing.Refund(c)
	scope := gatewayScope(c, info)
	scope.Request = "probe"
	_, err = gatewaybudget.New(common.RDB, scope).Reserve(t.Context(), 120)
	require.NoError(t, err)
}

func TestGatewayBudgetWalletCancellation(t *testing.T) {
	truncate(t)
	seedUser(t, 7431, 500)
	c := gatewayBudgetFixture(t, gatewaypolicy.Limit{Round: 100, Session: 100})
	c.Set("gateway_scoped_session", "session")
	info := budgetRelayInfo()
	raw, refusal := GatewayBudgetInput(c, info)
	require.Nil(t, refusal)
	require.Nil(t, PreConsumeGatewayBilling(c, info, raw))
	require.Equal(t, 10, info.Billing.GetPreConsumedQuota())
	info.ClientCanceledUpstream = true
	RefundRequestBilling(c, info)
	RefundRequestBilling(c, info)
	require.NoError(t, info.Billing.Settle(90))
	_, finished := model.WaitDetachedQuotaWork(2 * time.Second)
	require.True(t, finished)
	require.Equal(t, 490, getUserQuota(t, 7431))
	scope := gatewayScope(c, info)
	scope.Round, scope.Request = "second", "second"
	probe := gatewaybudget.New(common.RDB, scope)
	_, err := probe.Reserve(t.Context(), 91)
	require.ErrorIs(t, err, gatewaybudget.ErrLimit)
	_, err = probe.Reserve(t.Context(), 90)
	require.NoError(t, err)
}

func TestGatewayBudgetFailedSettlementCannotDebitMore(t *testing.T) {
	c := gatewayBudgetFixture(t, gatewaypolicy.Limit{Round: 100})
	info := budgetRelayInfo()
	require.ErrorIs(t, SettleBilling(c, info, 25), gatewaybudget.ErrConflict)
	scope := gatewayScope(c, info)
	reservation := gatewaybudget.New(common.RDB, scope)
	_, err := reservation.Reserve(t.Context(), 50)
	require.NoError(t, err)
	session := &BillingSession{relayInfo: info, funding: &WalletFunding{userId: info.UserId, consumed: 10}, preConsumedQuota: 10, budget: &gatewayHold{reservation: reservation, amount: 50}}
	info.Billing = session
	require.NoError(t, common.RDB.Close())
	require.ErrorIs(t, session.Settle(25), gatewaybudget.ErrUnavailable)
	require.False(t, session.settled)
	require.False(t, session.fundingSettled)
	require.Equal(t, 10, session.budget.actual)
	// No additional debit is needed to confirm an existing precharge.
	require.NoError(t, session.Settle(10))
	require.True(t, session.settled)
	require.NoError(t, session.Settle(90))
	require.Equal(t, 10, session.budget.actual)
	_, done := model.WaitDetachedQuotaWork(9 * time.Second)
	require.True(t, done)
}

func TestGatewayBudgetDelayedFinish(t *testing.T) {
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr(), MaxRetries: -1})
	t.Cleanup(func() { _ = client.Close() })
	scope := gatewaybudget.Scope{Round: "round", Request: "request", Limits: gatewaybudget.Limits{Round: 100}}
	hold := &gatewayHold{reservation: gatewaybudget.New(client, scope)}
	require.NoError(t, hold.reserve(t.Context(), 80))
	info := budgetRelayInfo()
	session := &BillingSession{relayInfo: info, funding: &WalletFunding{}, preConsumedQuota: 10, budget: hold}
	info.Billing = session
	server.SetError("ERR temporary")
	require.NoError(t, session.Settle(10))
	require.NoError(t, session.Settle(50))
	server.SetError("")
	_, done := model.WaitDetachedQuotaWork(2 * time.Second)
	require.True(t, done)
	scope.Request = "second"
	probe := gatewaybudget.New(client, scope)
	_, err := probe.Reserve(t.Context(), 91)
	require.ErrorIs(t, err, gatewaybudget.ErrLimit)
	_, err = probe.Reserve(t.Context(), 90)
	require.NoError(t, err)
}

func TestGatewayBudgetExcessUsageCannotExceedHold(t *testing.T) {
	truncate(t)
	seedUser(t, 7431, 500)
	c := gatewayBudgetFixture(t, gatewaypolicy.Limit{Round: 100})
	info := budgetRelayInfo()
	raw, refusal := GatewayBudgetInput(c, info)
	require.Nil(t, refusal)
	bound, err := gatewayMaximum(info, raw)
	require.NoError(t, err)
	// Use a matching precharge so the excess must not create a second debit.
	info.PriceData.QuotaToPreConsume = bound
	require.Nil(t, PreConsumeGatewayBilling(c, info, raw))
	require.NoError(t, info.Billing.Settle(common.MaxQuota))
	require.NoError(t, info.Billing.Settle(0))
	info.Billing.Refund(c)
	require.Equal(t, 500-bound, getUserQuota(t, 7431))
	scope := gatewayScope(c, info)
	scope.Request = "child"
	_, err = gatewaybudget.New(common.RDB, scope).Reserve(t.Context(), 101-bound)
	require.ErrorIs(t, err, gatewaybudget.ErrLimit)
}

func TestGatewayBudgetPrechargeFailureReleasesHold(t *testing.T) {
	truncate(t)
	seedUser(t, 7431, 1)
	c := gatewayBudgetFixture(t, gatewaypolicy.Limit{Round: 100})
	info := budgetRelayInfo()
	raw, refusal := GatewayBudgetInput(c, info)
	require.Nil(t, refusal)
	require.NotNil(t, PreConsumeGatewayBilling(c, info, raw))
	require.Nil(t, info.Billing)
	scope := gatewayScope(c, info)
	scope.Request = "child"
	_, err := gatewaybudget.New(common.RDB, scope).Reserve(t.Context(), 100)
	require.NoError(t, err)
}

func TestGatewayBudgetChildAndServerTool(t *testing.T) {
	c := gatewayBudgetFixture(t, gatewaypolicy.Limit{Round: 120})
	CaptureGatewayBudget(c)
	child := c.Copy()
	BeginGatewayBudgetChild(child)
	info := budgetRelayInfo()
	info.Request = &dto.SystemOneRequest{Model: "jev", RawBody: []byte(`{"model":"jev","state":"text","questions":{}}`)}
	raw, refusal := GatewayBudgetInput(child, info)
	require.Nil(t, refusal)
	require.JSONEq(t, string(info.Request.(*dto.SystemOneRequest).RawBody), string(raw))
	require.Equal(t, raw, info.BillingRequestInput.Body)
	require.NotNil(t, PreConsumeGatewayBilling(child, info, raw))
	chat := budgetRelayInfo()
	chat.Billing = &BillingSession{relayInfo: chat, funding: &WalletFunding{}}
	require.Nil(t, GuardGatewayBudgetPayload(c, chat, []byte(`{"max_tokens":10}`)))
	search := &ServerSearchQuota{rounds: []textCharge{{summary: textQuotaSummary{Quota: 31}}}}
	tool := budgetRelayInfo()
	tool.PriceData.UsePrice = true
	tool.PriceData.ModelPrice = 90 / common.QuotaPerUnit
	require.NotNil(t, GuardGatewayBudgetTool(c, chat, tool, search))
	tool.PriceData.ModelPrice = 20 / common.QuotaPerUnit
	require.Nil(t, GuardGatewayBudgetTool(c, chat, tool, search))
	search.AddTool(tool, 20, 0)
	require.NotNil(t, GuardGatewayBudgetPayload(c, chat, []byte(`{"max_tokens":30}`)))
	chat.Billing.Refund(c)
}
