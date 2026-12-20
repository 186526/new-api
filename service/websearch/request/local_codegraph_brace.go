package request

import "strings"

// localBlock is one open brace block. A block opened by a declaration remembers
// which symbol it belongs to, so its closing brace ends that symbol's range.
type localBlock struct {
	container bool
	body      bool
	symbol    int
}

// localBracedSymbols scans a language whose declarations end at a closing brace.
func localBracedSymbols(content, language string, rules localScanRules) []localSymbol {
	style := localSourceStyles[language]
	var symbols []localSymbol
	var blocks []localBlock
	pending := -1
	pendingContainer := false
	pendingStale := false
	parens := 0
	state := localMaskState{}
	lineNumber := 0
	for _, raw := range strings.Split(content, "\n") {
		lineNumber++
		code := maskLocalSource(raw, &state, style)
		trimmed := strings.TrimLeft(code, " \t")
		if pendingStale {
			// C and C# write a declaration's opening brace under its signature
			// rather than at the end of it, so a signature that ended without an
			// operator still owns a line that is only that brace. Any other next
			// line with code on it means the declaration is complete on its own
			// line; a blank line keeps the question open.
			if trimmed != "" {
				pendingStale = false
				if !strings.HasPrefix(trimmed, "{") {
					pending = -1
				}
			}
		}
		if pending < 0 && localScanAtTop(blocks) {
			if kind, name, ok := localDeclarationAt(code, rules); ok {
				symbols = append(symbols, localSymbol{
					Kind: kind, Name: name, Depth: localContainerDepth(blocks),
					StartLine: lineNumber, EndLine: lineNumber,
				})
				pending = len(symbols) - 1
				pendingContainer = rules.container[kind]
			}
		}
		for _, character := range code {
			switch character {
			case '(', '[':
				parens++
			case ')', ']':
				if parens > 0 {
					parens--
				}
			case '{':
				block := localBlock{symbol: -1}
				// A brace inside a signature is part of the signature, not the
				// body: `interface{}`, `struct{ A int }` and a destructured
				// parameter list all sit between parentheses. Only a brace outside
				// them opens the block a later closing brace ends.
				if pending >= 0 && parens == 0 {
					block = localBlock{container: pendingContainer, body: !pendingContainer, symbol: pending}
					pending = -1
				}
				blocks = append(blocks, block)
			case '}':
				if last := len(blocks) - 1; last >= 0 {
					if blocks[last].symbol >= 0 {
						symbols[blocks[last].symbol].EndLine = lineNumber
					}
					blocks = blocks[:last]
				}
			}
		}
		if pending >= 0 && !localStatementContinues(code) {
			pendingStale = true
		}
	}
	// A file cut at the read limit ends inside its last declaration's body. What
	// was read is that declaration's body, so its range reaches the last line
	// instead of stopping at its signature.
	for _, block := range blocks {
		if block.symbol >= 0 {
			symbols[block.symbol].EndLine = lineNumber
		}
	}
	return symbols
}

// localScanAtTop reports whether a declaration may start here: at the file's top
// level or inside one container, and never inside a function or method body.
func localScanAtTop(blocks []localBlock) bool {
	containers := 0
	for _, block := range blocks {
		if block.body {
			return false
		}
		if block.container {
			containers++
		}
	}
	return containers <= 1
}

// localContainerDepth is how many containers the current position sits in.
func localContainerDepth(blocks []localBlock) int {
	containers := 0
	for _, block := range blocks {
		if block.container {
			containers++
		}
	}
	return containers
}

// localStatementContinues reports whether a declaration is still being written
// across this line, so a signature spread over several lines keeps waiting for
// its opening brace. A line that leaves a parenthesis open or ends on an operator
// has more of the declaration coming; any other line that opened no block is a
// declaration of its own.
func localStatementContinues(code string) bool {
	trimmed := strings.TrimRight(code, " \t\r")
	if trimmed == "" {
		return true
	}
	open := 0
	for _, character := range trimmed {
		switch character {
		case '(', '[':
			open++
		case ')', ']':
			open--
		}
	}
	if open > 0 {
		return true
	}
	switch trimmed[len(trimmed)-1] {
	case ',', '=', ':', '|', '&', '+', '.', '<', '>', '(', '[':
		return true
	}
	for _, word := range []string{"extends", "implements", "where", "for", "as", "with"} {
		if strings.HasSuffix(trimmed, " "+word) {
			return true
		}
	}
	return false
}
