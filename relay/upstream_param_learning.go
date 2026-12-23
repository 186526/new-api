package relay

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/cachex"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/samber/hot"
)

const (
	// upstreamParamLearningNamespace isolates the learned refusals from the
	// other relay caches. A full key is
	// `new-api:upstream_param_learning:v1:<channel id>:<model>:<param key>`.
	upstreamParamLearningNamespace = "new-api:upstream_param_learning:v1"
	// upstreamParamLearningTTL keeps one learning short: an upstream that starts
	// accepting the parameter again is not stripped forever.
	upstreamParamLearningTTL     = 10 * time.Minute
	upstreamParamLearningEntries = 10_000
)

// learnableParams lists the member paths whose refusal is learned. Each entry
// names the path the gateway removes from the body next time.
var learnableParams = map[string][]string{
	"temperature":             {"temperature"},
	"top_p":                   {"top_p"},
	"reasoning.effort":        {"reasoning", "effort"},
	"tools[].function.strict": nil,
	"response_format":         {"response_format"},
}

// paramRefusalPattern matches an upstream that names a parameter it does not
// accept. A value range complaint ("invalid value", "must be between") is a
// different fault: the parameter exists, and stripping it would silently change
// the answer, so those are not learned.
var paramRefusalPattern = regexp.MustCompile(`(?i)(?:` +
	// "unknown parameter \"reasoning.effort\""
	`(unsupported|unrecognized|unknown|not supported|no such)[\s:]+(?:parameter|argument|field|property)?[\s:=]*[` + "`" + `"']?(?P<after>[a-z_.\[\]]+)` +
	`|` +
	// "reasoning.effort is not supported"
	`(?:parameter|argument|field|property)\s+[` + "`" + `"']?(?P<before>[a-z_.\[\]]+)[` + "`" + `"']?\s+(?:is\s+)?(?:unsupported|unrecognized|unknown|not supported|no such)` +
	`|` +
	// A bare "reasoning.effort is not supported" names no member word, so the
	// name must be dotted to read as a parameter rather than prose.
	`[` + "`" + `"']?(?P<before_dotted>[a-z_][a-z_.\[\]]*(?:\.[a-z_][a-z_.\[\]]*)+)[` + "`" + `"']?\s+(?:is\s+)?(?:unsupported|unrecognized|unknown|not supported|no such)` +
	`)`)

var (
	upstreamParamLearningCacheOnce sync.Once
	upstreamParamLearningCache     *cachex.HybridCache[string]
)

func getUpstreamParamLearningCache() *cachex.HybridCache[string] {
	upstreamParamLearningCacheOnce.Do(func() {
		upstreamParamLearningCache = cachex.NewHybridCache[string](cachex.HybridCacheConfig[string]{
			Namespace: cachex.Namespace(upstreamParamLearningNamespace),
			Redis:     common.RDB,
			RedisEnabled: func() bool {
				return common.RedisEnabled && common.RDB != nil
			},
			RedisCodec: cachex.StringCodec{},
			Memory: func() *hot.HotCache[string, string] {
				return hot.NewHotCache[string, string](hot.LRU, upstreamParamLearningEntries).
					WithTTL(upstreamParamLearningTTL).
					WithJanitor().
					Build()
			},
		})
	})
	return upstreamParamLearningCache
}

func upstreamParamLearningKey(channelID int, modelName string, param string) string {
	if channelID <= 0 || modelName == "" || param == "" {
		return ""
	}
	return strconv.Itoa(channelID) + ":" + modelName + ":" + param
}

// refusedParamsFor returns the parameter paths this channel and model last
// refused.
func refusedParamsFor(channelID int, modelName string) []string {
	refused := make([]string, 0)
	for param := range learnableParams {
		key := upstreamParamLearningKey(channelID, modelName, param)
		if key == "" {
			continue
		}
		value, found, err := getUpstreamParamLearningCache().Get(key)
		if err != nil || !found || value == "" {
			continue
		}
		refused = append(refused, param)
	}
	return refused
}

// LearnUpstreamParamRefusalFor records every learnable parameter an upstream
// named in a 400 or 422 refusal of one channel and model. It returns the
// parameters it learned.
func LearnUpstreamParamRefusalFor(channelID int, modelName string, statusCode int, body []byte) []string {
	if statusCode != http.StatusBadRequest && statusCode != http.StatusUnprocessableEntity {
		return nil
	}
	learned := make([]string, 0)
	after := paramRefusalPattern.SubexpIndex("after")
	before := paramRefusalPattern.SubexpIndex("before")
	beforeDotted := paramRefusalPattern.SubexpIndex("before_dotted")
	for _, match := range paramRefusalPattern.FindAllStringSubmatch(string(body), -1) {
		name := canonicalLearnableParam(match[after])
		if name == "" {
			name = canonicalLearnableParam(match[before])
		}
		if name == "" {
			name = canonicalLearnableParam(match[beforeDotted])
		}
		if name == "" {
			continue
		}
		key := upstreamParamLearningKey(channelID, modelName, name)
		if key == "" {
			continue
		}
		if err := getUpstreamParamLearningCache().SetWithTTL(key, name, upstreamParamLearningTTL); err != nil {
			common.SysError(common.LogText("upstream param learning write failed: key=%s, err=%v", key, err))
			continue
		}
		learned = append(learned, name)
	}
	return learned
}

