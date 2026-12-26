package cachebreakdiff

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	jsoniter "github.com/json-iterator/go"
	"github.com/tidwall/gjson"
)

type sessionMetadata struct {
	session string
	client  string
	user    string
}

func Identity(headers http.Header, raw []byte) string {
	// Every supported JSON field lives under metadata or client_metadata.
	// Escaped field names must still go through the JSON parser.
	if !bytes.Contains(raw, []byte("metadata")) && bytes.IndexByte(raw, '\\') < 0 {
		return sessionMetadata{}.identity(headers)
	}
	if len(raw) > 1<<20 {
		return ReaderIdentity(headers, bytes.NewReader(raw))
	}
	return readMetadata(jsoniter.ParseBytes(jsoniter.ConfigDefault, raw), 0).identity(headers)
}

// ReaderIdentity uses bounded memory for spilled JSON, including a single
// multi-megabyte base64 value anywhere before the metadata.
func ReaderIdentity(headers http.Header, reader io.Reader) string {
	parser := jsoniter.Parse(jsoniter.ConfigDefault, &identityReader{reader: reader}, 16<<10)
	return readMetadata(parser, 0).identity(headers)
}

func readMetadata(parser *jsoniter.Iterator, depth int) sessionMetadata {
	var fields, nested sessionMetadata
	var wrapped bool
	if parser.WhatIsNext() != jsoniter.ObjectValue {
		return fields
	}
	parser.ReadObjectCB(func(value *jsoniter.Iterator, name string) bool {
		switch {
		case value.WhatIsNext() != jsoniter.ObjectValue:
			value.Skip()
		case name == "response" && depth == 0:
			nested, wrapped = readMetadata(value, 1), true
		case name == "request" && depth < 2 && !wrapped:
			nested, wrapped = readMetadata(value, 2), true
		case name == "metadata" || name == "client_metadata":
			fields.read(value, name)
		default:
			value.Skip()
		}
		return value.Error == nil
	})
	if wrapped {
		return nested
	}
	return fields
}

func (fields *sessionMetadata) read(parser *jsoniter.Iterator, name string) {
	parser.ReadObjectCB(func(value *jsoniter.Iterator, key string) bool {
		switch {
		case value.WhatIsNext() != jsoniter.StringValue:
			value.Skip()
		case name == "metadata" && key == "session_id":
			fields.session = strings.TrimSpace(value.ReadString())
		case name == "metadata" && key == "user_id":
			fields.user = value.ReadString()
		case name == "client_metadata" && key == "session_id":
			fields.client = strings.TrimSpace(value.ReadString())
		default:
			value.Skip()
		}
		return value.Error == nil
	})
}

// The fixed session header names already use http.CanonicalHeaderKey spelling.
func sessionHeader(headers http.Header, canonicalName string) string {
	values := headers[canonicalName]
	if len(values) == 0 {
		return ""
	}
	return strings.TrimSpace(values[0])
}

func (fields sessionMetadata) identity(headers http.Header) string {
	root := sessionHeader(headers, "X-Affinity")
	child := fields.session
	for _, field := range []string{"X-Claude-Code-Session-Id", "Session_id", "Session-Id", "Thread_id", "Thread-Id", "X-Session-Id", "Mcp-Session-Id"} {
		if child != "" {
			break
		}
		child = sessionHeader(headers, field)
	}
	if child == "" {
		child = fields.client
	}
	if child == "" && fields.user != "" {
		embedded := gjson.Get(fields.user, "session_id")
		if embedded.Type == gjson.String {
			child = strings.TrimSpace(embedded.Str)
		}
	}
	if (root == "" && child == "") || len(child) > 512 || len(root) > 512 {
		return ""
	}
	return common.GenerateHMAC(fmt.Sprintf("session:%d:%s:%s", len(root), root, child))
}

// The iterator's Skip materializes strings spanning read buffers. Cap the
// unescaped length in the independent inspection stream only. The cap leaves
// over 512 decoded bytes even for strings made entirely of unicode escapes.
type identityReader struct {
	reader          io.Reader
	quoted, escaped bool
	length          int
	unicodeDigits   int
}

func (stream *identityReader) Read(buffer []byte) (int, error) {
	for {
		count, err := stream.reader.Read(buffer)
		written := 0
		for _, char := range buffer[:count] {
			keep := !stream.quoted || stream.length < 8192
			switch {
			case stream.unicodeDigits > 0:
				stream.unicodeDigits--
			case stream.escaped:
				stream.escaped = false
				if char == 'u' {
					stream.unicodeDigits = 4
				}
			case char == '"':
				stream.quoted = !stream.quoted
				stream.length = 0
				keep = true
			case stream.quoted && char == '\\':
				stream.escaped = true
			}
			if stream.quoted && !stream.escaped && stream.unicodeDigits == 0 {
				stream.length++
			}
			if keep {
				buffer[written] = char
				written++
			}
		}
		if written > 0 || err != nil || count == 0 {
			return written, err
		}
	}
}
