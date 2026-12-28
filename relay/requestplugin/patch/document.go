package requestpatch

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/big"
	"strconv"
	"strings"

	"github.com/186526/new-api/common"
	"github.com/tidwall/gjson"
)

// node is a JSON value that keeps object member order and the text of
// every scalar and member name it was parsed from.
type node struct {
	kind    byte // '{', '[' or 0 for a scalar
	keys    []string
	rawKeys []string
	values  []*node
	raw     string
}

func parseDocument(body []byte) (*node, error) {
	if !gjson.ValidBytes(body) {
		return nil, fmt.Errorf("json.patch needs a JSON body")
	}
	return parseNode(gjson.ParseBytes(body), 0)
}

func parseValue(raw json.RawMessage) (*node, error) {
	if !gjson.ValidBytes(raw) {
		return nil, fmt.Errorf("value is not valid JSON")
	}
	return parseNode(gjson.ParseBytes(raw), 0)
}

func parseNode(value gjson.Result, depth int) (*node, error) {
	if depth > maxDepth {
		return nil, fmt.Errorf("JSON nests deeper than %d levels", maxDepth)
	}
	switch {
	case value.IsObject():
		parsed := &node{kind: '{'}
		var err error
		value.ForEach(func(key, member gjson.Result) bool {
			var child *node
			if child, err = parseNode(member, depth+1); err != nil {
				return false
			}
			parsed.keys = append(parsed.keys, key.String())
			parsed.rawKeys = append(parsed.rawKeys, key.Raw)
			parsed.values = append(parsed.values, child)
			return true
		})
		return parsed, err
	case value.IsArray():
		parsed := &node{kind: '['}
		var err error
		value.ForEach(func(_, item gjson.Result) bool {
			var child *node
			if child, err = parseNode(item, depth+1); err != nil {
				return false
			}
			parsed.values = append(parsed.values, child)
			return true
		})
		return parsed, err
	default:
		return &node{raw: strings.TrimSpace(value.Raw)}, nil
	}
}

func (n *node) clone() *node {
	cloned := &node{kind: n.kind, raw: n.raw}
	if n.kind == 0 {
		return cloned
	}
	cloned.keys = append([]string(nil), n.keys...)
	cloned.rawKeys = append([]string(nil), n.rawKeys...)
	cloned.values = make([]*node, len(n.values))
	for index, value := range n.values {
		cloned.values[index] = value.clone()
	}
	return cloned
}

// encodedSize is the length of the value's JSON text as encode writes it,
// counted until it passes limit.
func (n *node) encodedSize(limit int64) int64 {
	if n.kind == 0 {
		return int64(len(n.raw))
	}
	size := int64(2)
	for index, value := range n.values {
		if index > 0 {
			size++
		}
		if n.kind == '{' {
			size += int64(len(n.rawKeys[index])) + 1
		}
		if size += value.encodedSize(limit - size); size > limit {
			return size
		}
	}
	return size
}

func (n *node) encode(out *bytes.Buffer) {
	switch n.kind {
	case '{':
		out.WriteByte('{')
		for index, value := range n.values {
			if index > 0 {
				out.WriteByte(',')
			}
			out.WriteString(n.rawKeys[index])
			out.WriteByte(':')
			value.encode(out)
		}
		out.WriteByte('}')
	case '[':
		out.WriteByte('[')
		for index, value := range n.values {
			if index > 0 {
				out.WriteByte(',')
			}
			value.encode(out)
		}
		out.WriteByte(']')
	default:
		out.WriteString(n.raw)
	}
}

func (n *node) member(name string) int {
	for index, key := range n.keys {
		if key == name {
			return index
		}
	}
	return -1
}

func (n *node) setMember(name string, value *node) {
	if index := n.member(name); index >= 0 {
		n.values[index] = value
		return
	}
	encodedName, _ := common.Marshal(name)
	n.keys = append(n.keys, name)
	n.rawKeys = append(n.rawKeys, string(encodedName))
	n.values = append(n.values, value)
}

func (n *node) removeAt(index int) {
	if n.kind == '{' {
		n.keys = append(n.keys[:index], n.keys[index+1:]...)
		n.rawKeys = append(n.rawKeys[:index], n.rawKeys[index+1:]...)
	}
	n.values = append(n.values[:index], n.values[index+1:]...)
}

