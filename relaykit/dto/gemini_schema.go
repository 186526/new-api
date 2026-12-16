package dto

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
)

// jsonSchemaTypeNames are the type names JSON Schema defines. Gemini's typed
// Schema spells the same names as an uppercase enum, and a JSON Schema
// consumer such as the Chat Completions json_schema member accepts only these.
var jsonSchemaTypeNames = []string{"object", "array", "string", "integer", "number", "boolean", "null"}

// schemaSubschemaMembers name the schema members whose value is a subschema, a
// list of subschemas, or a boolean standing for one. The walker descends into
// each of them, so a schema written against any draft keeps its types
// lowercase; additionalItems and contentSchema are the Draft-07 and 2019-09
// spellings, which a client may still send in either request member.
var schemaSubschemaMembers = []string{
	"items",
	"prefixItems",
	"additionalItems",
	"anyOf",
	"oneOf",
	"allOf",
	"not",
	"if",
	"then",
	"else",
	"contains",
	"propertyNames",
	"additionalProperties",
	"unevaluatedProperties",
	"unevaluatedItems",
	"contentSchema",
}

// schemaMapMembers name the schema members whose value maps client-chosen names
// to subschemas. Those names are not schema members, so each value is walked as
// a schema root of its own rather than as a member of this schema. dependencies
// is the Draft-07 spelling of dependentSchemas; its value may instead be a list
// of property names, which the walker copies through untouched.
var schemaMapMembers = []string{"properties", "$defs", "definitions", "patternProperties", "dependentSchemas", "dependencies"}

// NormalizeGeminiResponseSchemaTypes rewrites every type in a Gemini response
// schema to the lowercase spelling JSON Schema defines. Gemini's typed Schema
// uses an uppercase enum (OBJECT, STRING, NUMBER, INTEGER, BOOLEAN, ARRAY,
// NULL), and passing that spelling on to a JSON Schema consumer makes the
// upstream reject the request. Both members that carry a schema reach this
// function — responseJsonSchema, which holds a whole JSON Schema document, and
// responseSchema, which holds the typed subset — so the walker covers every
// place either grammar allows a subschema.
//
// The rewrite is done on the client's bytes: only the quoted type values are
// replaced and every other byte is copied through, so a number wider than a
// float64 keeps its digits and every object keeps the client's member order.
// The schema is never decoded into a value and re-encoded. A schema that needs
// no rewrite is returned as the bytes it arrived as.
func NormalizeGeminiResponseSchemaTypes(schema json.RawMessage) (json.RawMessage, error) {
	if len(schema) == 0 {
		return schema, nil
	}
	decoder := json.NewDecoder(bytes.NewReader(schema))
	// The walker never reads a number as a value; UseNumber keeps it from being
	// parsed as a float64 on the way past.
	decoder.UseNumber()
	rewriter := schemaTypeRewriter{input: schema, decoder: decoder}
	if err := rewriter.rewriteRoot(); err != nil {
		return nil, err
	}
	if len(rewriter.replacements) == 0 {
		return schema, nil
	}
	return rewriter.apply(), nil
}

// replacement is one type value to overwrite, in input byte offsets.
type replacement struct {
	start int
	end   int
	value string
}

// schemaTypeRewriter walks the raw bytes of one schema. It reads tokens to
// learn where each value sits and records the type values that need the
// lowercase spelling, leaving every byte between them untouched.
type schemaTypeRewriter struct {
	input        json.RawMessage
	decoder      *json.Decoder
	replacements []replacement
}

// rewriteRoot consumes the whole schema and rejects trailing content, so a
// malformed request is reported here rather than reaching the upstream.
func (r *schemaTypeRewriter) rewriteRoot() error {
	token, err := r.decoder.Token()
	if err != nil {
		return fmt.Errorf("the schema is not valid JSON: %w", err)
	}
	if err := r.rewriteConsumed(token, ""); err != nil {
		return err
	}
	if _, err := r.decoder.Token(); !errors.Is(err, io.EOF) {
		return errors.New("the schema is not valid JSON: unexpected data after the schema")
	}
	return nil
}

