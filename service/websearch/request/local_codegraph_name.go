package request

import (
	"strings"
	"unicode"
)

// localDeclarationAt reads the declaration a line starts with. The keywords come
// from the language's rules; the name is the identifier after the keyword, with a
// Go receiver folded into it.
func localDeclarationAt(code string, rules localScanRules) (kind, name string, ok bool) {
	trimmed := strings.TrimLeft(code, " \t")
	if trimmed == "" {
		return "", "", false
	}
	if rules.parenFunctions {
		if name, found := localParenFunctionName(trimmed); found {
			return "function", name, true
		}
	}
	for {
		word := localLeadingWord(trimmed)
		if !localScanModifiers[word] {
			break
		}
		trimmed = strings.TrimLeft(trimmed[len(word):], " \t")
	}
	keyword := localLeadingWord(trimmed)
	kind, ok = rules.keywords[keyword]
	if !ok {
		return "", "", false
	}
	rest := strings.TrimLeft(trimmed[len(keyword):], " \t")
	receiver := ""
	if keyword == "func" || keyword == "fn" {
		// A Go method names its receiver before its own name: func (s *Server) Serve().
		// The receiver's type is part of what the declaration is called, because a
		// file has one Serve per type and the outline has to tell them apart.
		if strings.HasPrefix(rest, "(") {
			if end := localMatchingParen(rest); end >= 0 {
				receiver = localReceiverType(rest[1:end])
				rest = strings.TrimLeft(rest[end+1:], " \t")
			}
		}
	}
	if index := strings.IndexByte(rest, '{'); index >= 0 {
		rest = strings.TrimSpace(rest[:index])
	}
	if kind == "impl" {
		// An impl names its target whole: impl Foo for Bar.
		if rest != "" {
			return kind, rest, true
		}
	}
	name = localLeadingName(rest)
	if name == "" {
		name = kind
	}
	if receiver != "" {
		name = receiver + "." + name
	}
	return kind, name, true
}

// localReceiverType reads the type a method is declared on: `s *Server` and
// `Server` both name Server, and a generic `s *Store[T]` names Store.
func localReceiverType(text string) string {
	fields := strings.Fields(text)
	if len(fields) == 0 {
		return ""
	}
	last := strings.TrimLeft(fields[len(fields)-1], "*&")
	if index := strings.IndexByte(last, '['); index >= 0 {
		last = last[:index]
	}
	return strings.TrimRight(last, "]")
}

// localLeadingWord reads the identifier a line starts with.
func localLeadingWord(text string) string {
	end := 0
	for end < len(text) {
		character := rune(text[end])
		if character == '_' || unicode.IsLetter(character) || unicode.IsDigit(character) {
			end++
			continue
		}
		break
	}
	return text[:end]
}

// localLeadingName reads a declaration's name, which is an identifier, possibly
// dotted or namespaced. A trailing colon is the block's separator rather than
// part of the name: Python writes `class Store:`.
func localLeadingName(text string) string {
	end := 0
	for end < len(text) {
		character := rune(text[end])
		if character == '_' || character == '.' || character == '#' || character == ':' ||
			unicode.IsLetter(character) || unicode.IsDigit(character) {
			end++
			continue
		}
		break
	}
	return strings.TrimRight(text[:end], ":")
}

// localMatchingParen reports the index of the parenthesis closing the one at the
// start of text, or -1 when it is not closed on this line.
func localMatchingParen(text string) int {
	depth := 0
	for index, character := range text {
		switch character {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return index
			}
		}
	}
	return -1
}

// localParenFunctionName reads the `name() {` form a shell script declares a
// function with. The keyword form is read by the keyword table.
func localParenFunctionName(text string) (string, bool) {
	name := localLeadingWord(text)
	if name == "" || name == "function" {
		return "", false
	}
	rest := strings.TrimLeft(text[len(name):], " \t")
	if !strings.HasPrefix(rest, "()") {
		return "", false
	}
	rest = strings.TrimLeft(rest[2:], " \t")
	if rest == "" || strings.HasPrefix(rest, "{") {
		return name, true
	}
	return "", false
}
