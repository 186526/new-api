package aws

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	bedrockruntimeTypes "github.com/aws/aws-sdk-go-v2/service/bedrockruntime/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const converseTestImage = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg=="

type converseStreamFrame struct {
	Event   string
	Payload map[string]any
}

func decodeConverseRequestFixture(t *testing.T, fixture string) *dto.ClaudeRequest {
	t.Helper()
	var request dto.ClaudeRequest
	require.NoError(t, json.Unmarshal([]byte(fixture), &request))
	return &request
}

func TestConvertClaudeRequestToConverseContentAndTools(t *testing.T) {
	fixture := `{"model":"anthropic.claude-test","system":[{"type":"text","text":"Use tools."}],"max_tokens":512,"temperature":0.2,"top_p":0.8,"stop_sequences":["END"],"thinking":{"type":"enabled","budget_tokens":128},"output_config":{"effort":"high"},"tools":[{"name":"lookup","description":"Find a value","input_schema":{"type":"object","properties":{"key":{"type":"string"}}}}],"tool_choice":{"type":"tool","name":"lookup"},"messages":[{"role":"user","content":[{"type":"text","text":"Inspect this."},{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` + converseTestImage + `"}}]},{"role":"assistant","content":[{"type":"tool_use","id":"call_1","name":"lookup","input":{"key":"x"}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"call_1","content":[{"type":"text","text":"42"},{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` + converseTestImage + `"}}]}]}]}`
	converted, diagnostics, err := ConvertClaudeRequestToConverse(decodeConverseRequestFixture(t, fixture))
	require.NoError(t, err)
	assert.Empty(t, diagnostics)
	require.NotNil(t, converted.InferenceConfig)
	require.NotNil(t, converted.InferenceConfig.MaxTokens)
	assert.Equal(t, 512, *converted.InferenceConfig.MaxTokens)
	assert.Equal(t, 0.2, *converted.InferenceConfig.Temperature)
	assert.Equal(t, 0.8, *converted.InferenceConfig.TopP)
	assert.Equal(t, []string{"END"}, converted.InferenceConfig.StopSequences)
	require.Len(t, converted.System, 1)
	assert.Equal(t, "Use tools.", *converted.System[0].Text)
	require.Len(t, converted.Messages, 3)
	require.Len(t, converted.Messages[0].Content, 2)
	assert.Equal(t, "Inspect this.", *converted.Messages[0].Content[0].Text)
	require.NotNil(t, converted.Messages[0].Content[1].Image)
	assert.Equal(t, "png", converted.Messages[0].Content[1].Image.Format)
	assert.Equal(t, converseTestImage, converted.Messages[0].Content[1].Image.Source.Bytes)
	require.NotNil(t, converted.Messages[1].Content[0].ToolUse)
	assert.Equal(t, "call_1", converted.Messages[1].Content[0].ToolUse.ToolUseID)
	assert.JSONEq(t, `{"key":"x"}`, string(converted.Messages[1].Content[0].ToolUse.Input))
	require.NotNil(t, converted.Messages[2].Content[0].ToolResult)
	assert.Equal(t, "42", *converted.Messages[2].Content[0].ToolResult.Content[0].Text)
	assert.Equal(t, "png", converted.Messages[2].Content[0].ToolResult.Content[1].Image.Format)
	require.NotNil(t, converted.ToolConfig)
	require.Len(t, converted.ToolConfig.Tools, 1)
	assert.Equal(t, "lookup", converted.ToolConfig.Tools[0].ToolSpec.Name)
	assert.JSONEq(t, `{"type":"object","properties":{"key":{"type":"string"}}}`, string(converted.ToolConfig.Tools[0].ToolSpec.InputSchema.JSON))
	require.NotNil(t, converted.ToolConfig.ToolChoice.Tool)
	assert.Equal(t, "lookup", converted.ToolConfig.ToolChoice.Tool.Name)
	assert.JSONEq(t, `{"type":"enabled","budget_tokens":128}`, mustJSON(t, converted.AdditionalModelRequestFields["thinking"]))
	assert.JSONEq(t, `{"effort":"high"}`, mustJSON(t, converted.AdditionalModelRequestFields["output_config"]))
}

func TestConverseStopReasonMapping(t *testing.T) {
	tests := []struct{ bedrock, claude string }{
		{bedrock: "end_turn", claude: "end_turn"},
		{bedrock: "max_tokens", claude: "max_tokens"},
		{bedrock: "model_context_window_exceeded", claude: "max_tokens"},
		{bedrock: "stop_sequence", claude: "stop_sequence"},
		{bedrock: "tool_use", claude: "tool_use"},
		{bedrock: "content_filtered", claude: "refusal"},
		{bedrock: "guardrail_intervened", claude: "refusal"},
		{bedrock: "malformed_model_output", claude: "error"},
		{bedrock: "malformed_tool_use", claude: "tool_use"},
	}
	for _, test := range tests {
		t.Run(test.bedrock, func(t *testing.T) {
			assert.Equal(t, test.claude, converseJSONToClaudeStopReason(test.bedrock))
		})
	}
}

