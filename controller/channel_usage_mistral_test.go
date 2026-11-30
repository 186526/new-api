package controller

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
)

// TestNewMistralUsageReportsEveryBudget requires the dialog to report one row per
// budget the account reports, each with its own scope, plan amount and reset
// date: a key that carries both a Vibe and an API plan has allowance in both.
func TestNewMistralUsageReportsEveryBudget(t *testing.T) {
	vibeReset := time.Unix(1796083200, 0)
	apiReset := time.Unix(1797292800, 0)
	quota := &service.MistralQuota{
		Channel: "Mistral (pro)",
		Budgets: []service.MistralBudget{
			{Scope: service.MistralBudgetScopeVibe, UsagePercentage: 65.79, LimitUSD: 150, ResetAt: vibeReset},
			{Scope: service.MistralBudgetScopeAPI, UsagePercentage: 100, LimitUSD: 15, ResetAt: apiReset},
		},
		PaygEnabled: false,
		FetchedAt:   time.Unix(1793550000, 0),
	}

	usage := newMistralUsage(service.MistralQuotaAccount{Channel: "Mistral (pro)"}, quota)

	assert.Equal(t, "Mistral (pro)", usage.ChannelName)
	require.Len(t, usage.Budgets, 2, "each reported budget is one row")

	vibe := usage.Budgets[0]
	assert.Equal(t, service.MistralBudgetScopeVibe, vibe.Scope)
	assert.Equal(t, 65.79, vibe.UsagePercentage)
	assert.InDelta(t, 0.3421, vibe.RemainingRatio, 1e-9)
	assert.Equal(t, 150.0, vibe.LimitUSD)
	assert.InDelta(t, 51.315, vibe.RemainingUSD, 1e-9)
	assert.Equal(t, vibeReset.Unix(), vibe.ResetAt)

	api := usage.Budgets[1]
	assert.Equal(t, service.MistralBudgetScopeAPI, api.Scope)
	assert.Equal(t, 100.0, api.UsagePercentage)
	assert.InDelta(t, 0, api.RemainingRatio, 1e-9)
	assert.Equal(t, 15.0, api.LimitUSD)
	assert.InDelta(t, 0, api.RemainingUSD, 1e-9)
	assert.Equal(t, apiReset.Unix(), api.ResetAt)

	assert.False(t, usage.PaygEnabled)
	assert.Equal(t, int64(1793550000), usage.FetchedAt)
}

func TestNewMistralUsageWithoutAnAllowanceReportsNoRows(t *testing.T) {
	quota := &service.MistralQuota{
		FetchedAt: time.Unix(100, 0),
	}

	usage := newMistralUsage(service.MistralQuotaAccount{Channel: "Mistral (pro)"}, quota)

	assert.Empty(t, usage.Budgets)
}

func TestNewMistralUsageWithoutPlanAmountKeepsZeroDollars(t *testing.T) {
	quota := &service.MistralQuota{
		Budgets:   []service.MistralBudget{{Scope: service.MistralBudgetScopeVibe, UsagePercentage: 25}},
		FetchedAt: time.Unix(100, 0),
	}

	usage := newMistralUsage(service.MistralQuotaAccount{Channel: "Mistral (pro)"}, quota)

	require.Len(t, usage.Budgets, 1)
	assert.Equal(t, 0.0, usage.Budgets[0].LimitUSD)
	assert.Equal(t, 0.0, usage.Budgets[0].RemainingUSD)
	assert.InDelta(t, 0.75, usage.Budgets[0].RemainingRatio, 1e-9)
	assert.Equal(t, int64(0), usage.Budgets[0].ResetAt)
}

func TestClampRatio(t *testing.T) {
	cases := []struct {
		name string
		in   float64
		want float64
	}{
		{name: "half", in: 0.5, want: 0.5},
		{name: "overdrawn stays at zero", in: -0.2, want: 0},
		{name: "above one stays at one", in: 1.2, want: 1},
		{name: "not a number becomes zero", in: math.NaN(), want: 0},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			assert.Equal(t, testCase.want, clampRatio(testCase.in))
		})
	}
}

func TestUnixSeconds(t *testing.T) {
	assert.Equal(t, int64(0), unixSeconds(time.Time{}))
	assert.Equal(t, int64(1796083200), unixSeconds(time.Unix(1796083200, 0)))
}

func newMistralUsageRouter() *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.GET("/api/channel/:id/mistral/usage", GetMistralChannelUsage)
	return router
}

func getMistralUsage(t *testing.T, router *gin.Engine, id int) (int, map[string]any) {
	t.Helper()
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/channel/%d/mistral/usage", id), nil))
	var body map[string]any
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &body))
	return response.Code, body
}

