package requestplugin

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/pluginkit"
	relaycommon "github.com/186526/new-api/relay/common"
	requestpatch "github.com/186526/new-api/relay/requestplugin/patch"
	"github.com/tidwall/gjson"
)

var rejectCodePattern = regexp.MustCompile(`^[a-z0-9_.-]{1,64}$`)

// ParamOverride evaluates utils.paramOverride on the outbound hook's JSON
// view. The hook must return effects through the normal post-billing checks
// to change the actual request.
func ParamOverride(call pluginkit.TransformContext, body, override json.RawMessage) (json.RawMessage, error) {
	if int64(len(body)) > requestpatch.MaxBodyBytes() || !gjson.ValidBytes(body) || !gjson.ParseBytes(body).IsObject() {
		return nil, fmt.Errorf("utils.paramOverride body must be a JSON object within the request limit")
	}
	var rules map[string]any
	if int64(len(override)) > requestpatch.MaxBodyBytes() || common.Unmarshal(override, &rules) != nil || rules == nil {
		return nil, fmt.Errorf("utils.paramOverride override must be a JSON object within the request limit")
	}
	operationCount := len(rules)
	if operations, ok := rules["operations"].([]any); ok {
		operationCount += len(operations) - 1
	}
	if operationCount > requestpatch.MaxOperations {
		return nil, fmt.Errorf("utils.paramOverride has too many operations")
	}
	result, set, removed, err := relaycommon.ApplyPluginParamOverride(body, rules, overrideConditions(call), nil)
	if err != nil {
		return overrideRejection(err)
	}
	if int64(len(result)) > requestpatch.MaxBodyBytes() || !gjson.ParseBytes(result).IsObject() {
		return nil, errUnsafeEffect
	}
	reply := map[string]any{"body": json.RawMessage(result)}
	if len(set)+len(removed) > 0 {
		if len(set)+len(removed) > requestpatch.MaxHeaders {
			return nil, errUnsafeEffect
		}
		change := requestpatch.Effect{Type: requestpatch.EffectHeaderPatch, Set: set, Remove: removed}
		if _, _, err := requestpatch.Apply(nil, nil, []requestpatch.Effect{change}, protectedHeader); err != nil {
			return nil, err
		}
		reply["headers"] = struct {
			Set    map[string]string `json:"set,omitempty"`
			Remove []string          `json:"remove,omitempty"`
		}{set, removed}
	}
	return common.Marshal(reply)
}

func overrideConditions(call pluginkit.TransformContext) map[string]any {
	model := call.UpstreamModel
	if model == "" {
		model = call.Model
	}
	conditions := map[string]any{
		"model":          model,
		"upstream_model": model,
		"original_model": call.Model,
		"using_group":    call.Group,
		"request_path":   call.Path,
		"format":         call.Format,
		"retry_index":    call.Attempt,
		"is_retry":       call.Attempt > 0,
		"retry":          map[string]any{"index": call.Attempt, "is_retry": call.Attempt > 0},
	}
	if call.Channel != nil {
		conditions["channel_id"], conditions["channel_type"] = call.Channel.ID, call.Channel.Type
	}
	return conditions
}

func overrideRejection(err error) (json.RawMessage, error) {
	returned, ok := relaycommon.AsParamOverrideReturnError(err)
	if !ok {
		return nil, err
	}
	code := strings.ToLower(strings.TrimSpace(returned.Code))
	if !rejectCodePattern.MatchString(code) {
		code = "param_override"
	}
	message := strings.TrimSpace(returned.Message)
	if utf8.RuneCountInString(message) > 256 {
		message = string([]rune(message)[:256])
	}
	return common.Marshal(map[string]any{"reject": map[string]string{"code": code, "message": message}})
}
