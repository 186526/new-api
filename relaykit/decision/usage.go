package decision

import (
	"encoding/json"
	"errors"
	"math"
	"strings"

	"github.com/tidwall/gjson"
)

var errUsage = errors.New("invalid decision usage")

// ParseUsage reads billing facts independently of answer conversion. A provider
// can report a charge even when its answer cannot be rendered for the caller.
func ParseUsage(protocol string, raw []byte) (*DecisionUsage, error) {
	if !supported(protocol) || !json.Valid(raw) {
		return nil, errUsage
	}
	document := gjson.ParseBytes(raw)
	if !document.IsObject() || duplicateKeys(document) {
		return nil, errUsage
	}
	usage := document.Get("usage")
	if usage.Type == gjson.Null {
		return nil, nil
	}
	if !usage.IsObject() || duplicateKeys(usage) {
		return nil, errUsage
	}
	input, output := "input_tokens", "output_tokens"
	if protocol == Gemini {
		input, output = "total_input_tokens", "total_output_tokens"
	}
	if !usage.Get(input).Exists() && !usage.Get(output).Exists() {
		return nil, nil
	}
	result := &DecisionUsage{}
	counters := map[string]*int{
		input: &result.Input, output: &result.Output,
		"input_tokens_details.cached_tokens":       &result.Cached,
		"input_tokens_details.cache_write_tokens":  &result.CacheWrite,
		"output_tokens_details.reasoning_tokens":   &result.Reasoning,
		"tool_calls_details.search_web.invocation": &result.Searches,
		"tool_calls_details.fetch_url.invocation":  &result.Fetches,
	}
	for path, dst := range counters {
		if number := usage.Get(path); number.Exists() {
			if err := readCount(number, dst); err != nil {
				return nil, err
			}
		}
	}
	if result.Cached > result.Input || result.CacheWrite > result.Input-result.Cached || result.Reasoning > result.Output || result.Input > math.MaxInt32-result.Output {
		return nil, errUsage
	}
	if err := result.verifyTotals(usage); err != nil {
		return nil, err
	}
	return result, nil
}

func (usage *DecisionUsage) verifyTotals(raw gjson.Result) error {
	if total := raw.Get("total_tokens"); total.Exists() {
		var count int
		if readCount(total, &count) != nil || count != usage.Input+usage.Output {
			return errUsage
		}
	}
	for _, key := range []string{"input_tokens_details", "output_tokens_details", "tool_calls_details"} {
		if detail := raw.Get(key); detail.Exists() && detail.Type != gjson.Null && (!detail.IsObject() || duplicateKeys(detail)) {
			return errUsage
		}
	}
	details := raw.Get("input_tokens_details.cache_write_tokens_details")
	if details.Type != gjson.Null {
		if !details.IsObject() || duplicateKeys(details) {
			return errUsage
		}
		var short int
		for key, target := range map[string]*int{"ttl_30m_tokens": &short, "ttl_12h_tokens": &usage.CacheWrite12h} {
			if value := details.Get(key); value.Exists() && readCount(value, target) != nil {
				return errUsage
			}
		}
		if usage.CacheWrite-short != usage.CacheWrite12h {
			return errUsage
		}
	}
	return usage.readMedia(raw)
}

func readCount(value gjson.Result, dest *int) error {
	if value.Type != gjson.Number || value.Num < 0 || value.Num > math.MaxInt32 || math.Trunc(value.Num) != value.Num {
		return errUsage
	}
	if err := json.Unmarshal([]byte(value.Raw), dest); err != nil {
		return errUsage
	}
	return nil
}

func (usage *DecisionUsage) readMedia(raw gjson.Result) error {
	media := raw.Get("input_tokens_by_modality")
	if !media.Exists() {
		for key, dest := range map[string]*int{"image": &usage.Image, "audio": &usage.Audio, "video": &usage.Video} {
			count := raw.Get("input_tokens_details.multimodal_tokens." + key)
			if count.Exists() && readCount(count, dest) != nil {
				return errUsage
			}
		}
		if usage.Image > usage.Input || usage.Audio > usage.Input-usage.Image || usage.Video > usage.Input-usage.Image-usage.Audio {
			return errUsage
		}
		return nil
	}
	if !media.IsArray() {
		return errUsage
	}
	remaining := usage.Input
	for _, entry := range media.Array() {
		var count int
		if readCount(entry.Get("tokens"), &count) != nil || count > remaining {
			return errUsage
		}
		remaining -= count
		switch strings.ToLower(entry.Get("modality").Str) {
		case "image":
			usage.Image += count
		case "audio":
			usage.Audio += count
		case "video":
			usage.Video += count
		}
	}
	return nil
}

func (usage DecisionUsage) render(protocol string) object {
	if protocol == Gemini {
		tokens := []object{}
		for _, item := range []struct {
			kind  string
			count int
		}{
			{"text", usage.Input - usage.Image - usage.Audio - usage.Video},
			{"image", usage.Image}, {"audio", usage.Audio}, {"video", usage.Video},
		} {
			if item.count > 0 {
				tokens = append(tokens, object{"modality": item.kind, "tokens": item.count})
			}
		}
		return object{"total_input_tokens": usage.Input, "total_output_tokens": usage.Output, "total_tokens": usage.Input + usage.Output, "input_tokens_by_modality": tokens}
	}
	result := object{"input_tokens": usage.Input, "output_tokens": usage.Output}
	if protocol == OpenAI {
		details := object{"cached_tokens": usage.Cached, "cache_write_tokens": usage.CacheWrite}
		if usage.CacheWrite12h > 0 {
			details["cache_write_tokens_details"] = object{"ttl_12h_tokens": usage.CacheWrite12h, "ttl_30m_tokens": usage.CacheWrite - usage.CacheWrite12h}
		}
		result["input_tokens_details"] = details
		result["output_tokens_details"] = object{"reasoning_tokens": usage.Reasoning}
		result["total_tokens"] = usage.Input + usage.Output
	}
	return result
}
