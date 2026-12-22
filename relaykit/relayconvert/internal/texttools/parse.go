// Package texttools recovers tool calls that a model wrote into its answer
// text instead of a native tool_calls field. Three formats are recognised:
// Hermes/Qwen write <tool_call>{"name":…,"arguments":…}</tool_call>, DeepSeek
// writes its DSML <|tool_call|> and <|function_call|> tags, and GLM writes
// <tool_call>name<arg_key>…</arg_key><arg_value>…</arg_value></tool_call>.
// Without recovery a client shows the call as prose and never runs the tool.
//
// False positives are the main risk, so detection is deliberately narrow. A
// tag only counts when it starts a line at column zero (or starts the body), so
// an indented sample or a sentence that names the tag stays prose. Lines inside
// a ``` fence and lines that begin with ">" are never parsed, because a model
// explaining the format must not have its own example executed. The payload
// must then decode into an object with a non-empty name and an arguments
// object; anything else keeps its text. StreamParser applies the same rules and
// only holds a possible tag, bounded to 64 KiB and two seconds, so a stray "<"
// cannot delay or truncate the rest of the answer.
package texttools

import (
	"encoding/json"
	"strings"
)

const (
	// hermesOpen and its variants name the tag pairs of the three formats. The
	// GLM form shares the Hermes pair but carries a bare function name and
	// arg_key/arg_value children instead of one JSON object.
	hermesOpen    = "<tool_call>"
	hermesClose   = "</tool_call>"
	dsmlOpen      = "<|tool_call|>"
	dsmlClose     = "<|/tool_call|>"
	dsmlFuncOpen  = "<|function_call|>"
	dsmlFuncClose = "<|/function_call|>"
	fenceMark     = "```"
	quoteMark     = ">"
)

// Call is one recovered tool call. Arguments is always a JSON object so the
// caller can hand it to a native tool_calls field unchanged.
type Call struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

// tagSpec names one open/close pair and how its payload is read.
type tagSpec struct {
	open  string
	close string
	// named is set for the DSML function_call form, whose function name sits
	// between the open tag and a newline before the JSON object.
	named bool
}

var specs = []tagSpec{
	{open: hermesOpen, close: hermesClose},
	{open: dsmlOpen, close: dsmlClose},
	{open: dsmlFuncOpen, close: dsmlFuncClose, named: true},
}

// Parse recovers every tool call in body and returns the text with those calls
// removed. found is false and cleaned equals body when nothing parsed.
func Parse(body string) (calls []Call, cleaned string, found bool) {
	var removals [][2]int
	inFence := false
	lineStart := true
	for cursor := 0; cursor < len(body); {
		line, next, complete := nextLine(body, cursor)
		trimmed := strings.TrimSpace(line)
		if inFence {
			if complete && strings.HasPrefix(trimmed, fenceMark) {
				inFence = false
			}
			cursor, lineStart = next, true
			continue
		}
		if strings.HasPrefix(trimmed, fenceMark) {
			inFence = true
			cursor, lineStart = next, true
			continue
		}
		if strings.HasPrefix(trimmed, quoteMark) {
			cursor, lineStart = next, true
			continue
		}
		if lineStart {
			call, end, ok := parseAt(body, cursor, line)
			if ok {
				calls = append(calls, call)
				removals = append(removals, [2]int{cursor, end})
				cursor = end
				lineStart = cursor == 0 || body[cursor-1] == '\n'
				continue
			}
		}
		cursor, lineStart = next, true
	}
	if len(calls) == 0 {
		return nil, body, false
	}
	return calls, removeRanges(body, removals), true
}

// lineRemainder returns the text that follows position on the same line.
func lineRemainder(text string, position int) string {
	if position >= len(text) {
		return ""
	}
	end := strings.IndexByte(text[position:], '\n')
	if end < 0 {
		return strings.TrimSpace(text[position:])
	}
	return strings.TrimSpace(text[position : position+end])
}

// nextLineEnd returns the index just past the newline that ends the line at
// cursor, or the buffer length when no newline follows.
func nextLineEnd(text string, cursor int) int {
	_, next, _ := nextLine(text, cursor)
	return next
}

// nextLine returns the line at cursor without its newline or carriage return,
// the index just past the newline, and whether a newline was found. An
// incomplete final line is returned with complete false so a streaming caller
// can recognise a partial tag.
func nextLine(text string, cursor int) (string, int, bool) {
	index := strings.IndexByte(text[cursor:], '\n')
	if index < 0 {
		return text[cursor:], len(text), false
	}
	end := cursor + index
	next := end + 1
	line := text[cursor:end]
	if strings.HasSuffix(line, "\r") {
		line = line[:len(line)-1]
	}
	return line, next, true
}

// parseAt tries every format at the beginning of a line. A tag counts only when
// it opens the line at column zero: prose such as "use <tool_call>…" or an
// indented example names the format rather than making a call.
func parseAt(body string, start int, line string) (Call, int, bool) {
	for _, spec := range specs {
		if !strings.HasPrefix(line, spec.open) {
			continue
		}
		payload := body[start+len(spec.open):]
		closeIndex := strings.Index(payload, spec.close)
		if closeIndex < 0 {
			continue
		}
		call, ok := parsePayload(payload[:closeIndex], spec.named)
		if !ok {
			continue
		}
		return call, start + len(spec.open) + closeIndex + len(spec.close), true
	}
	return Call{}, start, false
}

