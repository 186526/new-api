package ir

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

func TestDecisionMediaReferences(t *testing.T) {
	for _, test := range []struct{ path, body, ref string }{
		{"/v1/decisions", `{"model":"gpt","input":[{"role":"user","content":[{"type":"input_image","image_url":"https://secret/image"}]}],"questions":[]}`, "input.0.content.0"},
		{"/v1beta/decisions", `{"model":"g","input":[{"type":"image","mime_type":"image/png","data":"secret"}],"questions":{}}`, "input.0"},
		{"/v1/systemone", `{"model":"jev","state":"img","assets":{"img":{"data_base64":"secret","format":"png"}},"questions":{}}`, "assets.img"},
		{"/v1/decisions", `{"model":"gpt","input":"a","questions":[{"instructions":[{"type":"input_image","image_url":"data:image/png;base64,secret"}]}]}`, "questions.0.instructions.0"},
	} {
		t.Run(test.ref, func(t *testing.T) {
			route := RouteForPath(test.path)
			raw := []byte(strings.Replace(test.body, "secret", strings.Repeat("secret", 200000), 1))
			view, err := HookView(route, raw)
			require.NoError(t, err)
			require.Less(t, len(view), 1024)
			require.NotContains(t, string(view), "secret")
			require.NotEmpty(t, gjson.GetBytes(view, test.ref+".ref").String())
			rewritten, err := sjson.SetBytes(view, "model", "new")
			require.NoError(t, err)
			updated, err := ApplyHookView(route, raw, rewritten)
			require.NoError(t, err)
			require.Equal(t, gjson.GetBytes(raw, test.ref).Raw, gjson.GetBytes(updated, test.ref).Raw)
			damaged, err := sjson.SetBytes(view, test.ref+".ref", "forged")
			require.NoError(t, err)
			_, err = ApplyHookView(route, raw, damaged)
			require.Error(t, err)
		})
	}
}

func TestDecisionOnlyRemoteMediaNeedsAProbe(t *testing.T) {
	for raw, want := range map[string]bool{
		`{"input":"see https://example.org/"}`:                          false,
		`{"input":[{"type":"image","url":"http://example.org/a.png"}]}`: true,
		`{"assets":{"photo":{"type":"image","data_base64":"AA=="}}}`:    false,
	} {
		_, media, err := DecisionHookBody([]byte(raw))
		require.NoError(t, err)
		require.Equal(t, want, media.HasRemote())
	}
}
