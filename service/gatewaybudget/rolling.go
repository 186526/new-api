package gatewaybudget

import (
	"context"
	"github.com/go-redis/redis/v8"
	"slices"
	"strconv"
)

type Window struct {
	Subject string
	Seconds int
	Quota   int
}
type Windows []Window

func (window Window) key() string {
	return "gateway:rolling:v1:" + window.Subject + ":" + strconv.Itoa(window.Seconds)
}

// Limits can be shared by a request and independent tool calls. Never mutate a previous snapshot.
func (limits Limits) WithWindow(next Window) Limits {
	var windows Windows
	if limits.Rolling != nil {
		for index, current := range *limits.Rolling {
			if current.Subject != next.Subject || current.Seconds != next.Seconds {
				continue
			}
			if current.Quota <= next.Quota {
				return limits
			}
			windows = slices.Clone(*limits.Rolling)
			windows[index] = next
			limits.Rolling = &windows
			return limits
		}
		windows = slices.Clone(*limits.Rolling)
	}
	windows = append(windows, next)
	limits.Rolling = &windows
	return limits
}

// A view advances expiration with the same bounded work as a reservation.
func (window Window) Usage(ctx context.Context, client *redis.Client) (int64, int64, error) {
	if client == nil {
		return 0, 0, ErrUnavailable
	}
	key := window.key()
	for range 8 {
		values, err := windowUsage.Run(ctx, client, []string{key, key + ":events"}, window.Seconds).Int64Slice()
		if err != nil || len(values) != 3 {
			return 0, 0, ErrUnavailable
		}
		if values[2] < 128 {
			return values[0], values[1], nil
		}
	}
	return 0, 0, ErrUnavailable
}

var windowUsage = redis.NewScript(`
local ledger,events = KEYS[1],KEYS[2]
local values = redis.call('HMGET', ledger,'spent','pending')
if redis.call('EXISTS',ledger)==1 and (not values[1] or not values[2]) then return {} end
local spent,pending = tonumber(values[1] or 0),tonumber(values[2] or 0)
if not spent or not pending or spent<0 or pending<0 or (spent>0)~=(redis.call('ZCARD',events)>0) then return {} end
local width=tonumber(ARGV[1])
local clock=redis.call('TIME')
local now=tonumber(clock[1])*1000+math.floor(tonumber(clock[2])/1000)
` + expireWindow + `
return {spent,pending,#aged}`)

const expireWindow = `
    local aged = redis.call('ZRANGEBYSCORE',events,'-inf',now-width*1000,'LIMIT',0,128)
    for _,event in ipairs(aged) do
      spent = spent - tonumber(string.match(event,'^(%d+):'))
    end
    if spent < 0 then return -3 end
    if #aged > 0 then
      redis.call('ZREM', events, unpack(aged))
      redis.call('HSET', ledger,'spent',spent)
    end
`

// All dimensions are checked before any hold changes. Expiration is independent
// of the caller's outcome. Backlogs conservatively overcount until drained.
const rollingScript = `
if #KEYS > 2 then
  local clock = redis.call('TIME')
  local now = tonumber(clock[1])*1000 + math.floor(tonumber(clock[2])/1000)
  local field = 'hold:'..owner
  local changes = {}
  for i = 3, #KEYS, 2 do
    local ledger, events = KEYS[i], KEYS[i+1]
    local width, cap = tonumber(ARGV[i+4]), tonumber(ARGV[i+5])
    local counters = redis.call('HMGET', ledger, 'spent', 'pending', field)
    if (not counters[1] or not counters[2]) and redis.call('EXISTS',ledger)==1 then return -3 end
    local spent, pending, held = tonumber(counters[1] or 0), tonumber(counters[2] or 0), tonumber(counters[3] or 0)
    if not spent or not pending or not held or spent < 0 or held < 0 or pending < held then return -3 end
    if (spent > 0) ~= (redis.call('ZCARD',events)>0) then return -3 end
    local tracked = redis.call('HEXISTS', KEYS[1], request..':'..ledger)
    if tracked == 1 and (not counters[3] or held ~= prior) then return -3 end
    if tracked == 0 and counters[3] then return -2 end
` + expireWindow + `
    if action == 'verify' then
      if tracked == 0 then return -2 end
    elseif action == 'finish' then
      if tracked == 1 then
        changes[i] = {spent+amount, pending-held, width}
      end
    else
      if spent+pending-held+amount > cap then return -1 end
      changes[i] = {spent, pending-held+amount, width}
    end
  end
  for i,change in pairs(changes) do
    local ledger, events = KEYS[i], KEYS[i+1]
    redis.call('HSET',ledger,'spent',change[1],'pending',change[2])
    if action == 'finish' then
      redis.call('HDEL',ledger,field)
      if amount > 0 then
        redis.call('ZADD',events,now,amount..':'..owner)
      end
      if redis.call('HLEN',ledger)==2 then
        redis.call('EXPIRE',ledger,change[3]+60)
        redis.call('EXPIRE',events,change[3]+60)
      end
    else
      redis.call('HSET',KEYS[1],request..':'..ledger,1)
      redis.call('HSET',ledger,field,amount)
      redis.call('PERSIST',ledger)
      redis.call('PERSIST',events)
    end
  end
end
`
