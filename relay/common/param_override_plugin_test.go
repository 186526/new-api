package common

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestApplyPluginParamOverrideReturnsOnlyItsHeaderChanges(t *testing.T) {
	override := map[string]any{
		"operations": []any{
			map[string]any{"mode": "set_header", "path": "X-Added", "value": "new"},
			map[string]any{"mode": "set_header", "path": "X-Changed", "value": "after"},
			map[string]any{"mode": "delete_header", "path": "X-Removed"},
			map[string]any{"mode": "delete_header", "path": "X-Also-Removed"},
			map[string]any{"mode": "copy_header", "from": "Authorization", "to": "X-Copy"},
			map[string]any{"mode": "set", "path": "temperature", "value": 0.5},
		},
	}
	base := map[string]any{"X-Kept": "kept", "X-Changed": "before", "X-Removed": "gone", "X-Also-Removed": "gone"}
	conditions := map[string]any{
		paramOverrideContextRequestHeaders: map[string]any{"authorization": "not-visible"},
		paramOverrideContextHeaderOverride: map[string]any{"authorization": "not-visible"},
	}
	body, set, removed, err := ApplyPluginParamOverride([]byte(`{"model":"gpt"}`), override, conditions, base)
	require.NoError(t, err)
	require.JSONEq(t, `{"model":"gpt","temperature":0.5}`, string(body))
	require.Equal(t, map[string]string{"x-added": "new", "x-changed": "after"}, set)
	require.Equal(t, []string{"x-also-removed", "x-removed"}, removed)
	require.Equal(t, "before", base["X-Changed"])
	require.Equal(t, map[string]any{"authorization": "not-visible"}, conditions[paramOverrideContextHeaderOverride])
	require.Equal(t, map[string]any{"authorization": "not-visible"}, conditions[paramOverrideContextRequestHeaders])
}

func TestApplyPluginParamOverrideEmptyContext(t *testing.T) {
	body, set, removed, err := ApplyPluginParamOverride([]byte(`{}`), nil, nil, nil)
	require.NoError(t, err)
	require.Equal(t, "{}", string(body))
	require.Empty(t, set)
	require.Empty(t, removed)
}
