package common

import (
	"encoding/json"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/model_setting"

	"github.com/tidwall/gjson"
)

// RemoveDisabledFields 从请求 JSON 数据中移除渠道设置中禁用的字段
// service_tier: 服务层级字段，可能导致额外计费（OpenAI、Claude、Responses API 支持）
// inference_geo: Claude 数据驻留推理区域字段（仅 Claude 支持，默认过滤）
// speed: Claude 推理速度模式字段（仅 Claude 支持，默认过滤）
// store: 数据存储授权字段，涉及用户隐私（仅 OpenAI、Responses API 支持，默认允许透传，禁用后可能导致 Codex 无法使用）
// safety_identifier: 安全标识符，用于向 OpenAI 报告违规用户（仅 OpenAI 支持，涉及用户隐私）
// stream_options.include_obfuscation: 响应流混淆控制字段（仅 OpenAI Responses API 支持）
// previous_response_id / conversation: 有状态的 Responses 字段，只发往自身持有响应状态的上游
// prompt_cache_key: 前缀缓存提示，发往读取该成员的上游（OpenAI 家族与 Mistral）前保留
// prompt_cache_options / prompt_cache_retention: 只有 OpenAI 家族读取，发往其它上游（含 Mistral、Claude、Gemini）前剥离
//
// target 描述这一份请求最终发往的上游，取自 relay.TargetRequestFieldsFor(info)。
func RemoveDisabledFields(jsonData []byte, channelOtherSettings dto.ChannelOtherSettings, channelPassThroughEnabled bool, target dto.TargetRequestFields) ([]byte, error) {
	if model_setting.GetGlobalSettings().PassThroughRequestEnabled || channelPassThroughEnabled {
		return jsonData, nil
	}
	if !hasRemovableDisabledField(jsonData, channelOtherSettings, target) {
		return jsonData, nil
	}

	// Only top-level members are decoded: nested values keep the client's
	// bytes and key order, which upstreams follow when they fill a schema.
	var data map[string]json.RawMessage
	if err := common.Unmarshal(jsonData, &data); err != nil {
		common.SysError(common.LogText("RemoveDisabledFields Unmarshal error :%s", err.Error()))
		return jsonData, nil
	}

	// 默认移除 service_tier，除非明确允许（避免额外计费风险）
	if !channelOtherSettings.AllowServiceTier {
		if _, exists := data["service_tier"]; exists {
			delete(data, "service_tier")
		}
	}

	// 默认移除 inference_geo，除非明确允许（避免在未授权情况下透传数据驻留区域）
	if !channelOtherSettings.AllowInferenceGeo {
		if _, exists := data["inference_geo"]; exists {
			delete(data, "inference_geo")
		}
	}

	// 默认移除 speed，除非明确允许（避免意外切换 Claude 推理速度模式）
	if !channelOtherSettings.AllowSpeed {
		if _, exists := data["speed"]; exists {
			delete(data, "speed")
		}
	}

	// 默认允许 store 透传，除非明确禁用（禁用可能影响 Codex 使用）
	if channelOtherSettings.DisableStore {
		if _, exists := data["store"]; exists {
			delete(data, "store")
		}
	}

	// 默认移除 safety_identifier，除非明确允许（保护用户隐私，避免向 OpenAI 报告用户信息）
	if !channelOtherSettings.AllowSafetyIdentifier {
		if _, exists := data["safety_identifier"]; exists {
			delete(data, "safety_identifier")
		}
	}

	// 默认移除 stream_options.include_obfuscation，除非明确允许（避免关闭响应流混淆保护）
	if !channelOtherSettings.AllowIncludeObfuscation {
		var streamOptions map[string]json.RawMessage
		if err := common.Unmarshal(data["stream_options"], &streamOptions); err == nil && streamOptions != nil {
			delete(streamOptions, "include_obfuscation")
			if len(streamOptions) == 0 {
				delete(data, "stream_options")
			} else {
				encoded, err := common.Marshal(streamOptions)
				if err != nil {
					common.SysError(common.LogText("RemoveDisabledFields Marshal error :%s", err.Error()))
					return jsonData, nil
				}
				data["stream_options"] = encoded
			}
		}
	}

	deleteTargetDisabledFields(data, target)

	jsonDataAfter, err := common.Marshal(data)
	if err != nil {
		common.SysError(common.LogText("RemoveDisabledFields Marshal error :%s", err.Error()))
		return jsonData, nil
	}
	return jsonDataAfter, nil
}

