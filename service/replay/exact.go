package replay

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/186526/new-api/common"
	"github.com/go-redis/redis/v8"
)

const (
	exactPrefix      = "gateway:exact:v1:data:"
	exactStats       = "gateway:exact:v1:stats"
	exactLifetime    = 5 * time.Minute
	ExactMaxResponse = 256 << 10
)

type ExactAnswer struct {
	Body  json.RawMessage
	Quota int
}

type ExactUsage struct {
	Hits       int64 `json:"hits"`
	Misses     int64 `json:"misses"`
	SavedQuota int64 `json:"saved_quota"`
	Count      int64 `json:"count"`
	Bytes      int64 `json:"bytes"`
	MaxBytes   int64 `json:"max_bytes"`
}

func exactClient() *redis.Client {
	if state := storage.Load(); state != nil && state.ready.Load() {
		return state.client
	}
	return nil
}

func exactCapacity() int {
	const ceiling = 4 << 20
	return max(0, min(ceiling, common.GetEnvOrDefault("EXACT_CACHE_MAX_BYTES", ceiling)))
}

// Independent keys have real TTLs. Only their sizes survive until the next
// bounded sweep. A full cache never displaces reports or unexpired answers.
var exactWrite = redis.NewScript(`
local index,sizes,stats = KEYS[1],KEYS[2],KEYS[3]
local action,key,payload = ARGV[1],KEYS[4],ARGV[2]
local cap,ttl = tonumber(ARGV[3]),tonumber(ARGV[4])
local time = redis.call('TIME')
local now = tonumber(time[1])*1000 + math.floor(tonumber(time[2])/1000)
local count = redis.call('ZCARD',index)
if count > 512 then return {-1} end
local function isAnswer(entry)
  return string.match(entry,'^gateway:exact:v1:data:[%w_%-]+$')
end
if action == 'clear' then
  local keys = redis.call('ZRANGE',index,0,-1)
  for _,entry in ipairs(keys) do
    if not isAnswer(entry) then return {-1} end
  end
  if #keys>0 then redis.call('DEL', unpack(keys)) end
  redis.call('DEL',index,sizes,stats)
  return {1}
end
local used = tonumber(redis.call('HGET',sizes,'@bytes') or 0)
if not used or used < count or (count>0 and redis.call('HLEN',sizes)~=count+1) then return {-1} end
local batch = 32
if action=='stats' then batch = 512 end
for _,entry in ipairs(redis.call('ZRANGEBYSCORE',index,'-inf',now,'LIMIT',0,batch)) do
  if not isAnswer(entry) then return {-1} end
  local size = tonumber(redis.call('HGET',sizes,entry))
  if not size or size<1 or used<size then return {-1} end
  used,count = used-size,count-1
  redis.call('DEL',entry)
  redis.call('HDEL',sizes,entry)
  redis.call('ZREM',index,entry)
  redis.call('HSET',sizes,'@bytes',used)
end
if action=='stats' then
  local totals = redis.call('HMGET',stats,'hits','misses','saved')
  return {1,count,used,tonumber(totals[1] or 0),tonumber(totals[2] or 0),tonumber(totals[3] or 0)}
end
if redis.call('ZSCORE',index,key) then return {1} end
if count>=512 or used+#payload>cap then return {0} end
redis.call('SET',key,payload,'PX',ttl)
redis.call('ZADD',index,now+ttl,key)
redis.call('HSET',sizes,key,#payload,'@bytes',used+#payload)
redis.call('PEXPIRE',index,ttl+60000)
redis.call('PEXPIRE',sizes,ttl+60000)
return {1}
`)

func exactUpdate(parent context.Context, action, key string, raw []byte) ([]int64, error) {
	client := exactClient()
	if client == nil {
		return nil, ErrStorage
	}
	ctx, cancel := context.WithTimeout(parent, 150*time.Millisecond)
	defer cancel()
	keys := []string{exactPrefix + "@index", exactPrefix + "@sizes", exactStats, key}
	results, err := exactWrite.Run(ctx, client, keys, action, raw, exactCapacity(), exactLifetime.Milliseconds()).Int64Slice()
	if err != nil || len(results) == 0 || results[0] < 0 {
		return nil, ErrStorage
	}
	if results[0] == 0 {
		return nil, ErrCapacity
	}
	return results, nil
}

func StoreExact(ctx context.Context, id string, answer ExactAnswer) error {
	if !validID.MatchString(id) || len(answer.Body) > ExactMaxResponse || answer.Quota < 0 || answer.Quota > common.MaxQuota {
		return ErrInvalid
	}
	key := exactPrefix + id
	data, err := seal(key, answer)
	if err != nil {
		return err
	}
	_, err = exactUpdate(ctx, "put", key, data)
	return err
}

func LoadExact(parent context.Context, id string) (ExactAnswer, error) {
	var answer ExactAnswer
	client := exactClient()
	if client == nil || !validID.MatchString(id) || exactCapacity() == 0 {
		return answer, ErrStorage
	}
	ctx, cancel := context.WithTimeout(parent, 100*time.Millisecond)
	defer cancel()
	key := exactPrefix + id
	data, err := client.Get(ctx, key).Bytes()
	if errors.Is(err, redis.Nil) {
		if err := client.HIncrBy(ctx, exactStats, "misses", 1).Err(); err != nil {
			return answer, ErrStorage
		}
		return answer, ErrNotFound
	}
	if err != nil {
		return answer, ErrStorage
	}
	if err := openRecord(key, data, &answer); err != nil {
		return ExactAnswer{}, err
	}
	return answer, nil
}

func RecordExactHit(parent context.Context, quota int) error {
	client := exactClient()
	if client == nil {
		return ErrStorage
	}
	ctx, cancel := context.WithTimeout(parent, 100*time.Millisecond)
	defer cancel()
	_, err := client.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
		pipe.HIncrBy(ctx, exactStats, "hits", 1)
		pipe.HIncrBy(ctx, exactStats, "saved", int64(quota))
		return nil
	})
	return err
}

func ExactStats(ctx context.Context) (ExactUsage, error) {
	results, err := exactUpdate(ctx, "stats", exactStats, nil)
	if err != nil || len(results) != 6 {
		return ExactUsage{}, ErrStorage
	}
	return ExactUsage{Count: results[1], Bytes: results[2], MaxBytes: int64(exactCapacity()), Hits: results[3], Misses: results[4], SavedQuota: results[5]}, nil
}

func ClearExact(ctx context.Context) error {
	_, err := exactUpdate(ctx, "clear", exactStats, nil)
	return err
}
