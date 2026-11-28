package antigravity

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/relay/channel/antigravity/modelname"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/tidwall/sjson"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/dynamicpb"
	"google.golang.org/protobuf/types/known/structpb"
)

type requestMetadata struct {
	requestOptions
	identity requestIdentity
}

func encodeRequest(modelName, projectID string, request *dto.GeminiChatRequest, metadata requestMetadata) ([]byte, error) {
	if requestDescriptorErr != nil {
		return nil, requestDescriptorErr
	}
	if request == nil || len(request.Requests) != 0 {
		return nil, errors.New("antigravity: expected a single generateContent request")
	}
	envelope := dynamicpb.NewMessage(envelopeDescriptor)
	inner := envelope.Mutable(field(envelope, "request")).Message()
	useEnumNumbers, err := mapGeminiRequest(inner, modelName, request, metadata.settings)
	if err != nil {
		return nil, err
	}
	rawSchema := request.GenerationConfig.ResponseJsonSchema
	if len(rawSchema) == 0 && request.GenerationConfig.ResponseSchema != nil {
		rawSchema, err = setResponseSchema(inner, request.GenerationConfig.ResponseSchema)
		if err != nil {
			return nil, err
		}
	}
	if len(rawSchema) > 0 {
		if !json.Valid(rawSchema) {
			return nil, errors.New("antigravity: invalid responseJsonSchema")
		}
		generation := inner.Mutable(field(inner, "generation_config")).Message()
		// Reserve the descriptor's field position without round-tripping raw JSON through structpb.Value.
		generation.Set(field(generation, "response_json_schema"), protoreflect.ValueOfMessage(structpb.NewBoolValue(true).ProtoReflect()))
	}
	setString(envelope, "project", projectID)
	setString(envelope, "request_id", metadata.identity.requestID())
	setString(envelope, "model", modelName)
	setString(envelope, "user_agent", envelopeUserAgent)
	setString(envelope, "request_type", requestTypeAgent)
	if metadata.settings.AntigravityEnableCreditTypes {
		credits := field(envelope, "enabled_credit_types")
		value := credits.Enum().Values().ByName("GOOGLE_ONE_AI").Number()
		envelope.Mutable(credits).List().Append(protoreflect.ValueOfEnum(value))
	}
	labels := inner.Mutable(field(inner, "labels")).Map()
	for key, value := range metadata.identity.labels(modelName) {
		labels.Set(protoreflect.ValueOfString(key).MapKey(), protoreflect.ValueOfString(value))
	}
	setString(inner, "session_id", sessionID(request))
	encoded, err := (protojson.MarshalOptions{UseEnumNumbers: useEnumNumbers}).Marshal(envelope)
	if err != nil {
		return nil, fmt.Errorf("antigravity: encode generateContent: %w", err)
	}
	if metadata.configuredThoughtSignature {
		encoded, err = restoreConfiguredThoughtSignatures(encoded, request.Contents)
		if err != nil {
			return nil, err
		}
	}
	encoded = spaceAfterCommas(encoded)
	if len(rawSchema) == 0 {
		return encoded, nil
	}
	encoded, err = sjson.SetRawBytes(encoded, "request.generationConfig.responseJsonSchema", rawSchema)
	if err != nil {
		return nil, fmt.Errorf("antigravity: preserve responseJsonSchema: %w", err)
	}
	return encoded, nil
}

