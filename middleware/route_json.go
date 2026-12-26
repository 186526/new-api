package middleware

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"github.com/tidwall/gjson"
)

// Every JSON relay request is read for its routing fields before a channel is
// chosen, and the body belongs to the client. scanRouteJSON validates the
// payload, counts its "model" keys and records the "model" and "group" values
// in one pass; the entry used to validate the payload, count the keys and pull
// the two fields with three separate traversals of the same bytes. The scan
// copies no key or value text: an unescaped key is compared in place, and only
// a key at brace depth one whose raw text is between five and thirty bytes and
// that contains an escape is decoded once, to at most thirty bytes when the raw
// text is valid UTF-8 and at most three bytes per byte of raw text otherwise,
// since invalid UTF-8 becomes U+FFFD. A value is decoded only once the whole
// payload is known to be valid and the value is known to be kept.
//
// The accepted grammar and the reported errors are the ones the entry always
// had: the validity rules of gjson.ValidBytes, a "model" key counted once per
// occurrence at brace depth one (a key of the root object, or of an object
// whose ancestors are arrays alone, nested to any depth), the first occurrence
// of a field winning, a null field reading as absent, and any other type
// refused by name. A repeated "model" key is refused; a repeated "group" key
// keeps its first value.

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

// routeJSONFieldValue locates the value of one routing field inside the
// payload. A string value is described by its quoted span, which is decoded on
// demand by modelRequest.
type routeJSONFieldValue struct {
	kind  routeJSONValueKind
	start int
	end   int
}

func (value routeJSONFieldValue) asString(data []byte, field string) (string, error) {
	switch value.kind {
	case routeJSONValueString:
		return routeJSONStringText(data[value.start:value.end]), nil
	case routeJSONValueNonString:
		return "", fmt.Errorf("field %s must be a string", field)
	default:
		return "", nil
	}
}

type routeJSONScan struct {
	data       []byte
	valid      bool
	modelCount int
	model      routeJSONFieldValue
	group      routeJSONFieldValue
}

// modelRequest applies the errors of the scan in the order the entry reports
// them: an unreadable payload first, then a repeated model, then a field of the
// wrong type. Only the two fields that survive are decoded here.
func (scan routeJSONScan) modelRequest() (ModelRequest, error) {
	if !scan.valid {
		return ModelRequest{}, errRouteJSONInvalid
	}
	if scan.modelCount > 1 {
		return ModelRequest{}, errRouteJSONModelOnce
	}
	model, err := scan.model.asString(scan.data, "model")
	if err != nil {
		return ModelRequest{}, err
	}
	group, err := scan.group.asString(scan.data, "group")
	if err != nil {
		return ModelRequest{}, err
	}
	return ModelRequest{Model: model, Group: group}, nil
}