// parsePointer splits an RFC 6901 JSON Pointer into reference tokens.
func parsePointer(pointer string) ([]string, error) {
	if pointer == "" {
		return nil, nil
	}
	if !strings.HasPrefix(pointer, "/") {
		return nil, fmt.Errorf("path %q must be empty or start with /", pointer)
	}
	tokens := strings.Split(pointer[1:], "/")
	for index, token := range tokens {
		for position := 0; position < len(token); position++ {
			if token[position] != '~' {
				continue
			}
			if position+1 >= len(token) || (token[position+1] != '0' && token[position+1] != '1') {
				return nil, fmt.Errorf("path %q has an invalid ~ escape", pointer)
			}
		}
		tokens[index] = strings.ReplaceAll(strings.ReplaceAll(token, "~1", "/"), "~0", "~")
	}
	return tokens, nil
}

// arrayIndex reads an RFC 6901 array index: digits without a leading zero.
func arrayIndex(token string, length int, allowEnd bool) (int, error) {
	if token == "-" && allowEnd {
		return length, nil
	}
	if token == "" || (len(token) > 1 && token[0] == '0') {
		return 0, fmt.Errorf("array index %q is invalid", token)
	}
	for _, character := range token {
		if character < '0' || character > '9' {
			return 0, fmt.Errorf("array index %q is invalid", token)
		}
	}
	index, err := strconv.Atoi(token)
	if err != nil {
		return 0, fmt.Errorf("array index %q is invalid", token)
	}
	limit := length - 1
	if allowEnd {
		limit = length
	}
	if index > limit {
		return 0, fmt.Errorf("array index %d is out of range", index)
	}
	return index, nil
}

// resolve returns the value at tokens.
func resolve(root *node, tokens []string) (*node, error) {
	current := root
	for _, token := range tokens {
		switch current.kind {
		case '{':
			index := current.member(token)
			if index < 0 {
				return nil, fmt.Errorf("member %q does not exist", token)
			}
			current = current.values[index]
		case '[':
			index, err := arrayIndex(token, len(current.values), false)
			if err != nil {
				return nil, err
			}
			current = current.values[index]
		default:
			return nil, fmt.Errorf("cannot reference %q inside a scalar", token)
		}
	}
	return current, nil
}

func applyOperations(document *node, operations []Operation, size *int64) (*node, error) {
	root := document.clone()
	for index, operation := range operations {
		var err error
		root, err = applyOperation(root, operation, size)
		if err != nil {
			return nil, fmt.Errorf("ops[%d] %s %s: %w", index, operation.Op, operation.Path, err)
		}
	}
	return root, nil
}

func applyOperation(root *node, operation Operation, size *int64) (*node, error) {
	tokens, err := parsePointer(operation.Path)
	if err != nil {
		return nil, err
	}
	switch operation.Op {
	case "add":
		value, err := parseValue(operation.Value)
		if err != nil {
			return nil, err
		}
		return add(root, tokens, value)
	case "remove":
		if len(tokens) == 0 {
			return nil, fmt.Errorf("cannot remove the whole document")
		}
		_, err = remove(root, tokens)
		return root, err
	case "replace":
		value, err := parseValue(operation.Value)
		if err != nil {
			return nil, err
		}
		if len(tokens) == 0 {
			return value, nil
		}
		parent, err := resolve(root, tokens[:len(tokens)-1])
		if err != nil {
			return nil, err
		}
		last := tokens[len(tokens)-1]
		switch parent.kind {
		case '{':
			index := parent.member(last)
			if index < 0 {
				return nil, fmt.Errorf("member %q does not exist", last)
			}
			parent.values[index] = value
		case '[':
			index, err := arrayIndex(last, len(parent.values), false)
			if err != nil {
				return nil, err
			}
			parent.values[index] = value
		default:
			return nil, fmt.Errorf("cannot replace %q inside a scalar", last)
		}
		return root, nil
	case "move":
		fromTokens, err := parsePointer(operation.From)
		if err != nil {
			return nil, err
		}
		if isProperPrefix(fromTokens, tokens) {
			return nil, fmt.Errorf("cannot move a value into itself")
		}
		if len(fromTokens) == 0 {
			if len(tokens) == 0 {
				return root, nil
			}
			return nil, fmt.Errorf("cannot move the whole document")
		}
		value, err := remove(root, fromTokens)
		if err != nil {
			return nil, err
		}
		return add(root, tokens, value)
	case "copy":
		fromTokens, err := parsePointer(operation.From)
		if err != nil {
			return nil, err
		}
		value, err := resolve(root, fromTokens)
		if err != nil {
			return nil, err
		}
		// A copy of the root doubles the body, so a few of them would pass
		// any limit: the copy fails before it is made.
		limit := MaxBodyBytes()
		if *size += value.encodedSize(limit - *size); *size > limit {
			return nil, fmt.Errorf("the patched body would exceed %d MB: %w", limit>>20, common.ErrRequestBodyTooLarge)
		}
		return add(root, tokens, value.clone())
	case "test":
		expected, err := parseValue(operation.Value)
		if err != nil {
			return nil, err
		}
		actual, err := resolve(root, tokens)
		if err != nil {
			return nil, err
		}
		if !equal(actual, expected) {
			return nil, fmt.Errorf("test failed")
		}
		return root, nil
	}
	return nil, fmt.Errorf("unsupported operation")
}

