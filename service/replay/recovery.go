package replay

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/go-redis/redis/v8"
)

// Recheck both the deadline and the body atomically. The scan can race a
// different manager that finishes recovery and starts accepting work again.
var removeOrphan = redis.NewScript(`
local deadline = redis.call("ZSCORE", KEYS[1], ARGV[1])
if deadline and tonumber(deadline) <= tonumber(ARGV[2]) and redis.call("EXISTS", KEYS[2]) == 0 then
  return redis.call("ZREM", KEYS[1], ARGV[1])
end
return 0`)

// Every finish must own a live reservation. A competing manager or the
// original worker can win the race without replacing an existing terminal.
func (limit capacity) recoverRuns(ctx context.Context, client *redis.Client) error {
	ids, err := client.ZRangeByScore(ctx, limit.index+":active", &redis.ZRangeBy{Min: "-inf", Max: strconv.FormatInt(time.Now().Unix(), 10), Count: 8}).Result()
	if err != nil {
		return err
	}
	for _, id := range ids {
		key := prefix + "run:" + id
		data, err := client.Get(ctx, key).Bytes()
		if errors.Is(err, redis.Nil) {
			keys := []string{limit.index + ":active", key}
			if err := removeOrphan.Run(ctx, client, keys, id, time.Now().Unix()).Err(); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		var run Run
		if err := openRecord(key, data, &run); err != nil {
			return err
		}
		if run.ID != id {
			return ErrInvalid
		}
		if run.Status == "running" {
			run.Status, run.Error = "failed", "timeout"
		}
		if err := run.persist(ctx, "finish"); err != nil {
			if errors.Is(err, ErrStorage) {
				return limit.repair(ctx, client)
			}
			return err
		}
	}
	return nil
}

// Quarantine this namespace during reconciliation. The two passes recover
// missing scores from the original TTL, then measure the remaining ciphertext.
// Keep progress fields outside the valid ID alphabet. A successor continues
// from the shared cursor without extending any payload's lifetime.
var reconcileCapacity = redis.NewScript(`
local index, sizes, active, work = KEYS[1], KEYS[2], KEYS[3], KEYS[4]
local base, meta, lifetime, ceiling, now = ARGV[1], ARGV[2], tonumber(ARGV[3]), tonumber(ARGV[4]), tonumber(ARGV[5])
local cursor = redis.call("HGET",work,"@cursor") or "0"
if cursor ~= "done" then
 local part=redis.call("HSCAN",sizes,cursor,"COUNT",32)
 for i=1,#part[2],2 do
  local name=part[2][i]
  if string.sub(name,1,1) ~= "@" and not redis.call("ZSCORE",index,name) then
   local remaining=redis.call("PTTL",base..name)
   if remaining>0 then redis.call("ZADD",index,now-lifetime+remaining/1000,name) end
  end
 end
 redis.call("HSET",work,"@cursor",part[1]=="0" and "done" or part[1])
 redis.call("EXPIRE",work,600)
 if part[1]~="0" then return 0 end
end
local offset=tonumber(redis.call("HGET",work,"@offset") or 0)
local used=tonumber(redis.call("HGET",work,"@bytes") or 0)
local reserved=tonumber(redis.call("HGET",work,"@reserved") or 0)
for _,name in ipairs(redis.call("ZRANGE",index,offset,offset+31)) do
 local length=redis.call("STRLEN",base..name)
 if length==0 then
  if meta~="" then redis.call("DEL",meta..name) end
  redis.call("ZREM",index,name)
  redis.call("ZREM",active,name)
 else
  if meta~="" then length=length+redis.call("STRLEN",meta..name) end
  if redis.call("ZSCORE",active,name) then reserved=reserved+ceiling-length end
  used=used+length
  offset=offset+1
  redis.call("HSET",work,name,length)
 end
end
redis.call("HSET",work,"@bytes",used,"@reserved",reserved,"@offset",offset)
redis.call("EXPIRE",work,600)
if offset<redis.call("ZCARD",index) then return 0 end
redis.call("HDEL",work,"@offset","@cursor")
redis.call("HSET",work,"@total",used+reserved)
redis.call("RENAME",work,sizes)
redis.call("EXPIRE",sizes,lifetime+60)
redis.call("EXPIRE",index,lifetime+60)
return 1`)

func (limit capacity) repair(ctx context.Context, client *redis.Client) error {
	base, meta := prefix+"snapshot:", prefix+"meta:"
	if limit.kind == "report" {
		base, meta = prefix+"run:", ""
	}
	keys := []string{limit.index, limit.index + ":sizes", limit.index + ":active", limit.index + ":repair"}
	return reconcileCapacity.Run(ctx, client, keys, base, meta, retention/time.Second, MaxSnapshotBytes, time.Now().Unix()).Err()
}
