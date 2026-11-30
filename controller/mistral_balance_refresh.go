package controller

import (
	"errors"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	appmetrics "github.com/QuantumNous/new-api/pkg/metrics"
	"github.com/QuantumNous/new-api/service"
)

// MistralBalanceRefreshInterval is how often every Mistral channel publishes the
// allowance its key reports, as the balance gauge and as the remaining-ratio
// windows. It is five minutes, the same cadence as the Command Code and
// Antigravity loops, and it keeps the "quota figure older than ten minutes"
// alert satisfied: one tick plus the thirty-second request timeout stays inside
// the threshold.
const MistralBalanceRefreshInterval = 5 * time.Minute

// errMistralBalanceRefreshInFlight reports a channel whose balance another write
// is already updating. The update is skipped instead of queued: the write in
// flight stores the same allowance, and a second read would only race it.
var errMistralBalanceRefreshInFlight = errors.New("Mistral channel balance refresh already in flight")

// mistralBalanceLocks holds one mutex per channel id, shared by the balance
// sweep and the allowance loop. Channel.UpdateBalance writes balance and
// balance_updated_time without a version check, so two readers that finish at
// the same time would let the older figure win.
var mistralBalanceLocks sync.Map

// tryLockMistralBalance takes the write lock of one channel. The second value is
// false when another write already holds it, which is the caller's signal to
// skip the channel instead of waiting.
func tryLockMistralBalance(channelID int) (func(), bool) {
	lock, _ := mistralBalanceLocks.LoadOrStore(channelID, &sync.Mutex{})
	mutex := lock.(*sync.Mutex)
	if !mutex.TryLock() {
		return nil, false
	}
	return mutex.Unlock, true
}

// refreshMistralChannelBalances reads the allowance of every Mistral channel and
// stores it as the balance. Every channel is visited, including one an admin
// disabled by hand: the balance sweep reads an enabled channel and one it
// disabled itself for its balance, so without this loop a disabled channel keeps
// its old balance and its old gauge. The status is left alone here; bringing a
// channel the sweep disabled back is the sweep's job.
func refreshMistralChannelBalances() {
	channels, err := model.GetAllChannels(0, 0, true, false)
	if err != nil {
		common.SysError(common.LogText("failed to list channels for the Mistral allowance refresh: %s", err.Error()))
		return
	}
	for _, channel := range channels {
		if channel.Type != constant.ChannelTypeMistral {
			continue
		}
		if _, err := updateChannelMistralBalance(channel); err != nil {
			if errors.Is(err, errMistralBalanceRefreshInFlight) {
				continue
			}
			common.SysLog(common.LogText("failed to refresh Mistral channel balance: channel_id=%d, error=%v", channel.Id, err))
		}
		time.Sleep(common.RequestInterval)
	}
}

// StartMistralBalanceRefresh polls the Mistral allowance in the background so the
// balance gauge always carries a recent figure. The first lookup runs at
// startup, which keeps a restarted process from publishing an old balance until
// the first tick.
func StartMistralBalanceRefresh(interval time.Duration) {
	if interval <= 0 {
		return
	}
	refreshMistralChannelBalances()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for range ticker.C {
		refreshMistralChannelBalances()
	}
}

// mistralQuotaWindows lists the allowances the source reported, one window per
// budget. A plan that carries a Vibe and an API side publishes both, each with
// its own plan amount and reset date; a plan whose API side has no allowance
// publishes the Vibe side alone.
func mistralQuotaWindows(quota *service.MistralQuota) []appmetrics.QuotaWindow {
	windows := make([]appmetrics.QuotaWindow, 0, len(quota.Budgets))
	for _, budget := range quota.Budgets {
		windows = append(windows, appmetrics.QuotaWindow{
			Scope:          budget.Scope,
			Window:         "monthly",
			RemainingRatio: clampMistralQuotaRatio(1 - budget.UsagePercentage/100),
			ResetAt:        budget.ResetAt,
		})
	}
	return windows
}

func clampMistralQuotaRatio(value float64) float64 {
	if value < 0 {
		return 0
	}
	if value > 1 {
		return 1
	}
	return value
}
