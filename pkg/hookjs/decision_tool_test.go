package hookjs

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestDecisionToolPreviewAndRestrictions(t *testing.T) {
	choice := `{"type":"choice","instructions":"priority","choices":[{"value":true},{"value":"true"}]}`
	predicate := `{"type":"predicate","instructions":"urgent?"}`
	score := `{"type":"score","instructions":"quality","levels":[{"label":"low"},{"label":"high"}]}`
	request := func(questions string) json.RawMessage {
		return json.RawMessage(`{"model":"decision-fast","input":"x","questions":[` + questions + `]}`)
	}
	valid := request(choice + "," + predicate + "," + score)
	answer, err := PreviewTool(t.Context(), "decide", valid)
	require.NoError(t, err)
	require.JSONEq(t, `{"skipped_in_preview":true,"valid":true,"diagnostics":[]}`, string(answer))
	var choices []string
	for index := range 33 {
		choices = append(choices, `{"value":"`+strconv.Itoa(index)+`"}`)
	}
	for _, body := range []json.RawMessage{
		request(strings.Repeat(predicate+",", 32) + predicate),
		request(`{"type":"choice","instructions":"x","choices":[` + strings.Join(choices, ",") + `]}`),
		request(strings.Replace(choice, `"true"`, `"`+strings.Repeat("a", 33000)+`"`, 1)),
		request(strings.Replace(score, `{"label":"high"}`, `{"label":"high","extra":true}`, 1)),
		request(`{"type":"predicate","instructions":[{"type":"input_image","image_url":"https://image"}]}`),
		json.RawMessage(strings.Replace(string(valid), `"input":"x"`, `"input":[{"type":"input_image"}]`, 1)),
		json.RawMessage(strings.Replace(string(valid), `"input":"x"`, `"input":"x","web_grounding":true`, 1)),
	} {
		require.Error(t, ValidateDecisionTool(body))
		invalid, err := PreviewTool(t.Context(), "decide", body)
		require.NoError(t, err)
		require.False(t, gjson.GetBytes(invalid, "valid").Bool())
		require.True(t, gjson.GetBytes(invalid, "skipped_in_preview").Bool())
	}
}

func TestDecisionToolResultPrivacy(t *testing.T) {
	result, err := DecisionToolResult([]byte(`{"model":"alias","answers":[{"type":"choice","choice":false,"internal":"private"},{"type":"refusal"}],"usage":{"input_tokens":1,"output_tokens":0,"total_tokens":1,"extra":"private"},"provider":"private"}`))
	require.NoError(t, err)
	require.NotContains(t, string(result), "private")
	require.Equal(t, gjson.False, gjson.GetBytes(result, "answers.0.choice").Type)
	require.Equal(t, "refusal", gjson.GetBytes(result, "answers.1.type").String())
}

func TestDecisionToolPreventsNestedTools(t *testing.T) {
	calls := 0
	ctx := WithTools(t.Context(), func(child context.Context, name string, _ json.RawMessage) (json.RawMessage, error) {
		calls++
		if name == "decide" {
			_, ok := invokeTool(child, "fetch", `{}`)
			require.False(t, ok)
		}
		return json.RawMessage(`{}`), nil
	})
	ctx, cancel := callContext(ctx, DefaultTimeout)
	defer cancel()
	for _, tool := range []string{"fetch", "search", "decide"} {
		_, ok := invokeTool(ctx, tool, `{}`)
		require.True(t, ok)
	}
	_, ok := invokeTool(ctx, "decide", `{}`)
	require.False(t, ok)
	require.Equal(t, 3, calls)
}
