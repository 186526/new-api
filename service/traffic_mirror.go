package service

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/model"
	appmetrics "github.com/186526/new-api/pkg/metrics"
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/service/redaction"
	"github.com/186526/new-api/service/replay"
	"github.com/186526/new-api/setting/gatewaypolicy"
	"github.com/gin-gonic/gin"
)

type trafficObservation struct {
	mirrorSafe bool
	quota      int
	settled    bool
	host       replay.Host
}

// Check the source before projection can remove state references. Require
// explicit opt-out where a Responses request would otherwise create state.
func mirrorSafeRequest(path string, raw []byte) bool {
	if len(raw) == 0 || len(raw) > 32<<10 {
		return false
	}
	var fields map[string]any
	if json.Unmarshal(raw, &fields) != nil || len(fields) == 0 {
		return false
	}
	if strings.HasSuffix(path, "/responses") && fields["store"] != false {
		return false
	}
	return mirrorTextOnly(fields, 0)
}

func mirrorTextOnly(document any, depth int) bool {
	if depth > 16 {
		return false
	}
	switch value := document.(type) {
	case map[string]any:
		for key, field := range value {
			switch key {
			case "store", "background":
				if field != false {
					return false
				}
			case "role":
				if field != "user" && field != "system" && field != "developer" && field != "assistant" && field != "model" {
					return false
				}
			case "type":
				if field != "text" && field != "input_text" && field != "output_text" && field != "message" {
					return false
				}
			case "model", "messages", "input", "content", "text", "system", "instructions", "contents", "parts", "systemInstruction", "system_instruction", "max_tokens", "max_completion_tokens", "max_output_tokens", "maxOutputTokens", "temperature", "top_p", "topP", "top_k", "topK", "stream", "stream_options", "include_usage", "n", "candidateCount", "generationConfig", "generation_config", "metadata", "session_id", "thread_id", "user", "user_id", "reasoning_effort", "effort", "reasoning", "stop", "stop_sequences", "service_tier", "prompt_cache_key":
				if !mirrorTextOnly(field, depth+1) {
					return false
				}
			default:
				return false
			}
		}
	case []any:
		for _, element := range value {
			if !mirrorTextOnly(element, depth+1) {
				return false
			}
		}
	}
	return true
}

func recordTrafficQuota(ctx *gin.Context, info *relaycommon.RelayInfo, amount int) {
	if current := observation(ctx); current != nil && current.info == info {
		current.traffic.quota = amount
		current.traffic.settled = true
	}
}

// Called only by the root relay after settlement. Never retain a Gin context
// or a production channel credential in the asynchronous comparison.
func MirrorGatewayRequest(ctx *gin.Context, host replay.Host) {
	if current := observation(ctx); current != nil && current.complete && current.traffic.mirrorSafe &&
		!redaction.IsProtectedRequest(ctx.Request.Context()) {
		current.traffic.host = host
	}
}

func (current *gatewayObservation) productionSample() TrafficSample {
	tokens := current.info.SessionTokens
	sample := TrafficSample{Requests: 1, Input: tokens.InputTokens, Output: tokens.OutputTokens,
		Latency: max(0, time.Since(current.info.StartTime).Milliseconds()), Quota: int64(current.traffic.quota), Cached: tokens.CacheReadTokens}
	if current.complete {
		sample.Successes = 1
	}
	return sample
}

func (current *gatewayObservation) dispatchTraffic() {
	info := current.info
	if info == nil || info.IsChannelTest || info.IsPlayground || len(current.snapshot.Attempts) == 0 || len(gatewaypolicy.Get().Experiments) == 0 {
		return
	}
	if rule, assigned := trafficExperiment(current.owner, "canary", info.UsingGroup, info.OriginModelName); rule.Version != "" {
		field := "baseline"
		if assigned && current.snapshot.Attempts[0].ChannelID == rule.ChannelID {
			field = "candidate"
		}
		sample := current.productionSample()
		canaryQueue.enqueue(func(ctx context.Context) {
			if err := experimentSeries(rule).merge(ctx, field, common.GetJsonString(sample)); err != nil {
				appmetrics.ObserveReplay("canary", "storage")
			}
		})
	}
	if rule, assigned := trafficExperiment(current.owner, "mirror", info.UsingGroup, info.OriginModelName); assigned {
		current.queueMirror(rule)
	}
}

func (current *gatewayObservation) queueMirror(rule gatewaypolicy.TrafficExperiment) {
	if !current.capture || current.snapshot.MetadataOnly || current.traffic.host == nil ||
		!current.traffic.settled || !current.traffic.mirrorSafe || !current.complete || len(current.snapshot.Attempts) != 1 {
		appmetrics.ObserveReplay("mirror", "ineligible")
		return
	}
	if !replay.StorageAvailable() || replay.StorageClient() == nil {
		appmetrics.ObserveReplay("mirror", "storage")
		return
	}
	info := current.info
	if info.GetChannelID() == rule.ChannelID {
		return
	}
	sample := current.productionSample()
	quota := current.traffic.quota
	baseline := replay.Result{ChannelID: info.GetChannelID(), Model: rule.Model, Status: 200, Terminal: "completed",
		Protocol: HealthProtocol(current.snapshot.Path), TotalMillis: &sample.Latency, ProjectedQuota: &quota}
	if info.FirstResponseTime.After(info.StartTime) {
		elapsed := info.FirstResponseTime.Sub(info.StartTime).Milliseconds()
		baseline.TTFTMillis = &elapsed
	}
	snapshot := current.snapshot
	snapshot.Attempts = nil
	mirror := replay.Mirror{Rule: rule, Input: snapshot, Baseline: baseline, Host: current.traffic.host}
	group := info.UsingGroup
	mirrorQueue.enqueue(func(ctx context.Context) {
		if !model.IsChannelEnabledForGroupModel(group, rule.Model, rule.ChannelID) {
			appmetrics.ObserveReplay("mirror", "channel_unavailable")
			return
		}
		compareTraffic(ctx, mirror, sample)
	})
}
