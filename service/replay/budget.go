package replay

import (
	"context"
	"time"

	"github.com/186526/new-api/setting/gatewaypolicy"
	"github.com/go-redis/redis/v8"
)

// Reserve before each call. An interrupted stream can still incur the full
// upstream charge, so the daily ceiling never reuses unused estimates.
var reserveScript = redis.NewScript(`
if redis.call("EXISTS",KEYS[2]) == 1 then return -1 end
local used=tonumber(redis.call("GET",KEYS[1]) or "0")
local amount=tonumber(ARGV[1])
if used + amount > tonumber(ARGV[2]) then return 0 end
redis.call("INCRBY",KEYS[1],amount)
redis.call("EXPIRE",KEYS[1],86400)
return 1`)

func (run *Run) reserve(ctx context.Context, amount int) error {
	if !StorageAvailable() {
		return ErrBudget
	}
	policy := gatewaypolicy.Get()
	if !policy.Enabled || !policy.Replay || amount <= 0 || amount > run.MaxQuota-run.ReservedQuota || amount > policy.ShadowQuota-run.ReservedQuota {
		return ErrBudget
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	day := time.Now().UTC().Format("20060102")
	if client := shared(); client != nil {
		ctx, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		keys := []string{prefix + "budget:" + day, prefix + "cancel:" + run.ID}
		granted, err := reserveScript.Run(ctx, client, keys, amount, policy.ShadowQuota).Int()
		if err == nil && granted == -1 {
			return context.Canceled
		}
		if err != nil || granted != 1 {
			return ErrBudget
		}
	} else {
		return ErrBudget
	}
	run.ReservedQuota += amount
	return nil
}
