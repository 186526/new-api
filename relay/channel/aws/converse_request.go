package aws

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	bedrockruntime "github.com/aws/aws-sdk-go-v2/service/bedrockruntime"
	bedrockdocument "github.com/aws/aws-sdk-go-v2/service/bedrockruntime/document"
	bedrockruntimeTypes "github.com/aws/aws-sdk-go-v2/service/bedrockruntime/types"
)

const converseMaxCachePoints = 4

// ConvertClaudeRequestToConverse converts an Anthropic Messages request into
// the Converse request body. The model identifier remains in the SDK input.
func ConvertClaudeRequestToConverse(request *dto.ClaudeRequest) (*ConverseRequest, []types.ConversionDiagnostic, error) {
	if request == nil {
		return nil, nil, fmt.Errorf("request is nil")
	}
	state := converseConversionState{request: request}
	converted := &ConverseRequest{
		Messages: make([]ConverseMessage, 0, len(request.Messages)),
	}
	converted.System = state.system()
	for messageIndex, message := range request.Messages {
		converseMessage, err := state.message(message, messageIndex)
		if err != nil {
			return nil, nil, err
		}
		converted.Messages = append(converted.Messages, converseMessage)
	}
	converted.InferenceConfig = state.inferenceConfig()
	toolConfig, err := state.toolConfig()
	if err != nil {
		return nil, nil, err
	}
	converted.ToolConfig = toolConfig
	fields, err := state.additionalModelRequestFields()
	if err != nil {
		return nil, nil, err
	}
	converted.AdditionalModelRequestFields = fields
	return converted, state.diagnostics, nil
}

// BuildConverseInput converts the platform-neutral request into the SDK input
// for a non-streaming Converse call.
func BuildConverseInput(converted *ConverseRequest, modelID string) (*bedrockruntime.ConverseInput, error) {
	shared, err := buildConverseRequestFields(converted, modelID)
	if err != nil {
		return nil, err
	}
	return &bedrockruntime.ConverseInput{
		ModelId:                      shared.ModelId,
		AdditionalModelRequestFields: shared.AdditionalModelRequestFields,
		InferenceConfig:              shared.InferenceConfig,
		Messages:                     shared.Messages,
		System:                       shared.System,
		ToolConfig:                   shared.ToolConfig,
	}, nil
}

func BuildConverseStreamInput(converted *ConverseRequest, modelID string) (*bedrockruntime.ConverseStreamInput, error) {
	shared, err := buildConverseRequestFields(converted, modelID)
	if err != nil {
		return nil, err
	}
	return &bedrockruntime.ConverseStreamInput{
		ModelId:                      shared.ModelId,
		AdditionalModelRequestFields: shared.AdditionalModelRequestFields,
		InferenceConfig:              shared.InferenceConfig,
		Messages:                     shared.Messages,
		System:                       shared.System,
		ToolConfig:                   shared.ToolConfig,
	}, nil
}

type converseSDKRequestFields struct {
	ModelId                      *string
	AdditionalModelRequestFields bedrockdocument.Interface
	InferenceConfig              *bedrockruntimeTypes.InferenceConfiguration
	Messages                     []bedrockruntimeTypes.Message
	System                       []bedrockruntimeTypes.SystemContentBlock
	ToolConfig                   *bedrockruntimeTypes.ToolConfiguration
}

