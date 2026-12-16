package oairesponses

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/relaykit/dto"
	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
)

// chatJSONSchema is dto.FormatJsonSchema with each member kept as the bytes the
// client wrote: a decoded schema would be re-encoded with sorted properties,
// and the model fills a schema's properties in the order it lists them.
type chatJSONSchema struct {
	Description json.RawMessage `json:"description,omitempty"`
	Name        json.RawMessage `json:"name,omitempty"`
	Schema      json.RawMessage `json:"schema,omitempty"`
	Strict      json.RawMessage `json:"strict,omitempty"`
}

func responsesRequestTextToChatResponseFormat(raw json.RawMessage) (*dto.ResponseFormat, error) {
	if !rawJSONPresent(raw) {
		return nil, nil
	}

	var textConfig map[string]json.RawMessage
	if err := kitutil.Unmarshal(raw, &textConfig); err != nil {
		return nil, clientInputError(fmt.Errorf("invalid text config: %w", err))
	}
	format := textConfig["format"]
	if kitutil.GetJsonType(format) != "object" {
		return nil, nil
	}

	var formatFields map[string]json.RawMessage
	if err := kitutil.Unmarshal(format, &formatFields); err != nil {
		return nil, fmt.Errorf("invalid text format: %w", err)
	}

	formatType := strings.TrimSpace(kitutil.JsonRawMessageToString(formatFields["type"]))
	switch formatType {
	case "", "text":
		// Chat generates plain text unless told otherwise, and upstreams that
		// reject an explicit {"type":"text"} (DeepSeek, older vLLM) then fail
		// the request. Leaving response_format out asks for the same default
		// in the one form every Chat upstream accepts.
		return nil, nil
	case "json_schema":
		jsonSchema, err := responsesFormatToChatJSONSchema(formatFields)
		if err != nil {
			return nil, err
		}
		return &dto.ResponseFormat{Type: formatType, JsonSchema: jsonSchema}, nil
	default:
		return &dto.ResponseFormat{Type: formatType}, nil
	}
}

// responsesFormatToChatJSONSchema builds the Chat response_format.json_schema
// object out of the Responses text.format object. format's own "type" member
// must not be copied inside: Responses declares the format kind at its top
// level, while Chat's json_schema object holds only name, schema, strict and
// description, and an upstream that validates it strictly rejects the extra
// member — Mistral's Pydantic model, for one, enforces extra="forbid" and
// answers 422 "Extra inputs are not permitted at
// response_format.json_schema.type", which the retry loop then exhausts into
// a 500.
func responsesFormatToChatJSONSchema(format map[string]json.RawMessage) (json.RawMessage, error) {
	present := func(key string) json.RawMessage {
		value := format[key]
		if kitutil.GetJsonType(value) == "null" {
			return nil
		}
		return value
	}
	out := chatJSONSchema{
		Description: present("description"),
		Name:        present("name"),
		Schema:      present("schema"),
		Strict:      present("strict"),
	}
	encoded, err := kitutil.Marshal(out)
	if err != nil {
		return nil, fmt.Errorf("invalid text format: %w", err)
	}
	return encoded, nil
}

func RequestTextToChatResponseFormat(raw json.RawMessage) (*dto.ResponseFormat, error) {
	return responsesRequestTextToChatResponseFormat(raw)
}