// apply rebuilds the schema from the input bytes with each type value swapped.
func (r *schemaTypeRewriter) apply() json.RawMessage {
	output := make([]byte, 0, len(r.input)+len(r.replacements)*8)
	copied := 0
	for _, entry := range r.replacements {
		output = append(output, r.input[copied:entry.start]...)
		output = append(output, entry.value...)
		copied = entry.end
	}
	return append(output, r.input[copied:]...)
}

// rewriteConsumed continues rewriting a value whose first token is already
// read. Only an object can carry a schema member, so a scalar is left alone.
func (r *schemaTypeRewriter) rewriteConsumed(token json.Token, path string) error {
	delimiter, isDelimiter := token.(json.Delim)
	if !isDelimiter {
		return nil
	}
	switch delimiter {
	case '{':
		return r.rewriteObjectMembers(path)
	case '[':
		for index := 0; ; index++ {
			element, err := r.decoder.Token()
			if err != nil {
				return fmt.Errorf("the schema is not valid JSON: %w", err)
			}
			if element == json.Delim(']') {
				return nil
			}
			if err := r.rewriteConsumed(element, joinSchemaPath(path, "["+strconv.Itoa(index)+"]")); err != nil {
				return err
			}
		}
	}
	return nil
}

// rewriteObjectMembers visits the members of one schema object. A member that
// holds a subschema is descended into; every other member is skipped, so the
// walker never mistakes a property name for a schema member.
func (r *schemaTypeRewriter) rewriteObjectMembers(path string) error {
	for {
		token, err := r.decoder.Token()
		if err != nil {
			return fmt.Errorf("the schema is not valid JSON: %w", err)
		}
		if token == json.Delim('}') {
			return nil
		}
		member, isString := token.(string)
		if !isString {
			return fmt.Errorf("the schema is not valid JSON: expected a member name at %s", responseSchemaPath(path))
		}
		switch {
		case member == "type":
			if err := r.rewriteTypeMember(path); err != nil {
				return err
			}
		case slices.Contains(schemaMapMembers, member):
			if err := r.rewriteSchemaMap(path, member); err != nil {
				return err
			}
		case slices.Contains(schemaSubschemaMembers, member):
			value, err := r.decoder.Token()
			if err != nil {
				return fmt.Errorf("the schema is not valid JSON: %w", err)
			}
			if err := r.rewriteConsumed(value, joinSchemaPath(path, member)); err != nil {
				return err
			}
		default:
			if err := r.skipValue(); err != nil {
				return err
			}
		}
	}
}

// rewriteSchemaMap walks the schemas behind a member whose value maps names to
// schemas. The names belong to the client, so a definition called "type" is a
// schema root rather than this schema's type member.
func (r *schemaTypeRewriter) rewriteSchemaMap(path string, member string) error {
	token, err := r.decoder.Token()
	if err != nil {
		return fmt.Errorf("the schema is not valid JSON: %w", err)
	}
	if token != json.Delim('{') {
		return r.skipConsumed(token)
	}
	for {
		token, err := r.decoder.Token()
		if err != nil {
			return fmt.Errorf("the schema is not valid JSON: %w", err)
		}
		if token == json.Delim('}') {
			return nil
		}
		name, isString := token.(string)
		if !isString {
			return fmt.Errorf("the schema is not valid JSON: expected a name at %s", responseSchemaPath(path))
		}
		value, err := r.decoder.Token()
		if err != nil {
			return fmt.Errorf("the schema is not valid JSON: %w", err)
		}
		if err := r.rewriteConsumed(value, joinSchemaPath(path, member+"."+name)); err != nil {
			return err
		}
	}
}

