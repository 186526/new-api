//go:build hookjs_wasi

package controller

import (
	"encoding/json"
	"testing"

	"github.com/186526/new-api/pkg/hookjs"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestLifecyclePreview(t *testing.T) {
	for _, sample := range []struct{ name, mode, result, input, path, expected string }{
		{"reasoning", "enforce", `{action:"apply",effort:"high"}`, `{"explicitlyDisabled":true,"config":{"enabled":true}}`, "effective.applied", "false"},
		{"reasoning", "observe", `{action:"apply",effort:"high"}`, `{"config":{"enabled":true},"defaultDecision":{"effort":"low"}}`, "effective.effort", "low"},
		{"media", "enforce", `{action:"replace",text:item.kind}`, `{"input":[{"type":"function_call_output","call_id":"pair","output":[{"type":"input_image","image_url":"data:image/png;base64,AAAA"}]}]}`, "effective.0.text", "image"},
		{"imageEviction", "enforce", `{action:"apply",keep:["missing"]}`, `{"images":[{"id":"valid"}]}`, "", ""},
		{"imageCompression", "enforce", `[{id:"one",action:"compress",quality:999}]`, `{"images":[{"id":"one"}]}`, "", ""},
		{"sampling", "observe", `{action:"apply",maxTokens:-2}`, `{}`, "", ""},
		{"toolPolicy", "enforce", `{action:"apply",allow:[],choice:"required"}`, `{}`, "", ""},
	} {
		t.Run(sample.name+"-"+sample.mode, func(t *testing.T) {
			script := sample.name + ".on().addHook(item=>(" + sample.result + "))"
			raw, err := json.Marshal(map[string]any{
				"fields":    []map[string]string{{"key": "draft", "mode": sample.name, "script": script}},
				"lifecycle": map[string]hookjs.Binding{sample.name: {Key: "draft", Mode: sample.mode}},
			})
			require.NoError(t, err)
			result := runHookJSTest(hookJSTestRequest{Key: "draft", Mode: sample.name, HookJS: raw, Body: json.RawMessage(sample.input)}, false)
			if sample.path == "" {
				require.Equal(t, hookJSTestError, result.Status, result.Message)
				return
			}
			require.Equal(t, hookJSTestOK, result.Status, result.Message)
			require.Equal(t, sample.expected, gjson.GetBytes(result.Body, sample.path).String(), string(result.Body))
		})
	}
}