func buildConverseRequestFields(converted *ConverseRequest, modelID string) (*converseSDKRequestFields, error) {
	if converted == nil {
		return nil, fmt.Errorf("Converse request is nil")
	}
	sdk := &converseSDKRequestFields{ModelId: stringPointer(modelID)}
	for _, message := range converted.Messages {
		content := make([]bedrockruntimeTypes.ContentBlock, 0, len(message.Content))
		for _, item := range message.Content {
			block, err := converseJSONContentToSDK(item)
			if err != nil {
				return nil, err
			}
			if block != nil {
				content = append(content, block)
			}
		}
		sdk.Messages = append(sdk.Messages, bedrockruntimeTypes.Message{
			Role: bedrockruntimeTypes.ConversationRole(message.Role), Content: content,
		})
	}
	for _, system := range converted.System {
		switch {
		case system.Text != nil:
			sdk.System = append(sdk.System, &bedrockruntimeTypes.SystemContentBlockMemberText{Value: *system.Text})
		case system.CachePoint != nil:
			sdk.System = append(sdk.System, &bedrockruntimeTypes.SystemContentBlockMemberCachePoint{Value: converseCachePointToSDK(system.CachePoint)})
		}
	}
	if converted.InferenceConfig != nil {
		config := &bedrockruntimeTypes.InferenceConfiguration{StopSequences: converted.InferenceConfig.StopSequences}
		if converted.InferenceConfig.MaxTokens != nil {
			value := int32(*converted.InferenceConfig.MaxTokens)
			config.MaxTokens = &value
		}
		if converted.InferenceConfig.Temperature != nil {
			value := float32(*converted.InferenceConfig.Temperature)
			config.Temperature = &value
		}
		if converted.InferenceConfig.TopP != nil {
			value := float32(*converted.InferenceConfig.TopP)
			config.TopP = &value
		}
		sdk.InferenceConfig = config
	}
	if converted.ToolConfig != nil {
		tools := make([]bedrockruntimeTypes.Tool, 0, len(converted.ToolConfig.Tools))
		for _, tool := range converted.ToolConfig.Tools {
			if tool.CachePoint != nil {
				tools = append(tools, &bedrockruntimeTypes.ToolMemberCachePoint{Value: converseCachePointToSDK(tool.CachePoint)})
				continue
			}
			if tool.ToolSpec == nil {
				continue
			}
			var schema any
			if err := json.Unmarshal(tool.ToolSpec.InputSchema.JSON, &schema); err != nil {
				return nil, fmt.Errorf("decode tool schema for %s: %w", tool.ToolSpec.Name, err)
			}
			tools = append(tools, &bedrockruntimeTypes.ToolMemberToolSpec{Value: bedrockruntimeTypes.ToolSpecification{
				Name: stringPointer(tool.ToolSpec.Name), Description: optionalStringPointer(tool.ToolSpec.Description),
				InputSchema: &bedrockruntimeTypes.ToolInputSchemaMemberJson{Value: bedrockdocument.NewLazyDocument(schema)},
				Strict:      tool.ToolSpec.Strict,
			}})
		}
		sdk.ToolConfig = &bedrockruntimeTypes.ToolConfiguration{Tools: tools, ToolChoice: converseToolChoiceToSDK(converted.ToolConfig.ToolChoice)}
	}
	if len(converted.AdditionalModelRequestFields) > 0 {
		sdk.AdditionalModelRequestFields = bedrockdocument.NewLazyDocument(converted.AdditionalModelRequestFields)
	}
	return sdk, nil
}

func converseJSONContentToSDK(item ConverseContent) (bedrockruntimeTypes.ContentBlock, error) {
	switch {
	case item.CachePoint != nil:
		return &bedrockruntimeTypes.ContentBlockMemberCachePoint{Value: converseCachePointToSDK(item.CachePoint)}, nil
	case item.Text != nil:
		return &bedrockruntimeTypes.ContentBlockMemberText{Value: *item.Text}, nil
	case item.Image != nil:
		bytes, err := decodeConverseBase64(item.Image.Source.Bytes)
		if err != nil {
			return nil, fmt.Errorf("decode image data: %w", err)
		}
		return &bedrockruntimeTypes.ContentBlockMemberImage{Value: bedrockruntimeTypes.ImageBlock{
			Format: bedrockruntimeTypes.ImageFormat(item.Image.Format),
			Source: &bedrockruntimeTypes.ImageSourceMemberBytes{Value: bytes},
		}}, nil
	case item.ToolUse != nil:
		value, err := converseJSONDocument(item.ToolUse.Input)
		if err != nil {
			return nil, err
		}
		var documentValue any
		if err := json.Unmarshal(value, &documentValue); err != nil {
			return nil, err
		}
		return &bedrockruntimeTypes.ContentBlockMemberToolUse{Value: bedrockruntimeTypes.ToolUseBlock{
			Input: bedrockdocument.NewLazyDocument(documentValue), Name: stringPointer(item.ToolUse.Name), ToolUseId: stringPointer(item.ToolUse.ToolUseID),
		}}, nil
	case item.ToolResult != nil:
		content := make([]bedrockruntimeTypes.ToolResultContentBlock, 0, len(item.ToolResult.Content))
		for _, result := range item.ToolResult.Content {
			switch {
			case result.Text != nil:
				content = append(content, &bedrockruntimeTypes.ToolResultContentBlockMemberText{Value: *result.Text})
			case result.Image != nil:
				bytes, err := decodeConverseBase64(result.Image.Source.Bytes)
				if err != nil {
					return nil, fmt.Errorf("decode tool result image: %w", err)
				}
				content = append(content, &bedrockruntimeTypes.ToolResultContentBlockMemberImage{Value: bedrockruntimeTypes.ImageBlock{
					Format: bedrockruntimeTypes.ImageFormat(result.Image.Format), Source: &bedrockruntimeTypes.ImageSourceMemberBytes{Value: bytes},
				}})
			}
		}
		return &bedrockruntimeTypes.ContentBlockMemberToolResult{Value: bedrockruntimeTypes.ToolResultBlock{
			ToolUseId: stringPointer(item.ToolResult.ToolUseID), Content: content, Status: bedrockruntimeTypes.ToolResultStatus(item.ToolResult.Status),
		}}, nil
	default:
		return nil, fmt.Errorf("empty Converse content block")
	}
}

