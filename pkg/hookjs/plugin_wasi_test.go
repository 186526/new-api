//go:build hookjs_wasi

package hookjs

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestPluginChunkedCallback(t *testing.T) {
	plugin, err := NewPlugin(t.Context(), `export function check(){return [utils.mediaText("x").length,new TextEncoder().encode("中文").length]}`, time.Second, 32)
	require.NoError(t, err)
	defer plugin.Close()
	calls := 0
	for range 2 {
		result, err := plugin.Execute(t.Context(), "call", []string{"check"}, nil, func(name string, args json.RawMessage) (json.RawMessage, error) {
			calls++
			require.Equal(t, "mediaText", name)
			return json.Marshal(strings.Repeat("图", 150000))
		})
		require.NoError(t, err)
		require.JSONEq(t, "[150000,6]", string(result))
	}
	require.Equal(t, 2, calls)
	require.Equal(t, 1, plugin.pool.createdCount())
}
