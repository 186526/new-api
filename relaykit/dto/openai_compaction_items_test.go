package dto

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestMain installs the info hook the legacy test reads. SetLogging has no
// counterpart that removes a hook, so it is installed once for the package and
// every other test simply leaves the collected messages alone.
func TestMain(m *testing.M) {
	kitutil.SetLogging(func(message string) {
		infoLog.Lock()
		infoLog.messages = append(infoLog.messages, message)
		infoLog.Unlock()
	}, nil)
	os.Exit(m.Run())
}

func TestCompactionContentRoundTrip(t *testing.T) {
	t.Setenv(compactionSecretEnv, "compaction-test-secret")
	summary := "目标：修复登录超时。\n已改：relay/login.go:42。\n下一步：补回归测试。"

	encoded := EncodeCompactionContent(summary)
	require.True(t, strings.HasPrefix(encoded, CompactionContentPrefix))

	decoded, ok := DecodeCompactionContent(encoded)
	require.True(t, ok)
	assert.Equal(t, summary, decoded)
}

// TestEncodeCompactionContentEncryptsSummary pins that the blob carries no
// readable summary: this is encryption, not a signature over plaintext.
func TestEncodeCompactionContentEncryptsSummary(t *testing.T) {
	t.Setenv(compactionSecretEnv, "compaction-test-secret")
	summary := "secret summary text"

	encoded := EncodeCompactionContent(summary)
	assert.NotContains(t, encoded, summary)
	decoded, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(encoded, CompactionContentPrefix))
	assert.NotContains(t, string(decoded), summary)
	assert.NotContains(t, string(decoded), base64.StdEncoding.EncodeToString([]byte(summary)))
}

// TestEncodeCompactionContentUsesAFreshNonce pins that two encodes of the same
// summary differ: a repeated nonce would leak equality and break GCM's security.
func TestEncodeCompactionContentUsesAFreshNonce(t *testing.T) {
	t.Setenv(compactionSecretEnv, "compaction-test-secret")
	first := EncodeCompactionContent("摘要正文")
	second := EncodeCompactionContent("摘要正文")

	assert.NotEqual(t, first, second, "the nonce must be fresh per encode")
	firstBody, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(first, CompactionContentPrefix))
	secondBody, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(second, CompactionContentPrefix))
	require.Greater(t, len(firstBody), 12+16, "nonce plus tag must be present")
	assert.NotEqual(t, firstBody[:12], secondBody[:12])
}

// TestEncodeCompactionContentWithoutSecretKeepsLegacyLayout pins the degenerate
// case: a host that configures no CRYPTO_SECRET has no key to encrypt with and
// keeps writing the pre-encryption blob. The server refuses to start without the
// variable, so only a library that embeds the kit reaches this path.
func TestEncodeCompactionContentWithoutSecretKeepsLegacyLayout(t *testing.T) {
	t.Setenv(compactionSecretEnv, "")

	encoded := EncodeCompactionContent("hi")
	assert.Equal(t, LegacyCompactionContentPrefix+base64.StdEncoding.EncodeToString([]byte("hi")), encoded)
}

func TestDecodeCompactionContentOpensCiphertext(t *testing.T) {
	t.Setenv(compactionSecretEnv, "compaction-test-secret")
	encoded := EncodeCompactionContent("摘要正文")

	decoded, ok := DecodeCompactionContent(encoded)
	require.True(t, ok)
	assert.Equal(t, "摘要正文", decoded)
}

// sealBody decodes a valid blob's sealed body, so the tests below can rewrite
// one byte of it and exercise the cipher rather than the base64 decoder.
func sealBody(t *testing.T, blob string) []byte {
	t.Helper()
	body, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(blob, CompactionContentPrefix))
	require.NoError(t, err)
	return body
}

func reencode(sealed []byte) string {
	return CompactionContentPrefix + base64.StdEncoding.EncodeToString(sealed)
}

// TestDecodeCompactionContentRejectsTamperedCiphertext flips a byte of the
// ciphertext, leaving the tag as it was: the GCM tag no longer matches and the
// blob must not open.
func TestDecodeCompactionContentRejectsTamperedCiphertext(t *testing.T) {
	t.Setenv(compactionSecretEnv, "compaction-test-secret")
	sealed := sealBody(t, EncodeCompactionContent("原始摘要"))
	// The layout is nonce || ciphertext || tag, so the byte before the tag is
	// the last ciphertext byte.
	sealed[len(sealed)-17] ^= 0xff

	_, ok := DecodeCompactionContent(reencode(sealed))
	assert.False(t, ok, "a tampered ciphertext must not open")
}

// TestDecodeCompactionContentRejectsTamperedTag flips a byte inside the tag.
func TestDecodeCompactionContentRejectsTamperedTag(t *testing.T) {
	t.Setenv(compactionSecretEnv, "compaction-test-secret")
	sealed := sealBody(t, EncodeCompactionContent("原始摘要"))
	sealed[len(sealed)-1] ^= 0x01

	_, ok := DecodeCompactionContent(reencode(sealed))
	assert.False(t, ok, "a tampered tag must not open")
}

// TestDecodeCompactionContentRejectsTamperedNonce flips a byte of the nonce. The
// nonce is authenticated through the tag, so the blob must not open with a key
// that never sealed it.
func TestDecodeCompactionContentRejectsTamperedNonce(t *testing.T) {
	t.Setenv(compactionSecretEnv, "compaction-test-secret")
	sealed := sealBody(t, EncodeCompactionContent("原始摘要"))
	sealed[0] ^= 0x01

	_, ok := DecodeCompactionContent(reencode(sealed))
	assert.False(t, ok, "a tampered nonce must not open")
}

