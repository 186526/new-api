package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestGatewayReplayBaseline(t *testing.T) {
	const snapshot = `{"path":"/v1/chat/completions","model":"test","input":{"messages":[{"role":"user","content":"private"}],"max_tokens":20},"attempts":[{"protocol":"claude","converted":{"system":"private"}}]}`
	var output bytes.Buffer
	require.NoError(t, convert(t.Context(), strings.NewReader(snapshot), &output, 0))
	require.NotContains(t, output.String(), "private")
	require.True(t, gjson.GetBytes(output.Bytes(), "messages.0.content").Exists())
	require.Error(t, convert(t.Context(), strings.NewReader(snapshot), &output, 1))
}
