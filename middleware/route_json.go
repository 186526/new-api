package middleware

import (
	"bytes"
	"errors"
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"github.com/tidwall/gjson"
)

// Every JSON relay request is read for its routing fields before a channel is
// chosen, and the body belongs to the client. The fields are therefore
// collected by one validating pass over the payload: validating it, counting
// the top-level "model" keys and extracting "model" and "group" used to be
// three separate traversals, and the extraction copied the whole body into a
// string once per field.
//
// The accepted grammar and the reported errors are the ones the entry always
// had: the validity rules of gjson.ValidBytes, a top-level "model" key counted
// once per occurrence (a key of the root object, or of an object directly
// inside a root array), the first occurrence of each field winning, a null
// field reading as absent, and any other type refused by name. Only the fields
// themselves are decoded; the rest of the payload is scanned, not copied.

var (
	errRouteJSONInvalid   = errors.New("invalid JSON request body")
	errRouteJSONModelOnce = errors.New("model must be provided once")
)

type routeJSONField uint8

const (
	routeJSONFieldNone routeJSONField = iota
	routeJSONFieldModel
	routeJSONFieldGroup
)

type routeJSONValueKind uint8

const (
	routeJSONValueAbsent routeJSONValueKind = iota
	routeJSONValueNull
	routeJSONValueString
	routeJSONValueNonString
)

type routeJSONValue struct {
	kind routeJSONValueKind
	text string
}

type routeJSONScan struct {
	valid      bool
	modelCount int
	model      routeJSONValue
	group      routeJSONValue
}

// modelRequest applies the errors of the scan in the order the entry reports
// them: an unreadable payload first, then a repeated model, then a field of the
// wrong type.
func (scan routeJSONScan) modelRequest() (ModelRequest, error) {
	if !scan.valid {
		return ModelRequest{}, errRouteJSONInvalid
	}
	if scan.modelCount > 1 {
		return ModelRequest{}, errRouteJSONModelOnce
	}
	model, err := scan.model.asString("model")
	if err != nil {
		return ModelRequest{}, err
	}
	group, err := scan.group.asString("group")
	if err != nil {
		return ModelRequest{}, err
	}
	return ModelRequest{Model: model, Group: group}, nil
}

func (value routeJSONValue) asString(field string) (string, error) {
	switch value.kind {
	case routeJSONValueString:
		return value.text, nil
	case routeJSONValueNonString:
		return "", fmt.Errorf("field %s must be a string", field)
	default:
		return "", nil
	}
}

// capture records the first value seen for a field. A later duplicate must not
// replace it: the entry reads the first occurrence, then refuses the payload as
// a whole.
func (scan *routeJSONScan) capture(field routeJSONField, value routeJSONValue) {
	switch field {
	case routeJSONFieldModel:
		if scan.model.kind == routeJSONValueAbsent {
			scan.model = value
		}
	case routeJSONFieldGroup:
		if scan.group.kind == routeJSONValueAbsent {
			scan.group = value
		}
	}
}

// routeJSONFrame is one open container of the scan. The stack is explicit
// because nesting depth follows the body, which the client chooses.
type routeJSONFrame struct {
	object bool
	root   bool
	state  uint8
}

const (
	frameStart      uint8 = iota // just opened: the closing bracket is allowed
	frameKey                     // a key is required
	frameColon                   // a ':' is required
	frameValue                   // a value is required
	frameCommaOrEnd              // ',' or the closing bracket
)

