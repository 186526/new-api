package hookjs

import (
	"slices"
	"strings"

	"github.com/tidwall/gjson"
)

func onlyFields(item gjson.Result, allowed ...string) bool {
	valid := item.IsObject()
	item.ForEach(func(key, _ gjson.Result) bool {
		valid = key.Str == "action" || slices.Contains(allowed, key.Str)
		return valid
	})
	return valid
}

func validDecision(name string, raw []byte) bool {
	result := gjson.ParseBytes(raw)
	if result.IsArray() {
		if name != "media" && name != "toolResult" && name != "imageCompression" {
			return false
		}
		valid := true
		result.ForEach(func(_, item gjson.Result) bool {
			if name == "imageCompression" {
				return true
			}
			action := item.Get("action").String()
			switch action {
			case "default", "skip", "reject":
				valid = onlyFields(item)
			case "keep", "drop":
				valid = name == "media" && onlyFields(item)
			case "replace", "apply":
				valid = onlyFields(item, "text") && (name == "media" && action == "replace" || name == "toolResult" && action == "apply") && item.Get("text").Type == gjson.String
			default:
				valid = false
			}
			return valid
		})
		return valid
	}
	if name == "media" || name == "toolResult" {
		return false
	}
	switch result.Get("action").String() {
	case "default", "skip":
		return onlyFields(result)
	case "reject":
		return onlyFields(result) && name != "finish" && name != "streamFrame" && name != "retry"
	case "apply":
		return validApply(name, result)
	}
	return false
}

func validApply(name string, result gjson.Result) bool {
	switch name {
	case "context":
		count := result.Get("keepLast")
		return onlyFields(result, "keepLast") && count.Type == gjson.Number && count.Int() > 0 && count.Float() == float64(count.Int())
	case "toolPolicy":
		choice := result.Get("choice")
		if !onlyFields(result, "allow", "choice") || !result.Get("allow").IsArray() || choice.Exists() && (choice.Type != gjson.String || !slices.Contains([]string{"auto", "none", "required"}, choice.Str)) {
			return false
		}
		for _, tool := range result.Get("allow").Array() {
			if tool.Type != gjson.String {
				return false
			}
		}
		return choice.Str != "required" || len(result.Get("allow").Array()) > 0
	case "sampling":
		temperature, tokens := result.Get("temperature"), result.Get("maxTokens")
		if temperature.Exists() && (temperature.Type != gjson.Number || temperature.Float() < 0 || temperature.Float() > 2) {
			return false
		}
		if tokens.Exists() && (tokens.Type != gjson.Number || tokens.Float() != float64(tokens.Int()) || tokens.Int() < 1 || tokens.Int() > 1<<30) {
			return false
		}
		return onlyFields(result, "temperature", "maxTokens") && (temperature.Exists() || tokens.Exists())
	case "routing":
		return onlyFields(result, "model") && strings.TrimSpace(result.Get("model").Str) != ""
	case "finish":
		return onlyFields(result, "note") && result.Get("note").Type == gjson.String && len(result.Get("note").String()) <= 1024
	case "streamFrame":
		return onlyFields(result, "text") && result.Get("text").Type == gjson.String
	case "reasoning", "imageEviction":
		return true
	}
	return false
}
