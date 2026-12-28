package upstreamhealth

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/186526/new-api/common"
	"github.com/go-redis/redis/v8"
)

const namespace = "gateway:health:v1:"
const activeKey = namespace + "active"

var local = struct {
	sync.Mutex
	lanes map[Route]*history
	quota map[int]Quota
	swept int64
}{lanes: make(map[Route]*history), quota: make(map[int]Quota)}

func shared() *redis.Client {
	if common.RedisEnabled {
		return common.RDB
	}
	return nil
}

func prune(now int64) {
	if local.swept == now {
		return
	}
	for route, lane := range local.lanes {
		if lane.updated <= now-600 {
			delete(local.lanes, route)
		}
	}
	for id, quota := range local.quota {
		if quota.Updated <= now-600 {
			delete(local.quota, id)
		}
	}
	local.swept = now
}

func Account(key string) string {
	if key == "" {
		return ""
	}
	return common.GenerateHMAC("upstream-window:" + key)
}

func quotaKey(id int) string { return namespace + "quota:" + strconv.Itoa(id) }

func PublishQuota(ctx context.Context, quota Quota) {
	if !Enabled() || quota.ChannelID <= 0 || quota.Account == "" {
		return
	}
	local.Lock()
	prune(time.Now().Unix())
	if local.quota[quota.ChannelID].Updated > quota.Updated {
		local.Unlock()
		return
	}
	local.quota[quota.ChannelID] = quota
	local.Unlock()
	client := shared()
	if client == nil {
		return
	}
	raw, err := json.Marshal(quota)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel()
	// Refresh loops may run concurrently on different admin instances.
	_ = client.Eval(ctx, `
 local prev=redis.call("GET",KEYS[1])
 if not prev or cjson.decode(prev).updated_at<=tonumber(ARGV[1]) then
 redis.call("SET",KEYS[1],ARGV[2],"EX",600)
 end
 return 1`, []string{quotaKey(quota.ChannelID)}, quota.Updated, raw).Err()
}

func key(route Route) string {
	encoded, _ := json.Marshal(route)
	return namespace + "lane:" + common.GenerateHMAC(string(encoded))
}

// Record accepts one final verdict per attempt. A zero duration means no
// stream token was observed and is excluded from latency calculations.
func Record(ctx context.Context, route Route, reason string, first time.Duration) {
	sample := observation{Reason: reason}
	if first > 0 {
		sample.Millis = max(1, first.Milliseconds())
	}
	record(ctx, route, sample)
}

func record(ctx context.Context, route Route, sample observation) {
	if !Enabled() || route.ChannelID <= 0 || route.Model == "" || len(route.Model) > 255 || route.Protocol == "" {
		return
	}
	now := time.Now()
	sample.At = now.UnixMicro()
	local.Lock()
	prune(now.Unix())
	if local.lanes[route] == nil {
		local.lanes[route] = &history{}
	}
	local.lanes[route].add(sample)
	local.Unlock()
	if client := shared(); client != nil {
		publish(ctx, client, route, sample)
	}
}

func publish(ctx context.Context, client *redis.Client, route Route, sample observation) {
	ctx, cancel := context.WithTimeout(ctx, 75*time.Millisecond)
	defer cancel()
	entry, _ := json.Marshal(sample)
	label, _ := json.Marshal(route)
	routeKey := key(route)
	cutoff := strconv.FormatInt(sample.At-Horizon.Microseconds(), 10)
	member := common.GetUUID() + "|" + string(entry)
	_, _ = client.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
		add := func(name, value string) {
			pipe.ZAdd(ctx, name, &redis.Z{Score: float64(sample.At), Member: value})
			pipe.ZRemRangeByScore(ctx, name, "-inf", cutoff)
			pipe.Expire(ctx, name, Horizon)
		}
		add(activeKey, string(label))
		add(routeKey, member)
		if sample.Reason != "" {
			add(routeKey+":fail", member)
		}
		return nil
	})
}