// scanRouteJSON validates data as one JSON payload and collects its routing
// fields in the same pass.
func scanRouteJSON(data []byte) routeJSONScan {
	var scan routeJSONScan
	// A local array keeps the usual payload free of allocations; append moves
	// the stack to the heap only when a body nests deeper than it.
	var frames [8]routeJSONFrame
	stack := frames[:1]
	stack[0] = routeJSONFrame{root: true, state: frameValue}
	braceDepth := 0
	pendingCapture := routeJSONFieldNone
	valueDone := false
	i := 0

	for {
		if valueDone {
			valueDone = false
			stack[len(stack)-1].state = frameCommaOrEnd
			continue
		}

		frame := stack[len(stack)-1]
		switch frame.state {
		case frameStart, frameKey:
			i = skipJSONSpace(data, i)
			if i == len(data) {
				return routeJSONScan{}
			}
			if !frame.object {
				if frame.state == frameStart && data[i] == ']' {
					stack = stack[:len(stack)-1]
					i++
					valueDone = true
					continue
				}
				stack[len(stack)-1].state = frameValue
				continue
			}
			if frame.state == frameStart && data[i] == '}' {
				braceDepth--
				stack = stack[:len(stack)-1]
				i++
				valueDone = true
				continue
			}
			if data[i] != '"' {
				return routeJSONScan{}
			}
			keyStart := i
			keyEnd, ok := scanJSONString(data, i)
			if !ok {
				return routeJSONScan{}
			}
			// A key at brace depth one is what the entry has always counted:
			// a key of the root object, or of an object directly inside a
			// root array. Only the root object's own keys are read as values.
			if braceDepth == 1 {
				switch {
				case jsonKeyIs(data[keyStart:keyEnd], "model"):
					scan.modelCount++
					if len(stack) == 2 {
						pendingCapture = routeJSONFieldModel
					}
				case jsonKeyIs(data[keyStart:keyEnd], "group"):
					if len(stack) == 2 {
						pendingCapture = routeJSONFieldGroup
					}
				}
			}
			i = keyEnd
			stack[len(stack)-1].state = frameColon
			continue
		case frameColon:
			i = skipJSONSpace(data, i)
			if i == len(data) || data[i] != ':' {
				return routeJSONScan{}
			}
			i++
			stack[len(stack)-1].state = frameValue
			continue
		case frameCommaOrEnd:
			i = skipJSONSpace(data, i)
			if frame.root {
				if i != len(data) {
					return routeJSONScan{}
				}
				scan.valid = true
				return scan
			}
			if i == len(data) {
				return routeJSONScan{}
			}
			if data[i] == ',' {
				i++
				if frame.object {
					stack[len(stack)-1].state = frameKey
				} else {
					stack[len(stack)-1].state = frameValue
				}
				continue
			}
			if frame.object {
				if data[i] != '}' {
					return routeJSONScan{}
				}
				braceDepth--
			} else if data[i] != ']' {
				return routeJSONScan{}
			}
			i++
			stack = stack[:len(stack)-1]
			valueDone = true
			continue
		}

		i = skipJSONSpace(data, i)
		if i == len(data) {
			return routeJSONScan{}
		}
		switch current := data[i]; {
		case current == '{':
			// A container is never a string field, and the field is settled now:
			// leaving it pending would let the first string inside the container
			// be read as the value.
			scan.capture(pendingCapture, routeJSONValue{kind: routeJSONValueNonString})
			pendingCapture = routeJSONFieldNone
			braceDepth++
			stack = append(stack, routeJSONFrame{object: true, state: frameStart})
			i++
		case current == '[':
			scan.capture(pendingCapture, routeJSONValue{kind: routeJSONValueNonString})
			pendingCapture = routeJSONFieldNone
			stack = append(stack, routeJSONFrame{object: false, state: frameStart})
			i++
		case current == '"':
			end, ok := scanJSONString(data, i)
			if !ok {
				return routeJSONScan{}
			}
			if pendingCapture != routeJSONFieldNone {
				// Only a routing field pays for decoding its string: any other
				// string in the payload is skipped, which matters when a message
				// body holds a megabyte of text.
				scan.capture(pendingCapture, routeJSONValue{kind: routeJSONValueString, text: routeJSONStringText(data[i:end])})
				pendingCapture = routeJSONFieldNone
			}
			i = end
			valueDone = true
		case current == 'n':
			end, ok := scanJSONLiteral(data, i, "null")
			if !ok {
				return routeJSONScan{}
			}
			scan.capture(pendingCapture, routeJSONValue{kind: routeJSONValueNull})
			pendingCapture = routeJSONFieldNone
			i = end
			valueDone = true
		case current == 't':
			end, ok := scanJSONLiteral(data, i, "true")
			if !ok {
				return routeJSONScan{}
			}
			scan.capture(pendingCapture, routeJSONValue{kind: routeJSONValueNonString})
			pendingCapture = routeJSONFieldNone
			i = end
			valueDone = true
		case current == 'f':
			end, ok := scanJSONLiteral(data, i, "false")
			if !ok {
				return routeJSONScan{}
			}
			scan.capture(pendingCapture, routeJSONValue{kind: routeJSONValueNonString})
			pendingCapture = routeJSONFieldNone
			i = end
			valueDone = true
		default:
			end, ok := scanJSONNumber(data, i)
			if !ok {
				return routeJSONScan{}
			}
			scan.capture(pendingCapture, routeJSONValue{kind: routeJSONValueNonString})
			pendingCapture = routeJSONFieldNone
			i = end
			valueDone = true
		}
	}
}

