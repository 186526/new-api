package service

import (
	"encoding/base64"
	"errors"
	"image"
	"strings"
)

// Keep the decoding error for diagnostics while distinguishing client input
// from storage failures and upstream transport errors.
type mediaInputError struct{ error }

func (e mediaInputError) Unwrap() error { return e.error }

func IsMediaInputError(err error) bool {
	var input mediaInputError
	return errors.As(err, &input)
}

func splitBase64Data(raw string) (payload, mimeType string) {
	raw = strings.TrimSpace(raw)
	if header, payload, ok := strings.Cut(raw, ","); ok && strings.HasPrefix(header, "data:") {
		mimeType, _, _ = strings.Cut(header[len("data:"):], ";")
		return strings.TrimSpace(payload), mimeType
	}
	return raw, ""
}

// NormalizeBase64Data validates inline data without allocating a second copy of
// a standard payload. Only URL-safe characters, line breaks and padding change.
func NormalizeBase64Data(raw string) (string, error) {
	data, _ := splitBase64Data(raw)
	if strings.ContainsAny(data, "\r\n") {
		data = strings.ReplaceAll(strings.ReplaceAll(data, "\r", ""), "\n", "")
	}
	if data == "" {
		return "", mediaInputError{errors.New("base64 string is empty")}
	}
	urlSafe, standard := false, false
	body := strings.TrimRight(data, "=")
	for i := 0; i < len(body); i++ {
		ch := body[i]
		switch {
		case ch >= 'A' && ch <= 'Z', ch >= 'a' && ch <= 'z', ch >= '0' && ch <= '9':
		case ch == '-' || ch == '_':
			urlSafe = true
		case ch == '+' || ch == '/':
			standard = true
		default:
			return "", mediaInputError{base64.CorruptInputError(i)}
		}
		if urlSafe && standard {
			return "", mediaInputError{base64.CorruptInputError(i)}
		}
	}
	padding := (-len(body)) & 3
	if padding == 3 || (len(body) != len(data) && len(data)-len(body) != padding) {
		return "", mediaInputError{base64.CorruptInputError(len(body))}
	}
	if urlSafe {
		data = urlAlphabet.Replace(data)
	}
	if padding > 0 && len(data) == len(body) {
		data += "=="[:padding]
	}
	return data, nil
}

var urlAlphabet = strings.NewReplacer("-", "+", "_", "/")

func decodeBase64Payload(raw string) ([]byte, string, error) {
	normalized, err := NormalizeBase64Data(raw)
	if err != nil {
		return nil, "", err
	}
	decoded, err := base64.StdEncoding.DecodeString(normalized)
	if err != nil {
		return nil, "", mediaInputError{err}
	}
	return decoded, normalized, nil
}

// NormalizeInlineMedia checks image headers even when the model has a fixed
// media price. Stream the header so a standard payload needs no decoded copy.
func NormalizeInlineMedia(raw, mime string) (string, error) {
	payload, declared := splitBase64Data(raw)
	normalized, err := NormalizeBase64Data(payload)
	if err != nil {
		return "", err
	}
	if !isImageMedia(mime) && !isImageMedia(declared) {
		return normalized, nil
	}
	decoder := base64.NewDecoder(base64.StdEncoding, strings.NewReader(normalized))
	if _, _, err := image.DecodeConfig(decoder); err == nil {
		return normalized, nil
	}
	// HEIF and HEIC dimensions may be in a later ISOBMFF box.
	if _, _, _, err := DecodeBase64ImageData(normalized); err != nil {
		return "", err
	}
	return normalized, nil
}

func isImageMedia(mime string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(mime)), "image/")
}