func converseCachePointToSDK(point *ConverseCachePoint) bedrockruntimeTypes.CachePointBlock {
	return bedrockruntimeTypes.CachePointBlock{Type: bedrockruntimeTypes.CachePointType(point.Type), Ttl: bedrockruntimeTypes.CacheTTL(point.TTL)}
}

func converseToolChoiceToSDK(choice *ConverseToolChoice) bedrockruntimeTypes.ToolChoice {
	if choice == nil {
		return nil
	}
	switch {
	case choice.Auto != nil:
		return &bedrockruntimeTypes.ToolChoiceMemberAuto{Value: bedrockruntimeTypes.AutoToolChoice{}}
	case choice.Any != nil:
		return &bedrockruntimeTypes.ToolChoiceMemberAny{Value: bedrockruntimeTypes.AnyToolChoice{}}
	case choice.Tool != nil:
		return &bedrockruntimeTypes.ToolChoiceMemberTool{Value: bedrockruntimeTypes.SpecificToolChoice{Name: stringPointer(choice.Tool.Name)}}
	default:
		return nil
	}
}

type converseConversionState struct {
	request     *dto.ClaudeRequest
	cachePoints int
	diagnostics []types.ConversionDiagnostic
}

func (state *converseConversionState) system() []ConverseSystemContent {
	if state.request.System == nil {
		return nil
	}
	if state.request.IsStringSystem() {
		if hasClaudeCacheControl(state.request.CacheControl) {
			state.diagnostics = append(state.diagnostics, converseCachePointDiagnostic("cache_control", "string system content cannot carry a cache point"))
		}
		return []ConverseSystemContent{
			{Text: stringPointer(state.request.GetStringSystem())},
		}
	}
	blocks := state.request.ParseSystem()
	converted := make([]ConverseSystemContent, 0, len(blocks)*2)
	for blockIndex, block := range blocks {
		if block.Type == dto.ContentTypeText {
			converted = append(converted, ConverseSystemContent{Text: stringPointer(block.GetText())})
		}
		if payload := state.cachePointPayload(block, fmt.Sprintf("system[%d]", blockIndex)); payload != nil {
			converted = append(converted, ConverseSystemContent{CachePoint: payload})
		}
	}
	return converted
}

func (state *converseConversionState) message(message dto.ClaudeMessage, messageIndex int) (ConverseMessage, error) {
	converted := ConverseMessage{Role: message.Role}
	if message.IsStringContent() {
		converted.Content = []ConverseContent{
			{Text: stringPointer(message.GetStringContent())},
		}
		return converted, nil
	}
	blocks, err := message.ParseContent()
	if err != nil {
		return ConverseMessage{}, fmt.Errorf("parse %s message content: %w", message.Role, err)
	}
	converted.Content = make([]ConverseContent, 0, len(blocks)*2)
	for blockIndex, block := range blocks {
		if err := state.appendContent(&converted.Content, block); err != nil {
			return ConverseMessage{}, fmt.Errorf("convert %s content: %w", message.Role, err)
		}
		state.appendCachePoint(&converted.Content, block, fmt.Sprintf("messages[%d].content[%d]", messageIndex, blockIndex))
	}
	return converted, nil
}

