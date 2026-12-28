package request

import "strings"

// Shell braces are reserved words only at the start of a command. Counting all
// braces would let a literal argument or a parameter expansion close a function.
func localShellSymbols(content string, rules localScanRules) []localSymbol {
	var scanner localShellScanner
	var symbols []localSymbol
	depth, owner, lineNumber := 0, -1, 0
	for raw := range strings.SplitSeq(content, "\n") {
		lineNumber++
		code := strings.TrimSpace(scanner.code(strings.TrimSuffix(raw, "\r")))
		if code == "" {
			continue
		}
		if depth == 0 && code[0] != '{' {
			owner = -1
			if kind, name, ok := localDeclarationAt(code, rules); ok && name != "" {
				owner = len(symbols)
				symbols = append(symbols, localSymbol{
					Kind: kind, Name: name, StartLine: lineNumber, EndLine: lineNumber,
				})
			}
		}
		for index, char := range code {
			if (char != '{' && char != '}') || !localShellGroupOperator(code, index) {
				continue
			}
			if char == '{' {
				depth++
			} else if depth > 0 {
				depth--
				if depth == 0 && owner >= 0 {
					symbols[owner].EndLine = lineNumber
					owner = -1
				}
			}
		}
	}
	if depth > 0 && owner >= 0 {
		symbols[owner].EndLine = lineNumber
	}
	return symbols
}

const localShellSeparators = " \t;&|()<>"

func localShellGroupOperator(code string, index int) bool {
	if index+1 < len(code) && !strings.ContainsRune(localShellSeparators, rune(code[index+1])) {
		return false
	}
	prefix := strings.TrimRight(code[:index], " \t")
	if prefix == "" || strings.ContainsRune(";&|()", rune(prefix[len(prefix)-1])) {
		return true
	}
	if code[index] == '}' {
		return false
	}
	word := prefix[strings.LastIndexAny(prefix, localShellSeparators)+1:]
	switch word {
	case "if", "then", "else", "do", "while", "until", "for", "!", "{":
		return true
	}
	return strings.HasPrefix(prefix, "function ") || strings.HasPrefix(prefix, "function\t")
}

// Quotes can surround a command substitution which has quotes and here
// documents of its own. Each delimiter restores the surrounding context.
type localShellScanner struct {
	scopes    []localShellScope
	documents []localShellDocument
}

type localShellDocument struct {
	end       string
	stripTabs bool
}

func (scanner *localShellScanner) code(line string) string {
	if len(scanner.documents) != 0 {
		document := scanner.documents[0]
		if document.stripTabs {
			line = strings.TrimLeft(line, "\t")
		}
		if line == document.end {
			scanner.documents = scanner.documents[1:]
		}
		return ""
	}
	var code strings.Builder
	for index := 0; index < len(line); {
		size := scanner.skip(line, index)
		if size != 0 {
			index += size
			continue
		}
		code.WriteByte(line[index])
		index++
	}
	return code.String()
}

type localShellScope struct {
	end        byte
	arithmetic bool
	ansiQuote  bool
}

func (scanner *localShellScanner) skip(line string, index int) int {
	rest := line[index:]
	var scope localShellScope
	if last := len(scanner.scopes) - 1; last >= 0 {
		scope = scanner.scopes[last]
		if rest[0] == scope.end {
			scanner.scopes = scanner.scopes[:last]
			return 1
		}
	}
	switch {
	case scope.end == '\'' && !scope.ansiQuote:
		return 1
	case rest[0] == '\\':
		return 2
	case scope.ansiQuote || scope.end == '`':
		return 1
	case strings.HasPrefix(rest, "${"):
		scanner.scopes = append(scanner.scopes, localShellScope{end: '}'})
		return 2
	case strings.HasPrefix(rest, "$(("):
		return scanner.arithmetic(3)
	case strings.HasPrefix(rest, "$("):
		scanner.scopes = append(scanner.scopes, localShellScope{end: ')'})
		return 2
	case scope.end == '"':
		return 1
	case strings.HasPrefix(rest, "$'"):
		scanner.scopes = append(scanner.scopes, localShellScope{end: '\'', ansiQuote: true})
		return 2
	case strings.ContainsRune("\"'`", rune(rest[0])):
		scanner.scopes = append(scanner.scopes, localShellScope{end: rest[0]})
		return 1
	case scope.end == '}':
		return 1
	case strings.HasPrefix(rest, "(("):
		return scanner.arithmetic(2)
	case scope.end == ')' && rest[0] == '(':
		scanner.scopes = append(scanner.scopes, scope)
		return 1
	case scope.arithmetic:
		return 1
	}
	return scanner.command(line, index, scope)
}

func (scanner *localShellScanner) arithmetic(size int) int {
	// A bit shift inside any nested pair of parentheses is not a here document.
	group := localShellScope{end: ')', arithmetic: true}
	scanner.scopes = append(scanner.scopes, group, group)
	return size
}

func (scanner *localShellScanner) command(line string, index int, scope localShellScope) int {
	rest := line[index:]
	switch {
	case rest[0] == '#' && (index == 0 || strings.ContainsRune(localShellSeparators, rune(line[index-1]))):
		return len(rest)
	case strings.HasPrefix(rest, "<<<"):
		return 3
	case strings.HasPrefix(rest, "<<"):
		return scanner.hereDocument(rest)
	case scope.end == ')':
		return 1
	}
	return 0
}

func (scanner *localShellScanner) hereDocument(rest string) int {
	word, stripTabs := strings.CutPrefix(rest[2:], "-")
	word = strings.TrimLeft(word, " \t")
	var end strings.Builder
	var quote byte
	position := 0
readDelimiter:
	for position < len(word) {
		char := word[position]
		switch {
		case quote != 0 && char == quote:
			quote = 0
		case quote == 0 && (char == '\'' || char == '"'):
			quote = char
		case quote == 0 && strings.ContainsRune(localShellSeparators, rune(char)):
			break readDelimiter
		case quote == 0 && char == '\\' && position+1 < len(word):
			position++
			end.WriteByte(word[position])
		default:
			end.WriteByte(char)
		}
		position++
	}
	if position != 0 && quote == 0 {
		scanner.documents = append(scanner.documents, localShellDocument{end: end.String(), stripTabs: stripTabs})
	}
	return len(rest) - len(word) + position
}
