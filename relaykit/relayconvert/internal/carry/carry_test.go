package carry

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testSecret = "0123456789abcdef-carry-test-secret"

func newTestKeyring(t *testing.T, keyID string) *Keyring {
	t.Helper()
	keyring, err := NewKeyring(keyID, []byte(testSecret))
	require.NoError(t, err)
	return keyring
}

func textBlock(text string) dto.ClaudeMediaMessage {
	return dto.ClaudeMediaMessage{Type: "text", Text: &text}
}

func blockMessage(role string, blocks ...dto.ClaudeMediaMessage) dto.ClaudeMessage {
	return dto.ClaudeMessage{Role: role, Content: blocks}
}

func TestSealOpenRoundTrip(t *testing.T) {
	keyring := newTestKeyring(t, "k1")
	envelope := Envelope{
		Source:     "gemini",
		Target:     "claude",
		Turn:       TurnDigest(nil),
		Signatures: map[string]string{"call_1": "sig"},
		Reasoning:  []json.RawMessage{json.RawMessage(`{"type":"thought"}`)},
	}
	sealed, err := keyring.Seal(envelope)
	require.NoError(t, err)
	assert.True(t, IsCarrier(sealed))

	opened, ok := keyring.Open(sealed)
	require.True(t, ok)
	assert.Equal(t, ReasonEnvelopeVersion, opened.Version)
	assert.Equal(t, "k1", opened.KeyID)
	assert.Equal(t, "gemini", opened.Source)
	assert.Equal(t, "claude", opened.Target)
	assert.Equal(t, envelope.Signatures, opened.Signatures)
	assert.Len(t, opened.Reasoning, 1)
}

func TestSealKeepsACallerSuppliedKeyID(t *testing.T) {
	keyring := newTestKeyring(t, "current")
	sealed, err := keyring.Seal(Envelope{KeyID: "old", Source: "a", Target: "b"})
	require.NoError(t, err)
	opened, ok := keyring.Open(sealed)
	require.True(t, ok)
	assert.Equal(t, "old", opened.KeyID)
}

func TestOpenRejectsHostileInput(t *testing.T) {
	keyring := newTestKeyring(t, "k1")
	sealed, err := keyring.Seal(Envelope{Source: "a"})
	require.NoError(t, err)

	tampered := []byte(sealed[len(Prefix):])
	tampered[len(tampered)-2] ^= 0x01
	tamperedValue := Prefix + string(tampered)

	cases := map[string]string{
		"plain text":       "hello",
		"prefix only":      Prefix,
		"bad base64":       Prefix + "!!!not-base64",
		"short ciphertext": Prefix + base64.RawURLEncoding.EncodeToString([]byte{1, 2, 3}),
		"tampered cipher":  tamperedValue,
		"other prefix":     "newapi:v1:" + sealed[len(Prefix):],
		"no prefix at all": sealed[len(Prefix):],
	}
	for name, value := range cases {
		t.Run(name, func(t *testing.T) {
			_, ok := keyring.Open(value)
			assert.False(t, ok)
		})
	}
}

func TestOpenWithAnotherKeyFails(t *testing.T) {
	first := newTestKeyring(t, "k1")
	second, err := NewKeyring("k2", []byte("another-secret-with-enough-length"))
	require.NoError(t, err)
	sealed, err := first.Seal(Envelope{Source: "a"})
	require.NoError(t, err)
	_, ok := second.Open(sealed)
	assert.False(t, ok)
}

func TestNewKeyringRejectsBadConfiguration(t *testing.T) {
	_, err := NewKeyring("", []byte(testSecret))
	assert.ErrorIs(t, err, ErrInvalidKey)
	_, err = NewKeyring("k1", []byte("short"))
	assert.ErrorIs(t, err, ErrInvalidKey)
}

func TestSealRefusesOversizedEnvelope(t *testing.T) {
	keyring := newTestKeyring(t, "k1")
	huge := json.RawMessage(`"` + strings.Repeat("x", 40*1024) + `"`)
	_, err := keyring.Seal(Envelope{Source: "a", Reasoning: []json.RawMessage{huge}})
	assert.ErrorIs(t, err, ErrTooLarge)
}