func TestBuildConverseInputCarriesSDKFields(t *testing.T) {
	fixture := `{"max_tokens":64,"messages":[{"role":"user","content":"hi"}],"tools":[{"name":"lookup","input_schema":{"type":"object","properties":{}}}],"tool_choice":{"type":"any"}}`
	converted, _, err := ConvertClaudeRequestToConverse(decodeConverseRequestFixture(t, fixture))
	require.NoError(t, err)
	input, err := BuildConverseInput(converted, "anthropic.claude-test")
	require.NoError(t, err)
	assert.Equal(t, "anthropic.claude-test", *input.ModelId)
	require.NotNil(t, input.InferenceConfig)
	assert.Equal(t, int32(64), *input.InferenceConfig.MaxTokens)
	require.Len(t, input.Messages, 1)
	require.Len(t, input.Messages[0].Content, 1)
	_, ok := input.Messages[0].Content[0].(*bedrockruntimeTypes.ContentBlockMemberText)
	assert.True(t, ok)
	require.NotNil(t, input.ToolConfig)
	_, ok = input.ToolConfig.ToolChoice.(*bedrockruntimeTypes.ToolChoiceMemberAny)
	assert.True(t, ok)
}

func TestConvertConverseJSONToClaudeContentAndCacheUsage(t *testing.T) {
	fixture := []byte(`{"output":{"message":{"role":"assistant","content":[{"text":"Hi"},{"toolUse":{"toolUseId":"call_1","name":"lookup","input":{"key":"x"}}}]}},"stopReason":"tool_use","usage":{"inputTokens":100,"outputTokens":20,"totalTokens":120,"cacheReadInputTokens":30,"cacheWriteInputTokens":40}}`)
	converted, err := ConvertConverseJSONToClaude(fixture, "anthropic.claude-test")
	require.NoError(t, err)
	assert.Equal(t, "tool_use", converted.StopReason)
	require.Len(t, converted.Content, 2)
	assert.Equal(t, "Hi", converted.Content[0].GetText())
	assert.Equal(t, "call_1", converted.Content[1].Id)
	require.NotNil(t, converted.Usage)
	assert.Equal(t, 100, converted.Usage.InputTokens)
	assert.Equal(t, 20, converted.Usage.OutputTokens)
	assert.Equal(t, 30, converted.Usage.CacheReadInputTokens)
	assert.Equal(t, 40, converted.Usage.CacheCreationInputTokens)
}

func TestStreamConverseEventsToClaude(t *testing.T) {
	payloads := [][]byte{
		[]byte(`{"messageStart":{"role":"assistant"}}`),
		[]byte(`{"contentBlockStart":{"contentBlockIndex":0,"start":{}}}`),
		[]byte(`{"contentBlockDelta":{"contentBlockIndex":0,"delta":{"text":"Hel"}}}`),
		[]byte(`{"contentBlockStop":{"contentBlockIndex":0}}`),
		[]byte(`{"contentBlockStart":{"contentBlockIndex":1,"start":{"toolUse":{"toolUseId":"call_1","name":"lookup"}}}}`),
		[]byte(`{"contentBlockDelta":{"contentBlockIndex":1,"delta":{"toolUse":{"input":"{\"key\":"}}}}`),
		[]byte(`{"contentBlockDelta":{"contentBlockIndex":1,"delta":{"toolUse":{"input":"\"x\"}"}}}}`),
		[]byte(`{"contentBlockStop":{"contentBlockIndex":1}}`),
		[]byte(`{"messageStop":{"stopReason":"tool_use"}}`),
		[]byte(`{"metadata":{"usage":{"inputTokens":100,"outputTokens":20,"cacheReadInputTokens":30,"cacheWriteInputTokens":40}}}`),
	}
	frames := make([]converseStreamFrame, 0, 10)
	usage, err := StreamConverseEventsToClaude(payloads, "msg_1", "claude-test", func(event string, payload any) error {
		encoded, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		var decoded map[string]any
		if err := json.Unmarshal(encoded, &decoded); err != nil {
			return err
		}
		frames = append(frames, converseStreamFrame{Event: event, Payload: decoded})
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, 100, usage.InputTokens)
	assert.Equal(t, 20, usage.OutputTokens)
	assert.Equal(t, 30, usage.CacheReadInputTokens)
	assert.Equal(t, 40, usage.CacheCreationInputTokens)
	assert.Equal(t, []string{
		"message_start", "content_block_start", "content_block_delta", "content_block_stop",
		"content_block_start", "content_block_delta", "content_block_delta", "content_block_stop",
		"message_delta", "message_stop",
	}, converseStreamEventNames(frames))
	assert.Equal(t, "text_delta", frames[2].Payload["delta"].(map[string]any)["type"])
	assert.Equal(t, "tool_use", frames[4].Payload["content_block"].(map[string]any)["type"])
	assert.Equal(t, "input_json_delta", frames[5].Payload["delta"].(map[string]any)["type"])
	assert.Equal(t, "tool_use", frames[8].Payload["delta"].(map[string]any)["stop_reason"])
	usageFrame := frames[8].Payload["usage"].(map[string]any)
	assert.Equal(t, float64(30), usageFrame["cache_read_input_tokens"])
	assert.Equal(t, float64(40), usageFrame["cache_creation_input_tokens"])
}

func converseStreamEventNames(frames []converseStreamFrame) []string {
	names := make([]string, len(frames))
	for index, frame := range frames {
		names[index] = frame.Event
	}
	return names
}

type converseHTTPError struct{ status int }

func (err converseHTTPError) Error() string       { return "bedrock error" }
func (err converseHTTPError) HTTPStatusCode() int { return err.status }

func TestDecodeConverseErrorUsesMessageAndStatus(t *testing.T) {
	tests := []struct {
		name    string
		status  int
		body    string
		message string
	}{
		{name: "validation", status: http.StatusBadRequest, body: `{"message":"Input is invalid"}`, message: "Input is invalid"},
		{name: "throttling", status: http.StatusTooManyRequests, body: `{"message":"Slow down"}`, message: "Slow down"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			apiError := DecodeConverseError(test.status, []byte(test.body))
			require.NotNil(t, apiError)
			assert.Equal(t, test.status, apiError.StatusCode)
			assert.Equal(t, test.message, apiError.Error())
		})
	}
	apiError := NewConverseErrorFromAWSError(converseHTTPError{status: http.StatusTooManyRequests})
	assert.Equal(t, http.StatusTooManyRequests, apiError.StatusCode)
}

