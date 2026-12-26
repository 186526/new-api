package controller

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service/replay"
	"github.com/gin-gonic/gin"
)

type gatewayReplayHost struct {
	transport http.RoundTripper
}

func (gatewayReplayHost) Options(ctx context.Context, id int) *convmeta.Options {
	var channel model.Channel
	if id > 0 && model.DB != nil && model.DB.WithContext(ctx).Select("type", "setting", "settings").Where("id = ?", id).Take(&channel).Error == nil {
		return replayOptions(&channel)
	}
	return relaycommon.ConvOptionsFor(0, dto.ChannelOtherSettings{}, false)
}

func replayOptions(channel *model.Channel) *convmeta.Options {
	// Channel.GetSetting and GetOtherSettings may persist repairs on parse
	// errors. A shadow conversion cannot mutate even a malformed channel.
	var settings dto.ChannelSettings
	var other dto.ChannelOtherSettings
	if channel.OtherSettings != "" && json.Unmarshal([]byte(channel.OtherSettings), &other) != nil {
		return nil
	}
	if channel.Setting != nil && *channel.Setting != "" && json.Unmarshal([]byte(*channel.Setting), &settings) != nil {
		return nil
	}
	options := relaycommon.ConvOptionsFor(channel.Type, other, true)
	options.CacheControlPassthrough = options.CacheControlPassthrough || settings.CacheControlPassthrough
	return options
}

func shadowProtocol(channel *model.Channel, snap replay.Snapshot) string {
	switch channel.Type {
	case constant.ChannelTypeAnthropic:
		return types.RelayFormatClaude
	case constant.ChannelTypeGemini:
		return types.RelayFormatGemini
	case constant.ChannelTypeOpenAI:
		if path := common.NormalizeRelayPath(snap.Path); path == "/responses" || path == "/v1/responses" {
			return types.RelayFormatOpenAIResponses
		}
		return string(types.RelayFormatOpenAI)
	case constant.ChannelTypeDeepSeek, constant.ChannelTypeMistral, constant.ChannelTypeVLLM, constant.ChannelTypeSGLang:
		return string(types.RelayFormatOpenAI)
	}
	return ""
}

var shadowModel = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_./+-]{0,150}$`)

func shadowTarget(channel *model.Channel, snap replay.Snapshot) string {
	if snap.ResolvedModel != "" {
		snap.Model = snap.ResolvedModel
	}
	if !slices.Contains(channel.GetModels(), snap.Model) {
		return ""
	}
	ctx := &gin.Context{}
	ctx.Set("model_mapping", channel.GetModelMapping())
	info := &relaycommon.RelayInfo{OriginModelName: snap.Model, ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: snap.Model}}
	if helper.ModelMappedHelper(ctx, info, nil) != nil {
		return ""
	}
	name := info.UpstreamModelName
	if !shadowModel.MatchString(name) || strings.Contains(name, "..") || common.IsSystemOneModel(name) {
		return ""
	}
	for _, part := range []string{"tools-", "image", "audio", "video", "search", "realtime", "computer-use", "deep-research", "embedding", "sonar", "-agent", "sk-"} {
		if strings.Contains(strings.ToLower(name), part) {
			return ""
		}
	}
	return name
}

func shadowCredential(channel *model.Channel) string {
	// Never advance the production multi-key cursor or refresh credentials.
	for index, key := range channel.GetKeys() {
		if state, ok := channel.ChannelInfo.MultiKeyStatusList[index]; ok && state != common.ChannelStatusEnabled {
			continue
		}
		if key != "" && !strings.ContainsAny(key, " \r\n\t{}[]") {
			return key
		}
	}
	return ""
}

func (host gatewayReplayHost) Probe(ctx context.Context, probe replay.Probe, result *replay.Result) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var channel model.Channel
	if model.DB == nil || model.DB.WithContext(ctx).Where("id = ? AND status = ?", result.ChannelID, common.ChannelStatusEnabled).Take(&channel).Error != nil {
		result.Error = "channel_unavailable"
		return
	}
	result.Protocol = shadowProtocol(&channel, probe.Snapshot)
	name := shadowTarget(&channel, probe.Snapshot)
	options := replayOptions(&channel)
	if result.Protocol == "" || name == "" || options == nil {
		result.Error = "unsupported_channel"
		return
	}
	result.Model = name
	snapshot, err := probeInput(probe.Snapshot, result.Protocol)
	if err != nil {
		result.Error = "conversion_failed"
		return
	}
	converted, err := replay.Convert(ctx, snapshot, result, options)
	if err != nil {
		result.Error = "conversion_failed"
		return
	}
	body, path := probePayload(converted, probe.Session, result, channel.Type)
	result.DeclaredToolCount, result.DeclaredToolSchema = result.ToolCount, result.ToolSchema
	result.ToolCount, result.ToolSchema = 0, ""
	if len(body) == 0 || len(body) > 32<<10 {
		result.Error = "input_limit"
		return
	}
	req := probeRequest(ctx, &channel, path, body)
	if req == nil {
		result.Error = "unsupported_channel"
		return
	}
	if !reserveProbe(probe, body, result) {
		return
	}
	host.probeResponse(req, result)
	host.Project(ctx, result, body)
}

func probeRequest(ctx context.Context, channel *model.Channel, path string, body []byte) *http.Request {
	base, err := url.Parse(channel.GetBaseURL())
	key := shadowCredential(channel)
	if key == "" || err != nil || !probeBaseAllowed(base) {
		return nil
	}
	endpoint := strings.TrimSuffix(base.String(), "/") + path
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("User-Agent", "New-API/Shadow")
	switch channel.Type {
	case constant.ChannelTypeAnthropic:
		req.Header.Set("x-api-key", key)
		req.Header.Set("anthropic-version", "2023-06-01")
	case constant.ChannelTypeGemini:
		req.Header.Set("x-goog-api-key", key)
	default:
		req.Header.Set("Authorization", "Bearer "+key)
	}
	return req
}

// Neither the replay body nor the channel can opt into redirects, proxies,
// private network targets or relaxed certificate verification.
func probeBaseAllowed(base *url.URL) bool {
	if base.Scheme != "https" || base.Hostname() == "" || base.User != nil || base.RawQuery != "" || base.ForceQuery || base.Fragment != "" {
		return false
	}
	if strings.Contains(base.Hostname(), "%") || strings.Contains(base.Path, "..") || strings.Contains(base.Path, "\\") {
		return false
	}
	return (&common.SSRFProtection{}).ValidateURL(base.String()) == nil
}

// Check the actual address passed to connect, including all DNS fallbacks.
func probeNetwork(_ context.Context, _, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	return (&common.SSRFProtection{}).ValidateResolvedIP("", net.ParseIP(host))
}

func (host gatewayReplayHost) probeResponse(req *http.Request, result *replay.Result) {
	client := &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	client.Transport = host.transport
	if client.Transport == nil {
		dialer := net.Dialer{Timeout: 5 * time.Second, ControlContext: probeNetwork}
		client.Transport = &http.Transport{DialContext: dialer.DialContext, DisableKeepAlives: true, TLSHandshakeTimeout: 5 * time.Second, MaxResponseHeaderBytes: 64 << 10}
	}
	start := time.Now()
	defer func() { elapsed := time.Since(start).Milliseconds(); result.TotalMillis = &elapsed }()
	response, err := client.Do(req)
	if err != nil {
		result.Error = "upstream_unavailable"
		return
	}
	defer response.Body.Close()
	result.Status = response.StatusCode
	if response.StatusCode != http.StatusOK {
		result.Error = "upstream_status"
		return
	}
	observeProbe(response, start, result)
}
