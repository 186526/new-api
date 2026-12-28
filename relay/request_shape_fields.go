package relay

import (
	"strings"

	"github.com/186526/new-api/common"
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/setting/model_setting"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// stripDisabledResponsesFields serializes a converted Responses request and
// removes the members the channel disables.
func stripDisabledResponsesFields(convertedRequest any, info *relaycommon.RelayInfo) ([]byte, error) {
	switch typed := convertedRequest.(type) {
	case dto.OpenAIResponsesRequest:
		stripResponsesFields(&typed, info)
		return common.Marshal(typed)
	case *dto.OpenAIResponsesRequest:
		if typed == nil {
			return common.Marshal(convertedRequest)
		}
		// Copy before rewriting: the pointer may belong to an adaptor that
		// reuses it across attempts, and the value members are cleared in place.
		copied := *typed
		stripResponsesFields(&copied, info)
		return common.Marshal(copied)
	}
	jsonData, isRaw := convertedRequest.([]byte)
	if !isRaw {
		var err error
		jsonData, err = common.Marshal(convertedRequest)
		if err != nil {
			return nil, err
		}
	}
	return relaycommon.RemoveDisabledFields(jsonData, info.ChannelOtherSettings, info.ChannelSetting.PassThroughBodyEnabled, relaycommon.TargetRequestFieldsFor(info))
}

// stripResponsesFields clears the members the channel disables. It mirrors
// RemoveDisabledFields: a pass-through channel keeps the body as the client
// sent it, and a member is cleared only when the filter would delete it.
func stripResponsesFields(typed *dto.OpenAIResponsesRequest, info *relaycommon.RelayInfo) {
	if typed == nil || info == nil {
		return
	}
	if model_setting.GetGlobalSettings().PassThroughRequestEnabled || info.ChannelSetting.PassThroughBodyEnabled {
		return
	}
	settings := info.ChannelOtherSettings
	// RemoveDisabledFields only touched stream_options when it fired on some
	// filtered member, and then dropped the whole key if clearing
	// include_obfuscation left it empty. Capture that condition before the
	// members below are cleared so the typed rewrite keeps an empty object
	// exactly when the byte filter would have.
	filterFires := responsesRequestHasDisabledField(typed, settings) || responsesRequestHasTargetDisabledField(typed, info)
	if !settings.AllowServiceTier {
		typed.ServiceTier = ""
	}
	if settings.DisableStore {
		typed.Store = nil
	}
	if !settings.AllowSafetyIdentifier {
		typed.SafetyIdentifier = nil
	}
	if !settings.AllowIncludeObfuscation && typed.StreamOptions != nil {
		// Replace the object instead of mutating it: the converted request is a
		// value whose pointer members may still be shared with the request the
		// adaptor holds, and a retried attempt must start from the client's value.
		streamOptions := *typed.StreamOptions
		streamOptions.IncludeObfuscation = false
		if filterFires && !streamOptions.IncludeUsage && len(streamOptions.ReasoningSummaryDelivery) == 0 {
			typed.StreamOptions = nil
		} else {
			typed.StreamOptions = &streamOptions
		}
	}
	// inference_geo and speed are Claude-only members; a Responses request has
	// no field for either, so a body serialized from one cannot carry them.
	target := relaycommon.TargetRequestFieldsFor(info)
	if !target.ResponsesStateful {
		typed.PreviousResponseID = ""
		typed.Conversation = nil
	}
	if !target.ReadsPromptCacheKey {
		typed.PromptCacheKey = nil
	}
	if !target.ReadsPromptCacheOptions {
		typed.PromptCacheOptions = nil
		typed.PromptCacheRetention = nil
	}
}

// responsesRequestHasTargetDisabledField reports whether the typed request
// carries a member the selected upstream cannot read, which is what makes
// RemoveDisabledFields rewrite the body.
func responsesRequestHasTargetDisabledField(request *dto.OpenAIResponsesRequest, info *relaycommon.RelayInfo) bool {
	if request == nil {
		return false
	}
	target := relaycommon.TargetRequestFieldsFor(info)
	if !target.ResponsesStateful && (strings.TrimSpace(request.PreviousResponseID) != "" || len(request.Conversation) > 0) {
		return true
	}
	if !target.ReadsPromptCacheKey && len(request.PromptCacheKey) > 0 {
		return true
	}
	if !target.ReadsPromptCacheOptions && (len(request.PromptCacheOptions) > 0 || len(request.PromptCacheRetention) > 0) {
		return true
	}
	return false
}

// responsesRequestValue is the typed request a converter answered with, if it
// answered with one. A converter that answered with raw bytes carries members
// the typed request has no field for, so those bytes are left alone.
//
// Both shapes are accepted. Every adaptor answers by value: the native
// Responses ones return dto.OpenAIResponsesRequest itself
// (relay/channel/ali/adaptor.go:209, relay/channel/deepseek/adaptor.go:225,
// relay/channel/xai/adaptor.go:106), and the rest return a non-Responses
// request, nil or an error. The pointer case exists for direct callers that
// already hold a request by pointer and pass it here rather than dereferencing
// it, so it is served rather than rejected.
//
// The value case returns a pointer into a copy this function owns. That copy is
// unreachable from the caller, so a rewrite applied through it survives only
// when it is handed back: every writer here returns the request it wrote
// (stripUnsupportedResponsesHostedTools is the one) and the caller adopts the
// return value instead of its argument. Reading through the pointer is safe for
// any caller, since a value answer is already the caller's own copy.
func responsesRequestValue(convertedRequest any) (*dto.OpenAIResponsesRequest, bool) {
	switch typed := convertedRequest.(type) {
	case dto.OpenAIResponsesRequest:
		return &typed, true
	case *dto.OpenAIResponsesRequest:
		return typed, typed != nil
	}
	return nil, false
}

// stripDanglingResponsesToolControls drops tool_choice and parallel_tool_calls
// when the request no longer carries any tool, because upstreams reject either
// control in a request without tools; it also drops a tool_choice that points
// at a tool the strip removed, whether it names that tool or names its type.
// kept counts every surviving tool, named or not: a tool type this layer
// passes through has no name of its own, yet it is still a tool upstream, so
// the controls keep their referent.
//
// A tool_choice that named a member of a flattened namespace is not dangling:
// the member is still there under its flattened name, so the choice is rewritten
// to that name rather than dropped. The client sent the member and its
// namespace, which is the pair relaykit reads on the bridged lane
// (toolconv.decodeOpenAIResponsesChoice), so the same pair
// identifies the hoisted definition here.
func stripDanglingResponsesToolControls(typed *dto.OpenAIResponsesRequest, kept int, surviving, stripped map[string]struct{}, flattenedChoices map[responsesNamespaceToolKey]string) {
	if kept == 0 {
		if len(typed.ToolChoice) > 0 {
			typed.ToolChoice = nil
		}
		if len(typed.ParallelToolCalls) > 0 {
			typed.ParallelToolCalls = nil
		}
		return
	}
	if len(typed.ToolChoice) == 0 {
		return
	}
	if name := strings.TrimSpace(gjson.GetBytes(typed.ToolChoice, "name").String()); name != "" {
		namespace := strings.TrimSpace(gjson.GetBytes(typed.ToolChoice, "namespace").String())
		if flattenedName, ok := flattenedChoices[responsesNamespaceToolKey{namespace: namespace, name: name}]; ok {
			if rewritten, err := sjson.DeleteBytes(typed.ToolChoice, "namespace"); err == nil {
				typed.ToolChoice = rewritten
			}
			if rewritten, err := sjson.SetBytes(typed.ToolChoice, "name", flattenedName); err == nil {
				typed.ToolChoice = rewritten
			}
			return
		}
		if _, ok := surviving[name]; !ok {
			typed.ToolChoice = nil
		}
		return
	}
	// A hosted tool_choice carries only its type, so a removed tool is matched
	// by that member instead.
	choiceType := strings.TrimSpace(gjson.GetBytes(typed.ToolChoice, "type").String())
	if _, ok := stripped[choiceType]; ok {
		typed.ToolChoice = nil
	}
}
