package dto

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCompactionContentRoundTrip(t *testing.T) {
	summary := "目标：修复登录超时。\n已改：relay/login.go:42。\n下一步：补回归测试。"

	encoded := EncodeCompactionContent(summary)
	require.True(t, strings.HasPrefix(encoded, CompactionContentPrefix))

	decoded, ok := DecodeCompactionContent(encoded)
	require.True(t, ok)
	assert.Equal(t, summary, decoded)
}

func TestDecodeCompactionContentRejectsUpstreamBlob(t *testing.T) {
	_, ok := DecodeCompactionContent("gAAAAABpM0Yj-abcdef")
	assert.False(t, ok, "an upstream blob is not ours and must be forwarded unchanged")
}

func TestNewCompactionItemID(t *testing.T) {
	first := NewCompactionItemID()
	second := NewCompactionItemID()

	assert.True(t, strings.HasPrefix(first, "cmp_"))
	assert.Len(t, first, len("cmp_")+32)
	assert.NotEqual(t, first, second)
}

func expandInput(t *testing.T, raw string) ([]map[string]any, bool) {
	t.Helper()
	expanded, changed, err := ExpandResponsesInput(json.RawMessage(raw))
	require.NoError(t, err)
	if !changed {
		return nil, false
	}
	var items []map[string]any
	require.NoError(t, json.Unmarshal(expanded, &items))
	return items, true
}

func itemType(item map[string]any) string {
	value, _ := item["type"].(string)
	return value
}

func itemText(t *testing.T, item map[string]any) string {
	t.Helper()
	content, ok := item["content"].([]any)
	require.True(t, ok, "expected a content array")
	require.NotEmpty(t, content)
	part, ok := content[0].(map[string]any)
	require.True(t, ok)
	text, _ := part["text"].(string)
	return text
}

func TestExpandResponsesInputReplacesLoneCompaction(t *testing.T) {
	summary := "摘要正文"
	raw := `[{"type":"compaction","id":"cmp_1","encrypted_content":"` + EncodeCompactionContent(summary) + `"}]`

	items, changed := expandInput(t, raw)
	require.True(t, changed)
	require.Len(t, items, 1)
	assert.Equal(t, "message", itemType(items[0]))
	assert.Equal(t, "user", items[0]["role"])
	assert.Equal(t, summary, itemText(t, items[0]))
}

func TestExpandResponsesInputDropsDuplicatedCompaction(t *testing.T) {
	summary := "摘要正文"
	raw := `[{"type":"message","role":"user","content":[{"type":"input_text","text":"摘要正文"}]},` +
		`{"type":"compaction","encrypted_content":"` + EncodeCompactionContent(summary) + `"}]`

	items, changed := expandInput(t, raw)
	require.True(t, changed)
	require.Len(t, items, 1)
	assert.Equal(t, "message", itemType(items[0]))
}

func TestExpandResponsesInputKeepsUpstreamBlob(t *testing.T) {
	raw := `[{"type":"compaction","encrypted_content":"gAAAAABpM0Yj-blob"}]`

	_, changed := expandInput(t, raw)
	assert.False(t, changed, "a blob we did not write must pass through untouched")
}

func TestExpandResponsesInputDropsCorruptBlob(t *testing.T) {
	raw := `[{"type":"compaction","encrypted_content":"` + CompactionContentPrefix + `not-base64!!"}]`

	items, changed := expandInput(t, raw)
	require.True(t, changed)
	assert.Empty(t, items, "a corrupt local blob is dropped rather than failing the request")
}

func TestExpandResponsesInputLeavesPlainInputAlone(t *testing.T) {
	_, changed := expandInput(t, `"一段普通输入"`)
	assert.False(t, changed)

	_, changed = expandInput(t, `[{"role":"user","content":"hi"}]`)
	assert.False(t, changed)
}

func TestExpandResponsesInputIsIdempotent(t *testing.T) {
	raw := `[{"type":"compaction","encrypted_content":"` + EncodeCompactionContent("摘要") + `"}]`

	first, changed, err := ExpandResponsesInput(json.RawMessage(raw))
	require.NoError(t, err)
	require.True(t, changed)

	second, changedAgain, err := ExpandResponsesInput(first)
	require.NoError(t, err)
	assert.False(t, changedAgain)
	assert.Equal(t, first, second)
}

func TestUsesChatCompaction(t *testing.T) {
	tests := []struct {
		value string
		want  bool
	}{
		{value: "", want: false},
		{value: "native", want: false},
		{value: "chat", want: true},
		{value: "CHAT", want: true},
		{value: " chat ", want: true},
	}
	for _, tt := range tests {
		settings := ChannelSettings{ResponsesCompaction: tt.value}
		assert.Equal(t, tt.want, settings.UsesChatCompaction(), "value %q", tt.value)
	}
}

func TestValidateResponsesCompaction(t *testing.T) {
	for _, value := range []string{"", "native", "chat"} {
		settings := ChannelSettings{ResponsesCompaction: value}
		assert.NoError(t, settings.ValidateHTTPTransport(), "value %q", value)
	}
	invalid := ChannelSettings{ResponsesCompaction: "summary"}
	err := invalid.ValidateHTTPTransport()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid responses_compaction")
}

func TestEncodeCompactionContentUsesStandardBase64(t *testing.T) {
	encoded := EncodeCompactionContent("hi")
	expected := CompactionContentPrefix + base64.StdEncoding.EncodeToString([]byte("hi"))
	assert.Equal(t, expected, encoded)
}