func skipJSONSpace(data []byte, i int) int {
	for i < len(data) {
		switch data[i] {
		case ' ', '\t', '\n', '\r':
			i++
		default:
			return i
		}
	}
	return i
}

// scanJSONString returns the index just past the closing quote of the string
// that starts at data[i].
func scanJSONString(data []byte, i int) (int, bool) {
	i++
	for i < len(data) {
		switch current := data[i]; {
		case current == '"':
			return i + 1, true
		case current == '\\':
			i++
			if i == len(data) {
				return i, false
			}
			switch data[i] {
			case '"', '\\', '/', 'b', 'f', 'n', 'r', 't':
				i++
			case 'u':
				if i+4 >= len(data) {
					return i, false
				}
				for offset := 1; offset <= 4; offset++ {
					if !isJSONHexDigit(data[i+offset]) {
						return i, false
					}
				}
				i += 5
			default:
				return i, false
			}
		case current < 0x20:
			return i, false
		default:
			i++
		}
	}
	return i, false
}

func isJSONHexDigit(current byte) bool {
	return (current >= '0' && current <= '9') ||
		(current >= 'a' && current <= 'f') ||
		(current >= 'A' && current <= 'F')
}

func scanJSONLiteral(data []byte, i int, literal string) (int, bool) {
	if i+len(literal) > len(data) || !bytes.Equal(data[i:i+len(literal)], []byte(literal)) {
		return i, false
	}
	return i + len(literal), true
}

func scanJSONNumber(data []byte, i int) (int, bool) {
	if data[i] == '-' {
		i++
		if i == len(data) {
			return i, false
		}
	}
	switch {
	case data[i] == '0':
		i++
	case data[i] >= '1' && data[i] <= '9':
		for i < len(data) && data[i] >= '0' && data[i] <= '9' {
			i++
		}
	default:
		return i, false
	}
	if i < len(data) && data[i] == '.' {
		i++
		if i == len(data) || data[i] < '0' || data[i] > '9' {
			return i, false
		}
		for i < len(data) && data[i] >= '0' && data[i] <= '9' {
			i++
		}
	}
	if i < len(data) && (data[i] == 'e' || data[i] == 'E') {
		i++
		if i < len(data) && (data[i] == '+' || data[i] == '-') {
			i++
		}
		if i == len(data) || data[i] < '0' || data[i] > '9' {
			return i, false
		}
		for i < len(data) && data[i] >= '0' && data[i] <= '9' {
			i++
		}
	}
	return i, true
}

// jsonKeyIs compares a quoted JSON key with an unescaped target. An escaped key
// is decoded the way the entry always decoded it.
func jsonKeyIs(quoted []byte, target string) bool {
	raw := quoted[1 : len(quoted)-1]
	if bytes.IndexByte(raw, '\\') < 0 {
		if len(raw) != len(target) {
			return false
		}
		for offset := range raw {
			if raw[offset] != target[offset] {
				return false
			}
		}
		return true
	}
	var decoded string
	if common.Unmarshal(quoted, &decoded) == nil {
		return decoded == target
	}
	return string(raw) == target
}

// routeJSONStringText answers the value of a quoted JSON string. gjson decodes
// the escaped form so a model name decodes exactly as it did through a path
// lookup, including lone surrogates.
func routeJSONStringText(quoted []byte) string {
	if bytes.IndexByte(quoted, '\\') < 0 {
		return string(quoted[1 : len(quoted)-1])
	}
	return gjson.ParseBytes(quoted).String()
}
