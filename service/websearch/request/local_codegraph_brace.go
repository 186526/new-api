package request

import "strings"

// localBlock is one open brace block. A block opened by a declaration remembers
// which symbol it belongs to, so its closing brace ends that symbol's range.
type localBlock struct {
	container bool
	body      bool
	symbol    int
}

// localPending is a declaration whose opening brace has not been read yet. A
// declaration written as a keyword is recorded when its line is read; a C-family
// function is held here until its body's brace proves it is not a prototype.
type localPending struct {
	symbol    int
	container bool
	typed     *localSymbol
	stale     bool
}

func (pending localPending) active() bool {
	return pending.symbol >= 0 || pending.typed != nil
}

// localBracedSymbols scans a language whose declarations end at a closing brace.
func localBracedSymbols(content, language string, rules localScanRules) []localSymbol {
	style := localSourceStyles[language]
	lines := strings.Split(content, "\n")
	masked := make([]string, len(lines))
	state := localMaskState{}
	for index, raw := range lines {
		masked[index] = maskLocalSource(raw, &state, style)
	}
	var symbols []localSymbol
	var blocks []localBlock
	pending := localPending{symbol: -1}
	parens := 0
	blockDecl, blockDeclParens := -1, 0
	for index, code := range masked {
		lineNumber := index + 1
		chars := []rune(code)
		trimmed := strings.TrimLeft(code, " \t")
		lineParens := parens
		bodyBrace := localBodyBraceIndex(chars, lineParens)
		if pending.stale {
			// C and C# write a declaration's opening brace under its signature
			// rather than at the end of it, so a signature that ended without an
			// operator still owns a line that carries that brace. A C++ initializer
			// list continues on the next line after a colon or a comma, so the
			// signature is still being written there too. Any other next line with
			// code on it means the declaration is complete on its own line; a blank
			// line keeps the question open.
			if trimmed != "" {
				pending.stale = false
				if !strings.HasPrefix(trimmed, "{") &&
					!strings.HasPrefix(trimmed, ":") && !strings.HasPrefix(trimmed, ",") {
					pending = localPending{symbol: -1}
				}
			}
		}
		// A block declaration owns everything between its parentheses: the entries
		// inside `const (` are the block's contents, not declarations beside it.
		if (blockDecl < 0 || lineParens <= blockDeclParens) && !pending.active() && localScanAtTop(blocks) {
			switch {
			case localForwardDeclaration(code, rules):
				// A forward declaration names a type the definition will name again.
			case localTypeKeywordFunction(code, rules):
				// A C function returning a pointer to a type it names: the keyword
				// opens the declaration, and the parameter list makes it a function.
				if name, ok := localTypedFunctionAt(code, rules, blocks, symbols); ok {
					held := localSymbol{
						Kind: "function", Name: name, Depth: localContainerDepth(blocks),
						StartLine: lineNumber, EndLine: lineNumber,
					}
					pending = localPending{symbol: -1, typed: &held}
				}
			default:
				if kind, ok := localBlockDeclarationAt(code, rules); ok {
					symbols = append(symbols, localSymbol{
						Kind: kind, Name: localBlockDeclarationName(masked, index),
						Depth: localContainerDepth(blocks), StartLine: lineNumber, EndLine: lineNumber,
					})
					blockDecl, blockDeclParens = len(symbols)-1, lineParens
				} else if kind, name, ok := localDeclarationAt(code, rules); ok {
					symbols = append(symbols, localSymbol{
						Kind: kind, Name: name, Depth: localContainerDepth(blocks),
						StartLine: lineNumber, EndLine: lineNumber,
					})
					pending = localPending{symbol: len(symbols) - 1, container: rules.container[kind]}
				} else if name, ok := localMethodAt(code, rules, blocks, symbols); ok {
					symbols = append(symbols, localSymbol{
						Kind: "method", Name: name, Depth: localContainerDepth(blocks),
						StartLine: lineNumber, EndLine: lineNumber,
					})
					pending = localPending{symbol: len(symbols) - 1}
				} else if name, ok := localTypedFunctionAt(code, rules, blocks, symbols); ok {
					held := localSymbol{
						Kind: "function", Name: name, Depth: localContainerDepth(blocks),
						StartLine: lineNumber, EndLine: lineNumber,
					}
					pending = localPending{symbol: -1, typed: &held}
				}
			}
		}
		for position, character := range chars {
			switch character {
			case '(', '[':
				parens++
			case ')', ']':
				if parens > 0 {
					parens--
				}
			case ';':
				// A prototype ends where it says it does. Waiting for the next line
				// to disprove the brace that never came listed every C header
				// function declared above its definition.
				if parens <= lineParens && pending.typed != nil {
					pending = localPending{symbol: -1}
				}
			case '{':
				block := localBlock{symbol: -1}
				if position == bodyBrace {
					switch {
					case pending.symbol >= 0:
						block = localBlock{container: pending.container, body: !pending.container, symbol: pending.symbol}
						pending = localPending{symbol: -1}
					case pending.typed != nil:
						symbols = append(symbols, *pending.typed)
						block = localBlock{body: true, symbol: len(symbols) - 1}
						pending = localPending{symbol: -1}
					default:
						// A block no declaration owns is a control-flow body: the
						// statements inside an if, a for or a `case 1: {` are not
						// declarations, and an unattributed block let them be listed
						// as top-level ones. A brace inside a signature stays
						// unattributed; an `extern "C"` wrapper holds declarations,
						// which are read as if the wrapper were not there.
						switch {
						case localLeadingWord(trimmed) == "extern":
							block = localBlock{symbol: -1}
						case parens == lineParens:
							block = localBlock{body: true, symbol: -1}
						}
					}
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
		if pending.active() && !localStatementContinues(code) {
			pending.stale = true
		}
		if blockDecl >= 0 && parens <= blockDeclParens {
			symbols[blockDecl].EndLine = lineNumber
			blockDecl = -1
		}
	}
	// A file cut at the read limit ends inside its last declaration's body. What
	// was read is that declaration's body, so its range reaches the last line
	// instead of stopping at its signature.
	if blockDecl >= 0 {
		symbols[blockDecl].EndLine = len(masked)
	}
	for _, block := range blocks {
		if block.symbol >= 0 {
			symbols[block.symbol].EndLine = len(masked)
		}
	}
	return symbols
}

// localScanAtTop reports whether a declaration may start here: at the file's top
// level or inside any number of container blocks, and never inside a function or
// method body. Nesting is not itself a reason to stop: a class inside a namespace
// is still a class, and its methods are still its methods.
func localScanAtTop(blocks []localBlock) bool {
	for _, block := range blocks {
		if block.body {
			return false
		}
	}
	return true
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

// localBodyBraceIndex reports the brace on this line that opens a declaration's
// body, or -1 when the line holds none. Without a colon the first brace outside
// parentheses and brackets is the body. A colon before that brace writes the
// return type or C++'s initializer list, so the body is the last brace on the
// line, and a line whose only brace after the colon is the type expression has no
// body: TypeScript's `foo(): { a: number };` declares a member.
//
// The colon-led expression is read as a balanced group. A semicolon inside it or
// after it ends the signature, which is how a member declaration is told from a
// method with a body.
func localBodyBraceIndex(chars []rune, startParens int) int {
	parens := startParens
	var topBraces, topColons []int
	var open []int
	closed := map[int]int{}
	for index, character := range chars {
		switch character {
		case '(', '[':
			parens++
		case ')', ']':
			if parens > startParens {
				parens--
			}
		case ':':
			if parens == startParens {
				topColons = append(topColons, index)
			}
		case '{':
			if parens == startParens {
				topBraces = append(topBraces, index)
			}
			open = append(open, index)
		case '}':
			if last := len(open) - 1; last >= 0 {
				closed[open[last]] = index
				open = open[:last]
			}
		}
	}
	if len(topBraces) == 0 {
		return -1
	}
	first := topBraces[0]
	colon := -1
	for _, candidate := range topColons {
		if candidate < first {
			colon = candidate
		}
	}
	if colon < 0 {
		// A container written on one line with a member keeps the container's
		// brace as its body: `class A { void f() {} }` opens at the first one.
		return first
	}
	last := topBraces[len(topBraces)-1]
	if localSignatureSemicolon(chars, colon, last, startParens) {
		// The signature ends at its own semicolon before any body's brace, so
		// whatever brace came before it belongs to the type, not to a body.
		return -1
	}
	switch localFirstCodeRune(chars, colon+1) {
	case '{':
		if close, ok := closed[first]; ok && close < last {
			return last
		}
		return -1
	case '<':
		if close := localMatchingAngleAt(chars, colon+1); close >= 0 {
			if next := localNextTopBrace(chars, close, startParens); next >= 0 {
				return next
			}
		}
		return -1
	}
	return last
}

// localMatchingAngleAt reports the index of the angle bracket closing the one at
// the index, or -1 when it is not closed on the line.
func localMatchingAngleAt(chars []rune, from int) int {
	depth := 0
	for index := from; index < len(chars); index++ {
		switch chars[index] {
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

// localSignatureSemicolon reports whether the signature that began at the colon
// ends at a semicolon before the brace this line's body could open.
//
// A semicolon written inside the last brace's group closes a statement in that
// group, not the declaration: `foo(): number { return 1; }` writes a body on one
// line, and `class A : B { int x; }` writes a container. Reading either as a
// member declaration dropped the body's brace, and with it the declaration. A
// semicolon anywhere outside every group still ends a member declaration, which is
// what `render(): { a: number };` writes.
func localSignatureSemicolon(chars []rune, colon, last, startParens int) bool {
	parens := startParens
	for index := colon + 1; index < len(chars) && index < last; index++ {
		switch chars[index] {
		case '(', '[':
			parens++
		case ')', ']':
			if parens > startParens {
				parens--
			}
		case ';':
			if parens == startParens {
				return true
			}
		}
	}
	return false
}

// localNextTopBrace reports the first brace after the index that is outside
// parentheses, or -1.
func localNextTopBrace(chars []rune, from, startParens int) int {
	parens := startParens
	for index := from + 1; index < len(chars); index++ {
		switch chars[index] {
		case '(', '[':
			parens++
		case ')', ']':
			if parens > startParens {
				parens--
			}
		case '{':
			if parens == startParens {
				return index
			}
		}
	}
	return -1
}

// localFirstCodeRune reports the first character that is not a space after the
// index, or 0 when the line ends first.
func localFirstCodeRune(chars []rune, from int) rune {
	for index := from; index < len(chars); index++ {
		if chars[index] != ' ' && chars[index] != '\t' {
			return chars[index]
		}
	}
	return 0
}
