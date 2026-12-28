package service

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/model"
)

type promptCachePolicy struct {
	samples   int64
	threshold int
}

type promptCacheAlert struct {
	ID        string           `json:"event_id"`
	Hour      int64            `json:"hour_start"`
	Requests  int64            `json:"requests"`
	HitRate   float64          `json:"hit_rate"`
	Threshold int              `json:"threshold_percent"`
	Reasons   map[string]int64 `json:"miss_reasons"`
}

func sendCacheAlert(ctx context.Context, alert promptCacheAlert) error {
	payload, err := common.Marshal(alert)
	if err != nil {
		return err
	}
	return postGatewayNotice(ctx, "PROMPT_CACHE", alert.ID, payload)
}

func (policy promptCachePolicy) check(ctx context.Context, hour int64, send func(context.Context, promptCacheAlert) error) error {
	notice := model.PromptCacheNotice{HourStart: hour}
	claimed, err := notice.Claim(ctx)
	if err != nil || !claimed {
		return err
	}
	rows, err := model.PromptCacheHours(ctx, model.PromptCacheFilter{Start: hour, End: hour + 3600})
	if err != nil {
		return err
	}
	if len(rows) == 0 || rows[0].Requests < policy.samples || rows[0].HitRate == nil || *rows[0].HitRate >= float64(policy.threshold)/100 {
		return notice.Finish(ctx)
	}
	reasons, err := notice.MissReasons(ctx)
	if err != nil {
		return err
	}
	alert := promptCacheAlert{ID: fmt.Sprintf("prompt-cache-%d", hour), Hour: hour, Requests: rows[0].Requests, HitRate: *rows[0].HitRate, Threshold: policy.threshold, Reasons: reasons}
	if err := send(ctx, alert); err != nil {
		return err
	}
	return notice.Finish(ctx)
}

func StartPromptCacheNotices(parent context.Context) context.CancelFunc {
	if os.Getenv("PROMPT_CACHE_WEBHOOK_URL") == "" {
		return func() {}
	}
	policy := promptCachePolicy{samples: int64(common.GetEnvOrDefault("PROMPT_CACHE_MIN_SAMPLES", 100)), threshold: common.GetEnvOrDefault("PROMPT_CACHE_MIN_HIT_PERCENT", 20)}
	if policy.samples <= 0 || policy.threshold <= 0 || policy.threshold > 100 {
		common.SysError(common.LogText("prompt cache notification failed"))
		return func() {}
	}
	ctx, cancel := context.WithCancel(parent)
	go func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				// Give settlements crossing the boundary one minute to commit.
				current := now.Truncate(time.Hour)
				if now.Sub(current) < time.Minute {
					continue
				}
				check, stop := context.WithTimeout(ctx, 10*time.Second)
				err := policy.check(check, current.Add(-time.Hour).Unix(), sendCacheAlert)
				stop()
				if err != nil && ctx.Err() == nil {
					common.SysError(common.LogText("prompt cache notification failed"))
				}
			}
		}
	}()
	return cancel
}
