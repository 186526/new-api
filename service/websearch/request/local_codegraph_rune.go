package request

import (
	"strings"
	"unicode"
)

// localQuotesAt reports whether the character at index opens a one-line string.
// A quote is a string only where the language puts nothing else there: Rust
// writes a lifetime `'a` with the same character, and Python alone among these
// languages writes an apostrophe inside a word.
func localQuotesAt(chars []rune, at int, style localSourceStyle) bool {
	character := chars[at]
	if !containsLocalRune(style.quotes, character) {
		return false
	}
	if character != '\'' {
		return true
	}
	if style.lifetimeQuotes {
		return localCharLiteralAt(chars, at)
	}
	if style.wordApostrophes && at > 0 && at+1 < len(chars) &&
		localWordRune(chars[at-1]) && localWordRune(chars[at+1]) {
		return false
	}
	return true
}

// localCharLiteralAt reports whether the apostrophe at index opens a character
// literal rather than a Rust lifetime. A literal holds one character or one
// escape and then closes: `'{'`, `'\n'`. A lifetime holds a name and no closing
// quote, and is code.
func localCharLiteralAt(chars []rune, at int) bool {
	if at+1 >= len(chars) {
		return false
	}
	if chars[at+1] == '\\' {
		return true
	}
	return at+2 < len(chars) && chars[at+2] == '\''
}

// localSpanningDelimiter reports the multi-line string delimiter a line starts
// with. The longest match wins, so a language with both a triple and a single
// quote form reads the triple one.
func localSpanningDelimiter(chars []rune, at int, delimiters []string) string {
	longest := ""
	for _, delimiter := range delimiters {
		if delimiter != "" && hasLocalRunePrefix(chars, at, delimiter) && len(delimiter) > len(longest) {
			longest = delimiter
		}
	}
	return longest
}

// hasLocalRunePrefix reports whether the characters at index begin with text.
func hasLocalRunePrefix(chars []rune, at int, text string) bool {
	index := at
	for _, character := range text {
		if index >= len(chars) || chars[index] != character {
			return false
		}
		index++
	}
	return true
}

// containsLocalRune reports whether one character is in a set of quote characters.
func containsLocalRune(set string, character rune) bool {
	return strings.ContainsRune(set, character)
}

// localWordRune reports whether a character is part of a word, which is where an
// apostrophe is punctuation rather than the start of a string.
func localWordRune(character rune) bool {
	switch {
	case character == '_', character >= '0' && character <= '9':
		return true
	case character >= 'a' && character <= 'z', character >= 'A' && character <= 'Z':
		return true
	case character > 0x7f:
		return !localIsSpace(character)
	}
	return false
}

// localIsSpace reports whether a character separates words.
func localIsSpace(character rune) bool {
	return unicode.IsSpace(character)
}
