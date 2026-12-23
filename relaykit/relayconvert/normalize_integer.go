package relayconvert

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/big"
	"strings"
)

// NormalizeIntegerArguments rewrites numeric tool arguments that the schema
// declares as integers but the model wrote in a float form such as 2500.0 or
// 1e3. Strict OpenAI-compatible parsers reject that form while the value stays
// exact. Every untouched number keeps its original text; the second result
// reports whether anything changed.
func NormalizeIntegerArguments(raw json.RawMessage, schema json.RawMessage) (json.RawMessage, bool, error) {
	value, err := decodeJSONNumber(raw)
	if err != nil {
		return nil, false, fmt.Errorf("decode tool arguments: %w", err)
	}
	decodedSchema, err := decodeJSONNumber(schema)
	if err != nil {
		return nil, false, fmt.Errorf("decode tool schema: %w", err)
	}
	if !normalizeIntegerValue(value, decodedSchema) {
		return append(json.RawMessage(nil), raw...), false, nil
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, false, fmt.Errorf("encode tool arguments: %w", err)
	}
	return encoded, true, nil
}

func decodeJSONNumber(raw json.RawMessage) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	return value, nil
}

func normalizeIntegerValue(value any, schema any) bool {
	schemaObject, isObject := schema.(map[string]any)
	if isObject && isIntegerSchema(schemaObject) {
		if number, isNumber := value.(json.Number); isNumber {
			canonical, rewritten := canonicalIntegerText(number.String())
			if rewritten && canonical != number.String() {
				return rewriteNumberInPlace(&value, canonical)
			}
		}
	}
	switch typed := value.(type) {
	case map[string]any:
		return normalizeIntegerProperties(typed, schemaObject)
	case []any:
		return normalizeIntegerArray(typed, schema)
	default:
		return false
	}
}

func rewriteNumberInPlace(value *any, canonical string) bool {
	*value = json.Number(canonical)
	return true
}

// rewriteChild applies normalizeIntegerValue to a child held behind an
// interface and stores the result back in place.
func rewriteChild(target *any, schema any) bool {
	child := *target
	if !normalizeIntegerValue(child, schema) {
		return false
	}
	*target = child
	return true
}

func normalizeIntegerProperties(object map[string]any, schema map[string]any) bool {
	properties, _ := schema["properties"].(map[string]any)
	additional, hasAdditional := schema["additionalProperties"].(map[string]any)
	changed := false
	for key, member := range object {
		memberSchema, found := properties[key]
		if !found {
			if !hasAdditional {
				continue
			}
			memberSchema = additional
		}
		if !rewriteChild(&member, memberSchema) {
			continue
		}
		object[key] = member
		changed = true
	}
	return changed
}

func normalizeIntegerArray(items []any, schema any) bool {
	schemaObject, isObject := schema.(map[string]any)
	if !isObject {
		return false
	}
	itemsSchema, hasItems := schemaObject["items"].(map[string]any)
	if !hasItems {
		return false
	}
	changed := false
	for index := range items {
		if rewriteChild(&items[index], itemsSchema) {
			changed = true
		}
	}
	return changed
}

func isIntegerSchema(schema map[string]any) bool {
	if typeDeclaresInteger(schema["type"]) {
		return true
	}
	for _, keyword := range []string{"anyOf", "oneOf"} {
		branches, ok := schema[keyword].([]any)
		if !ok {
			continue
		}
		for _, branch := range branches {
			branchObject, isObject := branch.(map[string]any)
			if isObject && isIntegerSchema(branchObject) {
				return true
			}
		}
	}
	return false
}

func typeDeclaresInteger(declared any) bool {
	switch typed := declared.(type) {
	case string:
		return typed == "integer"
	case []any:
		for _, entry := range typed {
			if name, isString := entry.(string); isString && name == "integer" {
				return true
			}
		}
	}
	return false
}

// canonicalIntegerText returns the canonical decimal text of a JSON number
// whose value is integral and fits int64, measured on the decimal text rather
// than through float64 so large integers never round.
func canonicalIntegerText(text string) (string, bool) {
	negative := strings.HasPrefix(text, "-")
	unsigned := strings.TrimPrefix(strings.TrimPrefix(text, "-"), "+")
	mantissa, exponent, _ := strings.Cut(unsigned, "e")
	if exponent == "" {
		mantissa, exponent, _ = strings.Cut(unsigned, "E")
	}
	exponentValue := 0
	if exponent != "" {
		parsed, ok := new(big.Int).SetString(exponent, 10)
		if !ok || !parsed.IsInt64() {
			return "", false
		}
		exponentValue = int(parsed.Int64())
	}
	whole, fraction, _ := strings.Cut(mantissa, ".")
	digits := whole + fraction
	scale := exponentValue - len(fraction)
	integer, ok := decimalToIntegerText(digits, scale)
	if !ok {
		return "", false
	}
	if negative && integer != "0" {
		integer = "-" + integer
	}
	return integer, true
}

func decimalToIntegerText(digits string, scale int) (string, bool) {
	digits = strings.TrimLeft(digits, "0")
	if digits == "" {
		return "0", true
	}
	if scale >= 0 {
		if len(digits)+scale > 19 {
			return "", false
		}
		return digits + strings.Repeat("0", scale), true
	}
	drop := -scale
	if drop > len(digits) {
		return "", false
	}
	kept, dropped := digits[:len(digits)-drop], digits[len(digits)-drop:]
	if strings.Trim(dropped, "0") != "" {
		return "", false
	}
	integer, ok := new(big.Int).SetString(kept, 10)
	if !ok || !integer.IsInt64() {
		return "", false
	}
	return integer.String(), true
}