// canonicalLearnableParam maps the names an upstream writes onto the learned
// keys.
func canonicalLearnableParam(name string) string {
	name = strings.Trim(name, "`\"'")
	name = strings.ToLower(name)
	switch name {
	case "temperature", "top_p", "response_format", "reasoning.effort":
		return name
	case "effort":
		return "reasoning.effort"
	}
	if strings.HasSuffix(name, "strict") {
		return "tools[].function.strict"
	}
	return ""
}

// PrepareOutboundBody hands the body a request is about to send to the
// corrections that outlived a refused attempt on this channel and model. A
// member the upstream named as unsupported is removed from this attempt and
// every later one until the learned entry expires, so a resend does not repeat
// the same refusal.
func PrepareOutboundBody(body []byte, channelID int, modelName string) []byte {
	if len(body) == 0 || channelID <= 0 {
		return body
	}
	stripped, _ := StripLearnedParams(body, channelID, modelName)
	return stripped
}

// StripLearnedParams removes the parameters this channel and model refused
// before, and reports them as diagnostics so the change stays visible.
func StripLearnedParams(body []byte, channelID int, modelName string) ([]byte, []string) {
	refused := refusedParamsFor(channelID, modelName)
	if len(refused) == 0 {
		return body, nil
	}
	var data map[string]json.RawMessage
	if err := common.Unmarshal(body, &data); err != nil {
		return body, nil
	}
	removed := make([]string, 0, len(refused))
	for _, param := range refused {
		if removeParamPath(data, learnableParams[param]) {
			removed = append(removed, param)
		}
	}
	if len(removed) == 0 {
		return body, nil
	}
	out, err := common.Marshal(data)
	if err != nil {
		return body, nil
	}
	return out, removed
}

// removeParamPath deletes a nested member; a nil path means the learnable
// parameter lives inside every tool definition, where removing it means
// clearing the strict flag rather than the tool.
func removeParamPath(data map[string]json.RawMessage, path []string) bool {
	if path == nil {
		return clearToolStrict(data)
	}
	if len(path) == 1 {
		if _, ok := data[path[0]]; !ok {
			return false
		}
		delete(data, path[0])
		return true
	}
	return removeNestedParam(data, path)
}

// removeNestedParam walks the remaining path, rewriting every parent member on
// the way down so the deletion reaches the root document.
func removeNestedParam(current map[string]json.RawMessage, path []string) bool {
	raw, ok := current[path[0]]
	if !ok {
		return false
	}
	var nested map[string]json.RawMessage
	if err := common.Unmarshal(raw, &nested); err != nil {
		return false
	}
	removed := false
	if len(path) == 2 {
		if _, ok := nested[path[1]]; ok {
			delete(nested, path[1])
			removed = true
		}
	} else {
		removed = removeNestedParam(nested, path[1:])
	}
	if !removed {
		return false
	}
	encoded, err := common.Marshal(nested)
	if err != nil {
		return false
	}
	current[path[0]] = encoded
	return true
}

func clearToolStrict(data map[string]json.RawMessage) bool {
	rawTools, ok := data["tools"]
	if !ok {
		return false
	}
	var tools []map[string]json.RawMessage
	if err := common.Unmarshal(rawTools, &tools); err != nil {
		return false
	}
	changed := false
	for _, tool := range tools {
		functionRaw, ok := tool["function"]
		if !ok {
			continue
		}
		var function map[string]json.RawMessage
		if err := common.Unmarshal(functionRaw, &function); err != nil {
			continue
		}
		if _, ok := function["strict"]; !ok {
			continue
		}
		delete(function, "strict")
		encoded, err := common.Marshal(function)
		if err != nil {
			continue
		}
		tool["function"] = encoded
		changed = true
	}
	if !changed {
		return false
	}
	encoded, err := common.Marshal(tools)
	if err != nil {
		return false
	}
	data["tools"] = encoded
	return true
}

// learnFromRelayError records a refusal the relay is about to return, using the
// error's status and body. A client fault (400/422 shaped by the upstream) is
// the only case that learns.
func learnFromRelayError(channelID int, modelName string, relayError *types.NewAPIError) {
	if relayError == nil || relayError.Err == nil {
		return
	}
	if relayError.StatusCode != http.StatusBadRequest && relayError.StatusCode != http.StatusUnprocessableEntity {
		return
	}
	LearnUpstreamParamRefusalFor(channelID, modelName, relayError.StatusCode, []byte(relayError.Err.Error()))
}

// LearnUpstreamParamRefusal records what an attempt's error names, for the
// retry that follows it. The retry loop calls it before DecideRelayRetry reads
// the source, so the next attempt drops the member the upstream rejected. An
// error the gateway raised itself carries no upstream wording and is skipped.
func LearnUpstreamParamRefusal(channelID int, modelName string, relayError *types.NewAPIError) {
	if relayError == nil || service.RelayErrorSource(relayError) != "upstream" {
		return
	}
	learnFromRelayError(channelID, modelName, relayError)
}
