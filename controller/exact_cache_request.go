package controller

import (
	"bytes"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/middleware"
	"github.com/186526/new-api/pkg/hookjs"
	"github.com/186526/new-api/relay"
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/relay/helper"
	"github.com/186526/new-api/relay/requestplugin"
	"github.com/186526/new-api/relaykit/types"
	"github.com/186526/new-api/service/redaction"
	"github.com/186526/new-api/setting/model_setting"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// A dedicated allowlist keeps future protocol extensions out until their
// state, side effects and input isolation have been reviewed.
func exactObject(value gjson.Result, fields ...string) bool {
	if !value.IsObject() {
		return false
	}
	seen := make(map[string]bool, len(fields))
	valid := true
	value.ForEach(func(key, _ gjson.Result) bool {
		name := key.String()
		valid = !seen[name] && slices.Contains(fields, name)
		seen[name] = true
		return valid
	})
	return valid
}

func exactTextMessages(messages gjson.Result) bool {
	if !messages.IsArray() || messages.Get("#").Int() == 0 {
		return false
	}
	valid := true
	messages.ForEach(func(_, item gjson.Result) bool {
		valid = exactObject(item, "role", "content") && item.Get("content").Type == gjson.String &&
			slices.Contains([]string{"system", "developer", "user", "assistant"}, item.Get("role").String())
		return valid
	})
	return valid
}

func exactTextInput(request gjson.Result, format types.RelayFormat) bool {
	temperature := request.Get("temperature")
	if temperature.Type != gjson.Number || strings.Trim(temperature.Raw, "0.-") != "" {
		return false
	}
	if stream := request.Get("stream"); stream.Exists() && stream.Type != gjson.False {
		return false
	}
	store := request.Get("store")
	if store.Exists() && store.Type != gjson.False {
		return false
	}
	switch format {
	case types.RelayFormatOpenAI:
		return exactObject(request, "model", "temperature", "messages", "stream", "store", "max_tokens", "max_completion_tokens", "top_p", "seed") &&
			exactTextMessages(request.Get("messages"))
	case types.RelayFormatOpenAIResponses:
		// The native Responses API defaults to storing the response.
		if !store.Exists() || !exactObject(request, "model", "temperature", "input", "instructions", "stream", "store", "max_output_tokens", "top_p") {
			return false
		}
		if instructions := request.Get("instructions"); instructions.Exists() && instructions.Type != gjson.String {
			return false
		}
		input := request.Get("input")
		return input.Type == gjson.String || exactTextMessages(input)
	default:
		return false
	}
}

func exactRoute(ctx *gin.Context, info *relaycommon.RelayInfo) bool {
	request := ctx.Request
	if request.Method != http.MethodPost || request.URL.RawQuery != "" || info.UserId <= 0 || info.TokenId <= 0 ||
		info.IsStream || info.IsChannelTest || info.IsPlayground || middleware.IsResponsesWSFrame(ctx) || requestplugin.Active(ctx) ||
		redaction.IsProtectedRequest(request.Context()) || model_setting.GetGlobalSettings().PassThroughRequestEnabled {
		return false
	}
	if _, active := ctx.Get(hookjs.ContextKeyHookChain); active || hookjs.HasScripts() || hookjs.HasUpstreamScripts() ||
		ctx.GetBool(string(constant.ContextKeyTokenHookScriptEnabled)) {
		return false
	}
	if _, judged := relay.AutoVerdictOf(ctx); judged {
		return false
	}
	if info.RelayFormat == types.RelayFormatOpenAIResponses {
		return request.URL.Path == "/v1/responses" || request.URL.Path == "/responses"
	}
	return info.RelayFormat == types.RelayFormatOpenAI && request.URL.Path == "/v1/chat/completions"
}

func exactKey(ctx *gin.Context, info *relaycommon.RelayInfo, version string, body []byte) string {
	if !exactRoute(ctx, info) || !utf8.Valid(body) || !gjson.ValidBytes(body) {
		return ""
	}
	document := gjson.ParseBytes(body)
	if document.Get("model").String() != info.OriginModelName || !exactTextInput(document, info.RelayFormat) {
		return ""
	}

	// Resolve against a separate attempt so a miss never changes retry state.
	probe := &relaycommon.RelayInfo{OriginModelName: info.OriginModelName, RelayFormat: info.RelayFormat}
	probe.InitChannelMeta(ctx)
	if probe.ChannelId <= 0 || probe.ChannelType != constant.ChannelTypeOpenAI ||
		len(probe.ParamOverride) != 0 || len(probe.HeadersOverride) != 0 || probe.ChannelSetting.PassThroughBodyEnabled ||
		len(probe.ChannelSetting.TaskPluginBindings()) != 0 {
		return ""
	}
	probe.UpstreamModelName = info.OriginModelName
	if helper.ModelMappedHelper(ctx, probe, nil) != nil {
		return ""
	}
	var normalized map[string]any
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if decoder.Decode(&normalized) != nil {
		return ""
	}
	// Include configuration and the selected credential's digest so a channel
	// update, tenant rotation or a different key cannot reuse a prior answer.
	probe.ApiKey = common.GenerateHMAC(probe.ApiKey)
	payload, err := common.Marshal([]any{version, info.UserId, info.TokenId, info.UsingGroup, info.RelayFormat, probe.ChannelMeta, normalized})
	if err != nil {
		return ""
	}
	return common.GenerateHMAC("gateway-exact-v1:" + string(payload))
}
