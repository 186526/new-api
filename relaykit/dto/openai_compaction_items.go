package dto

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"unicode/utf8"

	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
)

// CompactionContentPrefix marks a compaction blob this relay encrypted:
// newapi:v2:<base64(nonce||ciphertext||tag)>. The summary is AES-256-GCM
// ciphertext under a key derived from CRYPTO_SECRET. This is the gateway's own
// encryption: it is not the upstream's opaque encrypted_content, it is not
// OpenAI's server-side state, and only a gateway sharing the same CRYPTO_SECRET
// can open it. Any other encrypted_content value belongs to the upstream and is
// forwarded unchanged.
//
// What the encryption protects is the return path, not the answer: the compact
// envelope (relay/responses_compaction_chat.go) returns the same summary in a
// cleartext message item beside the blob, so a holder of the response can read
// it. When that blob comes back, the gateway proves it is resuming the
// conversation it compacted, and no other deployment can read it. Dropping the
// message item would make the blob confidential as well.
const CompactionContentPrefix = "newapi:v2:"

// LegacyCompactionContentPrefix is the blob released before the summary was
// encrypted: the bare base64 summary. It is read during the transition, because
// a client still holds those blobs in its own conversation history, and it is
// never written again.
const LegacyCompactionContentPrefix = "newapi:v1:"

// CompactionItemType is the Responses output item a compact endpoint returns for
// its summary.
const CompactionItemType = "compaction"

const (
	compactionItemIDPrefix = "cmp_"
	compactionItemIDBytes  = 16
	// compactionSecretEnv is the secret the host signs its other state with. The
	// kit is a separate module and cannot read the host's common.CryptoSecret, so
	// the deployment-level variable is the one value both sides agree on.
	compactionSecretEnv = "CRYPTO_SECRET"
	// compactionKeyDomain separates this key from every other use of the same
	// secret, so a later format change gets its own domain instead of reusing
	// this key.
	compactionKeyDomain = "compaction-v2:"
)

// ErrCompactionContentUnreadable reports a blob that claims to be this gateway's
// and cannot be opened: a different CRYPTO_SECRET, a rotated one, a tampered
// blob, or a host with no secret to open it at all. A request carrying one is
// refused rather than quietly losing the summary, because a remote-compaction
// client replaces its whole history with that single item, so dropping it hands
// the upstream an empty context and answers as if nothing were wrong.
var ErrCompactionContentUnreadable = errors.New("invalid compaction item: the encrypted summary cannot be read, which usually means the blob was tampered with or that CRYPTO_SECRET changed or differs between this gateway's replicas")

// EncodeCompactionContent encrypts a summary into the relay's own compaction
// blob. A host that configures no CRYPTO_SECRET has no key and writes the legacy
// blob instead; the server refuses to start without the variable, so a running
// deployment always encrypts.
//
// There is no fallback for a cipher that cannot be built: cipher.NewGCM only
// refuses in FIPS 140-only mode, and crypto/rand.Read never returns an error (it
// crashes the program instead). A fallback that wrote a plaintext blob on such a
// failure would turn a configuration mistake into a conversation stored in the
// clear, so the panic is the honest outcome.
func EncodeCompactionContent(summary string) string {
	key, ok := compactionKey()
	if !ok {
		return legacyCompactionContent(summary)
	}
	gcm, err := compactionCipher(key)
	if err != nil {
		panic("compaction encryption is unavailable: " + err.Error())
	}
	return CompactionContentPrefix + base64.StdEncoding.EncodeToString(sealCompactionSummary(gcm, summary))
}

func legacyCompactionContent(summary string) string {
	return LegacyCompactionContentPrefix + base64.StdEncoding.EncodeToString([]byte(summary))
}

// DecodeCompactionContent reads a blob this relay produced and reports whether it
// could be opened. ok is false for two different things: a blob that belongs to
// the upstream, which must be forwarded unchanged, and one this host cannot open,
// which must refuse the request. Every path that expands a Responses input uses
// decodeCompactionContentState and tells them apart, so nothing in this
// repository loses that distinction through this bool. An outside caller that
// needs it cannot get it from here and would need the state exported.
func DecodeCompactionContent(encrypted string) (summary string, ok bool) {
	summary, state := decodeCompactionContentState(encrypted)
	return summary, state == compactionContentDecoded
}

// compactionKey derives the AES-256 key from CRYPTO_SECRET, or reports that this
// host has no key to encrypt or decrypt with. The digest consumes the whole
// secret whatever its length, so no secret is silently clipped to 32 bytes.
func compactionKey() ([]byte, bool) {
	secret := os.Getenv(compactionSecretEnv)
	if secret == "" {
		return nil, false
	}
	digest := sha256.Sum256([]byte(compactionKeyDomain + secret))
	return digest[:], true
}

