package cachebreakdiff

import (
	"context"
	"encoding/json"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/go-redis/redis/v8"
)

const retention = 30 * time.Minute

type History struct {
	client   *redis.Client
	key      string
	seq      int64
	previous Turn
}

type entry struct {
	seq     int64
	turn    Turn
	expires time.Time
}

var local = struct {
	sync.Mutex
	items map[string]entry
	seq   atomic.Int64
}{items: make(map[string]entry)}

func Begin(parent context.Context, client *redis.Client, session string) *History {
	history := &History{client: client, key: "gateway:prefix:v1:" + session}
	if client == nil {
		local.Lock()
		defer local.Unlock()
		history.seq = local.seq.Add(1)
		if prior := local.items[session]; time.Now().Before(prior.expires) {
			history.previous = prior.turn
		}
		history.key = session
		return history
	}
	ctx, cancel := context.WithTimeout(parent, 150*time.Millisecond)
	defer cancel()
	pipe := client.TxPipeline()
	next := pipe.Incr(ctx, history.key+":sequence")
	old := pipe.HGet(ctx, history.key, "turn")
	pipe.Expire(ctx, history.key+":sequence", 2*retention)
	if _, err := pipe.Exec(ctx); err != nil && err != redis.Nil {
		return history
	}
	history.seq = next.Val()
	if raw, err := old.Bytes(); err == nil {
		if err := json.Unmarshal(raw, &history.previous); err != nil {
			history.previous = Turn{}
		}
	}
	return history
}

func (h *History) Compare(turn Turn) Report {
	prior := h.previous
	if prior.Channel == 0 && prior.Model == "" {
		kind := "first"
		if h.seq == 0 {
			kind = "unavailable"
		}
		return Report{Input: Difference{Kind: kind}, Output: Difference{Kind: kind}}
	}
	return Report{Input: compare(prior.Input, turn.Input), Output: compare(prior.Output, turn.Output), KeyChanged: prior.Key != turn.Key, ModelChanged: prior.Model != turn.Model, ChannelChanged: prior.Channel != turn.Channel, ProtocolChanged: prior.Protocol != turn.Protocol}
}

var commitTurn = redis.NewScript(`
local last=tonumber(redis.call("HGET",KEYS[1],"committed") or "0")
if last>=tonumber(ARGV[1]) or tonumber(redis.call("GET",KEYS[2]) or "0")<tonumber(ARGV[1]) then return 0 end
redis.call("HSET",KEYS[1],"committed",ARGV[1],"turn",ARGV[2])
redis.call("EXPIRE",KEYS[1],ARGV[3])
return 1`)

func (h *History) Commit(parent context.Context, turn Turn) {
	if h.seq == 0 {
		return
	}
	if h.client == nil {
		local.Lock()
		defer local.Unlock()
		if local.items[h.key].seq >= h.seq {
			return
		}
		if len(local.items) >= 512 {
			for key := range local.items {
				delete(local.items, key)
				break
			}
		}
		local.items[h.key] = entry{h.seq, turn, time.Now().Add(retention)}
		return
	}
	raw, err := json.Marshal(turn)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(parent, 150*time.Millisecond)
	defer cancel()
	if err := commitTurn.Run(ctx, h.client, []string{h.key, h.key + ":sequence"}, h.seq, raw, int(retention.Seconds())).Err(); err != nil {
		common.SysError(common.LogText("cache comparison could not store session fingerprints"))
	}
}