// ActiveRoutes is for the administrator report. Routing already knows the
// eligible candidates and never scans the global index.
func ActiveRoutes(ctx context.Context) []Route {
	if !Enabled() {
		return nil
	}
	known := make(map[Route]bool)
	now := time.Now()
	local.Lock()
	prune(now.Unix())
	for route := range local.lanes {
		known[route] = true
	}
	local.Unlock()
	if client := shared(); client != nil {
		ctx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
		defer cancel()
		entries, _ := client.ZRangeByScore(ctx, activeKey, &redis.ZRangeBy{Min: after(now.Add(-Horizon)), Max: "+inf"}).Result()
		for _, raw := range entries {
			var route Route
			if json.Unmarshal([]byte(raw), &route) == nil {
				known[route] = true
			}
		}
	}
	routes := make([]Route, 0, len(known))
	for route := range known {
		routes = append(routes, route)
	}
	return routes
}

func after(value time.Time) string { return "(" + strconv.FormatInt(value.UnixMicro(), 10) }

type readCommands struct {
	totals, failures []*redis.IntCmd
	recent           *redis.StringSliceCmd
	quota            *redis.StringCmd
}

func queue(ctx context.Context, pipe redis.Pipeliner, candidate Candidate, now time.Time, detail bool) readCommands {
	var read readCommands
	lane := key(candidate.Route)
	minScore := after(now.Add(-Horizon))
	read.recent = pipe.ZRevRangeByScore(ctx, lane, &redis.ZRangeBy{Min: minScore, Max: "+inf", Count: latencyHistory})
	if candidate.Account != "" {
		read.quota = pipe.Get(ctx, quotaKey(candidate.ChannelID))
	}
	width := Horizon
	if detail {
		width = time.Minute
	}
	for end := now.Add(width - Horizon); !end.After(now); end = end.Add(width) {
		minScore, maxScore := after(end.Add(-width)), strconv.FormatInt(end.UnixMicro(), 10)
		read.totals = append(read.totals, pipe.ZCount(ctx, lane, minScore, maxScore))
		read.failures = append(read.failures, pipe.ZCount(ctx, lane+":fail", minScore, maxScore))
	}
	return read
}

func (read readCommands) summary(now time.Time) Report {
	var report Report
	for idx, total := range read.totals {
		counts := Counts{Samples: int(total.Val()), Failures: int(read.failures[idx].Val())}
		report.Samples += counts.Samples
		report.Failures += counts.Failures
		if len(read.totals) > 1 {
			report.Trend[idx] = counts
		}
	}
	entries := read.recent.Val()
	recent := make([]observation, 0, len(entries))
	for idx := len(entries) - 1; idx >= 0; idx-- {
		var sample observation
		_, raw, found := strings.Cut(entries[idx], "|")
		if found && json.Unmarshal([]byte(raw), &sample) == nil {
			recent = append(recent, sample)
		}
	}
	report.evaluateAt(recent, now)
	return report
}

// Reports performs one pipelined Redis read per selection. On Redis failure
// only local observations are used, never a sum of local and remote counts.
func Reports(ctx context.Context, candidates []Candidate, detail bool) []Report {
	now := time.Now()
	reports := make([]Report, len(candidates))
	for idx, candidate := range candidates {
		reports[idx] = Report{Route: candidate.Route, Multiplier: 1, Reasons: []string{}}
	}
	if !Enabled() || len(candidates) == 0 {
		return reports
	}
	reads := readShared(ctx, candidates, now, detail)
	for idx, candidate := range candidates {
		local.Lock()
		prune(now.Unix())
		quota := local.quota[candidate.ChannelID]
		if lane := local.lanes[candidate.Route]; reads == nil && lane != nil {
			reports[idx] = lane.summarize(now)
		}
		local.Unlock()
		if reads != nil {
			read := reads[idx]
			reports[idx] = read.summary(now)
			if read.quota != nil && read.quota.Err() == nil {
				var remote Quota
				if json.Unmarshal([]byte(read.quota.Val()), &remote) == nil && remote.Updated >= quota.Updated {
					quota = remote
				}
			}
		}
		reports[idx].Route = candidate.Route
		reports[idx].applyQuota(now, candidate, quota)
	}
	return reports
}

func readShared(ctx context.Context, candidates []Candidate, now time.Time, detail bool) []readCommands {
	client := shared()
	if client == nil {
		return nil
	}
	timeout := 75 * time.Millisecond
	if detail {
		timeout = time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	reads := make([]readCommands, len(candidates))
	_, err := client.Pipelined(ctx, func(pipe redis.Pipeliner) error {
		for idx, candidate := range candidates {
			reads[idx] = queue(ctx, pipe, candidate, now, detail)
		}
		return nil
	})
	if err != nil && err != redis.Nil {
		return nil
	}
	return reads
}
