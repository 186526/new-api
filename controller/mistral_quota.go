package controller

import (
	"context"
	"errors"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	appmetrics "github.com/QuantumNous/new-api/pkg/metrics"
	"github.com/QuantumNous/new-api/service"
)

// MistralQuotaRefreshInterval is how often the configured Mistral accounts
// publish their monthly allowance to the metrics endpoint. Each tick reads every
// account once, with the key its channel carries, which the deployed one-minute
// value turns into one request per account a minute, with no pause between them
// because POLLING_INTERVAL is unset. A failed refresh stretches the wait between
// ticks: a rejected credential backs off to six intervals, any other failed
// source to two, and a tick in which every account answers re-jitters the
// interval. Each tick still adds jitter so the accounts do not poll on an exact
// schedule.
const MistralQuotaRefreshInterval = time.Minute

const mistralQuotaMaxBackoff = time.Hour

type mistralQuotaRefreshResult struct {
	authFailed bool
	failed     bool
}

func refreshMistralQuotas() mistralQuotaRefreshResult {
	return refreshMistralQuotasContext(context.Background())
}

// refreshMistralQuotasContext is the tick the loop runs. It takes the context so
// a cancellation aborts the request in flight instead of letting the loop outlive
// the process it serves, and so it stops between the accounts of one tick rather
// than after the whole tick.
func refreshMistralQuotasContext(ctx context.Context) mistralQuotaRefreshResult {
	accounts, err := service.LoadMistralQuotaAccounts()
	if err != nil {
		common.SysError(common.LogText("failed to load Mistral quota accounts: %s", err.Error()))
		return mistralQuotaRefreshResult{failed: true}
	}
	if len(accounts) == 0 {
		return mistralQuotaRefreshResult{}
	}

	client := service.NewMistralQuotaClient()
	result := mistralQuotaRefreshResult{}
	channels := loadMistralChannelIndex()
	if channels.readErr != nil {
		common.SysError(common.LogText("failed to list channels for the Mistral quota refresh: %s", channels.readErr.Error()))
	}
	missing := newMistralMissingChannels(accounts)
	missing.recordChannels(channels)
	for _, account := range accounts {
		if err := ctx.Err(); err != nil {
			// The loop is stopping, so the accounts not read yet are not a failed
			// refresh: reporting one would put the next tick on the backoff.
			return result
		}
		// The channel is resolved before the allowance is read, so the allowance
		// is read with the key the channel actually calls the upstream with
		// instead of the key recorded in the accounts file, and so the series of an
		// account whose channel is gone is labelled channel_configured="false"
		// instead of reading as a live channel.
		channel, orphaned := channels.resolve(account.Channel)
		account.ChannelKey = mistralChannelKey(channel)
		quota, err := client.Fetch(ctx, account)
		if err != nil {
			if ctx.Err() != nil {
				return result
			}
			result.failed = true
			var authErr *service.MistralQuotaAuthError
			if errors.As(err, &authErr) {
				result.authFailed = true
			}
			common.SysLog(common.LogText("failed to refresh Mistral quota: channel=%s, error=%v", account.Channel, err))
			continue
		}
		appmetrics.ObserveUpstreamQuota(appmetrics.UpstreamQuota{
			Channel:         quota.Channel,
			Windows:         mistralQuotaWindows(quota),
			RefreshedAt:     quota.FetchedAt,
			ChannelOrphaned: orphaned,
		})
		if orphaned {
			missing.recordAbsent(account.Channel)
		}
		// The channel balance is the largest headroom left across the account's
		// independent ledgers, and the balance sweep visits a disabled channel
		// only when it disabled it itself, so it is refreshed here for every
		// configured channel instead. An account without a channel has no
		// balance to store.
		if err := storeMistralChannelBalance(channel, quota); err != nil {
			common.SysLog(common.LogText("failed to refresh Mistral channel balance: channel=%s, error=%v", account.Channel, err))
		}
		// A zero interval fires the timer at once, so the pause costs nothing
		// unless POLLING_INTERVAL sets one, and a cancellation ends the wait here
		// rather than after it.
		pause := time.NewTimer(common.RequestInterval)
		select {
		case <-ctx.Done():
			pause.Stop()
			return result
		case <-pause.C:
		}
	}
	missing.logOnce()
	return result
}

