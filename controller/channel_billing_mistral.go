package controller

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	appmetrics "github.com/QuantumNous/new-api/pkg/metrics"
	"github.com/QuantumNous/new-api/service"
)

// mistralChannelIndex answers which Mistral channel carries the name of a
// configured quota account. A refresh reads the channel table once per tick and
// resolves every account against that read, so the accounts of one tick cannot
// disagree about which channels exist.
type mistralChannelIndex struct {
	byName map[string]*model.Channel
	names  []string
	// readErr is the failure to read the channel table. Every account of the
	// tick then stays labelled as configured: an unreadable table says nothing
	// about a channel being gone, and hiding a live channel is worse than
	// showing an orphan until the next tick reads the table again.
	readErr error
}

func loadMistralChannelIndex() mistralChannelIndex {
	index := mistralChannelIndex{byName: make(map[string]*model.Channel)}
	channels, err := model.GetAllChannels(0, 0, true, true)
	if err != nil {
		index.readErr = err
		return index
	}
	for _, channel := range channels {
		if channel.Type != constant.ChannelTypeMistral {
			continue
		}
		index.names = append(index.names, channel.Name)
		if _, exists := index.byName[channel.Name]; !exists {
			index.byName[channel.Name] = channel
		}
	}
	return index
}

// resolve returns the channel that carries the account name together with
// whether the account's allowance has lost its channel. The second value is the
// channel_configured label: false only when the table was read and no channel
// carries the name.
func (i mistralChannelIndex) resolve(name string) (*model.Channel, bool) {
	if i.readErr != nil {
		return nil, false
	}
	channel, ok := i.byName[name]
	return channel, !ok
}

// errMistralChannelWithoutKey reports a Mistral channel that carries no key.
// Such a channel cannot call the upstream, so its allowance cannot be read; it
// is an error and not a balance of zero, which the sweep would take as an
// exhausted plan and disable the channel for.
var errMistralChannelWithoutKey = errors.New("Mistral channel has no key")

// quotaAccountForChannel builds the allowance account of a channel from the key
// the channel carries. The public billing endpoint reports the plan amount of
// its own sides, so no configured amount or credential is needed.
func quotaAccountForChannel(channel *model.Channel) service.MistralQuotaAccount {
	if channel == nil {
		return service.MistralQuotaAccount{}
	}
	return service.MistralQuotaAccount{
		Channel:    channel.Name,
		ChannelKey: mistralChannelKey(channel),
	}
}

// updateChannelMistralBalance reports what is left of the channel's allowance as
// the channel balance, and publishes the allowance windows to the metrics
// endpoint. A plan may carry a Vibe and an API side with their own plan amount and
// reset date, and the channel draws on both, so the balance is the headroom of the
// side that still has any. The allowance is read with the channel's own key, which
// is the credential the channel is billed on.
func updateChannelMistralBalance(channel *model.Channel) (float64, error) {
	// The balance sweep and the five-minute allowance loop both land here, and
	// UpdateBalance writes the two balance columns without a version check, so
	// only one of them may write a channel at a time. The other skips the
	// channel for this round rather than waiting: the winner stores the same
	// allowance.
	unlock, locked := tryLockMistralBalance(channel.Id)
	if !locked {
		return 0, errMistralBalanceRefreshInFlight
	}
	defer unlock()
	account := quotaAccountForChannel(channel)
	if account.ChannelKey == "" {
		common.SysError(common.LogText(
			"Mistral channel #%d %q carries no key, so its allowance cannot be read", channel.Id, channel.Name))
		return 0, errMistralChannelWithoutKey
	}
	quota, err := service.FetchMistralQuota(context.Background(), account)
	if err != nil {
		var authErr *service.MistralQuotaAuthError
		if errors.As(err, &authErr) {
			common.SysError(common.LogText(
				"Mistral rejected the key of channel #%d %q: %s", channel.Id, channel.Name, err.Error()))
		}
		return 0, err
	}
	appmetrics.ObserveUpstreamQuota(appmetrics.UpstreamQuota{
		Channel:     quota.Channel,
		Windows:     mistralQuotaWindows(quota),
		RefreshedAt: quota.FetchedAt,
		Status:      channel.Status,
	})
	balance, err := applyMistralChannelBalance(channel, quota)
	if err == nil {
		publishMistralWindows(channel, quota)
	}
	return balance, err
}

// mistralChannelKey returns the key a channel calls the upstream with, or an
// empty string for a channel that carries none. A Mistral channel holds one key,
// so the first key of a multi-line value is the one it uses.
func mistralChannelKey(channel *model.Channel) string {
	if channel == nil {
		return ""
	}
	keys := channel.GetKeys()
	if len(keys) == 0 {
		return ""
	}
	return strings.TrimSpace(keys[0])
}

// storeMistralChannelBalance stores the allowance of a channel whose quota was
// already fetched by the quota refresh, so the balance does not wait for the
// channel balance sweep, which reads a disabled channel only when it disabled it
// for its balance. A nil channel is an account without a channel: its allowance
// is still published as the upstream quota, but there is no channel balance to
// store.
func storeMistralChannelBalance(channel *model.Channel, quota *service.MistralQuota) error {
	if channel == nil {
		return nil
	}
	_, err := applyMistralChannelBalance(channel, quota)
	return err
}

// applyMistralChannelBalance stores what is left of the account's allowance as
// the channel balance. A plan may carry a Vibe and an API side, each with its own
// plan amount and reset date, and a channel draws on both: the API side running
// out does not take the channel out of service, because the Vibe side still has
// headroom. The balance is therefore zero only when every side is exhausted, and
// otherwise the headroom of a side that still has any. Taking the smallest side
// instead would zero the balance of every channel whose key carries an exhausted
// API plan, and the sweep disables a channel at a balance of zero.
func applyMistralChannelBalance(channel *model.Channel, quota *service.MistralQuota) (float64, error) {
	if len(quota.Budgets) == 0 {
		return 0, common.NewMessage(fmt.Sprintf(
			"Mistral quota account %q reported no monthly allowance", channel.Name))
	}
	balance := 0.0
	hasPlanAmount := false
	for _, budget := range quota.Budgets {
		if budget.LimitUSD <= 0 {
			continue
		}
		hasPlanAmount = true
		balance = max(balance, budget.LimitUSD*(1-budget.UsagePercentage/100))
	}
	if !hasPlanAmount {
		return 0, common.NewMessage(fmt.Sprintf(
			"Mistral quota account %q has no plan amount for its monthly allowance", channel.Name))
	}
	channel.UpdateBalance(balance)
	appmetrics.ObserveChannelBalanceUSD(channel.Name, channel.Id, channel.Status, balance)
	return balance, nil
}
