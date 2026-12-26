package jsplugin

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestResponseUtils(t *testing.T) {
	engine, err := Compile(`
export function decode(req) { return utils.responses.input(req); }
export function render(ctx) { return utils.responses.videoText(ctx); }
`, Options{Key: "responses"})
	require.NoError(t, err)
	response, err := engine.Call(t.Context(), "decode", map[string]any{
		"input": []any{
			"a", "  ", nil, 3, []any{"skip"},
			map[string]any{"type": "input_image", "image_url": " a.png "},
			map[string]any{"content": []any{
				map[string]any{"type": "text", "text": " b "},
				map[string]any{"type": "image_url", "image_url": map[string]any{"url": "b.png"}},
				map[string]any{"type": "input_text", "text": "c"},
				map[string]any{"type": "output_text", "text": "skip"},
			}},
			map[string]any{"content": "d"},
		},
	})
	require.NoError(t, err)
	require.Equal(t, map[string]any{"prompt": "a\n b \nc\nd", "images": []any{"a.png", "b.png"}}, response)
	for _, input := range []any{nil, "hello", []any{"hello"}} {
		result, err := engine.Call(t.Context(), "decode", map[string]any{"input": input})
		require.NoError(t, err)
		prompt := "hello"
		if input == nil {
			prompt = ""
		}
		require.Equal(t, map[string]any{"prompt": prompt, "images": []any{}}, result)
	}
	video, err := engine.Call(t.Context(), "render", map[string]any{
		"artifacts": map[string]any{"video": map[string]any{"url": ` https://example.test/?q="<">&id=1 `}},
	})
	require.NoError(t, err)
	require.Equal(t, `<video controls src="https://example.test/?q=&quot;&lt;&quot;&gt;&amp;id=1"></video>`, video)
	_, err = engine.Call(t.Context(), "render", map[string]any{})
	require.ErrorContains(t, err, "video artifact is unavailable")
}
