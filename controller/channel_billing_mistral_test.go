package controller

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	prometheusmodel "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	appmetrics "github.com/QuantumNous/new-api/pkg/metrics"
	"github.com/QuantumNous/new-api/service"
)

func setupMistralBalanceTest(t *testing.T) {
	t.Helper()
	originalDB := model.DB
	database, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{
		Logger: logger.Discard,
	})
	require.NoError(t, err)
	sqlDB, err := database.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	require.NoError(t, database.AutoMigrate(&model.Channel{}))
	model.DB = database
	t.Cleanup(func() {
		model.DB = originalDB
	})
}

// newMistralBillingServer answers the billing endpoint with one allowance used at
// percentage percent of limit dollars, with an API side at 15 USD carrying the
// same percentage, which a test can read as the second budget. The endpoint is the
// only source the balance path reads, so anything else is a 404.
func newMistralBillingServer(t *testing.T, percentage float64, limit float64) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/billing/budget" {
			http.NotFound(w, r)
			return
		}
		assert.Contains(t, r.Header.Get("Authorization"), "Bearer mstrl_")
		_, _ = fmt.Fprintf(w,
			`{"vibe_budget":{"usage_percentage":%v,"initial_budget":%v,"currency":"USD","reset_at":"2026-12-01T00:00:00Z","payg_enabled":false},"api_budget":{"usage_percentage":%v,"initial_budget":15,"currency":"USD","reset_at":"2026-12-01T00:00:00Z","payg_enabled":false}}`,
			percentage, limit, percentage)
	}))
	t.Cleanup(server.Close)
	return server
}

// setMistralBillingBaseURL points the billing endpoint at the server the caller
// passes in, so a test reads the allowance from its own answer.
func setMistralBillingBaseURL(t *testing.T, serverURL string) {
	t.Helper()
	t.Setenv("MISTRAL_QUOTA_API_BASE_URL", serverURL)
}

// TestMistralBalanceReadsTheChannelKey requires the balance path to read the
// allowance with the key the channel calls the upstream with: the billing
// endpoint reports the plan that key is billed on, here 1.238795712% of 150 USD
// used, which leaves about 148.14 USD.
func TestMistralBalanceReadsTheChannelKey(t *testing.T) {
	setupMistralBalanceTest(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/billing/budget" {
			t.Errorf("path = %q, want the key billing endpoint", r.URL.Path)
			http.Error(w, "the balance path reads only the key endpoint", http.StatusInternalServerError)
			return
		}
		assert.Equal(t, "Bearer mstrl_channel", r.Header.Get("Authorization"),
			"the balance path reads with the key the channel carries")
		_, _ = w.Write([]byte(`{"vibe_budget":{"usage_percentage":1.238795712,"initial_budget":150},"api_budget":{"usage_percentage":0.00018766,"initial_budget":15}}`))
	}))
	t.Cleanup(server.Close)
	setMistralBillingBaseURL(t, server.URL)

	channel := &model.Channel{Type: constant.ChannelTypeMistral, Key: "mstrl_channel", Name: "Mistral Vibe (xu.bo)"}
	require.NoError(t, model.DB.Create(channel).Error)

	result, err := updateChannelBalance(channel)

	require.NoError(t, err)
	assert.InDelta(t, 148.14, result.Balance, 0.01, "the channel key reports the plan's own allowance")
	assert.InDelta(t, 148.14, channel.Balance, 0.01)
}