func isProperPrefix(prefix, tokens []string) bool {
	if len(prefix) >= len(tokens) {
		return false
	}
	for index := range prefix {
		if prefix[index] != tokens[index] {
			return false
		}
	}
	return true
}

func add(root *node, tokens []string, value *node) (*node, error) {
	if len(tokens) == 0 {
		return value, nil
	}
	parent, err := resolve(root, tokens[:len(tokens)-1])
	if err != nil {
		return nil, err
	}
	last := tokens[len(tokens)-1]
	switch parent.kind {
	case '{':
		parent.setMember(last, value)
	case '[':
		index, err := arrayIndex(last, len(parent.values), true)
		if err != nil {
			return nil, err
		}
		parent.values = append(parent.values, nil)
		copy(parent.values[index+1:], parent.values[index:])
		parent.values[index] = value
	default:
		return nil, fmt.Errorf("cannot add %q inside a scalar", last)
	}
	return root, nil
}

func remove(root *node, tokens []string) (*node, error) {
	parent, err := resolve(root, tokens[:len(tokens)-1])
	if err != nil {
		return nil, err
	}
	last := tokens[len(tokens)-1]
	switch parent.kind {
	case '{':
		index := parent.member(last)
		if index < 0 {
			return nil, fmt.Errorf("member %q does not exist", last)
		}
		removed := parent.values[index]
		parent.removeAt(index)
		return removed, nil
	case '[':
		index, err := arrayIndex(last, len(parent.values), false)
		if err != nil {
			return nil, err
		}
		removed := parent.values[index]
		parent.removeAt(index)
		return removed, nil
	default:
		return nil, fmt.Errorf("cannot remove %q inside a scalar", last)
	}
}

// equal compares two values as RFC 6902 test does: objects by member set,
// numbers by value and strings after unescaping.
func equal(left, right *node) bool {
	if left.kind != right.kind {
		return false
	}
	switch left.kind {
	case '{':
		if len(left.keys) != len(right.keys) {
			return false
		}
		for index, key := range left.keys {
			other := right.member(key)
			if other < 0 || !equal(left.values[index], right.values[other]) {
				return false
			}
		}
		return true
	case '[':
		if len(left.values) != len(right.values) {
			return false
		}
		for index := range left.values {
			if !equal(left.values[index], right.values[index]) {
				return false
			}
		}
		return true
	}
	leftValue, rightValue := gjson.Parse(left.raw), gjson.Parse(right.raw)
	if leftValue.Type != rightValue.Type {
		return false
	}
	switch leftValue.Type {
	case gjson.String:
		return leftValue.String() == rightValue.String()
	case gjson.Number:
		leftNumber, leftOK := new(big.Rat).SetString(left.raw)
		rightNumber, rightOK := new(big.Rat).SetString(right.raw)
		return leftOK && rightOK && leftNumber.Cmp(rightNumber) == 0
	default:
		return left.raw == right.raw
	}
}
