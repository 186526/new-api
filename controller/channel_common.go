package controller

import (
	"strings"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/model"
	"github.com/186526/new-api/service"
	"github.com/186526/new-api/service/authz"

	"github.com/gin-gonic/gin"
)

type channelResponse struct {
	model.Channel
	HasParamOverride bool `json:"has_param_override,omitempty"`
}

// Project a copy. The model getters can repair invalid settings in storage,
// which must never happen while listing channels.
func channelForReader(stored *model.Channel, sensitive bool) channelResponse {
	view := channelResponse{Channel: *stored}
	view.Key = ""
	view.ChannelInfo.MultiKeyDisabledReason = nil
	view.ChannelInfo.MultiKeyDisabledTime = nil
	view.HasParamOverride = view.ParamOverride != nil && strings.TrimSpace(*view.ParamOverride) != ""
	if sensitive {
		return view
	}
	view.HeaderOverride, view.ParamOverride, view.Setting = nil, nil, nil
	view.BaseURL, view.OpenAIOrganization, view.Other = nil, nil, ""
	var routing struct {
		BalanceSource string   `json:"balance_source,omitempty"`
		Plugin        string   `json:"task_plugin_key,omitempty"`
		Extensions    []string `json:"task_extend_plugin_keys,omitempty"`
		PassThrough   bool     `json:"pass_through_body_enabled,omitempty"`
	}
	if stored.Setting != nil && common.UnmarshalJsonStr(*stored.Setting, &routing) == nil {
		if data, err := common.Marshal(routing); err == nil {
			view.Setting = new(string(data))
		}
	}
	view.OtherSettings = modelUpdateSettings(stored.OtherSettings)
	return view
}

func modelUpdateSettings(raw string) string {
	var updates struct {
		Check     bool     `json:"upstream_model_update_check_enabled,omitempty"`
		Sync      bool     `json:"upstream_model_update_auto_sync_enabled,omitempty"`
		CheckedAt int64    `json:"upstream_model_update_last_check_time,omitempty"`
		Added     []string `json:"upstream_model_update_last_detected_models,omitempty"`
		Removed   []string `json:"upstream_model_update_last_removed_models,omitempty"`
		Ignored   []string `json:"upstream_model_update_ignored_models,omitempty"`
	}
	if raw == "" || common.UnmarshalJsonStr(raw, &updates) != nil {
		return ""
	}
	data, err := common.Marshal(updates)
	if err != nil {
		return ""
	}
	return string(data)
}

func channelsForReader(c *gin.Context, channels []*model.Channel) []channelResponse {
	sensitive := canAccessSensitiveChannelConfig(c)
	views := make([]channelResponse, 0, len(channels))
	for _, channel := range channels {
		views = append(views, channelForReader(channel, sensitive))
	}
	return views
}

func canAccessSensitiveChannelConfig(c *gin.Context) bool {
	if c.GetBool("use_access_token") && !c.GetBool("access_token_legacy") {
		scope := service.AccessTokenScopeOf(authz.ChannelSensitiveWrite)
		if !service.AccessTokenScopeGranted(c.GetStringSlice("access_token_scopes"), scope) {
			return false
		}
	}
	return authz.Can(c.GetInt("id"), c.GetInt("role"), authz.ChannelSensitiveWrite)
}

func channelIDsFromChannels(channels []*model.Channel) []int {
	ids := make([]int, 0, len(channels))
	for _, channel := range channels {
		if channel != nil && channel.Id > 0 {
			ids = append(ids, channel.Id)
		}
	}
	return ids
}

func closeActiveChannelWebSockets(channelIDs []int) {
	service.CloseActiveWebSocketsForChannels(channelIDs, service.ChannelDisabledCloseReason)
}

func isManageableChannelStatus(status int) bool {
	return status == common.ChannelStatusEnabled || status == common.ChannelStatusManuallyDisabled
}

// equalStringPtr 比较两个 *string 是否相等（均为 nil 视为相等）。
func equalStringPtr(a, b *string) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return *a == *b
}