// TestMistralBalanceReportsARejectedChannelKey requires a key the endpoint
// refuses to be reported as an error instead of a stored balance: a balance of
// zero would read as an exhausted plan and let the sweep disable the channel,
// so the channel keeps the balance it had until the key is replaced.
func TestMistralBalanceReportsARejectedChannelKey(t *testing.T) {
	setupMistralBalanceTest(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"message":"Unauthorized"}`, http.StatusUnauthorized)
	}))
	t.Cleanup(server.Close)
	setMistralBillingBaseURL(t, server.URL)

	channel := &model.Channel{
		Type: constant.ChannelTypeMistral, Key: "mstrl_rotated", Name: "Mistral (pro)", Balance: 12,
	}
	require.NoError(t, model.DB.Create(channel).Error)

	_, err := updateChannelBalance(channel)

	var authErr *service.MistralQuotaAuthError
	require.ErrorAs(t, err, &authErr)
	assert.Equal(t, 12.0, channel.Balance, "a rejected key leaves the stored balance alone")
}

// TestMistralBalanceUsesTheKeyEachChannelCarries requires each channel to send
// its own key: a Mistral channel is billed on the key it carries, so the balance
// path must not reuse a key from anywhere else. 65.79% of the Vibe side's 150 USD
// leaves 51.315 USD, which is more than the API side's 5.13 USD and therefore the
// balance.
func TestMistralBalanceUsesTheKeyEachChannelCarries(t *testing.T) {
	setupMistralBalanceTest(t)
	server := newMistralBillingServer(t, 65.79, 150)
	setMistralBillingBaseURL(t, server.URL)

	keys := []string{"mstrl_studio", "mstrl_vibe", "mstrl_other"}
	for _, key := range keys {
		channel := &model.Channel{Type: constant.ChannelTypeMistral, Key: key, Name: "Mistral (pro) " + key}
		require.NoError(t, model.DB.Create(channel).Error)
		result, err := updateChannelBalance(channel)
		require.NoError(t, err, "key %q", key)
		assert.InDelta(t, 51.315, result.Balance, 1e-9, "key %q", key)
		assert.InDelta(t, 51.315, channel.Balance, 1e-9, "key %q", key)
	}
}

// TestMistralBalanceRejectsAnAccountWithoutAPlanAmount requires an account whose
// every budget side reports no plan amount to be an error instead of a stored
// balance of zero, which the sweep would read as an exhausted allowance.
func TestMistralBalanceRejectsAnAccountWithoutAPlanAmount(t *testing.T) {
	setupMistralBalanceTest(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"vibe_budget":{"usage_percentage":25,"initial_budget":0},"api_budget":{"usage_percentage":0,"initial_budget":0}}`))
	}))
	t.Cleanup(server.Close)
	setMistralBillingBaseURL(t, server.URL)

	channel := &model.Channel{Type: constant.ChannelTypeMistral, Key: "mstrl_key", Name: "Mistral (pro)"}

	_, err := updateChannelBalance(channel)

	require.ErrorContains(t, err, "has no plan amount for its monthly allowance")
}

// TestMistralBalanceRejectsAChannelWithoutAKey requires a Mistral channel that
// carries no key to be reported as such instead of a balance of zero: the
// channel cannot call the upstream at all, and a zero would let the sweep
// disable it for an allowance that was never read.
func TestMistralBalanceRejectsAChannelWithoutAKey(t *testing.T) {
	setupMistralBalanceTest(t)
	setMistralBillingBaseURL(t, "http://127.0.0.1:1")

	channel := &model.Channel{Type: constant.ChannelTypeMistral, Key: "", Name: "Mistral (no key)", Balance: 7}
	require.NoError(t, model.DB.Create(channel).Error)

	_, err := updateChannelBalance(channel)

	require.ErrorIs(t, err, errMistralChannelWithoutKey)
	assert.Equal(t, 7.0, channel.Balance, "a channel without a key keeps the balance it had")
}

// newMistralAutoDisableServer serves the allowance of one account and flips it
// between an exhausted and a refilled plan, so a test can take a channel through
// the disable and the recovery of the same allowance. Both sources report the
// same figure, because the balance path reads the key endpoint first.
type mistralAutoDisableServer struct {
	*httptest.Server
	exhausted bool
}

func newMistralAutoDisableState(t *testing.T) *mistralAutoDisableServer {
	t.Helper()
	state := &mistralAutoDisableServer{}
	state.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		percentage, limit := 100.0, 150.0
		if !state.exhausted {
			percentage, limit = 65.79, 150.0
		}
		if r.URL.Path == "/v1/billing/budget" {
			_, _ = fmt.Fprintf(w,
				`{"vibe_budget":{"usage_percentage":%v,"initial_budget":%v,"currency":"USD","reset_at":"2026-12-01T00:00:00Z","payg_enabled":false}}`,
				percentage, limit)
			return
		}
		_, _ = fmt.Fprintf(w,
			`{"result":{"data":{"json":{"usage_percentage":%v,"initial_budget":%v,"currency":"USD","reset_at":"2026-12-01T00:00:00Z","payg_enabled":false}}}}`,
			percentage, limit)
	}))
	t.Cleanup(state.Close)
	return state
}

// captureMistralSweepLog pins the sweep's pause between channels to zero and
// returns the buffer its lines land in.
func captureMistralSweepLog(t *testing.T) {
	t.Helper()
	previous := common.RequestInterval
	common.RequestInterval = 0
	t.Cleanup(func() { common.RequestInterval = previous })
}

