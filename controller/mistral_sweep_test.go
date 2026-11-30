package controller

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
)

// TestMistralSweepKeepsAChannelWhoseAPIledgerIsExhausted drives the failure the
// dual-ledger read is for end to end: the channel's key carries a Vibe plan with
// 88.39% of 150 USD used and an API plan at 100% of 15 USD. The API ledger alone
// is spent, so the channel still has about 17.42 USD to spend and the sweep must
// leave it enabled; reading only the smallest ledger put it at zero and disabled
// it for a plan side that does not decide the channel's availability.
func TestMistralSweepKeepsAChannelWhoseAPIledgerIsExhausted(t *testing.T) {
	setupMistralBalanceTest(t)
	captureMistralSweepLog(t)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/billing/budget" {
			http.NotFound(w, r)
			return
		}
		_, _ = fmt.Fprint(w,
			`{"vibe_budget":{"usage_percentage":88.39,"initial_budget":150,"reset_at":"2026-12-01T00:00:00Z"},"api_budget":{"usage_percentage":100,"initial_budget":15,"reset_at":"2026-12-15T00:00:00Z"}}`)
	}))
	t.Cleanup(server.Close)
	setMistralBillingBaseURL(t, server.URL)

	channel := &model.Channel{
		Type: constant.ChannelTypeMistral, Key: "mstrl_vibe", Name: "Mistral (pro)",
		Status: common.ChannelStatusEnabled, OtherInfo: "{}",
	}
	require.NoError(t, model.DB.Create(channel).Error)

	require.NoError(t, updateAllChannelsBalance())

	stored, err := model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	require.Equal(t, common.ChannelStatusEnabled, stored.Status,
		"an exhausted API ledger must not take the channel out while the Vibe ledger has allowance")
	require.InDelta(t, 17.415, stored.Balance, 1e-9)
}

// TestMistralSweepReenablesADisabledChannelAfterTheAllowanceResets drives the
// whole dead end end to end: an exhausted allowance takes the channel out, and
// the same allowance coming back brings it in again. The sweep used to visit
// enabled channels only, so the channel it disabled was never read again and
// stayed out of service until an admin re-enabled it by hand. The allowance is
// read from the channel's own key, which is the only source the sweep uses.
func TestMistralSweepReenablesADisabledChannelAfterTheAllowanceResets(t *testing.T) {
	setupMistralBalanceTest(t)
	captureMistralSweepLog(t)

	exhausted := true
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/billing/budget" {
			http.NotFound(w, r)
			return
		}
		percentage, limit := 100.0, 150.0
		if !exhausted {
			percentage = 65.79
		}
		_, _ = fmt.Fprintf(w,
			`{"vibe_budget":{"usage_percentage":%v,"initial_budget":%v,"currency":"USD","reset_at":"2026-12-01T00:00:00Z"},"api_budget":{"usage_percentage":%v,"initial_budget":15,"currency":"USD","reset_at":"2026-12-15T00:00:00Z"}}`,
			percentage, limit, percentage)
	}))
	t.Cleanup(server.Close)
	setMistralBillingBaseURL(t, server.URL)

	channel := &model.Channel{
		Type: constant.ChannelTypeMistral, Key: "mstrl_vibe", Name: "Mistral (pro)",
		Status: common.ChannelStatusEnabled, OtherInfo: "{}",
	}
	require.NoError(t, model.DB.Create(channel).Error)

	require.NoError(t, updateAllChannelsBalance())
	disabled, err := model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	require.Equal(t, common.ChannelStatusAutoDisabled, disabled.Status,
		"a channel with nothing left must be disabled by the sweep")

	exhausted = false
	require.NoError(t, updateAllChannelsBalance())
	enabled, err := model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	require.Equal(t, common.ChannelStatusEnabled, enabled.Status,
		"a refilled allowance must bring the channel back")
}

// TestMistralBalanceLoopRefreshesAManuallyDisabledChannel requires the allowance
// loop to visit a Mistral channel an admin disabled by hand. The balance sweep
// reads an enabled channel and one it disabled itself, so such a channel would
// otherwise keep its old balance and its old gauge until someone re-enabled it.
// The loop refreshes the figures and leaves the status alone: only the sweep
// brings back a channel it disabled.
func TestMistralBalanceLoopRefreshesAManuallyDisabledChannel(t *testing.T) {
	setupMistralBalanceTest(t)
	captureMistralSweepLog(t)
	server := newMistralBillingServer(t, 25, 150)
	setMistralBillingBaseURL(t, server.URL)

	channel := &model.Channel{
		Type: constant.ChannelTypeMistral, Key: "mstrl_disabled", Name: "Mistral (manual)",
		Balance: 999, Status: common.ChannelStatusManuallyDisabled, OtherInfo: "{}",
	}
	require.NoError(t, model.DB.Create(channel).Error)

	refreshMistralChannelBalances()

	stored, err := model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	assert.Equal(t, common.ChannelStatusManuallyDisabled, stored.Status,
		"the allowance loop refreshes the figures and leaves the status to the sweep")
	assert.InDelta(t, 112.5, stored.Balance, 1e-9,
		"75% of 150 USD is left, so the disabled channel carries a fresh balance")
	assert.InDelta(t, 0.75, mistralRemainingRatio(t, "Mistral (manual)", "vibe"), 1e-9,
		"the disabled channel publishes its remaining fraction too")
}

// TestMistralBalanceWritesAreSerialisedPerChannel requires the sweep and the
// allowance loop to take the same per-channel lock: a write already in flight
// makes the other path skip the channel for that round, so only one read and one
// write happen for one tick. The allowance endpoint here is held behind the lock
// the test takes, which is the state a real race leaves it in.
func TestMistralBalanceWritesAreSerialisedPerChannel(t *testing.T) {
	setupMistralBalanceTest(t)
	captureMistralSweepLog(t)

	var reads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		_, _ = fmt.Fprint(w,
			`{"vibe_budget":{"usage_percentage":25,"initial_budget":150},"api_budget":{"usage_percentage":25,"initial_budget":15}}`)
	}))
	t.Cleanup(server.Close)
	setMistralBillingBaseURL(t, server.URL)

	channel := &model.Channel{
		Type: constant.ChannelTypeMistral, Key: "mstrl_locked", Name: "Mistral (locked)",
		Status: common.ChannelStatusEnabled, OtherInfo: "{}",
	}
	require.NoError(t, model.DB.Create(channel).Error)

	unlock, locked := tryLockMistralBalance(channel.Id)
	require.True(t, locked)

	_, err := updateChannelMistralBalance(channel)
	require.ErrorIs(t, err, errMistralBalanceRefreshInFlight,
		"a channel whose balance is being written is skipped this round")
	require.Zero(t, reads.Load(), "the skipped path must not read the allowance either")

	require.NoError(t, updateAllChannelsBalance())
	require.Zero(t, reads.Load(), "the sweep takes the same lock and skips the channel too")

	unlock()

	require.NoError(t, updateAllChannelsBalance())
	require.Equal(t, int32(1), reads.Load(), "once the lock is free exactly one read happens")
	stored, err := model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	require.InDelta(t, 112.5, stored.Balance, 1e-9)
}