// targetMemberGroup is one set of top-level members only some upstreams
// understand, with the predicate that keeps the whole set.
type targetMemberGroup struct {
	members []string
	kept    func(dto.TargetRequestFields) bool
}

// targetMemberGroups is the one list both the byte filter here and the typed
// Responses rewrite in relay/request_shape.go read through KeptByTarget, so a
// member cannot be dropped on one path and kept on the other.
var targetMemberGroups = []targetMemberGroup{
	{members: []string{"previous_response_id", "conversation"}, kept: func(target dto.TargetRequestFields) bool { return target.ResponsesStateful }},
	{members: []string{"prompt_cache_key"}, kept: func(target dto.TargetRequestFields) bool { return target.ReadsPromptCacheKey }},
	{members: []string{"prompt_cache_options", "prompt_cache_retention"}, kept: func(target dto.TargetRequestFields) bool { return target.ReadsPromptCacheOptions }},
}

// KeptByTarget reports whether the named member reaches the selected upstream.
// It answers from the same groups targetDisabledFields lists, so the typed
// Responses rewrite and the byte filter cannot disagree about a member. A
// member outside the groups is kept.
func KeptByTarget(target dto.TargetRequestFields, member string) bool {
	for _, group := range targetMemberGroups {
		for _, candidate := range group.members {
			if candidate == member {
				return group.kept(target)
			}
		}
	}
	return true
}

// targetDisabledFields lists the top-level members that only one kind of
// upstream understands.
func targetDisabledFields(target dto.TargetRequestFields) []string {
	fields := make([]string, 0, 5)
	for _, group := range targetMemberGroups {
		if group.kept(target) {
			continue
		}
		fields = append(fields, group.members...)
	}
	return fields
}

func deleteTargetDisabledFields(data map[string]json.RawMessage, target dto.TargetRequestFields) {
	for _, field := range targetDisabledFields(target) {
		delete(data, field)
	}
}

func hasRemovableDisabledField(jsonData []byte, channelOtherSettings dto.ChannelOtherSettings, target dto.TargetRequestFields) bool {
	values := gjson.GetManyBytes(
		jsonData,
		"service_tier",
		"inference_geo",
		"speed",
		"store",
		"safety_identifier",
		"stream_options.include_obfuscation",
	)

	if (!channelOtherSettings.AllowServiceTier && values[0].Exists()) ||
		(!channelOtherSettings.AllowInferenceGeo && values[1].Exists()) ||
		(!channelOtherSettings.AllowSpeed && values[2].Exists()) ||
		(channelOtherSettings.DisableStore && values[3].Exists()) ||
		(!channelOtherSettings.AllowSafetyIdentifier && values[4].Exists()) ||
		(!channelOtherSettings.AllowIncludeObfuscation && values[5].Exists()) {
		return true
	}
	for _, field := range targetDisabledFields(target) {
		if gjson.GetBytes(jsonData, field).Exists() {
			return true
		}
	}
	return false
}

// RemoveGeminiDisabledFields removes disabled fields from Gemini request JSON data
// Currently supports removing functionResponse.id field which Vertex AI does not support
func RemoveGeminiDisabledFields(jsonData []byte) ([]byte, error) {
	if !model_setting.GetGeminiSettings().RemoveFunctionResponseIdEnabled {
		return jsonData, nil
	}

	var data map[string]any
	if err := common.Unmarshal(jsonData, &data); err != nil {
		common.SysError(common.LogText("RemoveGeminiDisabledFields Unmarshal error: %s", err.Error()))
		return jsonData, nil
	}

	// Process contents array
	// Handle both camelCase (functionResponse) and snake_case (function_response)
	if contents, ok := data["contents"].([]any); ok {
		for _, content := range contents {
			if contentMap, ok := content.(map[string]any); ok {
				if parts, ok := contentMap["parts"].([]any); ok {
					for _, part := range parts {
						if partMap, ok := part.(map[string]any); ok {
							// Check functionResponse (camelCase)
							if funcResp, ok := partMap["functionResponse"].(map[string]any); ok {
								delete(funcResp, "id")
							}
							// Check function_response (snake_case)
							if funcResp, ok := partMap["function_response"].(map[string]any); ok {
								delete(funcResp, "id")
							}
						}
					}
				}
			}
		}
	}

	jsonDataAfter, err := common.Marshal(data)
	if err != nil {
		common.SysError(common.LogText("RemoveGeminiDisabledFields Marshal error: %s", err.Error()))
		return jsonData, nil
	}
	return jsonDataAfter, nil
}
