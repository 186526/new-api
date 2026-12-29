package common

import (
	"errors"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"
)

// GeminiModelPath accepts decoded model names only. Escapes in a mapped name
// are ambiguous after a proxy normalizes the URL.
func GeminiModelPath(model string) (string, error) {
	segments := strings.Split(model, "/")
	for index, segment := range segments {
		if segment == "" || segment == "." || segment == ".." || !utf8.ValidString(segment) || strings.ContainsAny(segment, "\\?#%") || strings.IndexFunc(segment, invalidModelRune) >= 0 {
			return "", errors.New("invalid Gemini model path")
		}
		segments[index] = url.PathEscape(segment)
	}
	return strings.Join(segments, "/"), nil
}

func invalidModelRune(char rune) bool { return unicode.IsControl(char) || unicode.IsSpace(char) }