func TestTrimReasoningKeepsLatestTwo(t *testing.T) {
	keyring := newTestKeyring(t, "k1")
	envelope := Envelope{Reasoning: []json.RawMessage{
		json.RawMessage(`1`), json.RawMessage(`2`), json.RawMessage(`3`),
	}}
	trimmed := keyring.TrimReasoning(envelope, 0)
	require.Len(t, trimmed.Reasoning, 2)
	assert.JSONEq(t, `2`, string(trimmed.Reasoning[0]))
	assert.JSONEq(t, `3`, string(trimmed.Reasoning[1]))

	explicit := keyring.TrimReasoning(envelope, 1)
	require.Len(t, explicit.Reasoning, 1)
	assert.JSONEq(t, `3`, string(explicit.Reasoning[0]))

	untouched := keyring.TrimReasoning(Envelope{Reasoning: envelope.Reasoning[:1]}, 2)
	assert.Len(t, untouched.Reasoning, 1)
}

func TestTurnDigestStableAcrossMapOrdering(t *testing.T) {
	first := []dto.ClaudeMediaMessage{{Type: "tool_use", Id: "call_1", Name: "read", Input: map[string]any{"a": 1, "b": 2}}}
	second := []dto.ClaudeMediaMessage{{Type: "tool_use", Id: "call_1", Name: "read", Input: map[string]any{"b": 2, "a": 1}}}
	assert.Equal(t, TurnDigest(first), TurnDigest(second))
	assert.Len(t, TurnDigest(first), 16)
}

func TestTurnDigestChangesWithArgumentsOnly(t *testing.T) {
	base := TurnDigest([]dto.ClaudeMediaMessage{{Type: "tool_use", Id: "call_1", Name: "read", Input: map[string]any{"path": "a.go"}}})
	changed := TurnDigest([]dto.ClaudeMediaMessage{{Type: "tool_use", Id: "call_1", Name: "read", Input: map[string]any{"path": "b.go"}}})
	assert.NotEqual(t, base, changed)

	textEdited := []dto.ClaudeMediaMessage{textBlock("a different prompt")}
	otherText := []dto.ClaudeMediaMessage{textBlock("the prompt changed")}
	assert.Equal(t, TurnDigest(textEdited), TurnDigest(otherText))
}

func TestStripClaudeRemovesCarriersAndEmptyTurns(t *testing.T) {
	keyring := newTestKeyring(t, "k1")
	carrier, err := keyring.Seal(Envelope{Source: "gemini", Target: "claude"})
	require.NoError(t, err)

	messages := []dto.ClaudeMessage{
		blockMessage("assistant", dto.ClaudeMediaMessage{Type: redactedThinkingType, Data: carrier}),
		blockMessage("assistant",
			dto.ClaudeMediaMessage{Type: redactedThinkingType, Data: "upstream-native"},
			textBlock("kept"),
		),
		{Role: "user", Content: "string content " + carrier},
		blockMessage("user", dto.ClaudeMediaMessage{Type: "tool_result", ToolUseId: "x"}),
	}
	stripped := StripClaude(messages)
	require.Len(t, stripped, 3)
	keptBlocks, err := stripped[0].ParseContent()
	require.NoError(t, err)
	require.Len(t, keptBlocks, 2)
	assert.Equal(t, "upstream-native", keptBlocks[0].Data)
	assert.Equal(t, "kept", keptBlocks[1].GetText())
	assert.Equal(t, "string content "+carrier, stripped[1].Content)
	userBlocks, err := stripped[2].ParseContent()
	require.NoError(t, err)
	assert.Equal(t, "tool_result", userBlocks[0].Type)
}

func TestCarrierOfClaudeRedactedReturnsTheNewest(t *testing.T) {
	keyring := newTestKeyring(t, "k1")
	older, err := keyring.Seal(Envelope{Source: "gemini", Target: "claude", Turn: "older"})
	require.NoError(t, err)
	newer, err := keyring.Seal(Envelope{Source: "gemini", Target: "claude", Turn: "newer"})
	require.NoError(t, err)
	messages := []dto.ClaudeMessage{
		blockMessage("assistant", dto.ClaudeMediaMessage{Type: redactedThinkingType, Data: "native"}),
		blockMessage("assistant", dto.ClaudeMediaMessage{Type: redactedThinkingType, Data: older}),
		blockMessage("assistant", dto.ClaudeMediaMessage{Type: redactedThinkingType, Data: newer}),
	}
	found, ok := CarrierOfClaudeRedacted(messages)
	require.True(t, ok)
	assert.Equal(t, newer, found)

	first, ok := CarrierOfClaudeRedactedInOrder(messages)
	require.True(t, ok)
	assert.Equal(t, older, first)

	_, ok = CarrierOfClaudeRedacted(messages[:1])
	assert.False(t, ok)
}