// TestChannelBalanceSweepReenablesAChannelItDisabled requires a channel the sweep
// disabled at zero balance to come back once the allowance it draws on resets.
// The sweep used to visit enabled channels only, so the channel it disabled was
// never read again and stayed out of service until an admin re-enabled it by
// hand. The reset is the allowance of a merged monthly plan, which every channel
// of the account draws on.
func TestChannelBalanceSweepReenablesAChannelItDisabled(t *testing.T) {
	setupMistralBalanceTest(t)
	captureMistralSweepLog(t)
	state := newMistralAutoDisableState(t)
	setMistralBillingBaseURL(t, state.Server.URL)

	channel := &model.Channel{
		Type: constant.ChannelTypeMistral, Key: "mstrl_key", Name: "Mistral (pro)",
		Status: common.ChannelStatusEnabled, OtherInfo: "{}",
	}
	require.NoError(t, model.DB.Create(channel).Error)

	state.exhausted = true
	require.NoError(t, updateAllChannelsBalance())
	disabled, err := model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	require.Equal(t, common.ChannelStatusAutoDisabled, disabled.Status,
		"a channel with nothing left must be disabled by the sweep")
	require.Equal(t, channelStatusReasonInsufficientBalance, disabled.GetOtherInfo()["status_reason"])

	state.exhausted = false
	require.NoError(t, updateAllChannelsBalance())
	enabled, err := model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	assert.Equal(t, common.ChannelStatusEnabled, enabled.Status,
		"a refilled allowance must bring the channel back")
}

// TestChannelBalanceSweepLeavesAManualDisableAlone requires the recovery to stay
// with the balance: a channel an admin disabled by hand keeps that state even
// when its allowance is healthy.
func TestChannelBalanceSweepLeavesAManualDisableAlone(t *testing.T) {
	setupMistralBalanceTest(t)
	captureMistralSweepLog(t)
	server := newMistralBillingServer(t, 25, 150)
	setMistralBillingBaseURL(t, server.URL)

	channel := &model.Channel{Type: constant.ChannelTypeMistral, Key: "mstrl_key", Name: "Mistral (pro)"}
	require.NoError(t, model.DB.Create(channel).Error)
	require.True(t, model.UpdateChannelStatus(channel.Id, "", common.ChannelStatusManuallyDisabled, "manual operation"))

	require.NoError(t, updateAllChannelsBalance())

	stored, err := model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	assert.Equal(t, common.ChannelStatusManuallyDisabled, stored.Status)
}

// TestChannelBalanceSweepLeavesARelayDisableAlone requires a channel the relay
// disabled after upstream failures to stay disabled when its balance is healthy:
// only a channel the sweep itself took out is the sweep's to bring back.
func TestChannelBalanceSweepLeavesARelayDisableAlone(t *testing.T) {
	setupMistralBalanceTest(t)
	captureMistralSweepLog(t)
	server := newMistralBillingServer(t, 25, 150)
	setMistralBillingBaseURL(t, server.URL)

	channel := &model.Channel{Type: constant.ChannelTypeMistral, Key: "mstrl_key", Name: "Mistral (pro)"}
	require.NoError(t, model.DB.Create(channel).Error)
	require.True(t, model.UpdateChannelStatus(channel.Id, "", common.ChannelStatusAutoDisabled, "upstream returned 401"))

	require.NoError(t, updateAllChannelsBalance())

	stored, err := model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	assert.Equal(t, common.ChannelStatusAutoDisabled, stored.Status)
	assert.Equal(t, "upstream returned 401", stored.GetOtherInfo()["status_reason"])
}