func (state *converseConversionState) appendContent(content *[]ConverseContent, block dto.ClaudeMediaMessage) error {
	var converted ConverseContent
	switch block.Type {
	case dto.ContentTypeText:
		converted = ConverseContent{Text: stringPointer(block.GetText())}
	case "image":
		image, err := converseImage(block)
		if err != nil {
			return err
		}
		converted = ConverseContent{Image: image}
	case "tool_use":
		input, err := converseJSONDocument(block.Input)
		if err != nil {
			return fmt.Errorf("convert tool input: %w", err)
		}
		converted = ConverseContent{ToolUse: &ConverseToolUse{
			Input: input, Name: block.Name, ToolUseID: block.Id,
		}}
	case "tool_result":
		result, err := converseToolResult(block)
		if err != nil {
			return err
		}
		converted = ConverseContent{ToolResult: result}
	case "thinking", "redacted_thinking":
		state.diagnostics = append(state.diagnostics, types.ConversionDiagnostic{
			Code: "converse_continuation_state_dropped", Path: "messages[].content[]",
			Message:  "Bedrock Converse has no request block for Claude thinking state",
			Severity: types.ConversionDiagnosticWarning, From: types.RelayFormatClaude, To: types.RelayFormatClaude,
		})
		return nil
	default:
		return fmt.Errorf("unsupported Claude content block type %q", block.Type)
	}
	*content = append(*content, converted)
	return nil
}

func (state *converseConversionState) appendCachePoint(content *[]ConverseContent, block dto.ClaudeMediaMessage, path string) {
	payload := state.cachePointPayload(block, path)
	if payload == nil {
		return
	}
	*content = append(*content, ConverseContent{CachePoint: payload})
}

func (state *converseConversionState) cachePointPayload(block dto.ClaudeMediaMessage, path string) *ConverseCachePoint {
	payload := claudeCacheControlPayload(block.CacheControl)
	if payload == nil {
		return nil
	}
	return state.allocateCachePoint(payload, path)
}

func (state *converseConversionState) allocateCachePoint(payload *claudeCacheControl, path string) *ConverseCachePoint {
	if payload == nil {
		return nil
	}
	if state.cachePoints >= converseMaxCachePoints {
		state.diagnostics = append(state.diagnostics, converseCachePointDiagnostic(path, "dropped cache point after four positions"))
		return nil
	}
	state.cachePoints++
	return &ConverseCachePoint{Type: "default", TTL: payload.TTL}
}

type claudeCacheControl struct {
	Type string `json:"type"`
	TTL  string `json:"ttl"`
}

func claudeCacheControlPayload(value json.RawMessage) *claudeCacheControl {
	if !hasClaudeCacheControl(value) {
		return nil
	}
	var payload claudeCacheControl
	if err := json.Unmarshal(value, &payload); err != nil {
		return nil
	}
	if payload.Type == "" {
		return nil
	}
	return &payload
}

// ApplyConverseCachePoints places cache points after already converted blocks.
// It preserves the supplied order and drops every marker beyond the fourth.
func ApplyConverseCachePoints(request *ConverseRequest, points []ConverseCachePointPosition) []types.ConversionDiagnostic {
	if request == nil {
		return nil
	}
	diagnostics := make([]types.ConversionDiagnostic, 0)
	used := 0
	for _, point := range points {
		if point.ToolIndex >= 0 {
			if request.ToolConfig == nil || point.ToolIndex >= len(request.ToolConfig.Tools) {
				continue
			}
			if used >= converseMaxCachePoints {
				diagnostics = append(diagnostics, converseCachePointDiagnostic(fmt.Sprintf("tools[%d]", point.ToolIndex), "dropped cache point after four positions"))
				continue
			}
			request.ToolConfig.Tools = insertConverseToolCachePoint(request.ToolConfig.Tools, point.ToolIndex)
			used++
			continue
		}
		if point.MessageIndex < 0 || point.MessageIndex >= len(request.Messages) || point.ContentIndex < 0 || point.ContentIndex >= len(request.Messages[point.MessageIndex].Content) {
			continue
		}
		if used >= converseMaxCachePoints {
			diagnostics = append(diagnostics, converseCachePointDiagnostic(fmt.Sprintf("messages[%d].content[%d]", point.MessageIndex, point.ContentIndex), "dropped cache point after four positions"))
			continue
		}
		message := &request.Messages[point.MessageIndex]
		message.Content = insertConverseContentCachePoint(message.Content, point.ContentIndex)
		used++
	}
	return diagnostics
}

