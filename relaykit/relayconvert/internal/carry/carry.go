// Package carry seals reasoning state that a protocol conversion would
// otherwise lose into a versioned, encrypted sidecar.
//
// Several protocols keep server-side reasoning state (Anthropic thinking
// signatures, Gemini thought signatures, OpenAI encrypted reasoning) that
// another protocol has no field for. A conversion can therefore not simply
// copy the state across; it has to park it somewhere the target protocol
// tolerates and read it back on the next turn. The sidecar below is that
// parking space: it is sealed with a key derived from CRYPTO_SECRET, it names
// the source and target protocol so a reader only uses it where it fits, and
// its prefix marks every value the gateway invented so the outbound boundary
// can strip it before a native upstream sees it.
package carry

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"strings"

	"github.com/186526/new-api/relaykit/dto"
)

// Prefix marks a carrier written by this gateway. It shares the versioned
// scheme of the compaction blob (relay/responses_compaction_chat.go) so an
// operator recognises both as gateway-made values.
const Prefix = "newapi:v2:"

// ReasonEnvelopeVersion is the only envelope version this package writes or
// reads. A future change bumps it so an old gateway does not misread the new
// layout.
const ReasonEnvelopeVersion = 1

// MaxCarrierBytes bounds one sealed carrier. Chat and Responses bodies travel
// through several buffers, and every history turn repeats its carrier, so a
// large blob multiplies across a conversation. Two rounds fit comfortably.
const MaxCarrierBytes = 32 * 1024

// DefaultReasoningRounds is how many recent reasoning entries travel. Older
// entries are dropped rather than replayed: the upstream only needs the state
// of the turn it is continuing.
const DefaultReasoningRounds = 2

// redactedThinkingType names the Claude block the gateway parks a carrier in:
// it is opaque to every other protocol, so a converted lane ignores it and a
// native lane is protected by StripClaude.
const redactedThinkingType = "redacted_thinking"

// minSecretBytes keeps a configuration mistake (an empty or placeholder
// secret) from producing a trivially guessable key.
const minSecretBytes = 16

// ErrTooLarge reports an envelope whose sealed form exceeds MaxCarrierBytes.
var ErrTooLarge = errors.New("carry: sealed carrier exceeds the size limit")

// ErrInvalidKey reports an unusable keyring key, such as an empty identifier
// or a secret shorter than 16 bytes.
var ErrInvalidKey = errors.New("carry: invalid keyring key")

// Envelope is the plaintext of a carrier.
//
// Turn is a digest of the turn's tool calls only. A client that edits its
// prompt text between turns must still find its reasoning state, and the tool
// calls it replays are the part a model's reasoning actually answers.
type Envelope struct {
	Version    int               `json:"v"`
	KeyID      string            `json:"kid"`
	Source     string            `json:"src"`
	Target     string            `json:"dst"`
	Turn       string            `json:"turn"`
	Signatures map[string]string `json:"sig,omitempty"`
	Reasoning  []json.RawMessage `json:"reason,omitempty"`
}

// Keyring seals and opens carriers with one key.
//
// KeyID travels in the plaintext envelope so an operator can tell which
// CRYPTO_SECRET sealed an old blob after a rotation; it is not used to pick a
// key, because only the current secret is configured.
type Keyring struct {
	id     string
	secret []byte
}

// NewKeyring builds a keyring from a CRYPTO_SECRET-derived identifier and the
// secret itself. The identifier must be non-empty and the secret at least 16
// bytes, so a missing configuration fails at startup instead of producing a
// key any reader could derive.
func NewKeyring(keyID string, secret []byte) (*Keyring, error) {
	if keyID == "" || len(secret) < minSecretBytes {
		return nil, ErrInvalidKey
	}
	key := sha256.Sum256(secret)
	return &Keyring{id: keyID, secret: key[:]}, nil
}

// ID returns the key identifier written into every sealed envelope.
func (k *Keyring) ID() string {
	return k.id
}

