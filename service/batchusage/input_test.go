package batchusage

import (
	"github.com/stretchr/testify/require"
	"strings"
	"testing"
)

func TestValidateInputChecksEntireFile(t *testing.T) {
	first := `{"method":"POST","custom_id":"a","url":"/v1/responses","body":{"model":"m","pad":"` + strings.Repeat("x", 1<<20) + `"}}` + "\n"
	last := `{"method":"POST","custom_id":"b","url":"/v1/responses","body":{"model":"n"}}`
	header, err := ValidateInput(strings.NewReader(first+last), "/v1/responses")
	require.NoError(t, err)
	require.Equal(t, map[string]int{"m": 1, "n": 1}, header.Counts)
	for _, tail := range []string{"{", first, strings.Replace(last, "responses", "embeddings", 1), strings.Replace(last, "POST", "GET", 1)} {
		_, err = ValidateInput(strings.NewReader(first+tail), "/v1/responses")
		require.Error(t, err)
	}
}