func insertConverseContentCachePoint(content []ConverseContent, index int) []ConverseContent {
	cachePoint := ConverseContent{CachePoint: &ConverseCachePoint{Type: "default"}}
	position := index + 1
	content = append(content, *new(ConverseContent))
	copy(content[position+1:], content[position:])
	content[position] = cachePoint
	return content
}

func insertConverseToolCachePoint(tools []ConverseTool, index int) []ConverseTool {
	cachePoint := ConverseTool{CachePoint: &ConverseCachePoint{Type: "default"}}
	position := index + 1
	tools = append(tools, *new(ConverseTool))
	copy(tools[position+1:], tools[position:])
	tools[position] = cachePoint
	return tools
}

func converseImage(block dto.ClaudeMediaMessage) (*ConverseImage, error) {
	if block.Source == nil {
		return nil, fmt.Errorf("image block has no source")
	}
	if block.Source.Type != "base64" {
		return nil, fmt.Errorf("unsupported image source type %q", block.Source.Type)
	}
	data, ok := block.Source.Data.(string)
	if !ok || data == "" {
		return nil, fmt.Errorf("image source has no base64 data")
	}
	format := strings.TrimPrefix(block.Source.MediaType, "image/")
	if format == "" || format == block.Source.MediaType {
		return nil, fmt.Errorf("unsupported image media type %q", block.Source.MediaType)
	}
	return &ConverseImage{Format: format, Source: ConverseImageSource{Bytes: data}}, nil
}

func converseToolResult(block dto.ClaudeMediaMessage) (*ConverseToolResult, error) {
	result := &ConverseToolResult{
		ToolUseID: block.ToolUseId,
		Content:   make([]ConverseToolResultContent, 0),
	}
	if block.IsError != nil && *block.IsError {
		result.Status = "error"
	}
	if block.IsStringContent() {
		result.Content = append(result.Content, ConverseToolResultContent{Text: stringPointer(block.GetStringContent())})
		return result, nil
	}
	items := block.ParseMediaContent()
	for _, item := range items {
		switch item.Type {
		case dto.ContentTypeText:
			result.Content = append(result.Content, ConverseToolResultContent{Text: stringPointer(item.GetText())})
		case "image":
			image, err := converseImage(item)
			if err != nil {
				return nil, err
			}
			result.Content = append(result.Content, ConverseToolResultContent{Image: image})
		default:
			return nil, fmt.Errorf("unsupported tool result content block type %q", item.Type)
		}
	}
	return result, nil
}

func (state *converseConversionState) inferenceConfig() *ConverseInferenceConfig {
	request := state.request
	if request.MaxTokens == nil && request.Temperature == nil && request.TopP == nil && len(request.StopSequences) == 0 {
		return nil
	}
	config := &ConverseInferenceConfig{
		StopSequences: append([]string(nil), request.StopSequences...),
	}
	if request.MaxTokens != nil {
		maxTokens := int(*request.MaxTokens)
		config.MaxTokens = &maxTokens
	}
	if request.Temperature != nil {
		temperature := *request.Temperature
		config.Temperature = &temperature
	}
	if request.TopP != nil {
		topP := *request.TopP
		config.TopP = &topP
	}
	return config
}

func (state *converseConversionState) toolConfig() (*ConverseToolConfig, error) {
	sourceTools := state.request.GetTools()
	normalTools, _ := dto.ProcessTools(sourceTools)
	if len(normalTools) == 0 {
		return nil, nil
	}
	converted := make([]ConverseTool, 0, len(normalTools)*2)
	for toolIndex, tool := range normalTools {
		if tool == nil {
			continue
		}
		schema := json.RawMessage(`{"type":"object","properties":{}}`)
		if len(tool.InputSchema) > 0 {
			var value json.RawMessage
			if err := json.Unmarshal(tool.InputSchema, &value); err != nil {
				return nil, fmt.Errorf("decode tool %s schema: %w", tool.Name, err)
			}
			schema = value
		}
		converted = append(converted, ConverseTool{ToolSpec: &ConverseToolSpec{
			Name: tool.Name, Description: tool.Description, Strict: tool.Strict,
		}})
		converted[len(converted)-1].ToolSpec.InputSchema.JSON = schema
		if converseSourceToolHasCacheControl(sourceTools, tool.Name) {
			state.appendToolCachePoint(&converted, toolIndex)
		}
	}
	choice, err := converseToolChoice(state.request.ToolChoice)
	if err != nil {
		return nil, err
	}
	return &ConverseToolConfig{Tools: converted, ToolChoice: choice}, nil
}

