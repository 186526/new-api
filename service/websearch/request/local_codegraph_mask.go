package request

import "strings"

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
	chars := []rune(line)
	blank := func(from, to int) {
		if to > len(chars) {
			to = len(chars)
		}
		for index := from; index < to; index++ {
			chars[index] = ' '
		}
	}
	at := 0
	for at < len(chars) {
		rest := string(chars[at:])
		switch {
		case state.spanning != "":
			if strings.HasPrefix(rest, state.spanning) {
				size := len([]rune(state.spanning))
				blank(at, at+size)
				at += size
				state.spanning = ""
				continue
			}
			blank(at, at+1)
			at++
			continue
		case state.block:
			if style.blockClose != "" && strings.HasPrefix(rest, style.blockClose) {
				size := len([]rune(style.blockClose))
				blank(at, at+size)
				at += size
				state.block = false
				continue
			}
			blank(at, at+1)
			at++
			continue
		}
		if style.lineComment != "" && strings.HasPrefix(rest, style.lineComment) {
			blank(at, len(chars))
			break
		}
		if style.blockOpen != "" && strings.HasPrefix(rest, style.blockOpen) {
			size := len([]rune(style.blockOpen))
			blank(at, at+size)
			at += size
			state.block = true
			continue
		}
		if delimiter := localSpanningDelimiter(rest, style.spanning); delimiter != "" {
			size := len([]rune(delimiter))
			blank(at, at+size)
			at += size
			state.spanning = delimiter
			continue
		}
		if strings.ContainsRune(style.quotes, chars[at]) {
			quote := chars[at]
			blank(at, at+1)
			at++
			for at < len(chars) {
				if chars[at] == '\\' {
					blank(at, at+2)
					at += 2
					continue
				}
				if chars[at] == quote {
					blank(at, at+1)
					at++
					break
				}
				blank(at, at+1)
				at++
			}
			continue
		}
		at++
	}
	return string(chars)
}

// localSpanningDelimiter reports the multi-line string delimiter a line starts
// with. The longest match wins, so a language with both a triple and a single
// quote form reads the triple one.
func localSpanningDelimiter(text string, delimiters []string) string {
	longest := ""
	for _, delimiter := range delimiters {
		if delimiter != "" && strings.HasPrefix(text, delimiter) && len(delimiter) > len(longest) {
			longest = delimiter
		}
	}
	return longest
}
