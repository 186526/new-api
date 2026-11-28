package antigravity

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/dynamicpb"
)

func setResponseSchema(inner protoreflect.Message, schema any) (json.RawMessage, error) {
	raw, err := json.Marshal(schema)
	if err != nil {
		return nil, fmt.Errorf("antigravity: encode responseSchema: %w", err)
	}
	var typedSchema any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&typedSchema); err != nil {
		return nil, fmt.Errorf("antigravity: decode responseSchema: %w", err)
	}
	if len(relayconvert.AntigravitySchemaMisfits(typedSchema)) != 0 {
		return raw, nil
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
