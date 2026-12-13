package dto

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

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

// TestExpandResponsesInputReadsTheItemMap pins that a compaction item is
// recognised by the same rule the expansion itself applies: the value the item
// map holds for "type", which a repeated member overrides and a non-string
// member replaces. A scan that read the member another way either forwarded
// the private blob or dropped a compaction it should expand.
func TestExpandResponsesInputReadsTheItemMap(t *testing.T) {
	blob := EncodeCompactionContent("Hi")
	for name, raw := range map[string]string{
		"repeated member": `[{"type":"compaction","Type":"message","encrypted_content":"` + blob + `"}]`,
		"non-string type": `[{"type":12,"type":"compaction","encrypted_content":"` + blob + `"}]`,
	} {
		t.Run(name, func(t *testing.T) {
			items, changed := expandInput(t, raw)
			require.True(t, changed)
			require.Len(t, items, 1)
			assert.Equal(t, "message", itemType(items[0]))
			assert.Equal(t, "user", items[0]["role"])
			assert.Equal(t, "Hi", itemText(t, items[0]))
		})
	}
}

// TestExpandResponsesInputRejectsUnreadableItem keeps the decode error for an
// item whose value cannot be read as a JSON number.
func TestExpandResponsesInputRejectsUnreadableItem(t *testing.T) {
	_, _, err := ExpandResponsesInput(json.RawMessage(`[{"type":"message","extra":1e400}]`))
	require.ErrorContains(t, err, "invalid responses input array")
}

// TestResponsesInputItemsRepairsInvalidUTF8Summary pins that a summary the
// blob decodes to invalid UTF-8 reaches the items as the text the JSON form of
// the same message carries: each invalid byte becomes U+FFFD. A caller reading
// the items directly never receives a string that is not valid UTF-8.
func TestResponsesInputItemsRepairsInvalidUTF8Summary(t *testing.T) {
	for name, tt := range map[string]struct {
		summary []byte
		want    string
	}{
		"single byte":       {summary: []byte{0xff}, want: "\uFFFD"},
		"consecutive":       {summary: []byte{0xff, 0xfe, 'A'}, want: "\uFFFD\uFFFDA"},
		"truncated rune":    {summary: []byte{0xe2, 0x82}, want: "\uFFFD\uFFFD"},
		"invalid amid text": {summary: []byte{'h', 0xff, 'i'}, want: "h\uFFFDi"},
	} {
		t.Run(name, func(t *testing.T) {
			raw := json.RawMessage(`[{"type":"compaction","encrypted_content":` +
				mustQuote(t, EncodeCompactionContent(string(tt.summary))) + `}]`)
			items, changed, err := ResponsesInputItems(raw)
			require.NoError(t, err)
			require.True(t, changed)
			require.Len(t, items, 1)

			text := itemText(t, items[0])
			assert.True(t, utf8.ValidString(text), "summary text must be valid UTF-8")
			assert.Equal(t, tt.want, text)
		})
	}
}

func mustQuote(t *testing.T, value string) string {
	t.Helper()
	encoded, err := json.Marshal(value)
	require.NoError(t, err)
	return string(encoded)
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

// TestResponsesInputItemsDedupesAgainstRepairedText pins the dedupe on the text
// the model would read, not on the raw bytes the blob carries: a summary whose
// bytes are not UTF-8 is written as U+FFFD, so an input that already spells out
// that text must drop the compaction instead of reading the summary twice.
func TestResponsesInputItemsDedupesAgainstRepairedText(t *testing.T) {
	repaired := "\uFFFD"
	for name, tt := range map[string]struct {
		raw  string
		want []string
	}{
		"a readable message already carries the repaired text": {
			raw: `[{"type":"message","role":"user","content":[{"type":"input_text","text":"\uFFFD"}]},` +
				`{"type":"compaction","encrypted_content":` + mustQuote(t, EncodeCompactionContent("\xff")) + `}]`,
			want: []string{"message"},
		},
		"one invalid and one literal replacement character are the same text": {
			raw: `[{"type":"compaction","encrypted_content":` + mustQuote(t, EncodeCompactionContent("\xff")) + `},` +
				`{"type":"compaction","encrypted_content":` + mustQuote(t, EncodeCompactionContent(repaired)) + `}]`,
			want: []string{"message"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			items, changed, err := ResponsesInputItems(json.RawMessage(tt.raw))
			require.NoError(t, err)
			require.True(t, changed)
			require.Len(t, items, len(tt.want))
			for index, want := range tt.want {
				assert.Equal(t, want, itemType(items[index]))
			}
			for _, item := range items {
				if itemType(item) == "message" {
					assert.Equal(t, repaired, itemText(t, item))
				}
			}
		})
	}
}