// capture records the first value seen for a field. A repeated "model" key is
// refused by modelRequest, and a repeated "group" key keeps this first value,
// because the entry reads the first occurrence.
func (scan *routeJSONScan) capture(field routeJSONField, kind routeJSONValueKind, start, end int) {
	value := routeJSONFieldValue{kind: kind, start: start, end: end}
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

type routeJSONState uint8

const (
	// routeJSONStateValue expects the root value, an array entry, or the value
	// of an object member.
	routeJSONStateValue routeJSONState = iota
	// routeJSONStateValueOrEnd begins an array, where the closing bracket is
	// still allowed.
	routeJSONStateValueOrEnd
	// routeJSONStateKey expects a member key.
	routeJSONStateKey
	// routeJSONStateKeyOrEnd begins an object, where the closing brace is still
	// allowed.
	routeJSONStateKeyOrEnd
	// routeJSONStateColon expects the ':' after a key.
	routeJSONStateColon
	// routeJSONStateCommaOrEnd expects ',' or the closing bracket.
	routeJSONStateCommaOrEnd
	// routeJSONStateEnd has read the root value and expects only trailing space.
	routeJSONStateEnd
	// routeJSONStateDone has accepted the whole payload.
	routeJSONStateDone
)

// routeJSONChunkWords is the size of one overflow chunk in 64-bit words: 2 KiB
// covering the kind of 16384 open containers.
const routeJSONChunkWords = 256

// routeJSONChunkBits is the nesting depth one overflow chunk covers.
const routeJSONChunkBits = routeJSONChunkWords * 64

// routeJSONHeadWords is the inline part of the stack: the kind of 256 open
// containers in 32 bytes of the scanner, which is the depth any payload nesting
// no deeper than that occupies without a chunk.
const routeJSONHeadWords = 4

// routeJSONHeadBits is the nesting depth the inline part covers.
const routeJSONHeadBits = routeJSONHeadWords * 64

// routeJSONContainers stores one bit per open container: 1 for an object, 0 for
// an array. A body of N bytes opens at most N containers at one bit each, so the
// stack is 32 inline bytes plus ceil((N-256)/16384) chunks of 2 KiB, about N/8
// bytes, and growth appends a fresh chunk instead of copying what is already
// there. The default 128 MiB body limit therefore caps the whole stack at about
// 16 MiB, and a payload that nests no deeper than 256 containers allocates no
// chunk.
type routeJSONContainers struct {
	head  [routeJSONHeadWords]uint64
	extra []*[routeJSONChunkWords]uint64
	depth int
}

// bitWord appends the chunks up to the one that holds index and answers the word
// and the mask naming its bit.
func (stack *routeJSONContainers) bitWord(index int) (*uint64, uint64) {
	mask := uint64(1) << (index % 64)
	if index < routeJSONHeadBits {
		return &stack.head[index/64], mask
	}
	chunk := (index - routeJSONHeadBits) / routeJSONChunkBits
	word := (index - routeJSONHeadBits) / 64 % routeJSONChunkWords
	for len(stack.extra) <= chunk {
		stack.extra = append(stack.extra, new([routeJSONChunkWords]uint64))
	}
	return &stack.extra[chunk][word], mask
}

func (stack *routeJSONContainers) push(object bool) {
	word, mask := stack.bitWord(stack.depth)
	if object {
		*word |= mask
	} else {
		*word &^= mask
	}
	stack.depth++
}

func (stack *routeJSONContainers) pop() bool {
	stack.depth--
	word, mask := stack.bitWord(stack.depth)
	return *word&mask != 0
}

func (stack *routeJSONContainers) topObject() bool {
	word, mask := stack.bitWord(stack.depth - 1)
	return *word&mask != 0
}

// routeJSONParser is the mutable state of one scan. The four scan methods
// advance it one token each, so no single function carries the whole grammar.
type routeJSONParser struct {
	scan        routeJSONScan
	data        []byte
	containers  routeJSONContainers
	state       routeJSONState
	objectDepth int
	pending     routeJSONField
	i           int
}

// scanRouteJSON validates data as one JSON payload and collects its routing
// fields in the same pass. Only the current state is kept: when a value
// completes, its parent container always resumes at a comma or its closing
// bracket, so the stack remembers the kind of each open container and nothing
// else.
func scanRouteJSON(data []byte) routeJSONScan {
	parser := routeJSONParser{scan: routeJSONScan{data: data}, data: data}
	for parser.state != routeJSONStateDone {
		if !parser.step() {
			return routeJSONScan{}
		}
	}
	return parser.scan
}

// step advances the parser by one token. It reports whether the payload is
// still readable.
func (parser *routeJSONParser) step() bool {
	switch parser.state {
	case routeJSONStateValue, routeJSONStateValueOrEnd:
		return parser.scanValue()
	case routeJSONStateKey, routeJSONStateKeyOrEnd:
		return parser.scanKey()
	case routeJSONStateColon:
		return parser.scanColon()
	case routeJSONStateCommaOrEnd:
		return parser.scanCommaOrEnd()
	default:
		return parser.scanEnd()
	}
}

// scanValue reads one value, or closes an array that was just opened.
func (parser *routeJSONParser) scanValue() bool {
	data := parser.data
	parser.i = skipJSONSpace(data, parser.i)
	if parser.i == len(data) {
		return false
	}
	if data[parser.i] == ']' && parser.state == routeJSONStateValueOrEnd {
		parser.containers.pop()
		parser.i++
		parser.finishContainer()
		return true
	}
	if data[parser.i] != '{' && data[parser.i] != '[' {
		return parser.scanScalar()
	}
	// A container is never a string field, and the field is settled now: leaving
	// it pending would let the first string inside the container be read as the
	// value.
	parser.settle(routeJSONValueNonString, 0, 0)
	object := data[parser.i] == '{'
	if object {
		parser.objectDepth++
	}
	parser.containers.push(object)
	parser.i++
	if object {
		parser.state = routeJSONStateKeyOrEnd
	} else {
		parser.state = routeJSONStateValueOrEnd
	}
	return true
}

// scanScalar reads a string, a literal or a number and hands it to the field
// waiting for it.
func (parser *routeJSONParser) scanScalar() bool {
	end, kind, ok := scanRouteJSONScalar(parser.data, parser.i)
	if !ok {
		return false
	}
	parser.settle(kind, parser.i, end)
	parser.i = end
	parser.state = routeJSONStateCommaOrEnd
	parser.finishContainer()
	return true
}

// scanKey reads a member key, or closes an object that was just opened.
func (parser *routeJSONParser) scanKey() bool {
	data := parser.data
	parser.i = skipJSONSpace(data, parser.i)
	if parser.i == len(data) {
		return false
	}
	if data[parser.i] == '}' && parser.state == routeJSONStateKeyOrEnd {
		if parser.containers.pop() {
			parser.objectDepth--
		}
		parser.i++
		parser.finishContainer()
		return true
	}
	if data[parser.i] != '"' {
		return false
	}
	end, ok := scanJSONString(data, parser.i)
	if !ok {
		return false
	}
	// A key at brace depth one is what the entry has always counted: a key of
	// the root object, or of an object whose ancestors are arrays alone, nested
	// to any depth. Only the root object's own members are read as values.
	field := routeJSONRoutingKey(data[parser.i:end], parser.objectDepth == 1)
	if field == routeJSONFieldModel {
		parser.scan.modelCount++
	}
	if field != routeJSONFieldNone && parser.containers.depth == 1 {
		parser.pending = field
	}
	parser.i = end
	parser.state = routeJSONStateColon
	return true
}

func (parser *routeJSONParser) scanColon() bool {
	parser.i = skipJSONSpace(parser.data, parser.i)
	if parser.i == len(parser.data) || parser.data[parser.i] != ':' {
		return false
	}
	parser.i++
	parser.state = routeJSONStateValue
	return true
}

func (parser *routeJSONParser) scanCommaOrEnd() bool {
	data := parser.data
	parser.i = skipJSONSpace(data, parser.i)
	if parser.i == len(data) {
		return false
	}
	object := parser.containers.topObject()
	if data[parser.i] == ',' {
		parser.i++
		if object {
			parser.state = routeJSONStateKey
		} else {
			parser.state = routeJSONStateValue
		}
		return true
	}
	if object {
		if data[parser.i] != '}' {
			return false
		}
		parser.objectDepth--
	} else if data[parser.i] != ']' {
		return false
	}
	parser.containers.pop()
	parser.i++
	parser.finishContainer()
	return true
}

func (parser *routeJSONParser) scanEnd() bool {
	if skipJSONSpace(parser.data, parser.i) != len(parser.data) {
		return false
	}
	parser.scan.valid = true
	parser.state = routeJSONStateDone
	return true
}

// finishContainer moves to the state that follows a completed value. A value
// that closed the outermost container ends the payload.
func (parser *routeJSONParser) finishContainer() {
	parser.state = routeJSONStateEnd
	if parser.containers.depth > 0 {
		parser.state = routeJSONStateCommaOrEnd
	}
}

// settle assigns the value just read to the field waiting for it. Only the span
// of a string is recorded, never its text.
func (parser *routeJSONParser) settle(kind routeJSONValueKind, start, end int) {
	if parser.pending == routeJSONFieldNone {
		return
	}
	parser.scan.capture(parser.pending, kind, start, end)
	parser.pending = routeJSONFieldNone
}

// scanRouteJSONScalar scans the value that starts at data[i] and names the kind
// to record for it. Containers and the closing bracket are handled by the caller.
func scanRouteJSONScalar(data []byte, i int) (int, routeJSONValueKind, bool) {
	switch data[i] {
	case '"':
		end, ok := scanJSONString(data, i)
		if !ok {
			return i, routeJSONValueAbsent, false
		}
		return end, routeJSONValueString, true
	case 'n':
		end, ok := scanJSONLiteral(data, i, routeJSONNullBytes)
		if !ok {
			return i, routeJSONValueAbsent, false
		}
		return end, routeJSONValueNull, true
	case 't':
		end, ok := scanJSONLiteral(data, i, routeJSONTrueBytes)
		if !ok {
			return i, routeJSONValueAbsent, false
		}
		return end, routeJSONValueNonString, true
	case 'f':
		end, ok := scanJSONLiteral(data, i, routeJSONFalseBytes)
		if !ok {
			return i, routeJSONValueAbsent, false
		}
		return end, routeJSONValueNonString, true
	default:
		end, ok := scanJSONNumber(data, i)
		if !ok {
			return i, routeJSONValueAbsent, false
		}
		return end, routeJSONValueNonString, true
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
		// Skip eight ordinary bytes at a time. A control byte borrows
		// when subtracting 0x20. XOR turns a quote or escape into zero
		// for the same test with 0x01. Recheck the whole matching word
		// bytewise so a borrow across byte boundaries cannot hide errors.
		for len(data)-i >= 8 {
			const ones = 0x0101010101010101
			const high = 0x8080808080808080
			word := binary.LittleEndian.Uint64(data[i:])
			quotes, escapes := word^(ones*'"'), word^(ones*'\\')
			control := (word - 0x20*ones) &^ word
			special := (quotes-ones)&^quotes | (escapes-ones)&^escapes
			if (control|special)&high != 0 {
				break
			}
			i += 8
		}
		if i == len(data) {
			break
		}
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

var (
	routeJSONNullBytes  = []byte("null")
	routeJSONTrueBytes  = []byte("true")
	routeJSONFalseBytes = []byte("false")
)

func scanJSONLiteral(data []byte, i int, literal []byte) (int, bool) {
	if !bytes.HasPrefix(data[i:], literal) {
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

// routeJSONRoutingKey names the routing field a quoted member key refers to,
// and counts nothing outside brace depth one. The two targets are the five
// ASCII characters of "model" and "group": an escape sequence is the only way a
// longer raw key can name one of them, and the longest escape takes six bytes
// per source letter, so a raw key shorter than five or longer than thirty bytes
// cannot name either target however it is escaped. Other keys are compared byte
// for byte, and a candidate that does contain an escape is decoded once.
func routeJSONRoutingKey(quoted []byte, atBraceDepthOne bool) routeJSONField {
	if !atBraceDepthOne {
		return routeJSONFieldNone
	}
	raw := quoted[1 : len(quoted)-1]
	if len(raw) < 5 || len(raw) > 30 {
		return routeJSONFieldNone
	}
	if bytes.IndexByte(raw, '\\') < 0 {
		switch {
		case routeJSONKeyIs(raw, "model"):
			return routeJSONFieldModel
		case routeJSONKeyIs(raw, "group"):
			return routeJSONFieldGroup
		}
		return routeJSONFieldNone
	}
	var decoded string
	if common.Unmarshal(quoted, &decoded) != nil {
		return routeJSONFieldNone
	}
	switch decoded {
	case "model":
		return routeJSONFieldModel
	case "group":
		return routeJSONFieldGroup
	}
	return routeJSONFieldNone
}

func routeJSONKeyIs(raw []byte, target string) bool {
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

// routeJSONStringText answers the value of a quoted JSON string. gjson decodes
// the escaped form so a model name decodes exactly as it did through a path
// lookup, including lone surrogates.
func routeJSONStringText(quoted []byte) string {
	if bytes.IndexByte(quoted, '\\') < 0 {
		return string(quoted[1 : len(quoted)-1])
	}
	return gjson.ParseBytes(quoted).String()
}
