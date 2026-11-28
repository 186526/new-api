package antigravity

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/relay/channel/antigravity/modelname"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/tidwall/gjson"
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
	wireRequest := *request
	tools, toolSchemas, err := reserveToolSchemas(request.Tools, request.RawToolSchemas)
	if err != nil {
		return nil, err
	}
	wireRequest.Tools = tools
	thinkingLevel, err := mapGeminiRequest(inner, modelName, &wireRequest, metadata.settings)
	if err != nil {
		return nil, err
	}
	rawSchema, err := setResponseSchema(inner, request.GenerationConfig)
	if err != nil {
		return nil, err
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
	encoded, err := (protojson.MarshalOptions{}).Marshal(envelope)
	if err != nil {
		return nil, fmt.Errorf("antigravity: encode generateContent: %w", err)
	}
	// UseEnumNumbers would also turn Schema.type and other unrelated enums into numbers.
	if thinkingLevel > 4 {
		encoded, err = sjson.SetBytes(encoded, "request.generationConfig.thinkingConfig.thinkingLevel", int32(thinkingLevel))
		if err != nil {
			return nil, fmt.Errorf("antigravity: encode numeric thinkingLevel: %w", err)
		}
	}
	if metadata.configuredThoughtSignature {
		encoded, err = restoreConfiguredThoughtSignatures(encoded, request.Contents)
		if err != nil {
			return nil, err
		}
	}
	if len(rawSchema) > 0 {
		toolSchemas = append(toolSchemas, rawWireField{"request.generationConfig.responseJsonSchema", string(rawSchema)})
	}
	return restoreRawWireFields(spaceAfterCommas(encoded), toolSchemas)
}

type rawWireField struct {
	path string
	raw  string
}

func restoreRawWireFields(encoded []byte, fields []rawWireField) ([]byte, error) {
	for _, field := range fields {
		var err error
		encoded, err = sjson.SetRawBytes(encoded, field.path, []byte(field.raw))
		if err != nil {
			return nil, fmt.Errorf("antigravity: preserve %s: %w", field.path, err)
		}
	}
	return encoded, nil
}

// reserveToolSchemas keeps every function declaration schema out of the
// protobuf round trip: the typed Schema loses zero-valued numeric bounds and
// cannot carry an OpenAPI-style lowercase type. A schema the converter already
// selected for parametersJsonSchema carries its own tool and declaration
// indexes, because the converter drops or reorders other tool kinds by itself;
// every other declaration is found by walking the tools JSON, which also covers
// a request that arrived in the Gemini dialect.
func reserveToolSchemas(tools json.RawMessage, rawSchemas []dto.GeminiRawToolSchema) (json.RawMessage, []rawWireField, error) {
	// Gemini accepts a bare Tool object as well as an array. Protobuf requires an array.
	if trimmed := bytes.TrimSpace(tools); len(trimmed) > 0 && trimmed[0] == '{' {
		tools = append(append([]byte{'['}, trimmed...), ']')
	}
	if len(tools) == 0 || !json.Valid(tools) {
		return tools, nil, nil
	}
	reserved := make(map[string]struct{}, len(rawSchemas))
	var fields []rawWireField
	var reserveErr error
	reserve := func(inputPath, wirePath, raw, placeholder string) {
		next, err := sjson.SetRawBytes(tools, inputPath, []byte(placeholder))
		if err != nil {
			reserveErr = fmt.Errorf("antigravity: reserve tool schema: %w", err)
			return
		}
		tools = next
		fields = append(fields, rawWireField{wirePath, raw})
	}
	for _, schema := range rawSchemas {
		inputPath := fmt.Sprintf("%d.functionDeclarations.%d.parametersJsonSchema", schema.ToolIndex, schema.DeclarationIndex)
		wirePath := fmt.Sprintf("request.tools.%d.functionDeclarations.%d.parametersJsonSchema", schema.ToolIndex, schema.DeclarationIndex)
		reserved[wirePath] = struct{}{}
		reserve(inputPath, wirePath, string(schema.Parameters), "true")
		if reserveErr != nil {
			return nil, nil, reserveErr
		}
	}
	for toolIndex, tool := range gjson.ParseBytes(tools).Array() {
		for _, declarationsKey := range []string{"functionDeclarations", "function_declarations"} {
			for declarationIndex, declaration := range tool.Get(declarationsKey).Array() {
				// gjson.Get matches a member name inexactly, so looking up
				// "parameters" would also select "parametersJsonSchema".
				// Enumerate the declaration's members and compare them exactly.
				declaration.ForEach(func(member, value gjson.Result) bool {
					spec, ok := reservedSchemaMembers[member.String()]
					if !ok || value.Type == gjson.Null {
						// A schema-less function carries parameters: null, which
						// protojson treats as an unset field. Reserving it would
						// write the null back as a member the client never sent.
						return true
					}
					inputPath := fmt.Sprintf("%d.%s.%d.%s", toolIndex, declarationsKey, declarationIndex, member.String())
					wirePath := fmt.Sprintf("request.tools.%d.functionDeclarations.%d.%s", toolIndex, declarationIndex, spec.wireMember)
					if _, done := reserved[wirePath]; done {
						return true
					}
					reserve(inputPath, wirePath, value.Raw, spec.placeholder)
					return reserveErr == nil
				})
				if reserveErr != nil {
					return nil, nil, reserveErr
				}
			}
		}
	}
	return tools, fields, nil
}

// reservedSchemaMembers names the declaration members that carry a client
// schema. parameters is a Schema message, so a JSON literal placeholder would
// fail to parse; parametersJsonSchema is a Value and accepts any JSON value.
var reservedSchemaMembers = map[string]struct {
	wireMember  string
	placeholder string
}{
	"parameters":             {"parameters", "{}"},
	"parametersJsonSchema":   {"parametersJsonSchema", "true"},
	"parameters_json_schema": {"parametersJsonSchema", "true"},
}

func mapGeminiRequest(inner protoreflect.Message, modelName string, wireRequest *dto.GeminiChatRequest, settings dto.ChannelSettings) (protoreflect.EnumNumber, error) {
	if !settings.AntigravityForwardSafetySettings {
		wireRequest.SafetySettings = nil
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
	input, err := json.Marshal(wireRequest)
	if err != nil {
		return 0, fmt.Errorf("antigravity: map Gemini request: %w", err)
	}
	// Public Gemini and Antigravity share JSON field names, but a few public
	// fields have no counterpart. The protobuf parser applies the wire types
	// (float32 rounding, int32 range validation, int64 strings and enums).
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(input, inner.Interface()); err != nil {
		return 0, fmt.Errorf("antigravity: map Gemini request to wire types: %w", err)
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
		return 0, nil
	}
	thinking := generation.Mutable(thinkingField).Message()
	if err := setThinkingExtensions(thinking, config.ThinkingConfig); err != nil {
		return 0, err
	}
	return thinking.Get(field(thinking, "thinking_level")).Enum(), nil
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
