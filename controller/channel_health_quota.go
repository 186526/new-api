package controller

import (
	"context"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel/antigravity/modelname"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/upstreamhealth"
)

func publishChannelWindows(channel *model.Channel, updated int64, windows []upstreamhealth.Window) {
	if !upstreamhealth.Enabled() || channel.ChannelInfo.IsMultiKey {
		return
	}
	upstreamhealth.PublishQuota(context.Background(), upstreamhealth.Quota{
		ChannelID: channel.Id, Account: service.QuotaAccount(channel), Updated: updated, Windows: windows,
	})
}

func publishCommandCodeWindows(channel *model.Channel, accounts []commandCodeCredits) {
	// A partial multi-account read must never qualify as a single account.
	if len(accounts) != 1 || channel.ChannelInfo.IsMultiKey || len(commandCodeCredentials(channel)) != 1 {
		return
	}
	credit := accounts[0]
	windows := make([]upstreamhealth.Window, 0, 2)
	for _, entry := range []struct {
		name  string
		value commandCodeCreditWindow
	}{
		{commandCodeWindowFiveHour, credit.WindowLimits.FiveHour},
		{commandCodeWindowWeekly, credit.WindowLimits.Weekly},
	} {
		window := entry.value
		if window.Cap <= 0 || window.Used < 0 || window.ResetAt <= 0 {
			continue
		}
		remaining := max(0, 1-window.Used/window.Cap)
		if credit.remainingUSD() <= 0 {
			remaining = 0
		}
		windows = append(windows, upstreamhealth.Window{Name: entry.name, Remaining: remaining, ResetAt: time.UnixMilli(window.ResetAt).Unix()})
	}
	publishChannelWindows(channel, time.Now().Unix(), windows)
}

func publishMistralWindows(channel *model.Channel, quota *service.MistralQuota) {
	var windows []upstreamhealth.Window
	for _, window := range mistralQuotaWindows(quota) {
		windows = append(windows, upstreamhealth.Window{
			Name: window.Window, Ledger: window.Scope, Remaining: window.RemainingRatio, ResetAt: window.ResetAt.Unix(),
		})
	}
	publishChannelWindows(channel, quota.FetchedAt.Unix(), windows)
}

func publishAntigravityWindows(channel *model.Channel, usage *service.AntigravityUsage) {
	var windows []upstreamhealth.Window
	for _, group := range usage.Groups {
		for _, bucket := range group.Buckets {
			window := upstreamhealth.Window{
				Name: bucket.Window, Model: modelname.Collapse(bucket.ModelID),
				Remaining: bucket.RemainingFraction, ResetAt: parseQuotaResetTime(bucket.ResetTime).Unix(),
			}
			// A named summary can cover several model families. Never extrapolate an
			// unknown summary to every model on the account.
			if window.Model == "" {
				family, _, _ := strings.Cut(strings.ToLower(bucket.BucketID), "-")
				if family == "" {
					family, _, _ = strings.Cut(strings.ToLower(group.DisplayName), " ")
				}
				switch family {
				case "gemini", "claude", "gpt":
					window.Family = family
				default:
					continue
				}
			}
			windows = append(windows, window)
		}
	}
	publishChannelWindows(channel, usage.FetchedAt, windows)
}
