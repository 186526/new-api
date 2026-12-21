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
	if index := localTopBraceIndex(rest); index >= 0 {
		rest = strings.TrimSpace(rest[:index])
	}
	if kind == "impl" {
		// An impl names its target whole: impl Foo for Bar. Its own generic
		// parameters stand before the target and are not part of its name.
		if strings.HasPrefix(rest, "<") {
			if end := localMatchingAngle(rest); end > 0 {
				rest = strings.TrimLeft(rest[end+1:], " \t")
			}
		}
		if rest != "" {
			return kind, rest, true
		}
	}
	name = localLeadingName(rest)
	if name == keyword || name == "" {
		// A declaration that names nothing keeps its kind alone: `namespace {` is
		// anonymous, and the outline writes one word rather than `namespace
		// namespace`. A C block's `typedef struct {` is the exception, because the
		// name it defines comes after the closing brace.
		name = ""
		if kind == "typedef" {
			name = keyword
		}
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
	for index, character := range text {
		if character != '_' && !unicode.IsLetter(character) && !unicode.IsDigit(character) {
			return text[:index]
		}
	}
	return text
}

// localDeclarationKindAt reports the kind of container a line opens, or "" for a
// line that opens none. It is localDeclarationAt without the receiver and the
// name, for a caller that only needs to know whether the line's colon writes a
// return type rather than an inheritance.
func localDeclarationKindAt(code string, rules localScanRules) string {
	trimmed := strings.TrimLeft(code, " \t")
	for {
		word := localLeadingWord(trimmed)
		if !localScanModifiers[word] {
			break
		}
		trimmed = strings.TrimLeft(trimmed[len(word):], " \t")
	}
	kind, ok := rules.keywords[localLeadingWord(trimmed)]
	if !ok || !rules.container[kind] {
		return ""
	}
	return kind
}

// localSignatureContinuesAbove reports whether the line above this one left a
// declaration unfinished, so that a colon on this line writes its return type:
// TypeScript wraps `render():` and the type that follows onto the next line.
//
// The colon has to close a parameter list. A label such as C++'s `public:` and a
// `case 1:` also end with the character, and reading either as a wrapped signature
// made the next line's last brace a body where the line's first brace opens the
// container the label sits in.
func localSignatureContinuesAbove(index int, masked []string) bool {
	if index == 0 {
		return false
	}
	above := strings.TrimRight(masked[index-1], " \t\r")
	if !strings.HasSuffix(above, ":") {
		return false
	}
	above = strings.TrimRight(above[:len(above)-1], " \t")
	return strings.HasSuffix(above, ")")
}

// localLeadingName reads a declaration's name, which is an identifier, possibly
// dotted or namespaced. A trailing colon is the block's separator rather than
// part of the name: Python writes `class Store:`.
func localLeadingName(text string) string {
	for index, character := range text {
		switch {
		case character == '_' || character == '.' || character == '#' || character == ':':
		case unicode.IsLetter(character), unicode.IsDigit(character):
		default:
			return strings.TrimRight(text[:index], ":")
		}
	}
	return strings.TrimRight(text, ":")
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

// localTopBraceIndex reports the index of the first brace outside parentheses
// and angle brackets, which is the one that opens the body rather than one
// belonging to a parameter's type.
func localTopBraceIndex(text string) int {
	parens, angles := 0, 0
	for index, character := range text {
		switch character {
		case '(', '[':
			parens++
		case ')', ']':
			if parens > 0 {
				parens--
			}
		case '<':
			angles++
		case '>':
			if angles > 0 {
				angles--
			}
		case '{':
			if parens == 0 && angles == 0 {
				return index
			}
		}
	}
	return -1
}

// localMatchingAngle reports the index of the angle bracket closing the one at
// the start of text, or -1 when it is not closed on this line.
func localMatchingAngle(text string) int {
	depth := 0
	for index, character := range text {
		switch character {
		case '<':
			depth++
		case '>':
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