// TestMistralBalancePublishesBothLedgerWindows requires updateChannelMistralBalance
// to publish one newapi_upstream_quota_remaining_ratio series per plan side, with
// the scope the dashboard and the quota alert rule group by. The windows used to be
// published by a separate refresh loop; the balance path is now the only place a
// Mistral allowance is read, so it is also the only place that can publish it.
func TestMistralBalancePublishesBothLedgerWindows(t *testing.T) {
	setupMistralBalanceTest(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"vibe_budget":{"usage_percentage":88.39,"initial_budget":150},"api_budget":{"usage_percentage":100,"initial_budget":15}}`))
	}))
	t.Cleanup(server.Close)
	setMistralBillingBaseURL(t, server.URL)

	channel := &model.Channel{Type: constant.ChannelTypeMistral, Key: "mstrl_key", Name: "Mistral (publish)"}
	require.NoError(t, model.DB.Create(channel).Error)

	_, err := updateChannelBalance(channel)
	require.NoError(t, err)

	assert.InDelta(t, 0.1161, mistralRemainingRatio(t, "Mistral (publish)", "vibe"), 1e-9,
		"the Vibe side publishes its remaining fraction under scope=vibe")
	assert.InDelta(t, 0, mistralRemainingRatio(t, "Mistral (publish)", "api"), 1e-9,
		"the API side publishes its remaining fraction under scope=api")
}

// mistralRemainingRatio reads one newapi_upstream_quota_remaining_ratio series of
// the registry the metrics endpoint serves, so the assertion is on what an
// operator sees. A missing series reads as -1, which is outside a fraction.
func mistralRemainingRatio(t *testing.T, channel, scope string) float64 {
	t.Helper()
	families, err := appmetrics.Registry().Gather()
	require.NoError(t, err)
	for _, family := range families {
		if family.GetName() != "newapi_upstream_quota_remaining_ratio" {
			continue
		}
		for _, metric := range family.GetMetric() {
			if metricHasLabels(metric, map[string]string{
				"channel": channel, "scope": scope, "window": "monthly",
			}) {
				return metric.GetGauge().GetValue()
			}
		}
	}
	return -1
}

func metricHasLabels(metric *prometheusmodel.Metric, want map[string]string) bool {
	labels := make(map[string]string, len(metric.GetLabel()))
	for _, label := range metric.GetLabel() {
		labels[label.GetName()] = label.GetValue()
	}
	for name, value := range want {
		if labels[name] != value {
			return false
		}
	}
	return true
}

// account whose API side is exhausted but whose Vibe side still has allowance to
// keep a non-zero balance: an exhausted API plan does not take the channel out of
// service, and taking the smaller side would have zeroed the balance and let the
// sweep disable the channel.
func TestApplyMistralChannelBalanceKeepsTheSideThatStillHasHeadroom(t *testing.T) {
	setupMistralBalanceTest(t)
	channel := &model.Channel{Type: constant.ChannelTypeMistral, Key: "mstrl_key", Name: "Mistral (pro)"}
	quota := &service.MistralQuota{
		Channel: "Mistral (pro)",
		Budgets: []service.MistralBudget{
			{
				Scope:           service.MistralBudgetScopeVibe,
				UsagePercentage: 88.39,
				LimitUSD:        150,
				ResetAt:         time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
			},
			{
				Scope:           service.MistralBudgetScopeAPI,
				UsagePercentage: 100,
				LimitUSD:        15,
				ResetAt:         time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC),
			},
		},
		FetchedAt: time.Unix(1793550000, 0),
	}

	balance, err := applyMistralChannelBalance(channel, quota)

	require.NoError(t, err)
	assert.InDelta(t, 17.415, balance, 1e-9, "the Vibe side still has 11.61% of 150 USD left")
	assert.InDelta(t, 17.415, channel.Balance, 1e-9)
}

// TestApplyMistralChannelBalanceNeverGoesNegative requires an overdrawn side not
// to pull the balance below the headroom of the other, and a side with no plan
// amount to be skipped instead of counting as zero allowance.
func TestApplyMistralChannelBalanceNeverGoesNegative(t *testing.T) {
	setupMistralBalanceTest(t)
	channel := &model.Channel{Type: constant.ChannelTypeMistral, Key: "mstrl_key", Name: "Mistral (pro)"}
	quota := &service.MistralQuota{
		Channel: "Mistral (pro)",
		Budgets: []service.MistralBudget{
			{Scope: service.MistralBudgetScopeVibe, UsagePercentage: 120, LimitUSD: 150},
			{Scope: service.MistralBudgetScopeAPI, UsagePercentage: 0, LimitUSD: 15},
		},
	}

	balance, err := applyMistralChannelBalance(channel, quota)

	require.NoError(t, err)
	assert.InDelta(t, 15, balance, 1e-9, "the API side is untouched and the overdrawn Vibe side is not counted")
}

// TestApplyMistralChannelBalanceRejectsAnAccountWithoutAnyBudget requires an
// answer that carried no budget at all to be reported as such, instead of being
// read as an account whose plan amount is missing.
func TestApplyMistralChannelBalanceRejectsAnAccountWithoutAnyBudget(t *testing.T) {
	setupMistralBalanceTest(t)
	channel := &model.Channel{Type: constant.ChannelTypeMistral, Key: "mstrl_key", Name: "Mistral (pro)"}

	_, err := applyMistralChannelBalance(channel, &service.MistralQuota{Channel: "Mistral (pro)"})

	require.ErrorContains(t, err, "reported no monthly allowance")
}

// TestApplyMistralChannelBalanceIsZeroWhenEverySideIsExhausted requires both
// budget sides to be spent before the balance reports nothing, which is what lets
// the sweep disable the channel.
func TestApplyMistralChannelBalanceIsZeroWhenEverySideIsExhausted(t *testing.T) {
	setupMistralBalanceTest(t)
	channel := &model.Channel{Type: constant.ChannelTypeMistral, Key: "mstrl_key", Name: "Mistral (pro)"}
	quota := &service.MistralQuota{
		Channel: "Mistral (pro)",
		Budgets: []service.MistralBudget{
			{Scope: service.MistralBudgetScopeVibe, UsagePercentage: 100, LimitUSD: 150},
			{Scope: service.MistralBudgetScopeAPI, UsagePercentage: 100, LimitUSD: 15},
		},
	}

	balance, err := applyMistralChannelBalance(channel, quota)

	require.NoError(t, err)
	assert.Zero(t, balance)
	assert.Zero(t, channel.Balance)
}