func TestGetMistralChannelUsageReturnsEveryBudget(t *testing.T) {
	setupMistralBalanceTest(t)
	server := newMistralBillingServer(t, 25, 150)
	setMistralBillingBaseURL(t, server.URL)

	channel := &model.Channel{Type: constant.ChannelTypeMistral, Key: "mstrl_studio", Name: "Mistral (pro)"}
	require.NoError(t, model.DB.Create(channel).Error)

	status, body := getMistralUsage(t, newMistralUsageRouter(), channel.Id)

	require.Equal(t, http.StatusOK, status)
	require.Equal(t, true, body["success"])
	data := body["data"].(map[string]any)
	assert.Equal(t, "Mistral (pro)", data["channel_name"])
	budgets := data["budgets"].([]any)
	require.Len(t, budgets, 2, "the key answer carries a Vibe and an API side, so the dialog reports two rows")

	vibe := budgets[0].(map[string]any)
	assert.Equal(t, service.MistralBudgetScopeVibe, vibe["scope"])
	assert.Equal(t, 25.0, vibe["usage_percentage"])
	assert.InDelta(t, 0.75, vibe["remaining_ratio"], 1e-9)
	assert.Equal(t, 150.0, vibe["limit_usd"])
	assert.InDelta(t, 112.5, vibe["remaining_usd"], 1e-9)
	assert.Equal(t, float64(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC).Unix()), vibe["reset_at"])

	api := budgets[1].(map[string]any)
	assert.Equal(t, service.MistralBudgetScopeAPI, api["scope"])
	assert.Equal(t, 15.0, api["limit_usd"])
	assert.InDelta(t, 11.25, api["remaining_usd"], 1e-9)

	assert.NotZero(t, data["fetched_at"])
}

func TestGetMistralChannelUsageRejectsOtherChannelTypes(t *testing.T) {
	setupMistralBalanceTest(t)
	channel := &model.Channel{Type: constant.ChannelTypeOpenAI, Key: "sk-test", Name: "openai"}
	require.NoError(t, model.DB.Create(channel).Error)

	_, body := getMistralUsage(t, newMistralUsageRouter(), channel.Id)

	assert.Equal(t, false, body["success"])
	assert.Equal(t, "channel type is not Mistral", body["message"])
}

// TestGetMistralChannelUsageWithoutAKey requires the dialog of a Mistral
// channel that carries no key to say so instead of reporting an error from the
// upstream: the allowance cannot be read without a key, and the channel owner
// needs to know the channel has none.
func TestGetMistralChannelUsageWithoutAKey(t *testing.T) {
	setupMistralBalanceTest(t)
	setMistralBillingBaseURL(t, "http://127.0.0.1:1")
	channel := &model.Channel{Type: constant.ChannelTypeMistral, Key: "", Name: "Mistral (no key)"}
	require.NoError(t, model.DB.Create(channel).Error)

	_, body := getMistralUsage(t, newMistralUsageRouter(), channel.Id)

	assert.Equal(t, false, body["success"])
	assert.Equal(t, "This channel has no key, so its Mistral usage cannot be read", body["message"])
}

// TestGetMistralChannelUsageReadsTheChannelKey requires the usage dialog of a
// channel to read the allowance with the key the channel carries, which here
// reports 1.238795712% of 150 USD used and leaves about 148.14 USD.
func TestGetMistralChannelUsageReadsTheChannelKey(t *testing.T) {
	setupMistralBalanceTest(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/billing/budget" {
			assert.Equal(t, "Bearer mstrl_channel", r.Header.Get("Authorization"),
				"the dialog reads with the key the channel carries")
			_, _ = w.Write([]byte(`{"vibe_budget":{"usage_percentage":1.238795712,"initial_budget":150,"reset_at":"2026-12-01T00:00:00Z"}}`))
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(server.Close)
	setMistralBillingBaseURL(t, server.URL)

	channel := &model.Channel{Type: constant.ChannelTypeMistral, Key: "mstrl_channel", Name: "Mistral Vibe (xu.bo)"}
	require.NoError(t, model.DB.Create(channel).Error)

	_, body := getMistralUsage(t, newMistralUsageRouter(), channel.Id)

	require.Equal(t, true, body["success"])
	data := body["data"].(map[string]any)
	budgets := data["budgets"].([]any)
	require.Len(t, budgets, 1)
	merged := budgets[0].(map[string]any)
	assert.InDelta(t, 1.238795712, merged["usage_percentage"], 1e-9)
	assert.InDelta(t, 150.0, merged["limit_usd"], 1e-9)
	assert.InDelta(t, 148.14, merged["remaining_usd"], 0.01)
}

// TestGetMistralChannelUsageReportsARejectedKey requires a key the endpoint
// refuses to be reported as a channel key that needs replacing, which is what
// the reader of the dialog can act on.
func TestGetMistralChannelUsageReportsARejectedKey(t *testing.T) {
	setupMistralBalanceTest(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(server.Close)
	setMistralBillingBaseURL(t, server.URL)
	channel := &model.Channel{Type: constant.ChannelTypeMistral, Key: "mstrl_key", Name: "Mistral (pro)"}
	require.NoError(t, model.DB.Create(channel).Error)

	_, body := getMistralUsage(t, newMistralUsageRouter(), channel.Id)

	assert.Equal(t, false, body["success"])
	assert.Equal(t, "Mistral rejected this channel's key; update the channel key", body["message"])
}

func TestGetMistralChannelUsageForMissingChannel(t *testing.T) {
	setupMistralBalanceTest(t)

	_, body := getMistralUsage(t, newMistralUsageRouter(), 999)

	assert.Equal(t, false, body["success"])
	assert.Equal(t, "channel not found", body["message"])
}