// parsePayload reads one payload. The Hermes and DSML object forms share the
// {"name","arguments"} shape; the GLM form is recognised by its arg_key child.
func parsePayload(inner string, named bool) (Call, bool) {
	inner = strings.TrimSpace(inner)
	if named {
		return parseNamedPayload(inner)
	}
	if strings.HasPrefix(inner, "{") {
		var call Call
		if decodeHermes(inner, &call) {
			return call, true
		}
	}
	if strings.Contains(inner, "<arg_key>") {
		return parseGLM(inner)
	}
	// Anything else keeps its text: a payload the gateway cannot name and
	// decode is prose, not a call.
	return Call{}, false
}

func parseNamedPayload(inner string) (Call, bool) {
	name, rest, ok := strings.Cut(inner, "\n")
	if !ok {
		return Call{}, false
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return Call{}, false
	}
	arguments, ok := objectArguments(strings.TrimSpace(rest))
	if !ok {
		return Call{}, false
	}
	return Call{Name: name, Arguments: arguments}, true
}

// decodeHermes accepts an object whose name is a string and whose arguments is
// either an object or a JSON string that holds an object.
func decodeHermes(raw string, call *Call) bool {
	var envelope struct {
		Name      *string         `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal([]byte(raw), &envelope); err != nil {
		return false
	}
	if envelope.Name == nil || *envelope.Name == "" {
		return false
	}
	arguments, ok := objectArguments(string(envelope.Arguments))
	if !ok {
		return false
	}
	call.Name = *envelope.Name
	call.Arguments = arguments
	return true
}

// objectArguments normalises an arguments value to a JSON object. A quoted
// object string is re-decoded up to three times because several upstreams
// double-encode the value before writing it into the tag.
func objectArguments(raw string) (json.RawMessage, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "null" {
		return nil, false
	}
	for layer := 0; layer < 3 && strings.HasPrefix(trimmed, `"`); layer++ {
		var inner string
		if err := json.Unmarshal([]byte(trimmed), &inner); err != nil {
			return nil, false
		}
		trimmed = strings.TrimSpace(inner)
	}
	if !strings.HasPrefix(trimmed, "{") {
		return nil, false
	}
	var probe map[string]json.RawMessage
	if err := json.Unmarshal([]byte(trimmed), &probe); err != nil {
		return nil, false
	}
	return json.RawMessage(trimmed), true
}

// parseGLM reads the arg_key/arg_value form into an object of decoded values.
func parseGLM(inner string) (Call, bool) {
	nameEnd := strings.Index(inner, "<arg_key>")
	if nameEnd < 0 {
		return Call{}, false
	}
	name := strings.TrimSpace(inner[:nameEnd])
	if name == "" {
		return Call{}, false
	}
	fields := make(map[string]json.RawMessage)
	rest := inner[nameEnd:]
	for {
		keyStart := strings.Index(rest, "<arg_key>")
		if keyStart < 0 {
			break
		}
		rest = rest[keyStart+len("<arg_key>"):]
		keyEnd := strings.Index(rest, "</arg_key>")
		if keyEnd < 0 {
			return Call{}, false
		}
		key := strings.TrimSpace(rest[:keyEnd])
		rest = rest[keyEnd+len("</arg_key>"):]
		valueStart := strings.Index(rest, "<arg_value>")
		if valueStart < 0 {
			return Call{}, false
		}
		rest = rest[valueStart+len("<arg_value>"):]
		valueEnd := strings.Index(rest, "</arg_value>")
		if valueEnd < 0 {
			return Call{}, false
		}
		rawValue := decodeGLMValue(strings.TrimSpace(rest[:valueEnd]))
		rest = rest[valueEnd+len("</arg_value>"):]
		fields[key] = rawValue
	}
	if len(fields) == 0 {
		fields = map[string]json.RawMessage{}
	}
	arguments, err := json.Marshal(fields)
	if err != nil {
		return Call{}, false
	}
	return Call{Name: name, Arguments: arguments}, true
}

// decodeGLMValue keeps a value that is already JSON (a number, object or
// array) and quotes anything else, so a string argument survives the rebuild.
func decodeGLMValue(value string) json.RawMessage {
	var probe any
	if err := json.Unmarshal([]byte(value), &probe); err == nil {
		return json.RawMessage(value)
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return json.RawMessage(`""`)
	}
	return json.RawMessage(encoded)
}

// removeRanges drops the parsed calls and collapses the blank lines left
// behind, so removing a call does not break the surrounding paragraph.
func removeRanges(body string, removals [][2]int) string {
	var builder strings.Builder
	cursor := 0
	for _, span := range removals {
		builder.WriteString(body[cursor:span[0]])
		cursor = skipNewline(body, span[1])
	}
	builder.WriteString(body[cursor:])
	return collapseBlankLines(builder.String())
}

func collapseBlankLines(text string) string {
	lines := strings.Split(text, "\n")
	result := make([]string, 0, len(lines))
	blank := 0
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			blank++
			if blank > 1 {
				continue
			}
		} else {
			blank = 0
		}
		result = append(result, line)
	}
	return strings.Trim(strings.Join(result, "\n"), "\n")
}

// skipNewline advances past the newline that follows a removed call, so the
// call does not leave an empty line behind.
func skipNewline(text string, cursor int) int {
	if cursor+1 < len(text) && text[cursor] == '\r' && text[cursor+1] == '\n' {
		return cursor + 2
	}
	if cursor < len(text) && text[cursor] == '\n' {
		return cursor + 1
	}
	return cursor
}
