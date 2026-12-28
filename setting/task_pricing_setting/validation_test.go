package task_pricing_setting

import (
	"github.com/stretchr/testify/require"
	"testing"
)

func TestLegacyRatioValidation(t *testing.T) {
	for _, key := range []string{"task_pricing_setting.sora_size_ratio", "task_pricing_setting.vertex_resolution_4k_ratio"} {
		for _, invalid := range []string{`null`, `{"":1}`, `{"model":-1}`, `{"model":0}`, `{"model":1e300}`, `{"model":"2"}`} {
			require.Error(t, ValidateOption(key, invalid))
		}
		require.NoError(t, ValidateOption(key, `{"model":1.25}`))
	}
}