func (state *converseConversionState) appendToolCachePoint(tools *[]ConverseTool, toolIndex int) {
	payload := state.allocateCachePoint(&claudeCacheControl{Type: "ephemeral"}, fmt.Sprintf("tools[%d]", toolIndex))
	if payload == nil {
		return
	}
	*tools = append(*tools, ConverseTool{CachePoint: payload})
}

func converseSourceToolHasCacheControl(sourceTools []any, name string) bool {
	for _, sourceTool := range sourceTools {
		raw, err := json.Marshal(sourceTool)
		if err != nil {
			continue
		}
		var members map[string]json.RawMessage
		if err := json.Unmarshal(raw, &members); err != nil {
			continue
		}
		var sourceName string
		if err := json.Unmarshal(members["name"], &sourceName); err != nil || sourceName != name {
			continue
		}
		return hasClaudeCacheControl(members["cache_control"])
	}
	return false
}

func converseToolChoice(value any) (*ConverseToolChoice, error) {
	if value == nil {
		return nil, nil
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, fmt.Errorf("marshal tool choice: %w", err)
	}
	var choice dto.ClaudeToolChoice
	if err := json.Unmarshal(raw, &choice); err != nil {
		return nil, fmt.Errorf("parse tool choice: %w", err)
	}
	switch choice.Type {
	case "auto":
		return &ConverseToolChoice{Auto: &struct{}{}}, nil
	case "any":
		return &ConverseToolChoice{Any: &struct{}{}}, nil
	case "tool":
		return &ConverseToolChoice{Tool: &ConverseNamedToolChoice{Name: choice.Name}}, nil
	case "none":
		return nil, nil
	default:
		return nil, fmt.Errorf("unsupported Claude tool choice type %q", choice.Type)
	}
}

func (state *converseConversionState) additionalModelRequestFields() (map[string]any, error) {
	fields := make(map[string]any)
	if state.request.Thinking != nil {
		var thinking map[string]any
		raw, err := json.Marshal(state.request.Thinking)
		if err != nil {
			return nil, fmt.Errorf("marshal thinking: %w", err)
		}
		if err := json.Unmarshal(raw, &thinking); err != nil {
			return nil, fmt.Errorf("decode thinking: %w", err)
		}
		fields["thinking"] = thinking
	}
	if effort := state.request.GetEfforts(); effort != "" {
		fields["output_config"] = map[string]any{"effort": effort}
	}
	if len(fields) == 0 {
		return nil, nil
	}
	return fields, nil
}

func converseJSONDocument(value any) (json.RawMessage, error) {
	if value == nil {
		return json.RawMessage(`{}`), nil
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	if len(encoded) == 0 || string(encoded) == "null" {
		return json.RawMessage(`{}`), nil
	}
	return encoded, nil
}

func decodeConverseBase64(value string) ([]byte, error) {
	return base64.StdEncoding.DecodeString(value)
}

func converseCachePointDiagnostic(path, message string) types.ConversionDiagnostic {
	return types.ConversionDiagnostic{
		Code:     "cache_point_limit",
		Path:     path,
		Message:  message,
		Severity: types.ConversionDiagnosticWarning,
		From:     types.RelayFormatClaude,
		To:       types.RelayFormatClaude,
	}
}

func hasClaudeCacheControl(value json.RawMessage) bool {
	trimmed := strings.TrimSpace(string(value))
	return trimmed != "" && trimmed != "null"
}

func stringPointer(value string) *string {
	return &value
}

func optionalStringPointer(value string) *string {
	if value == "" {
		return nil
	}
	return stringPointer(value)
}
