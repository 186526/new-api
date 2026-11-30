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
// strings, matching what protojson writes for the typed fields. It walks only
// the members the descriptor declares as a Schema (or a map, list or array of
// Schema) and copies every other byte verbatim, so a data value that happens
// to be named after a bound, such as a default or an example, keeps its type.
func quoteSchemaIntegerBounds(raw []byte) []byte {
	quoter := schemaQuoter{raw: raw, out: make([]byte, 0, len(raw)+16)}
	end := quoter.value(0, schemaModeRoot)
	if end < len(raw) {
		return raw
	}
	return quoter.out
}

type schemaMode int

const (
	schemaModeNone schemaMode = iota
	schemaModeRoot
	schemaModeSchema
	schemaModeSchemaMap
)

// schemaChildModes names the Schema members whose value is itself a Schema or
// a list of them. properties and defs are maps from an arbitrary name to a
// Schema, so their keys carry no meaning of their own.
var schemaChildModes = map[string]schemaMode{
	"items":                      schemaModeSchema,
	"prefixItems":                schemaModeSchema,
	"oneOf":                      schemaModeSchema,
	"allOf":                      schemaModeSchema,
	"anyOf":                      schemaModeSchema,
	"not":                        schemaModeSchema,
	"additionalPropertiesSchema": schemaModeSchema,
	"properties":                 schemaModeSchemaMap,
	"defs":                       schemaModeSchemaMap,
}

type schemaQuoter struct {
	raw []byte
	out []byte
}

// value copies one JSON value, quoting the integer bounds when the value is a
// Schema and returning the index just past it. A malformed value stops the
// walk; the caller already validated the JSON.
func (q *schemaQuoter) value(index int, mode schemaMode) int {
	index = q.copySpace(index)
	if index >= len(q.raw) {
		return index
	}
	switch q.raw[index] {
	case '{':
		return q.object(index, mode)
	case '[':
		return q.array(index, mode)
	case '"':
		end := q.stringEnd(index)
		q.out = append(q.out, q.raw[index:end+1]...)
		return end + 1
	}
	end := index
	for end < len(q.raw) && !isJSONValueEnd(q.raw[end]) {
		end++
	}
	q.out = append(q.out, q.raw[index:end]...)
	return end
}

func (q *schemaQuoter) object(index int, mode schemaMode) int {
	q.out = append(q.out, '{')
	index++
	for {
		index = q.copySpace(index)
		if index >= len(q.raw) {
			return index
		}
		switch q.raw[index] {
		case '}':
			q.out = append(q.out, '}')
			return index + 1
		case ',':
			q.out = append(q.out, ',')
			index++
			continue
		case '"':
		default:
			return index
		}
		keyEnd := q.stringEnd(index)
		key := string(q.raw[index+1 : keyEnd])
		q.out = append(q.out, q.raw[index:keyEnd+1]...)
		index = q.copySpace(keyEnd + 1)
		if index < len(q.raw) && q.raw[index] == ':' {
			q.out = append(q.out, ':')
			index++
		}
		index = q.copySpace(index)
		index = q.member(index, mode, key)
	}
}

func (q *schemaQuoter) member(index int, mode schemaMode, key string) int {
	switch mode {
	case schemaModeSchemaMap:
		return q.value(index, schemaModeSchema)
	case schemaModeRoot, schemaModeSchema:
		if _, ok := schemaIntegerBounds[key]; ok {
			return q.quoteNumber(index)
		}
		if childMode, ok := schemaChildModes[key]; ok {
			return q.value(index, childMode)
		}
	}
	return q.value(index, schemaModeNone)
}

func (q *schemaQuoter) array(index int, mode schemaMode) int {
	q.out = append(q.out, '[')
	index++
	elementMode := schemaModeNone
	if mode == schemaModeRoot || mode == schemaModeSchema {
		elementMode = schemaModeSchema
	}
	for {
		index = q.copySpace(index)
		if index >= len(q.raw) {
			return index
		}
		switch q.raw[index] {
		case ']':
			q.out = append(q.out, ']')
			return index + 1
		case ',':
			q.out = append(q.out, ',')
			index++
			continue
		}
		index = q.value(index, elementMode)
	}
}

// quoteNumber wraps a bound's numeric literal in quotes and returns the index
// just past it. A value that is not a number is copied unchanged.
func (q *schemaQuoter) quoteNumber(index int) int {
	if index < len(q.raw) && (q.raw[index] == '-' || q.raw[index] >= '0' && q.raw[index] <= '9') {
		end := index
		for end < len(q.raw) && isJSONNumberByte(q.raw[end]) {
			end++
		}
		q.out = append(q.out, '"')
		q.out = append(q.out, q.raw[index:end]...)
		q.out = append(q.out, '"')
		return end
	}
	return q.value(index, schemaModeNone)
}

func (q *schemaQuoter) copySpace(index int) int {
	for index < len(q.raw) {
		switch q.raw[index] {
		case ' ', '\t', '\n', '\r':
			q.out = append(q.out, q.raw[index])
			index++
		default:
			return index
		}
	}
	return index
}

func (q *schemaQuoter) stringEnd(index int) int {
	for index++; index < len(q.raw); index++ {
		switch q.raw[index] {
		case '\\':
			index++
		case '"':
			return index
		}
	}
	return len(q.raw)
}

func isJSONValueEnd(char byte) bool {
	switch char {
	case ',', '}', ']', ' ', '\t', '\n', '\r':
		return true
	}
	return false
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
