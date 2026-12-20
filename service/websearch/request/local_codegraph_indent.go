package request

import "strings"

// localIndentedSymbols scans a language whose declarations end where the indent
// returns, which is Python. A declaration owns every following line indented
// deeper than the line that declared it.
func localIndentedSymbols(content string, rules localScanRules) []localSymbol {
	style := localSourceStyles["python"]
	type scope struct {
		indent int
		symbol int
		kind   string
	}
	var scopes []scope
	var symbols []localSymbol
	state := localMaskState{}
	lastContentLine := 0
	for index, raw := range strings.Split(content, "\n") {
		lineNumber := index + 1
		code := maskLocalSource(raw, &state, style)
		indent := localIndentWidth(raw)
		trimmed := strings.TrimLeft(code, " \t")
		if strings.TrimSpace(trimmed) == "" {
			// A line the masker blanked is still part of the body: a docstring and
			// an indented comment are text a reader wants with the declaration
			// they belong to. Only a line that was blank before masking is skipped.
			if strings.TrimSpace(raw) != "" && len(scopes) > 0 && indent > scopes[len(scopes)-1].indent {
				lastContentLine = lineNumber
			}
			continue
		}
		for len(scopes) > 0 && scopes[len(scopes)-1].indent >= indent {
			if open := scopes[len(scopes)-1]; open.symbol >= 0 {
				symbols[open.symbol].EndLine = lastContentLine
			}
			scopes = scopes[:len(scopes)-1]
		}
		lastContentLine = lineNumber
		kind, name, ok := localDeclarationAt(trimmed, rules)
		if !ok {
			continue
		}
		recorded, depth := true, 0
		for _, open := range scopes {
			if open.symbol < 0 || !rules.container[open.kind] {
				recorded = false
			}
			if open.symbol >= 0 && rules.container[open.kind] {
				depth++
			}
		}
		symbol := -1
		if recorded {
			symbols = append(symbols, localSymbol{
				Kind: kind, Name: name, Depth: depth,
				StartLine: lineNumber, EndLine: lineNumber,
			})
			symbol = len(symbols) - 1
		}
		scopes = append(scopes, scope{indent: indent, symbol: symbol, kind: kind})
	}
	for _, open := range scopes {
		if open.symbol >= 0 {
			symbols[open.symbol].EndLine = lastContentLine
		}
	}
	return symbols
}

// localIndentWidth reads a line's indent in columns, counting a tab as four. The
// unit only has to compare one line's indent with another's.
func localIndentWidth(code string) int {
	width := 0
	for _, character := range code {
		switch character {
		case ' ':
			width++
		case '\t':
			width += 4
		default:
			return width
		}
	}
	return width
}
