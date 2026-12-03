package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	appmetrics "github.com/QuantumNous/new-api/pkg/metrics"
)

const (
	// MistralProbeInterval is how often every Mistral channel is called
	// directly. A minute keeps the series fine enough to line up with the
	// relay's own upstream-header histogram.
	MistralProbeInterval = time.Minute
	mistralProbeTimeout  = 30 * time.Second
	// mistralProbeFallbackModel is used when a channel configures no model.
	// The request is one token long, so the probe measures the wait before
	// generation instead of generation.
	mistralProbeFallbackModel = "mistral-small-latest"
	mistralProbeBodyLimit     = 1 << 20
)

// StartMistralProbe calls the chat endpoint of every Mistral channel once per
// interval. The relay's own upstream-header histogram mixes channel traffic
// with retries and client cancels; the probe is a fixed, tiny request, so a
// rising wait in it means the upstream or the route is slow rather than the
// request mix.
func StartMistralProbe() {
	ticker := time.NewTicker(MistralProbeInterval)
	defer ticker.Stop()
	for range ticker.C {
		probeMistralChannels()
	}
}

func probeMistralChannels() {
	channels, err := model.GetAllChannels(0, 0, true, false)
	if err != nil {
		common.SysError(common.LogText("failed to list channels for the Mistral probe: %s", err.Error()))
		return
	}
	for _, channel := range channels {
		if channel.Type != constant.ChannelTypeMistral {
			continue
		}
		probeMistralChannel(channel)
		time.Sleep(common.RequestInterval)
	}
}

func probeMistralChannel(channel *model.Channel) {
	keys := channel.GetKeys()
	if len(keys) == 0 {
		return
	}
	apiKey := strings.TrimSpace(keys[0])
	if apiKey == "" {
		return
	}
	modelName := firstProbeModel(channel.Models)
	if modelName == "" {
		modelName = mistralProbeFallbackModel
	}
	modelName = resolveProbeModel(channel, modelName)
	settings := channel.GetSetting()
	client, err := GetHttpClientWithProxySettings(settings.Proxy, settings)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), mistralProbeTimeout)
	defer cancel()
	probe := sendMistralProbe(ctx, client, defaultMistralAPIBaseURL, mistralProbeRequest{
		APIKey:   apiKey,
		Model:    modelName,
		Affinity: probeAffinity(channel.Id),
	})
	probe.ChannelID = channel.Id
	probe.ChannelName = channel.Name
	appmetrics.ObserveUpstreamProbe(probe)
}

// mistralProbeRequest is one probe call. The affinity is fixed per channel so
// the probe keeps hitting the same upstream shard it measured before.
type mistralProbeRequest struct {
	APIKey   string
	Model    string
	Affinity string
}

func sendMistralProbe(ctx context.Context, client *http.Client, baseURL string, probe mistralProbeRequest) appmetrics.UpstreamProbe {
	payload := map[string]any{
		"model":      probe.Model,
		"messages":   []map[string]string{{"role": "user", "content": "ping"}},
		"max_tokens": 1,
		"stream":     false,
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return appmetrics.UpstreamProbe{Model: probe.Model}
	}
	req, err := http.NewRequestWithContext(
		ctx,
		http.MethodPost,
		strings.TrimRight(baseURL, "/")+"/v1/chat/completions",
		bytes.NewReader(encoded),
	)
	if err != nil {
		return appmetrics.UpstreamProbe{Model: probe.Model}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+probe.APIKey)
	req.Header.Set("User-Agent", constant.MistralVibeUserAgent)
	if probe.Affinity != "" {
		req.Header.Set("x-affinity", probe.Affinity)
	}

	var firstByte time.Time
	start := time.Now()
	req = req.WithContext(httptrace.WithClientTrace(req.Context(), &httptrace.ClientTrace{
		GotFirstResponseByte: func() { firstByte = time.Now() },
	}))
	resp, err := client.Do(req)
	if err != nil {
		return appmetrics.UpstreamProbe{Model: probe.Model, Duration: time.Since(start)}
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, mistralProbeBodyLimit))

	duration := time.Since(start)
	if !firstByte.IsZero() {
		duration = firstByte.Sub(start)
	}
	result := appmetrics.UpstreamProbe{
		Model:    probe.Model,
		Status:   resp.StatusCode,
		Duration: duration,
	}
	if raw := strings.TrimSpace(resp.Header.Get("x-envoy-upstream-service-time")); raw != "" {
		if millis, err := strconv.ParseFloat(raw, 64); err == nil {
			result.EnvoyService = time.Duration(millis * float64(time.Millisecond))
			result.HasEnvoyService = true
		}
	}
	return result
}

// resolveProbeModel follows the channel's model_mapping, so the probe names the
// model the upstream serves rather than the client-facing alias. The relay
// applies the same mapping before it calls the upstream.
func resolveProbeModel(channel *model.Channel, modelName string) string {
	raw := strings.TrimSpace(channel.GetModelMapping())
	if raw == "" {
		return modelName
	}
	var mapping map[string]string
	if err := common.Unmarshal([]byte(raw), &mapping); err != nil {
		return modelName
	}
	for range 8 {
		mapped, ok := mapping[modelName]
		if !ok || mapped == "" || mapped == modelName {
			break
		}
		modelName = mapped
	}
	return modelName
}

func firstProbeModel(models string) string {
	for _, name := range strings.Split(models, ",") {
		if trimmed := strings.TrimSpace(name); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// probeAffinity names one fixed cache route per channel. Vibe derives the route
// from x-affinity, so holding it constant keeps every probe of a channel on the
// shard the first one reached.
func probeAffinity(channelID int) string {
	return fmt.Sprintf("00000000-0000-4000-8000-%012d", channelID)
}
