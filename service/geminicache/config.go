package geminicache

import (
	"strings"
	"time"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/model_setting"
)

const defaultCacheTimeout = 30 * time.Second

// ConfigFor builds a Gemini cache client configuration from a model channel.
// The optional model is the upstream model selected for this request.
func ConfigFor(channel *model.Channel, modelName ...string) Config {
	if channel == nil {
		return Config{APIVersion: "v1beta", Timeout: defaultCacheTimeout}
	}
	modelNameValue := firstModelName(channel.Models)
	if len(modelName) > 0 {
		modelNameValue = strings.TrimSpace(modelName[0])
	}
	apiKey := ""
	if keys := channel.GetKeys(); len(keys) > 0 {
		apiKey = strings.TrimSpace(keys[0])
	}
	baseURL := strings.TrimRight(strings.TrimSpace(channel.GetBaseURL()), "/")
	if baseURL == "" {
		baseURL = strings.TrimRight(constant.GetChannelBaseURL(constant.ChannelTypeGemini), "/")
	}
	apiVersion := model_setting.GetGeminiVersionSetting(modelNameValue)
	if apiVersion == "" {
		apiVersion = "v1beta"
	}
	return Config{
		BaseURL:    baseURL,
		APIVersion: apiVersion,
		APIKey:     apiKey,
		Proxy:      channel.GetSetting().Proxy,
		ChannelID:  channel.Id,
		Model:      modelNameValue,
		Timeout:    defaultCacheTimeout,
	}
}

// ConfigForChannel builds a cache client configuration from the selected relay
// attempt. The channel metadata already carries the actual key and upstream
// model after mapping.
func ConfigForChannel(info *relaycommon.RelayInfo) Config {
	if info == nil || info.ChannelMeta == nil {
		return Config{APIVersion: "v1beta", Timeout: defaultCacheTimeout}
	}
	modelName := strings.TrimSpace(info.UpstreamModelName)
	baseURL := strings.TrimRight(strings.TrimSpace(info.ChannelBaseUrl), "/")
	if baseURL == "" {
		baseURL = strings.TrimRight(constant.GetChannelBaseURL(constant.ChannelTypeGemini), "/")
	}
	apiVersion := strings.TrimSpace(info.ApiVersion)
	if apiVersion == "" {
		apiVersion = model_setting.GetGeminiVersionSetting(modelName)
	}
	if apiVersion == "" {
		apiVersion = "v1beta"
	}
	return Config{
		BaseURL:    baseURL,
		APIVersion: apiVersion,
		APIKey:     strings.TrimSpace(info.ApiKey),
		Proxy:      info.ChannelSetting.Proxy,
		ChannelID:  info.ChannelId,
		Model:      modelName,
		Timeout:    defaultCacheTimeout,
	}
}

func firstModelName(models string) string {
	firstName, _, _ := strings.Cut(models, ",")
	return strings.TrimSpace(firstName)
}
