// Package geminicache keeps one explicit Gemini cachedContents resource per
// conversation prefix. A Gemini request may name a cached resource instead of
// resending the history it covers; the gateway creates that resource from the
// prefix the first time and writes its name back into later requests that share
// the same prefix.
package geminicache

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/relaykit/dto"
)

// PrefixKey identifies one cacheable prefix: the channel, the model, and the
// messages before the first turn that changes. Only the prefix's own bytes are
// hashed, so two conversations that share their opening and diverge later share
// the cached resource.
func PrefixKey(channelID int, model string, contents []dto.GeminiChatContent) string {
	return KeyFromDigest(channelID, model, PrefixDigest(model, contents))
}

// PrefixKeyWithInstruction includes the system instruction in the digest. The
// instruction is part of the cached resource, so it must not be omitted from
// the key shared by Create and Lookup.
func PrefixKeyWithInstruction(channelID int, model string, instruction *dto.GeminiChatContent, contents []dto.GeminiChatContent) string {
	return KeyFromDigest(channelID, model, PrefixDigestWithInstruction(model, instruction, contents))
}

// KeyFromDigest builds the Redis key of the resource.
func KeyFromDigest(channelID int, model string, digest string) string {
	return fmt.Sprintf("newapi:gemini_cache:%d:%s:%s", channelID, strings.TrimSpace(model), digest)
}

// MinimumTokens answers the smallest prefix a model caches explicitly. A model
// outside the table answers zero, which means the feature never applies.
func MinimumTokens(model string) int {
	name := strings.ToLower(strings.TrimSpace(model))
	switch {
	case strings.HasPrefix(name, "gemini-2.5") || strings.Contains(name, "gemini-2.5"):
		return 1024
	case strings.HasPrefix(name, "gemini-3") || strings.Contains(name, "gemini-3"):
		return 4096
	default:
		return 0
	}
}

// encodeContent serializes one message with the same member order for every
// request. PrefixKey uses the bytes instead of hashing Go's map iteration order,
// which would otherwise give the same function call different keys.
func encodeContent(content dto.GeminiChatContent) ([]byte, error) {
	encoded, err := json.Marshal(content)
	if err != nil {
		return nil, fmt.Errorf("encode Gemini prefix content: %w", err)
	}
	return encoded, nil
}

// PrefixDigest returns the digest segment shared by PrefixKey and Lookup.
func PrefixDigest(model string, contents []dto.GeminiChatContent) string {
	return PrefixDigestWithInstruction(model, nil, contents)
}

// PrefixDigestWithInstruction returns the digest segment for contents together
// with an optional system instruction. A nil instruction preserves the digest
// produced by PrefixDigest.
func PrefixDigestWithInstruction(model string, instruction *dto.GeminiChatContent, contents []dto.GeminiChatContent) string {
	hasher := sha256.New()
	_, _ = hasher.Write([]byte(strings.TrimSpace(model)))
	if instruction != nil {
		encoded, err := encodeContent(*instruction)
		if err == nil {
			_, _ = hasher.Write([]byte{1})
			_, _ = hasher.Write(encoded)
		}
	}
	for _, content := range contents {
		writeContentDigest(hasher, content)
	}
	return hex.EncodeToString(hasher.Sum(nil))
}

type digestWriter interface {
	Write([]byte) (int, error)
}

func writeContentDigest(writer digestWriter, content dto.GeminiChatContent) {
	encoded, err := encodeContent(content)
	if err != nil {
		return
	}
	_, _ = writer.Write([]byte{0})
	_, _ = writer.Write(encoded)
}