// compactionAssociatedData binds a ciphertext to the format that produced it, so
// a blob cannot be replayed as another version's blob.
var compactionAssociatedData = []byte(CompactionContentPrefix)

// compactionCipher builds the AEAD both directions use. The key is a 32-byte
// SHA-256 digest, so aes.NewCipher accepts it; cipher.NewGCM then only refuses
// in FIPS 140-only mode. Open treats any error here as "cannot read this blob",
// and EncodeCompactionContent panics rather than write an unencrypted one.
func compactionCipher(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// sealCompactionSummary writes nonce || ciphertext || tag, the layout
// cipher.AEAD.Open expects. crypto/rand.Read never returns an error; it crashes
// the program when the system source fails, so there is no error to handle.
func sealCompactionSummary(gcm cipher.AEAD, plaintext string) []byte {
	sealed := make([]byte, gcm.NonceSize(), gcm.NonceSize()+len(plaintext)+gcm.Overhead())
	rand.Read(sealed)
	return gcm.Seal(sealed, sealed, []byte(plaintext), compactionAssociatedData)
}

type compactionContentState int

const (
	// compactionContentNotLocal is an encrypted_content value this relay never
	// wrote: an upstream blob, which is forwarded unchanged.
	compactionContentNotLocal compactionContentState = iota
	compactionContentDecoded
	// compactionContentUnreadable is a blob that claims to be this relay's and
	// cannot be opened. It must reach the client as an error, never be dropped.
	compactionContentUnreadable
)

func decodeCompactionContentState(encrypted string) (string, compactionContentState) {
	if payload, found := strings.CutPrefix(encrypted, CompactionContentPrefix); found {
		return openCompactionContent(payload)
	}
	if encoded, found := strings.CutPrefix(encrypted, LegacyCompactionContentPrefix); found {
		return openLegacyCompactionContent(encoded)
	}
	return "", compactionContentNotLocal
}

func openCompactionContent(payload string) (string, compactionContentState) {
	key, ok := compactionKey()
	if !ok {
		return "", compactionContentUnreadable
	}
	sealed, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		return "", compactionContentUnreadable
	}
	gcm, err := compactionCipher(key)
	if err != nil {
		return "", compactionContentUnreadable
	}
	// A blob shorter than nonce plus tag is not one this gateway wrote, and Open
	// would index past it.
	if len(sealed) < gcm.NonceSize()+gcm.Overhead() {
		return "", compactionContentUnreadable
	}
	nonce, ciphertext := sealed[:gcm.NonceSize()], sealed[gcm.NonceSize():]
	plaintext, err := gcm.Open(nil, nonce, ciphertext, compactionAssociatedData)
	if err != nil {
		// A wrong key, a tampered body and a tampered tag all land here, and GCM
		// makes them indistinguishable on purpose: the caller only learns it
		// cannot read the blob.
		return "", compactionContentUnreadable
	}
	return string(plaintext), compactionContentDecoded
}

// openLegacyCompactionContent reads the blob written before encryption existed.
// It is unauthenticated, so this is a transition-only path: it accepts the
// summary the client already holds and says out loud that a better blob exists.
// A host with a key still accepts it, because the only alternative is breaking
// every conversation started before the upgrade.
func openLegacyCompactionContent(encoded string) (string, compactionContentState) {
	decoded, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return "", compactionContentUnreadable
	}
	kitutil.LogInfo("responses_compaction_item_legacy: an unencrypted newapi:v1 compaction blob was read; new responses write newapi:v2 encrypted blobs")
	return string(decoded), compactionContentDecoded
}

// NewCompactionItemID is the id a compact response shares between its message
// and its compaction item.
func NewCompactionItemID() string {
	var raw [compactionItemIDBytes]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return compactionItemIDPrefix
	}
	return compactionItemIDPrefix + hex.EncodeToString(raw[:])
}

// ExpandResponsesInput replaces every compaction item this relay produced with
// the summary it carries, so a converter that reads messages sees the text. A
// blob that is not ours is forwarded unchanged. A blob that claims to be ours
// and cannot be opened aborts the request with ErrCompactionContentUnreadable
// instead of being dropped: the compaction item is the entire history of a
// remotely compacted conversation, so losing it silently would hand the upstream
// an empty context. When a readable message already carries the same summary the
// compaction item is dropped instead of duplicated. changed reports whether the
// returned bytes differ from raw.
func ExpandResponsesInput(raw json.RawMessage) (json.RawMessage, bool, error) {
	if !isJSONArray(raw) {
		return raw, false, nil
	}
	items, changed, err := ResponsesInputItems(raw)
	if err != nil {
		return nil, false, err
	}
	if !changed {
		return raw, false, nil
	}
	encoded, err := json.Marshal(items)
	if err != nil {
		return nil, false, fmt.Errorf("failed to encode expanded responses input: %w", err)
	}
	return encoded, true, nil
}

