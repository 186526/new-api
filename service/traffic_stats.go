package service

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/service/replay"
	"github.com/186526/new-api/setting/gatewaypolicy"
	"github.com/go-redis/redis/v8"
)

type TrafficSample struct {
	Requests  int64 `json:"requests"`
	Successes int64 `json:"successes"`
	Latency   int64 `json:"latency_ms"`
	Output    int64 `json:"output_tokens"`
	Quota     int64 `json:"quota"`
	Cached    int64 `json:"cache_read_tokens"`
	Input     int64 `json:"input_tokens"`
}

type TrafficReport struct {
	Version   string        `json:"version"`
	Mode      string        `json:"mode"`
	Percent   int           `json:"percent"`
	ChannelID int           `json:"channel_id"`
	Model     string        `json:"model"`
	Available bool          `json:"available"`
	Baseline  TrafficSample `json:"baseline"`
	Candidate TrafficSample `json:"candidate"`
	LastRunID string        `json:"last_run_id,omitempty"`
}

type trafficSeries struct {
	key string
	id  string
}

func experimentSeries(rule gatewaypolicy.TrafficExperiment) trafficSeries {
	// A percentage change with the same version preserves the comparison.
	rule.Percent = 0
	raw := common.GetJsonString(rule)
	return trafficSeries{key: "gateway:experiments:v1:" + time.Now().UTC().Format("20060102"), id: common.GenerateHMAC("experiment:" + raw)}
}

// One fixed-size field per version. Reject new series instead of growing
// metadata without bound if an operator rotates versions rapidly.
var mergeTraffic = redis.NewScript(`
local encoded=redis.call('HGET',KEYS[1],ARGV[1])
if not encoded and redis.call('HLEN',KEYS[1])>=128 then return 0 end
local report=encoded and cjson.decode(encoded) or {}
for index=2,#ARGV,2 do
  local field,value=ARGV[index],ARGV[index+1]
  if field=='run' then
    report.last_run_id=value
  else
    local totals=report[field] or {}
    for name,count in pairs(cjson.decode(value)) do
      totals[name]=(totals[name] or 0)+count
    end
    report[field]=totals
  end
end
redis.call('HSET',KEYS[1],ARGV[1],cjson.encode(report))
redis.call('EXPIRE',KEYS[1],86400)
return 1
`)

func (series trafficSeries) merge(parent context.Context, updates ...any) error {
	ctx, cancel := context.WithTimeout(parent, 250*time.Millisecond)
	defer cancel()
	client := replay.StorageClient()
	if client == nil || !replay.StorageAvailable() {
		return replay.ErrStorage
	}
	args := append([]any{series.id}, updates...)
	updated, err := mergeTraffic.Run(ctx, client, []string{series.key}, args...).Int()
	if err != nil || updated != 1 {
		return replay.ErrStorage
	}
	return nil
}

func TrafficReports(parent context.Context) []TrafficReport {
	rules := gatewaypolicy.Get().Experiments
	reports := make([]TrafficReport, len(rules))
	client := replay.StorageClient()
	var pipeline redis.Pipeliner
	if client != nil && replay.StorageAvailable() {
		pipeline = client.Pipeline()
		defer pipeline.Close()
	}
	ctx, cancel := context.WithTimeout(parent, time.Second)
	defer cancel()
	reads := make([]*redis.StringCmd, 0, len(rules))
	for index, rule := range rules {
		reports[index] = TrafficReport{Version: rule.Version, Mode: rule.Mode, Percent: rule.Percent, ChannelID: rule.ChannelID, Model: rule.Model}
		if pipeline != nil {
			series := experimentSeries(rule)
			reads = append(reads, pipeline.HGet(ctx, series.key, series.id))
		}
	}
	if len(reads) == 0 {
		return reports
	}
	if _, err := pipeline.Exec(ctx); err != nil && !errors.Is(err, redis.Nil) {
		return reports
	}
	for index, read := range reads {
		var totals struct {
			Baseline  TrafficSample `json:"baseline"`
			Candidate TrafficSample `json:"candidate"`
			LastRunID string        `json:"last_run_id"`
		}
		raw, err := read.Bytes()
		if !errors.Is(err, redis.Nil) && (err != nil || json.Unmarshal(raw, &totals) != nil) {
			continue
		}
		report := &reports[index]
		report.Available = true
		report.Baseline, report.Candidate, report.LastRunID = totals.Baseline, totals.Candidate, totals.LastRunID
	}
	return reports
}
