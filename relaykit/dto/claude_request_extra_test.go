package dto

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A native Claude lane forwards a top-level member this struct does not
// model. A dropped member must not come back from the raw copy.
func TestClaudeRequestExtraRoundTripsAndDrops(t *testing.T) {
	body := `{"model":"claude-sonnet-4","max_tokens":64,"messages":[{"role":"user","content":"hi"}],"safeguards":{"policy":"x"},"future_field":{"a":1}}`
	var request ClaudeRequest
	require.NoError(t, json.Unmarshal([]byte(body), &request))
	assert.JSONEq(t, `{"a":1}`, string(request.Extra["future_field"]))
	_, kept := request.Extra["safeguards"]
	assert.False(t, kept, "a modelled member never goes into Extra")

	encoded, err := json.Marshal(request)
	require.NoError(t, err)
	assert.Contains(t, string(encoded), `"future_field":{"a":1}`)
	assert.Contains(t, string(encoded), `"safeguards":{"policy":"x"}`)

	request.DropMember("safeguards")
	request.DropMember("future_field")
	encoded, err = json.Marshal(request)
	require.NoError(t, err)
	assert.False(t, strings.Contains(string(encoded), "safeguards"))
	assert.False(t, strings.Contains(string(encoded), "future_field"))
}

func TestClaudeRequestExtraNeverOverridesModelledMember(t *testing.T) {
	request := ClaudeRequest{
		Model: "claude-sonnet-4",
		Extra: map[string]json.RawMessage{
			"model":          json.RawMessage(`"other"`),
			"future_field_x": json.RawMessage(`true`),
		},
	}
	encoded, err := json.Marshal(request)
	require.NoError(t, err)
	assert.Contains(t, string(encoded), `"model":"claude-sonnet-4"`)
	assert.False(t, strings.Contains(string(encoded), `"model":"other"`))
	assert.Contains(t, string(encoded), `"future_field_x":true`)
}

