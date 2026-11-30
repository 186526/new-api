package antigravity

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/dynamicpb"
)

func setResponseSchema(inner protoreflect.Message, config dto.GeminiChatGenerationConfig) (json.RawMessage, error) {
	if len(config.ResponseJsonSchema) != 0 || (len(config.RawResponseSchema) == 0 && config.ResponseSchema == nil) {
		return config.ResponseJsonSchema, nil
	}
	raw := config.RawResponseSchema
	var typedJSON []byte
	if len(raw) == 0 {
		var err error
		typedJSON, err = json.Marshal(config.ResponseSchema)
		if err != nil {
			return nil, fmt.Errorf("antigravity: encode responseSchema: %w", err)
		}
		raw = typedJSON
	}
	typedSchema, err := decodeSchema(raw)
	if err != nil {
		return nil, fmt.Errorf("antigravity: decode responseSchema: %w", err)
	}
	if len(relayconvert.AntigravitySchemaMisfits(typedSchema)) != 0 || !fitsSchemaNumbers(typedSchema) || !keepsSchemaZeros(typedSchema) {
		return raw, nil
	}
	if len(typedJSON) == 0 {
		typedJSON, err = json.Marshal(config.ResponseSchema)
		if err != nil {
			return nil, fmt.Errorf("antigravity: encode responseSchema: %w", err)
		}
		typedSchema, err = decodeSchema(typedJSON)
		if err != nil {
			return nil, fmt.Errorf("antigravity: decode typed responseSchema: %w", err)
		}
	}
	normalizeResponseSchemaTypes(typedSchema)
	normalized, err := json.Marshal(typedSchema)
	if err != nil {
		return nil, fmt.Errorf("antigravity: encode normalized responseSchema: %w", err)
	}
	generation := inner.Mutable(field(inner, "generation_config")).Message()
	schemaField := field(generation, "response_schema")
	message := dynamicpb.NewMessage(schemaField.Message())
	if err := protojson.Unmarshal(normalized, message); err != nil {
		return raw, nil
	}
	generation.Set(schemaField, protoreflect.ValueOfMessage(message))
	return nil, nil
}

func decodeSchema(raw []byte) (any, error) {
	var schema any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	err := decoder.Decode(&schema)
	return schema, err
}

func fitsSchemaNumbers(schema any) bool {
	switch value := schema.(type) {
	case json.Number:
		converted, err := value.Float64()
		if err != nil {
			return false
		}
		// Compare decimal values as they appear on the wire, not the binary expansion of float64.
		originalDigits, originalPower := decimalParts(value.String())
		encodedDigits, encodedPower := decimalParts(strconv.FormatFloat(converted, 'g', -1, 64))
		return originalDigits == encodedDigits && originalPower == encodedPower
	case map[string]any:
		for _, item := range value {
			if !fitsSchemaNumbers(item) {
				return false
			}
		}
	case []any:
		for _, item := range value {
			if !fitsSchemaNumbers(item) {
				return false
			}
		}
	}
	return true
}

// keepsSchemaZeros reports whether no number in the schema is written as zero.
// Schema.minimum, Schema.maximum and the integer bounds have no proto3 presence,
// so protojson cannot tell a written 0 from an unset field and omits it.
// A schema that constrains a value to 0 must therefore keep its original bytes.
func keepsSchemaZeros(schema any) bool {
	switch value := schema.(type) {
	case json.Number:
		converted, err := value.Float64()
		return err != nil || converted != 0
	case map[string]any:
		for _, item := range value {
			if !keepsSchemaZeros(item) {
				return false
			}
		}
	case []any:
		for _, item := range value {
			if !keepsSchemaZeros(item) {
				return false
			}
		}
	}
	return true
}

// quoteSchemaIntegerBounds rewrites the int64 bounds of a Schema as JSON
// strings, matching what protojson writes for the typed fields. Everything
// else in the client's bytes is kept verbatim, in order, because a client
// schema can carry values the typed Schema cannot express.
func quoteSchemaIntegerBounds(raw []byte) []byte {
	output := make([]byte, 0, len(raw)+16)
	for index := 0; index < len(raw); index++ {
		output = append(output, raw[index])
		if raw[index] != '"' {
			continue
		}
		keyStart := index + 1
		end := keyStart
		for end < len(raw) {
			if raw[end] == '\\' {
				end += 2
				continue
			}
			if raw[end] == '"' {
				break
			}
			end++
		}
		if end >= len(raw) {
			return append(output, raw[keyStart:]...)
		}
		key := raw[keyStart:end]
		output = append(output, raw[keyStart:end+1]...)
		index = end
		cursor := skipJSONSpace(raw, index+1)
		if _, ok := schemaIntegerBounds[string(key)]; !ok || cursor >= len(raw) || raw[cursor] != ':' {
			continue
		}
		output = append(output, ':')
		cursor = skipJSONSpace(raw, cursor+1)
		numberEnd := cursor
		if numberEnd < len(raw) && (raw[numberEnd] == '-' || raw[numberEnd] >= '0' && raw[numberEnd] <= '9') {
			for numberEnd < len(raw) && isJSONNumberByte(raw[numberEnd]) {
				numberEnd++
			}
			output = append(output, '"')
			output = append(output, raw[cursor:numberEnd]...)
			output = append(output, '"')
			cursor = numberEnd
		}
		index = cursor - 1
	}
	return output
}

func skipJSONSpace(raw []byte, index int) int {
	for index < len(raw) {
		switch raw[index] {
		case ' ', '\t', '\n', '\r':
			index++
		default:
			return index
		}
	}
	return index
}

func isJSONNumberByte(char byte) bool {
	switch char {
	case '-', '+', '.', 'e', 'E':
		return true
	}
	return char >= '0' && char <= '9'
}

var schemaIntegerBounds = map[string]struct{}{
	"minItems":      {},
	"maxItems":      {},
	"minLength":     {},
	"maxLength":     {},
	"minProperties": {},
	"maxProperties": {},
}

func decimalParts(number string) (string, int) {
	mantissa, exponent, _ := strings.Cut(strings.ToLower(number), "e")
	whole, fraction, _ := strings.Cut(mantissa, ".")
	digits := strings.TrimLeft(whole+fraction, "-0")
	if digits == "" {
		return "", 0
	}
	trimmed := strings.TrimRight(digits, "0")
	power, _ := strconv.Atoi(exponent)
	return trimmed, power - len(fraction) + len(digits) - len(trimmed)
}

func normalizeResponseSchemaTypes(schema any) {
	object, ok := schema.(map[string]any)
	if !ok {
		return
	}
	if name, ok := object["type"].(string); ok {
		object["type"] = strings.ToUpper(name)
	}
	if properties, ok := object["properties"].(map[string]any); ok {
		for _, property := range properties {
			normalizeResponseSchemaTypes(property)
		}
	}
	normalizeResponseSchemaTypes(object["items"])
	if variants, ok := object["anyOf"].([]any); ok {
		for _, variant := range variants {
			normalizeResponseSchemaTypes(variant)
		}
	}
}