// ResponsesInputItems decodes a Responses input array and replaces every
// compaction item this relay produced with the summary message
// ExpandResponsesInput writes. A converter that reads the items uses this
// rather than expanding the bytes and decoding them again. changed reports
// whether the items differ from the array as received. An item this relay wrote
// but cannot open is returned as ErrCompactionContentUnreadable.
func ResponsesInputItems(raw json.RawMessage) ([]map[string]any, bool, error) {
	var items []map[string]any
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, false, fmt.Errorf("invalid responses input array: %w", err)
	}
	return ExpandResponsesItems(items)
}

// ExpandResponsesItems accepts the same immutable maps already decoded by the
// tool classifier. Only the result slice and local summary messages are new.
func ExpandResponsesItems(items []map[string]any) ([]map[string]any, bool, error) {
	existing := ""
	existingCollected := false
	inserted := make(map[string]bool, 2)
	expanded := make([]map[string]any, 0, len(items))
	changed := false
	for _, item := range items {
		encrypted, isCompaction := compactionContent(item)
		if !isCompaction {
			expanded = append(expanded, item)
			continue
		}
		summary, state := decodeCompactionContentState(encrypted)
		switch state {
		case compactionContentNotLocal:
			expanded = append(expanded, item)
			continue
		case compactionContentUnreadable:
			return nil, false, ErrCompactionContentUnreadable
		case compactionContentDecoded:
		}
		if !existingCollected {
			// Whether the summary is already spelled out decides whether the item
			// is duplicated, so the readable text is only collected once a
			// compaction item is there to need it.
			existing = readableResponsesText(items)
			existingCollected = true
		}
		// The readable text of the input is already repaired the way JSON writes
		// it, so the comparison and the dedupe key must use the repaired summary
		// too: a raw byte that is not UTF-8 would otherwise never match the text
		// it was written as, and the summary would be read twice.
		text := compactSummaryText(summary)
		trimmed := strings.TrimSpace(text)
		// An empty summary carries nothing a model can read, and a summary the
		// input already spells out in a message would be read twice.
		if trimmed == "" || strings.Contains(existing, text) || inserted[text] {
			changed = true
			continue
		}
		inserted[text] = true
		expanded = append(expanded, compactionSummaryMessage(text))
		changed = true
	}
	if !changed {
		return items, false, nil
	}
	return expanded, true, nil
}

func readableResponsesText(items []map[string]any) string {
	var text strings.Builder
	for _, item := range items {
		text.WriteString(responsesItemText(item))
	}
	return text.String()
}

func isJSONArray(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) > 0 && trimmed[0] == '['
}

// compactionContent reports the encrypted_content of a compaction item.
func compactionContent(item map[string]any) (string, bool) {
	itemType, _ := item["type"].(string)
	if strings.TrimSpace(itemType) != CompactionItemType {
		return "", false
	}
	encrypted, _ := item["encrypted_content"].(string)
	return encrypted, true
}

func compactionSummaryMessage(summary string) map[string]any {
	return map[string]any{
		"type": "message",
		"role": "user",
		"content": []any{
			map[string]any{"type": "input_text", "text": compactSummaryText(summary)},
		},
	}
}

// compactSummaryText repairs a summary whose bytes are not valid UTF-8 the way
// encoding/json writes the same string: each invalid byte becomes U+FFFD. The
// expanded input used to travel through JSON, which repaired the bytes on the
// way, so a caller reading the items directly must see the same text instead of
// a string that is not valid UTF-8.
func compactSummaryText(summary string) string {
	if utf8.ValidString(summary) {
		return summary
	}
	return string([]rune(summary))
}

// responsesItemText concatenates the readable text of one Responses input item.
func responsesItemText(item map[string]any) string {
	switch content := item["content"].(type) {
	case string:
		return content
	case []any:
		var text strings.Builder
		for _, part := range content {
			partMap, ok := part.(map[string]any)
			if !ok {
				continue
			}
			partType, _ := partMap["type"].(string)
			switch partType {
			case "input_text", "output_text", "text":
				value, _ := partMap["text"].(string)
				text.WriteString(value)
			}
		}
		return text.String()
	}
	return ""
}
