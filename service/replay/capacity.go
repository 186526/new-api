package replay

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/186526/new-api/common"
	appmetrics "github.com/186526/new-api/pkg/metrics"
	"github.com/go-redis/redis/v8"
)

type capacity struct {
	kind  string
	index string
	bytes int64
	count int64
}

type recordWrite struct {
	action  string
	id      string
	created int64
	micros  int64
	data    []byte
	summary []byte
}

func newCapacity(kind string, bytes, count int) capacity {
	name := "REPLAY_" + strings.ToUpper(kind)
	limit := capacity{
		kind:  kind,
		index: indexKey,
		bytes: int64(common.GetEnvOrDefault(name+"_MAX_BYTES", bytes)),
		count: int64(common.GetEnvOrDefault(name+"_MAX_COUNT", count)),
	}
	if kind == "report" {
		limit.index = prefix + "run:index"
	}
	return limit
}

var capacityScript = redis.NewScript(`
local index, sizes, active = KEYS[1], KEYS[2], KEYS[3]
local action, id = ARGV[1], ARGV[2]
local maxBytes, maxCount, maxReport = tonumber(ARGV[3]), tonumber(ARGV[4]), tonumber(ARGV[5])
local created, ttl, now, lifetime, timeout = tonumber(ARGV[6]), tonumber(ARGV[7]), tonumber(ARGV[8]), tonumber(ARGV[9]), tonumber(ARGV[10])
local data, summary = ARGV[11], ARGV[12]
local count = redis.call("ZCARD", index)
local fields = redis.call("HLEN", sizes)
local used, reserved = 0, 0
local function fail() return {-1, 0, 0, 0} end
if redis.call("EXISTS",index..":repair") == 1 then return fail() end
if fields > 0 or count > 0 then
  used = tonumber(redis.call("HGET", sizes, "@bytes"))
  reserved = tonumber(redis.call("HGET", sizes, "@reserved"))
  local total = tonumber(redis.call("HGET", sizes, "@total"))
  if not used or not reserved or fields ~= count+3 or used < count or reserved < 0 then return fail() end
  if total ~= used + reserved or (count == 0 and total ~= 0) then return fail() end
end
local running = redis.call("ZCARD", active)
if running > count or reserved > running*maxReport then return fail() end
local function counters()
  redis.call("HSET", sizes, "@bytes", used, "@reserved", reserved, "@total", used+reserved)
end
if action == "clean" then
  local expired = redis.call("ZRANGEBYSCORE", index, "-inf", now-lifetime, "LIMIT", 0, 32)
  for _, name in ipairs(expired) do
    local length = tonumber(redis.call("HGET", sizes, name))
    if not length or length <= 0 or used < length then return fail() end
    if not redis.call("ZSCORE", active, name) then
      used = used-length
      count = count-1
      redis.call("HDEL", sizes, name)
      redis.call("ZREM", index, name)
      counters()
    end
  end
  if #expired < 32 and count > 0 then
    local audit = index..":audit"
    local offset = tonumber(redis.call("GET", audit) or 0)
    if not offset or offset < 0 or offset >= count then offset = 0 end
    for _, name in ipairs(redis.call("ZRANGE", index, offset, offset+31)) do
      local length = redis.call("STRLEN", KEYS[4]..name)
      if length == 0 then return fail() end
      if ARGV[13] == "snapshot" then
        length = length + redis.call("STRLEN", KEYS[5]..name)
      end
      if length ~= tonumber(redis.call("HGET", sizes, name)) then return fail() end
    end
    if offset+32 < count then
      redis.call("SET", audit, offset+32, "EX", 600)
    elseif offset > 0 then
      redis.call("DEL", audit)
    end
  end
  return {1, used, count, reserved}
end
local exists = redis.call("ZSCORE", index, id)
local prior = tonumber(redis.call("HGET", sizes, id) or "0")
if not prior or prior < 0 or (prior > 0) ~= (exists ~= false) then return fail() end
if exists then
  created = math.min(created, tonumber(exists))
  ttl = math.min(ttl, redis.call("PTTL", KEYS[4]))
  if action == "snapshot" then ttl = math.min(ttl, redis.call("PTTL", KEYS[5])) end
  if ttl <= 0 then return fail() end
end
local length = #data + #summary
local held = redis.call("ZSCORE", active, id)
local delta = length - prior
local hold = 0
if action == "start" then
  if exists or held then return fail() end
  hold = maxReport-length
elseif action == "update" or action == "finish" then
  if not exists or not held then return fail() end
  hold = prior-maxReport
  if action == "update" then hold = hold + maxReport-length end
elseif action ~= "snapshot" then
  return fail()
end
if used < prior or reserved + hold < 0 then return fail() end
if (not exists and count >= maxCount) or (delta+hold > 0 and used+reserved+delta+hold > maxBytes) then
  return {0, used, count, reserved}
end
if not exists then count = count + 1 end
used = used + delta
reserved = reserved + hold
redis.call("SET", KEYS[4], data, "PX", ttl)
if action == "snapshot" then redis.call("SET", KEYS[5], summary, "PX", ttl) end
if action == "start" then
  redis.call("ZADD", active, created + timeout, id)
  redis.call("EXPIRE", active, lifetime + 60)
elseif action == "finish" then
  redis.call("ZREM", active, id)
end
redis.call("ZADD", index, created, id)
redis.call("HSET", sizes, id, length)
counters()
redis.call("EXPIRE", index, lifetime + 60)
redis.call("EXPIRE", sizes, lifetime + 60)
return {1, used, count, reserved}`)

func (limit capacity) apply(ctx context.Context, client *redis.Client, record recordWrite) error {
	if limit.bytes < 0 || limit.bytes > 1<<52 || limit.count < 0 || limit.count > 1<<31-1 {
		return ErrStorage
	}
	if record.action == "clean" && limit.kind == "report" {
		if err := limit.recoverRuns(ctx, client); err != nil {
			return err
		}
	}
	dataKey := prefix + "snapshot:" + record.id
	if limit.kind == "report" {
		dataKey = prefix + "run:" + record.id
	}
	keys := []string{limit.index, limit.index + ":sizes", limit.index + ":active", dataKey, prefix + "meta:" + record.id}
	now := time.Now()
	ttl := time.Unix(record.created, 0).Add(retention).Sub(now).Milliseconds()
	if record.action != "clean" && (ttl <= 0 || ttl > retention.Milliseconds()) {
		return ErrInvalid
	}
	score := float64(record.created) + float64(record.micros%1_000_000)/1e6
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	values, err := capacityScript.Run(ctx, client, keys, record.action, record.id, limit.bytes,
		limit.count, MaxSnapshotBytes, score, ttl, now.Unix(), retention/time.Second,
		jobTimeout/time.Second+3, record.data, record.summary, limit.kind).Int64Slice()
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			return err
		}
		return ErrStorage
	}
	if len(values) != 4 || values[0] < 0 {
		appmetrics.ObserveReplay("failure", "capacity_accounting")
		if record.action == "clean" {
			return limit.repair(ctx, client)
		}
		return ErrStorage
	}
	appmetrics.SetReplayCapacity(limit.kind, values[1], limit.bytes, values[2], values[3])
	if values[0] == 0 {
		return ErrCapacity
	}
	return nil
}
