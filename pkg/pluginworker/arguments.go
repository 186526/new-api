package pluginworker

import (
	"encoding/json"
	"errors"
	"math"
	"strconv"
)

// Internal v1 task facts can contain non-finite numbers. Preserve these for
// the JS validator without confusing any client JSON member with a marker.
func encodeArguments(args []any) ([]byte, error) {
	data, err := json.Marshal(args)
	var unsupported *json.UnsupportedValueError
	if !errors.As(err, &unsupported) {
		return data, err
	}
	var numbers []exceptionalNumber
	values, ok := normalizeNumbers(args, nil, &numbers)
	if !ok || len(numbers) == 0 {
		return nil, err
	}
	return json.Marshal(map[string]any{"values": values, "numbers": numbers})
}

type exceptionalNumber struct {
	Path  []string `json:"path"`
	Value string   `json:"value"`
}

func normalizeNumbers(value any, path []string, numbers *[]exceptionalNumber) (any, bool) {
	if len(path) > 64 {
		return nil, false
	}
	switch typed := value.(type) {
	case float64:
		if math.IsInf(typed, 0) || math.IsNaN(typed) {
			name := "NaN"
			if math.IsInf(typed, 1) {
				name = "Infinity"
			}
			if math.IsInf(typed, -1) {
				name = "-Infinity"
			}
			*numbers = append(*numbers, exceptionalNumber{append([]string(nil), path...), name})
			return nil, true
		}
	case []any:
		items := make([]any, len(typed))
		for index, member := range typed {
			normalized, ok := normalizeNumbers(member, append(path, strconv.Itoa(index)), numbers)
			if !ok {
				return nil, false
			}
			items[index] = normalized
		}
		return items, true
	case map[string]any:
		fields := make(map[string]any, len(typed))
		for key, member := range typed {
			normalized, ok := normalizeNumbers(member, append(path, key), numbers)
			if !ok {
				return nil, false
			}
			fields[key] = normalized
		}
		return fields, true
	}
	return value, true
}