// Seal encrypts an envelope and returns Prefix followed by the raw URL-safe
// base64 of nonce||ciphertext.
//
// The version and key identifier are filled in here so every carrier states
// what wrote it. A carrier over MaxCarrierBytes is refused instead of being
// written into a body an upstream or client would truncate.
func (k *Keyring) Seal(envelope Envelope) (string, error) {
	envelope.Version = ReasonEnvelopeVersion
	if envelope.KeyID == "" {
		envelope.KeyID = k.id
	}
	plain, err := json.Marshal(envelope)
	if err != nil {
		return "", fmt.Errorf("carry: marshal envelope: %w", err)
	}
	block, err := aes.NewCipher(k.secret)
	if err != nil {
		return "", fmt.Errorf("carry: new cipher: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return "", fmt.Errorf("carry: new gcm: %w", err)
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", fmt.Errorf("carry: nonce: %w", err)
	}
	sealed := aead.Seal(nonce, nonce, plain, nil)
	if len(sealed) > MaxCarrierBytes {
		return "", ErrTooLarge
	}
	return Prefix + base64.RawURLEncoding.EncodeToString(sealed), nil
}

// Open decrypts a carrier. It reports false for any value that is not a
// carrier, does not decrypt with this key, or states another version, so a
// caller can fall back to the native field instead of failing a request.
func (k *Keyring) Open(value string) (Envelope, bool) {
	if !IsCarrier(value) || len(value)-len(Prefix) > base64.RawURLEncoding.EncodedLen(MaxCarrierBytes) {
		return Envelope{}, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(value[len(Prefix):])
	if err != nil {
		return Envelope{}, false
	}
	block, err := aes.NewCipher(k.secret)
	if err != nil {
		return Envelope{}, false
	}
	aead, err := cipher.NewGCM(block)
	if err != nil || len(raw) < aead.NonceSize() {
		return Envelope{}, false
	}
	nonce := raw[:aead.NonceSize()]
	plain, err := aead.Open(nil, nonce, raw[aead.NonceSize():], nil)
	if err != nil {
		return Envelope{}, false
	}
	var envelope Envelope
	if err := json.Unmarshal(plain, &envelope); err != nil {
		return Envelope{}, false
	}
	if envelope.Version != ReasonEnvelopeVersion {
		return Envelope{}, false
	}
	return envelope, true
}

// IsCarrier reports whether a value carries the gateway prefix.
func IsCarrier(value string) bool {
	return strings.HasPrefix(value, Prefix)
}

// TrimReasoning keeps only the latest rounds reasoning entries so a repeated
// carrier stays small. rounds <= 0 selects DefaultReasoningRounds.
func (k *Keyring) TrimReasoning(envelope Envelope, rounds int) Envelope {
	if rounds <= 0 {
		rounds = DefaultReasoningRounds
	}
	if len(envelope.Reasoning) <= rounds {
		return envelope
	}
	envelope.Reasoning = append([]json.RawMessage(nil), envelope.Reasoning[len(envelope.Reasoning)-rounds:]...)
	return envelope
}

// StripClaude removes every carrier from a Claude history before it reaches a
// native Anthropic, Bedrock, Vertex, Gemini or stateful Responses upstream.
//
// This is the hard outbound boundary: a carrier is gateway state that a native
// upstream would either reject or mistake for a real redacted_thinking block.
func StripClaude(messages []dto.ClaudeMessage) []dto.ClaudeMessage {
	stripped := make([]dto.ClaudeMessage, 0, len(messages))
	for _, message := range messages {
		cleaned, keep := stripCarrierBlocks(message)
		if keep {
			stripped = append(stripped, cleaned)
		}
	}
	return stripped
}

// CarrierOfClaudeRedacted returns the latest carrier found in a redacted_thinking
// block, so a reader can decode the sidecar the newest turn parked there. The
// history walks backwards because a carrier repeats on every assistant turn it
// trails, and the last one names the most recent reasoning state.
func CarrierOfClaudeRedacted(messages []dto.ClaudeMessage) (string, bool) {
	for index := len(messages) - 1; index >= 0; index-- {
		message := messages[index]
		for _, block := range claudeBlocks(message) {
			if block.Type == redactedThinkingType && IsCarrier(block.Data) {
				return block.Data, true
			}
		}
	}
	return "", false
}

// CarrierOfClaudeRedactedInOrder returns the first carrier in request order.
// It stays for callers that name the turn they mean; the newest state is read
// through CarrierOfClaudeRedacted.
func CarrierOfClaudeRedactedInOrder(messages []dto.ClaudeMessage) (string, bool) {
	for _, message := range messages {
		for _, block := range claudeBlocks(message) {
			if block.Type == redactedThinkingType && IsCarrier(block.Data) {
				return block.Data, true
			}
		}
	}
	return "", false
}

// CarrierOfChatDetails returns the carrier a Chat history holds in a
// reasoning_details entry of type reasoning.encrypted. The newest entry wins,
// because a repeated carrier names the most recent reasoning state.
func CarrierOfChatDetails(details json.RawMessage) (string, bool) {
	detailsList := detailList(details)
	for index := len(detailsList) - 1; index >= 0; index-- {
		detail := detailsList[index]
		if detail.Type != reasoningEncryptedType || !IsCarrier(detail.Data) {
			continue
		}
		return detail.Data, true
	}
	return "", false
}

// WriteChatDetails replaces the gateway carrier in a reasoning_details value
// with value and answers the encoded list. Every entry that is not a carrier
// keeps its bytes. It reports false when the list is not a JSON array, so a
// caller leaves a value it cannot read alone instead of rewriting it.
func WriteChatDetails(details json.RawMessage, value string) (json.RawMessage, bool) {
	var entries []json.RawMessage
	if err := json.Unmarshal(details, &entries); err != nil {
		return details, false
	}
	written := false
	for index, entry := range entries {
		detail, err := decodeDetail(entry)
		if err != nil || detail.Type != reasoningEncryptedType || !IsCarrier(detail.Data) {
			continue
		}
		entries[index] = encodeDetail(detail.Type, detail.ID, value)
		written = true
	}
	if !written {
		entries = append(entries, encodeDetail(reasoningEncryptedType, "", value))
	}
	encoded, err := json.Marshal(entries)
	if err != nil {
		return details, false
	}
	return encoded, true
}

// StripChatDetails removes the gateway carrier from a Chat reasoning_details
// value. A value that holds nothing else becomes nil, so the request to a
// native upstream carries no reasoning member at all.
func StripChatDetails(details json.RawMessage) json.RawMessage {
	var entries []json.RawMessage
	if err := json.Unmarshal(details, &entries); err != nil {
		return details
	}
	kept := make([]json.RawMessage, 0, len(entries))
	for _, entry := range entries {
		detail, err := decodeDetail(entry)
		if err == nil && detail.Type == reasoningEncryptedType && IsCarrier(detail.Data) {
			continue
		}
		kept = append(kept, entry)
	}
	if len(kept) == len(entries) {
		return details
	}
	if len(kept) == 0 {
		return nil
	}
	encoded, err := json.Marshal(kept)
	if err != nil {
		return details
	}
	return encoded
}

const reasoningEncryptedType = "reasoning.encrypted"

// reasoningDetail names the two members a carrier entry keeps. Every other
// member of the entry (a summary, an id of another type) is not needed to find
// the carrier again.
type reasoningDetail struct {
	Type string `json:"type"`
	Data string `json:"data"`
	ID   string `json:"id"`
}

func detailList(details json.RawMessage) []reasoningDetail {
	var entries []json.RawMessage
	if err := json.Unmarshal(details, &entries); err != nil {
		return nil
	}
	decoded := make([]reasoningDetail, 0, len(entries))
	for _, entry := range entries {
		detail, err := decodeDetail(entry)
		if err != nil {
			continue
		}
		decoded = append(decoded, detail)
	}
	return decoded
}

func decodeDetail(entry json.RawMessage) (reasoningDetail, error) {
	var detail reasoningDetail
	err := json.Unmarshal(entry, &detail)
	return detail, err
}

func encodeDetail(kind string, id string, data string) json.RawMessage {
	fields := map[string]string{"type": kind, "data": data}
	if id != "" {
		fields["id"] = id
	}
	encoded, _ := json.Marshal(fields)
	return encoded
}

// TurnDigest hashes the id, name and input of every tool call, in order. The
// same calls with differently ordered JSON keys produce the same digest, and
// any change of arguments produces a new one.
func TurnDigest(toolUses []dto.ClaudeMediaMessage) string {
	hasher := sha256.New()
	for _, toolUse := range toolUses {
		writeDigestPart(hasher, toolUse.Id)
		writeDigestPart(hasher, toolUse.Name)
		input, err := json.Marshal(toolUse.Input)
		if err != nil {
			input = nil
		}
		writeDigestPart(hasher, string(input))
	}
	return hex.EncodeToString(hasher.Sum(nil))[:16]
}

func writeDigestPart(hasher hash.Hash, part string) {
	hasher.Write([]byte(fmt.Sprintf("%d:", len(part))))
	hasher.Write([]byte(part))
}

func stripCarrierBlocks(message dto.ClaudeMessage) (dto.ClaudeMessage, bool) {
	if message.IsStringContent() {
		return message, true
	}
	blocks := claudeBlocks(message)
	if len(blocks) == 0 {
		return message, true
	}
	kept := make([]dto.ClaudeMediaMessage, 0, len(blocks))
	for _, block := range blocks {
		if block.Type == redactedThinkingType && IsCarrier(block.Data) {
			continue
		}
		kept = append(kept, block)
	}
	if len(kept) == len(blocks) {
		return message, true
	}
	if len(kept) == 0 {
		return message, false
	}
	message.Content = kept
	return message, true
}

func claudeBlocks(message dto.ClaudeMessage) []dto.ClaudeMediaMessage {
	blocks, err := message.ParseContent()
	if err != nil {
		return nil
	}
	return blocks
}