// mistralMissingChannels reports the configured accounts whose allowance has no
// channel behind it, so a channel deleted by mistake is named in the log instead
// of only losing its balance. The channels are read once per tick and every
// account of that tick is resolved against the same read.
type mistralMissingChannels struct {
	names    map[string]struct{}
	absent   []string
	channels []string
	loadErr  string
}

func newMistralMissingChannels(accounts []service.MistralQuotaAccount) *mistralMissingChannels {
	missing := &mistralMissingChannels{names: make(map[string]struct{}, len(accounts))}
	for _, account := range accounts {
		missing.names[account.Channel] = struct{}{}
	}
	return missing
}

// recordChannels keeps the Mistral channels of the tick and, when the table
// could not be read, the error that kept them from being resolved. An unreadable
// table turns no account into a missing one: the report would otherwise name
// every account as lost.
func (m *mistralMissingChannels) recordChannels(channels mistralChannelIndex) {
	if channels.readErr != nil {
		m.loadErr = channels.readErr.Error()
		return
	}
	m.channels = channels.names
}

// recordAbsent adds the account whose allowance was published without a channel
// behind it. The names come from the quota configuration, so only a configured
// account can reach the list.
func (m *mistralMissingChannels) recordAbsent(account string) {
	if _, ok := m.names[account]; !ok {
		return
	}
	m.absent = append(m.absent, account)
}

// logOnce writes one line for the accounts that have no channel. The line is
// written when a refresh first finds them and again only when the report
// changes: a channel deleted by mistake is reported again after the channel list
// is edited or read again, and a missing account does not hide the lines of the
// other accounts, because their balance line keeps its place in the log.
func (m *mistralMissingChannels) logOnce() {
	if len(m.absent) == 0 {
		return
	}
	slices.Sort(m.absent)
	slices.Sort(m.channels)
	absent := slices.Compact(slices.Clone(m.absent))
	report := strings.Join(absent, ", ") + "|" +
		strings.Join(slices.Compact(m.channels), ", ") + "|" + m.loadErr
	mistralMissingChannelLog.mu.Lock()
	defer mistralMissingChannelLog.mu.Unlock()
	if mistralMissingChannelLog.reported == report {
		return
	}
	mistralMissingChannelLog.reported = report
	common.SysLog(common.LogText(
		"no Mistral channel carries the name of the configured quota accounts %s, so their allowance is published without a channel balance",
		strings.Join(absent, ", ")))
}

// mistralMissingChannelLog holds the report of the last logged line, so the next
// refresh only logs a report that changed.
var mistralMissingChannelLog struct {
	mu       sync.Mutex
	reported string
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

// StartMistralQuotaRefresh polls the monthly allowances in the background until
// ctx is cancelled. The first lookup runs at startup so a restarted process does
// not report an empty quota until the first tick. A rejected credential backs off
// for up to an hour instead of retrying a dead cookie or a refused key at the
// normal cadence.
func StartMistralQuotaRefresh(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		return
	}
	wait := time.Duration(0)
	for {
		if err := ctx.Err(); err != nil {
			return
		}
		if wait > 0 {
			timer := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
		result := refreshMistralQuotasContext(ctx)
		if ctx.Err() != nil {
			return
		}
		switch {
		case result.authFailed:
			wait = min(6*interval, mistralQuotaMaxBackoff)
		case result.failed:
			wait = min(2*interval, mistralQuotaMaxBackoff)
		default:
			wait = jitterMistralQuotaInterval(interval)
		}
	}
}

func jitterMistralQuotaInterval(interval time.Duration) time.Duration {
	jitter := interval / 5
	if jitter <= 0 {
		return interval
	}
	return interval + rand.N(jitter)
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