func TestConverseCachePointPlacementAndCap(t *testing.T) {
	fixture := `{"system":[{"type":"text","text":"rules","cache_control":{"type":"ephemeral"}}],"tools":[{"name":"one","input_schema":{"type":"object"},"cache_control":{"type":"ephemeral"}},{"name":"two","input_schema":{"type":"object"},"cache_control":{"type":"ephemeral"}},{"name":"three","input_schema":{"type":"object"},"cache_control":{"type":"ephemeral"}},{"name":"four","input_schema":{"type":"object"},"cache_control":{"type":"ephemeral"}}],"messages":[{"role":"user","content":[{"type":"text","text":"one","cache_control":{"type":"ephemeral"}},{"type":"text","text":"two","cache_control":{"type":"ephemeral"}}]}]}`
	converted, diagnostics, err := ConvertClaudeRequestToConverse(decodeConverseRequestFixture(t, fixture))
	require.NoError(t, err)
	assert.Len(t, diagnostics, 3)
	require.Len(t, converted.System, 2)
	assert.NotNil(t, converted.System[1].CachePoint)
	require.Len(t, converted.Messages[0].Content, 4)
	assert.NotNil(t, converted.Messages[0].Content[1].CachePoint)
	assert.Nil(t, converted.Messages[0].Content[2].CachePoint)
	require.Len(t, converted.ToolConfig.Tools, 5)
	assert.NotNil(t, converted.ToolConfig.Tools[1].CachePoint)
	assert.Nil(t, converted.ToolConfig.Tools[2].CachePoint)
	assert.Nil(t, converted.ToolConfig.Tools[3].CachePoint)
	assert.Nil(t, converted.ToolConfig.Tools[4].CachePoint)
	for _, diagnostic := range diagnostics {
		assert.Equal(t, "cache_point_limit", diagnostic.Code)
		assert.Contains(t, diagnostic.Path, "tools[")
	}
}

func TestApplyConverseCachePointsPlacementAndCap(t *testing.T) {
	text := "one"
	request := &ConverseRequest{
		Messages:   []ConverseMessage{{Role: "user", Content: []ConverseContent{{Text: &text}, {Text: &text}, {Text: &text}}}},
		ToolConfig: &ConverseToolConfig{Tools: []ConverseTool{{ToolSpec: &ConverseToolSpec{Name: "one"}}, {ToolSpec: &ConverseToolSpec{Name: "two"}}}},
	}
	positions := []ConverseCachePointPosition{
		{MessageIndex: 0, ContentIndex: 0, ToolIndex: -1},
		{MessageIndex: -1, ContentIndex: -1, ToolIndex: 0},
		{MessageIndex: 0, ContentIndex: 2, ToolIndex: -1},
		{MessageIndex: 0, ContentIndex: 1, ToolIndex: -1},
		{MessageIndex: -1, ContentIndex: -1, ToolIndex: 1},
	}
	diagnostics := ApplyConverseCachePoints(request, positions)
	require.Len(t, diagnostics, 1)
	assert.Equal(t, "tools[1]", diagnostics[0].Path)
	require.Len(t, request.Messages[0].Content, 6)
	assert.NotNil(t, request.Messages[0].Content[1].CachePoint)
	assert.Nil(t, request.Messages[0].Content[3].CachePoint)
	require.Len(t, request.ToolConfig.Tools, 3)
	assert.NotNil(t, request.ToolConfig.Tools[1].CachePoint)
}

func mustJSON(t *testing.T, value any) string {
	t.Helper()
	encoded, err := json.Marshal(value)
	require.NoError(t, err)
	return string(encoded)
}