// TestDecodeCompactionContentRejectsTruncatedBlob drops the tag, leaving a body
// that is too short to authenticate.
func TestDecodeCompactionContentRejectsTruncatedBlob(t *testing.T) {
	t.Setenv(compactionSecretEnv, "compaction-test-secret")
	sealed := sealBody(t, EncodeCompactionContent("原始摘要"))

	for name, body := range map[string][]byte{
		"empty":              {},
		"shorter than nonce": sealed[:8],
		"nonce only":         sealed[:12],
		"tag dropped":        sealed[:len(sealed)-16],
	} {
		t.Run(name, func(t *testing.T) {
			_, ok := DecodeCompactionContent(reencode(body))
			assert.False(t, ok, "a truncated blob must not open")
		})
	}
}

// TestDecodeCompactionContentRejectsAnotherSecret pins that the key, not the
// shape of the blob, decides whether it opens.
func TestDecodeCompactionContentRejectsAnotherSecret(t *testing.T) {
	t.Setenv(compactionSecretEnv, "deployment-a")
	encoded := EncodeCompactionContent("摘要正文")

	t.Setenv(compactionSecretEnv, "deployment-b")
	_, ok := DecodeCompactionContent(encoded)
	assert.False(t, ok, "a blob sealed by another deployment must not open")
}

// TestDecodeCompactionContentWithoutSecretRefusesBlob pins the other side of the
// degenerate case: a host with no key cannot open an encrypted blob.
func TestDecodeCompactionContentWithoutSecretRefusesBlob(t *testing.T) {
	t.Setenv(compactionSecretEnv, "compaction-test-secret")
	encoded := EncodeCompactionContent("摘要正文")

	t.Setenv(compactionSecretEnv, "")
	_, ok := DecodeCompactionContent(encoded)
	assert.False(t, ok, "a host with no key cannot open a blob it did not seal")
}

// TestLegacyCompactionContentIsReadDuringTheTransition pins the compatibility
// rule: the unencrypted blob a client already holds keeps being read, whichever
// side of the upgrade the host is on, while nothing writes it any more. Reading
// one is logged, so an operator can watch the old format drain.
func TestLegacyCompactionContentIsReadDuringTheTransition(t *testing.T) {
	legacy := LegacyCompactionContentPrefix + base64.StdEncoding.EncodeToString([]byte("旧版摘要"))

	for name, secret := range map[string]string{
		"host without secret": "",
		"host with secret":    "compaction-test-secret",
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(compactionSecretEnv, secret)
			drainInfoLog()
			decoded, ok := DecodeCompactionContent(legacy)
			require.True(t, ok, "a client still holds this blob and must not lose its history")
			assert.Equal(t, "旧版摘要", decoded)

			logged := drainInfoLog()
			require.Len(t, logged, 1, "reading a legacy blob must say so once")
			assert.Contains(t, logged[0], "responses_compaction_item_legacy")
		})
	}
}

// infoLog collects what the codec reports through the kit's info hook. The hook
// is installed once for the package, because the kit has no setter to remove it.
var infoLog struct {
	sync.Mutex
	messages []string
}

func drainInfoLog() []string {
	infoLog.Lock()
	defer infoLog.Unlock()
	messages := infoLog.messages
	infoLog.messages = nil
	return messages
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

// TestExpandResponsesInputRefusesUnreadableBlob pins the 400 rule: a blob that
// claims to be this gateway's and cannot be opened aborts the request instead of
// being dropped. Dropping it would leave the upstream an empty context, because
// a remotely compacted conversation carries its whole history in that one item.
func TestExpandResponsesInputRefusesUnreadableBlob(t *testing.T) {
	t.Setenv(compactionSecretEnv, "compaction-test-secret")
	sealed := sealBody(t, EncodeCompactionContent("原始摘要"))
	sealed[len(sealed)-1] ^= 0xff

	for name, blob := range map[string]string{
		"not base64":          CompactionContentPrefix + "not-base64!!",
		"tampered ciphertext": reencode(sealed),
		"too short for nonce": CompactionContentPrefix + base64.StdEncoding.EncodeToString([]byte{1, 2, 3}),
	} {
		t.Run(name, func(t *testing.T) {
			raw := `[{"type":"compaction","id":"cmp_1","encrypted_content":` + mustQuote(t, blob) + `}]`
			_, _, err := ExpandResponsesInput(json.RawMessage(raw))
			require.ErrorIs(t, err, ErrCompactionContentUnreadable)

			// A converter reading the items directly must refuse it too, so a
			// body that bypassed the HTTP validator cannot lose the summary.
			_, _, err = ResponsesInputItems(json.RawMessage(raw))
			require.ErrorIs(t, err, ErrCompactionContentUnreadable)
		})
	}
}

// TestExpandResponsesInputRefusesBlobFromAnotherDeployment is the multi-replica
// case the 400 exists for: a blob sealed under a different CRYPTO_SECRET must
// fail loudly rather than arrive upstream as a lost history.
func TestExpandResponsesInputRefusesBlobFromAnotherDeployment(t *testing.T) {
	t.Setenv(compactionSecretEnv, "deployment-a")
	blob := EncodeCompactionContent("另一副本加密的摘要")

	t.Setenv(compactionSecretEnv, "deployment-b")
	raw := `[{"type":"compaction","encrypted_content":` + mustQuote(t, blob) + `}]`
	_, _, err := ExpandResponsesInput(json.RawMessage(raw))
	require.ErrorIs(t, err, ErrCompactionContentUnreadable)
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