// rewriteTypeMember validates the type value and records the spelling to write.
func (r *schemaTypeRewriter) rewriteTypeMember(path string) error {
	start := r.decoder.InputOffset()
	token, err := r.decoder.Token()
	if err != nil {
		return fmt.Errorf("the schema is not valid JSON: %w", err)
	}
	end := r.decoder.InputOffset()

	if name, isString := token.(string); isString {
		return r.recordTypeValue(name, r.input[start:end], start, path)
	}
	if token != json.Delim('[') {
		return fmt.Errorf("the type at %s must be a string or a list of strings, got %s",
			responseSchemaPath(path), jsonTokenKind(token))
	}
	for index := 0; ; index++ {
		entryStart := r.decoder.InputOffset()
		entry, err := r.decoder.Token()
		if err != nil {
			return fmt.Errorf("the schema is not valid JSON: %w", err)
		}
		entryEnd := r.decoder.InputOffset()
		if entry == json.Delim(']') {
			return nil
		}
		name, isString := entry.(string)
		if !isString {
			return fmt.Errorf("the type at %s must be a list of strings, but entry %d is %s",
				responseSchemaPath(path), index, jsonTokenKind(entry))
		}
		if err := r.recordTypeValue(name, r.input[entryStart:entryEnd], entryStart, path); err != nil {
			return err
		}
	}
}

// recordTypeValue checks one type name and records the replacement when its
// spelling has to change. span is the raw bytes the token was read from, which
// still carry the colon or comma that preceded it.
func (r *schemaTypeRewriter) recordTypeValue(name string, span []byte, offset int64, path string) error {
	lowered := strings.ToLower(strings.TrimSpace(name))
	if !slices.Contains(jsonSchemaTypeNames, lowered) {
		return fmt.Errorf("the type at %s is %q, which is not one of %s",
			responseSchemaPath(path), name, strings.Join(jsonSchemaTypeNames, ", "))
	}
	if lowered == name {
		return nil
	}
	literalStart, literalEnd, found := stringLiteralSpan(span)
	if !found {
		return fmt.Errorf("the schema is not valid JSON: the type at %s is not a quoted string", responseSchemaPath(path))
	}
	r.replacements = append(r.replacements, replacement{
		start: int(offset) + literalStart,
		end:   int(offset) + literalEnd,
		value: `"` + lowered + `"`,
	})
	return nil
}

// stringLiteralSpan locates the quoted string inside a token's raw bytes. The
// token span starts at the colon or comma that preceded the value.
func stringLiteralSpan(span []byte) (int, int, bool) {
	for start := 0; start < len(span); start++ {
		if span[start] != '"' {
			continue
		}
		for end := start + 1; end < len(span); end++ {
			switch span[end] {
			case '\\':
				end++
			case '"':
				return start, end + 1, true
			}
		}
		return 0, 0, false
	}
	return 0, 0, false
}

// skipValue consumes a value this walker does not look inside.
func (r *schemaTypeRewriter) skipValue() error {
	token, err := r.decoder.Token()
	if err != nil {
		return fmt.Errorf("the schema is not valid JSON: %w", err)
	}
	return r.skipConsumed(token)
}

func (r *schemaTypeRewriter) skipConsumed(token json.Token) error {
	delimiter, isDelimiter := token.(json.Delim)
	if !isDelimiter {
		return nil
	}
	switch delimiter {
	case '{':
		for {
			key, err := r.decoder.Token()
			if err != nil {
				return fmt.Errorf("the schema is not valid JSON: %w", err)
			}
			if key == json.Delim('}') {
				return nil
			}
			if err := r.skipValue(); err != nil {
				return err
			}
		}
	case '[':
		for {
			element, err := r.decoder.Token()
			if err != nil {
				return fmt.Errorf("the schema is not valid JSON: %w", err)
			}
			if element == json.Delim(']') {
				return nil
			}
			if err := r.skipConsumed(element); err != nil {
				return err
			}
		}
	}
	return nil
}

func jsonTokenKind(token json.Token) string {
	switch typed := token.(type) {
	case string:
		return "a string"
	case json.Number:
		return "a number"
	case bool:
		return "a boolean"
	case nil:
		return "null"
	case json.Delim:
		switch typed {
		case '{':
			return "an object"
		case '[':
			return "a list"
		}
	}
	return "an unsupported value"
}

func joinSchemaPath(path string, member string) string {
	if path == "" {
		return member
	}
	return path + "." + member
}

func responseSchemaPath(path string) string {
	if path == "" {
		return "the schema root"
	}
	return path
}