func mapGeminiRequest(inner protoreflect.Message, modelName string, request *dto.GeminiChatRequest, settings dto.ChannelSettings) (bool, error) {
	wireRequest := *request
	if !settings.AntigravityForwardSafetySettings {
		wireRequest.SafetySettings = nil
	}
	// Gemini accepts a bare Tool object as well as an array. The protobuf
	// representation is always a repeated field.
	if tools := bytes.TrimSpace(wireRequest.Tools); len(tools) > 0 && tools[0] == '{' {
		wireRequest.Tools = append(append([]byte{'['}, tools...), ']')
	}
	config := &wireRequest.GenerationConfig
	config.ResponseSchema = nil
	config.ResponseJsonSchema = nil
	if config.ThinkingConfig != nil {
		thinking := *config.ThinkingConfig
		thinking.ThinkingLevel = strings.ToUpper(strings.TrimSpace(thinking.ThinkingLevel))
		config.ThinkingConfig = &thinking
	}
	if base, level := modelname.SplitLevel(modelName); level != "" && strings.HasPrefix(base, "gemini-") {
		if config.ThinkingConfig == nil {
			config.ThinkingConfig = &dto.GeminiThinkingConfig{}
		}
		thinking := config.ThinkingConfig
		thinking.ThinkingLevel = strings.ToUpper(level)
		thinking.ThinkingBudget = nil
		if thinking.IncludeThoughts == nil {
			include := true
			thinking.IncludeThoughts = &include
		}
	}
	input, err := json.Marshal(&wireRequest)
	if err != nil {
		return false, fmt.Errorf("antigravity: map Gemini request: %w", err)
	}
	// Public Gemini and Antigravity share JSON field names, but a few public
	// fields have no counterpart. The protobuf parser applies the wire types
	// (float32 rounding, int32 range validation, int64 strings and enums).
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(input, inner.Interface()); err != nil {
		return false, fmt.Errorf("antigravity: map Gemini request to wire types: %w", err)
	}
	generationField := field(inner, "generation_config")
	generation := inner.Get(generationField).Message()
	thinkingField := field(generation, "thinking_config")
	if !generation.Has(thinkingField) {
		empty := true
		generation.Range(func(protoreflect.FieldDescriptor, protoreflect.Value) bool { empty = false; return false })
		if empty {
			inner.Clear(generationField)
		}
		return false, nil
	}
	thinking := generation.Mutable(thinkingField).Message()
	if err := setThinkingExtensions(thinking, config.ThinkingConfig); err != nil {
		return false, err
	}
	return thinking.Get(field(thinking, "thinking_level")).Enum() > 4, nil
}

func setThinkingExtensions(thinking protoreflect.Message, config *dto.GeminiThinkingConfig) error {
	if config.IncludeRawThoughts != nil {
		thinking.Set(field(thinking, "include_raw_thoughts"), protoreflect.ValueOfBool(*config.IncludeRawThoughts))
	}
	if config.EnableThinking != nil {
		thinking.Set(field(thinking, "enable_thinking"), protoreflect.ValueOfBool(*config.EnableThinking))
	}
	if name := strings.ToUpper(strings.TrimSpace(config.PrefixMismatchBehavior)); name != "" {
		descriptor := field(thinking, "prefix_mismatch_behavior")
		value := descriptor.Enum().Values().ByName(protoreflect.Name(name))
		if value == nil {
			return fmt.Errorf("antigravity: invalid prefixMismatchBehavior %q", config.PrefixMismatchBehavior)
		}
		thinking.Set(descriptor, protoreflect.ValueOfEnum(value.Number()))
	}
	return nil
}

func field(message protoreflect.Message, name protoreflect.Name) protoreflect.FieldDescriptor {
	return message.Descriptor().Fields().ByName(name)
}

func setString(message protoreflect.Message, name protoreflect.Name, value string) {
	message.Set(field(message, name), protoreflect.ValueOfString(value))
}

// protojson deliberately varies the amount of whitespace between JSON tokens.
// agy 1.5.19 uses one space after each separator comma and none after colons.
// Normalize separator whitespace only; never touch string contents or escapes.
func spaceAfterCommas(input []byte) []byte {
	output := make([]byte, 0, len(input))
	inString, escaped := false, false
	for index := 0; index < len(input); index++ {
		char := input[index]
		output = append(output, char)
		if inString {
			if escaped {
				escaped = false
			} else if char == '\\' {
				escaped = true
			} else if char == '"' {
				inString = false
			}
			continue
		}
		if char == '"' {
			inString = true
		}
		if char == ',' {
			output = append(output, ' ')
			for index+1 < len(input) && input[index+1] == ' ' {
				index++
			}
		}
	}
	return output
}
