package dto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
)

// GatewayEnvelopePrefix marks a value this gateway sealed: newapi:v2:<base64>.
// The value is AES-256-GCM ciphertext under a key derived from CRYPTO_SECRET
// and the context name, with the context name bound as associated data, so a
// value sealed for one purpose cannot be opened as another. A value without
// the prefix belongs to the client or the upstream and is never read here.
const GatewayEnvelopePrefix = "newapi:v2:"

// SealGatewayEnvelope encrypts plain with a key derived from the gateway
// secret and the context name.
func SealGatewayEnvelope(secret string, context string, plain []byte) (string, error) {
	aead, err := gatewayEnvelopeAEAD(secret, context)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	sealed := aead.Seal(nonce, nonce, plain, []byte(context))
	return GatewayEnvelopePrefix + base64.RawURLEncoding.EncodeToString(sealed), nil
}

// OpenGatewayEnvelope decrypts a value written by SealGatewayEnvelope. It
// answers an error for a value without the prefix, so a caller can tell the
// gateway's own value from one it must leave alone.
func OpenGatewayEnvelope(secret string, context string, value string) ([]byte, error) {
	if len(value) < len(GatewayEnvelopePrefix) || value[:len(GatewayEnvelopePrefix)] != GatewayEnvelopePrefix {
		return nil, fmt.Errorf("not a gateway envelope")
	}
	raw, err := base64.RawURLEncoding.DecodeString(value[len(GatewayEnvelopePrefix):])
	if err != nil {
		return nil, err
	}
	aead, err := gatewayEnvelopeAEAD(secret, context)
	if err != nil {
		return nil, err
	}
	if len(raw) < aead.NonceSize() {
		return nil, errors.New("gateway envelope is truncated")
	}
	nonce, ciphertext := raw[:aead.NonceSize()], raw[aead.NonceSize():]
	return aead.Open(nil, nonce, ciphertext, []byte(context))
}

// IsGatewayEnvelope reports whether value carries the gateway prefix.
func IsGatewayEnvelope(value string) bool {
	return len(value) >= len(GatewayEnvelopePrefix) && value[:len(GatewayEnvelopePrefix)] == GatewayEnvelopePrefix
}

func gatewayEnvelopeAEAD(secret string, context string) (cipher.AEAD, error) {
	if secret == "" {
		return nil, errors.New("gateway secret is empty")
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("new-api gateway envelope v2:" + context))
	block, err := aes.NewCipher(mac.Sum(nil))
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}
