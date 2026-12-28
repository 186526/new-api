package common

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

// ApplyPluginParamOverride runs the channel DSL against a private context.
// Only baseHeaders is readable. Channel overrides, incoming credentials and
// the audit recorder must never be inherited from the relay context.
func ApplyPluginParamOverride(body []byte, override, conditions, baseHeaders map[string]any) ([]byte, map[string]string, []string, error) {
	base := sanitizeHeaderOverrideMap(baseHeaders)
	context := make(map[string]any, len(conditions)+2)
	maps.Copy(context, conditions)
	delete(context, paramOverrideContextAuditRecorder)
	delete(context, paramOverrideContextHeaderSources)
	context[paramOverrideContextHeaderOverride] = maps.Clone(base)
	context[paramOverrideContextRequestHeaders] = map[string]any{}
	result, err := ApplyParamOverride(body, override, context)
	if err != nil {
		return nil, nil, nil, err
	}
	after := ensureMapKeyInContext(context, paramOverrideContextHeaderOverride)
	set := make(map[string]string)
	for name, value := range after {
		text := strings.TrimSpace(fmt.Sprint(value))
		if isHeaderPassthroughRuleKeyForOverride(name) || base[name] == text {
			continue
		}
		set[name] = text
	}
	var removed []string
	for name := range base {
		if _, kept := after[name]; !kept && !isHeaderPassthroughRuleKeyForOverride(name) {
			removed = append(removed, name)
		}
	}
	slices.Sort(removed)
	return result, set, removed, nil
}
