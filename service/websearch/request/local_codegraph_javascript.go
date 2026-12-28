package request

import (
	"regexp"
	"strings"
)

var localJavaScriptWrapper = regexp.MustCompile(`^\s*(?:async\b\s*)?(?:function\b[^{]*|\([^)]*\)\s*=>\s*)\{`)

// Parameter patterns and callbacks can both contain braces and declarations.
// Keep their delimiters and line breaks for the shared brace scanner. The
// immediately invoked wrapper around a module exposes its own declarations.
func localJavaScriptMaskArguments(lines []string) []string {
	code := strings.Join(lines, "\n")
	masked := []byte(code)
	wrapperEnd := -1
	for open := 0; open < len(code); open++ {
		if code[open] != '(' {
			continue
		}
		size := localMatchingParen(code[open:])
		if size < 0 {
			break
		}
		closeAt := open + size
		if open > wrapperEnd && localJavaScriptUnwrap(code, masked, open, closeAt) {
			wrapperEnd = closeAt
			continue
		}
		blankLocalJavaScript(masked[open+1 : closeAt])
		open = closeAt
	}
	return strings.Split(string(masked), "\n")
}

func blankLocalJavaScript(text []byte) {
	for index, character := range text {
		if character != '\n' {
			text[index] = ' '
		}
	}
}

func localJavaScriptUnwrap(code string, masked []byte, open, closeAt int) bool {
	// The call in map(function () {...})() invokes the return value of map.
	before := strings.TrimRight(code[:open], " \t\r\n")
	if before != "" && !strings.ContainsRune(";!&|", rune(before[len(before)-1])) {
		return false
	}
	group := code[open+1 : closeAt]
	header := localJavaScriptWrapper.FindString(group)
	if header == "" {
		return false
	}
	end := strings.LastIndexByte(group, '}')
	if end < 0 {
		return false
	}
	// Both (function () {...})() and (function () {...}()) invoke the wrapper.
	inside := strings.TrimSpace(group[end+1:])
	invoked := strings.HasPrefix(inside, "(") || inside == "" && strings.HasPrefix(strings.TrimSpace(code[closeAt+1:]), "(")
	if !invoked {
		return false
	}
	blankLocalJavaScript(masked[open : open+1+len(header)])
	blankLocalJavaScript(masked[open+1+end : closeAt+1])
	return true
}

func localCommonJSAssignment(code string) bool {
	return strings.HasPrefix(code, "exports.") || strings.HasPrefix(code, "module.exports")
}

const localJavaScriptBinding = `[\pL$_][\pL\pN$_]*`

var localJavaScriptExportName = regexp.MustCompile(`^((?:module\.)?exports\.` + localJavaScriptBinding + `|module\.exports)\s*=\s*`)
var localJavaScriptFunction = regexp.MustCompile(`^(?:async\b\s*)?(?:` +
	`function\b\s*\*?\s*(?:` + localJavaScriptBinding + `)?\s*\(|` +
	`(?:` + localJavaScriptBinding + `|\(\s*\))\s*=>)`)
var localJavaScriptArrowParams = regexp.MustCompile(`^(?:async\b\s*)?\($`)

func localJavaScriptNextLine(lines []string, index int) (string, int) {
	for index+1 < len(lines) {
		index++
		if code := strings.TrimSpace(lines[index]); code != "" {
			return code, index
		}
	}
	return "", index
}

func localJavaScriptExport(lines []string, index int) (localSymbol, bool) {
	code := strings.TrimSpace(lines[index])
	match := localJavaScriptExportName.FindStringSubmatch(code)
	if match == nil {
		return localSymbol{}, false
	}
	// Argument masking leaves only whitespace between multiline arrow parameters.
	value := strings.TrimSpace(code[len(match[0]):])
	last := index
	if value == "" {
		value, last = localJavaScriptNextLine(lines, last)
	}
	if localJavaScriptArrowParams.MatchString(value) {
		tail, next := localJavaScriptNextLine(lines, last)
		value, last = value+tail, next
	}
	signature := localJavaScriptFunction.FindString(value)
	if signature == "" {
		return localSymbol{}, false
	}
	if strings.HasSuffix(signature, "=>") {
		expression := strings.TrimSpace(value[len(signature):])
		if expression == "" {
			expression, last = localJavaScriptNextLine(lines, last)
		}
		if strings.HasSuffix(expression, "(") {
			_, last = localJavaScriptNextLine(lines, last)
		}
	}
	return localSymbol{Kind: "function", Name: match[1], StartLine: index + 1, EndLine: last + 1}, true
}

// A slash following a value is division. A slash where an operand is
// expected can start a regular expression, after checking comments first.
func localJavaScriptPatternStart(chars []rune, at int) bool {
	last := at - 1
	for last >= 0 && localIsSpace(chars[last]) {
		last--
	}
	if last < 0 {
		return true
	}
	if strings.ContainsRune("([{=,:;!?&|~^*%<>+-/", chars[last]) {
		return true
	}
	start := last
	for start >= 0 && localWordRune(chars[start]) {
		start--
	}
	switch string(chars[start+1 : last+1]) {
	case "return", "throw", "case", "yield", "await", "typeof", "void", "delete", "in", "of":
		return true
	}
	return false
}

func localJavaScriptPatternEnd(chars []rune, at int) int {
	inClass := false
	for index := at + 1; index < len(chars); index++ {
		switch chars[index] {
		case '\\':
			index++
		case '[':
			inClass = true
		case ']':
			inClass = false
		case '/':
			if !inClass {
				return index + 1
			}
		}
	}
	// A cut line may end in the middle of a character class. Consuming the
	// tail once also avoids re-scanning it from each slash inside that class.
	if inClass {
		return len(chars)
	}
	return at + 1
}
