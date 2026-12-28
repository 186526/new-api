package request

// localMaskState is what a line leaves behind for the next: a block comment that
// stays open, and the delimiter of a string that does.
type localMaskState struct {
	block    bool
	spanning string
}

// maskLocalSource blanks everything that is not code, so a brace or a keyword
// inside a comment or a literal is not read as code. The characters keep their
// place, which is what keeps a line's indent readable.
func maskLocalSource(line string, state *localMaskState, style localSourceStyle) string {
	masker := localMasker{chars: []rune(line), style: style, state: state}
	masker.run()
	return string(masker.chars)
}

// localMasker is one line being masked. It carries the line's characters so the
// masking steps can blank a run of them without slicing the line into strings.
type localMasker struct {
	chars []rune
	style localSourceStyle
	state *localMaskState
}

// run advances through the line until it is exhausted or a line comment ends it.
func (m localMasker) run() {
	for at := 0; at < len(m.chars); {
		switch {
		case m.state.spanning != "":
			at = m.stepSpanning(at)
		case m.state.block:
			at = m.stepBlockComment(at)
		default:
			var stop bool
			at, stop = m.stepCode(at)
			if stop {
				return
			}
		}
	}
}

// stepSpanning continues a multi-line string, which ends at its own delimiter
// unless a backslash escapes the character that would have closed it.
func (m localMasker) stepSpanning(at int) int {
	if m.style.spanningEscapes && m.chars[at] == '\\' {
		// A template literal writes a backtick as \` , and reading that as the
		// end of the string turned the rest of the file into code.
		m.blank(at, at+2)
		return at + 2
	}
	if hasLocalRunePrefix(m.chars, at, m.state.spanning) {
		size := len([]rune(m.state.spanning))
		m.blank(at, at+size)
		m.state.spanning = ""
		return at + size
	}
	m.blank(at, at+1)
	return at + 1
}

// stepBlockComment continues a block comment until its closing delimiter, which
// may be on a later line.
func (m localMasker) stepBlockComment(at int) int {
	if m.style.blockClose != "" && hasLocalRunePrefix(m.chars, at, m.style.blockClose) {
		size := len([]rune(m.style.blockClose))
		m.blank(at, at+size)
		m.state.block = false
		return at + size
	}
	m.blank(at, at+1)
	return at + 1
}

// stepCode reads one position of code: a comment, a literal, or a character that
// is left as it is. It reports the next position and whether the line is over.
func (m localMasker) stepCode(at int) (next int, stop bool) {
	if m.style.lineComment != "" && hasLocalRunePrefix(m.chars, at, m.style.lineComment) {
		m.blank(at, len(m.chars))
		return len(m.chars), true
	}
	if m.style.blockOpen != "" && hasLocalRunePrefix(m.chars, at, m.style.blockOpen) {
		size := len([]rune(m.style.blockOpen))
		m.blank(at, at+size)
		m.state.block = true
		return at + size, false
	}
	if m.style.regexLiterals && m.chars[at] == '/' && localJavaScriptPatternStart(m.chars, at) {
		end := localJavaScriptPatternEnd(m.chars, at)
		m.blank(at, end)
		return end, false
	}
	if delimiter := localSpanningDelimiter(m.chars, at, m.style.spanning); delimiter != "" {
		size := len([]rune(delimiter))
		m.blank(at, at+size)
		m.state.spanning = delimiter
		return at + size, false
	}
	if localQuotesAt(m.chars, at, m.style) {
		return m.maskQuoted(at), false
	}
	return at + 1, false
}

// maskQuoted blanks a one-line string. An unterminated one ends at the line's
// end, which leaves the next line as code rather than swallowing the file.
func (m localMasker) maskQuoted(at int) int {
	quote := m.chars[at]
	m.blank(at, at+1)
	at++
	for at < len(m.chars) {
		if m.chars[at] == '\\' {
			m.blank(at, at+2)
			at += 2
			continue
		}
		if m.chars[at] == quote {
			m.blank(at, at+1)
			return at + 1
		}
		m.blank(at, at+1)
		at++
	}
	return at
}

// blank replaces a run of characters with spaces, keeping the line's length.
func (m localMasker) blank(from, to int) {
	if to > len(m.chars) {
		to = len(m.chars)
	}
	for index := from; index < to; index++ {
		m.chars[index] = ' '
	}
}
