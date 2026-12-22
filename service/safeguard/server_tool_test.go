package safeguard

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseServerToolAcceptsDocumentedToolUseShapes(t *testing.T) {
	for _, test := range []struct {
		name      string
		document  string
		arguments string
	}{
		{
			name:      "function",
			document:  `{"id":"call_function","type":"function","function":{"name":"Bash","arguments":{"command":"pwd"}}}`,
			arguments: `{"command":"pwd"}`,
		},
		{
			name:      "arguments string",
			document:  `{"id":"call_arguments","name":"Read","arguments":"{\"path\":\"notes.txt\"}"}`,
			arguments: `{"path":"notes.txt"}`,
		},
		{
			name:      "input object",
			document:  `{"id":"call_input","name":"Write","input":{"path":"notes.txt","content":"changed"}}`,
			arguments: `{"path":"notes.txt","content":"changed"}`,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := `{"tool_uses":[` + test.document + `],"transcript":[{"role":"user","text":"continue"}],"permission_mode":"default"}`
			parsed, err := ParseServerTool(json.RawMessage(request))
			require.NoError(t, err)
			require.Len(t, parsed.ToolUses, 1)
			assert.Equal(t, test.arguments, parsed.ToolUses[0].Function.Arguments)
			assert.Equal(t, "default", parsed.PermissionMode)
		})
	}
}

func TestParseServerToolRejectsMalformedArguments(t *testing.T) {
	for _, test := range []struct{ name, arguments string }{
		{"unknown field", `{"tool_uses":[{"name":"Bash","arguments":{}}],"unknown":true}`},
		{"trailing data", `{"tool_uses":[{"name":"Bash","arguments":{}}]} true`},
		{"empty tool uses", `{"tool_uses":[]}`},
		{"conflicting argument forms", `{"tool_uses":[{"name":"Bash","arguments":{},"input":{}}]}`},
		{"conflicting function forms", `{"tool_uses":[{"name":"Bash","function":{"name":"Bash","arguments":{}}}]}`},
		{"missing name", `{"tool_uses":[{"arguments":{}}]}`},
		{"missing transcript role", `{"tool_uses":[{"name":"Bash","arguments":{}}],"transcript":[{"text":"continue"}]}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := ParseServerTool(json.RawMessage(test.arguments))
			assert.Error(t, err)
		})
	}
}

func TestServerToolDeclarationsNameTheClassifier(t *testing.T) {
	definitions := ServerToolDefinitions()
	require.Len(t, definitions, 1)
	assert.Equal(t, ServerToolName, definitions[0].Function.Name)
	assert.JSONEq(t, string(ServerToolOutputSchema()), string(ServerToolOutputSchema()))
}
