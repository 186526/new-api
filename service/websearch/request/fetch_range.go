package request

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/tidwall/sjson"
)

// FetchRange holds gateway-only presentation options for /v1/tools/fetch.
type FetchRange struct {
	Offset       int
	MaxChars     int
	IncludeLinks *bool
	Summary      bool
}

// ErrInvalidFetchRange reports a paging member a client wrote with a value the
// route cannot use. The message names the member, because the client fixes it.
var ErrInvalidFetchRange = errors.New("websearch: invalid fetch range")

// ReadFetchRange reads the paging members of a fetch body. A member that is
// absent is the whole page; one written with another type, or as null, is refused
// rather than coerced, because "abc" as an offset is a client bug and a silently
// read zero would answer the wrong range.
//
// A member written twice is refused as well: the body no longer says one thing,
// the forwarding delete removes only the first of them, and the rest would reach
// an upstream this server had already decided not to page.
func ReadFetchRange(body []byte) (FetchRange, error) {
	var members map[string]json.RawMessage
	if err := json.Unmarshal(body, &members); err != nil || members == nil {
		return FetchRange{}, fmt.Errorf("%w: the body is not a JSON object", ErrInvalidFetchRange)
	}
	if repeated, err := repeatedFetchRangeMember(body); err != nil || repeated != "" {
		return FetchRange{}, fmt.Errorf("%w: %s is written twice", ErrInvalidFetchRange, repeated)
	}
	var page FetchRange
	offset, hasOffset, err := intMember(members, "offset")
	if err != nil {
		return FetchRange{}, err
	}
	if hasOffset {
		if offset < 0 {
			return FetchRange{}, fmt.Errorf("%w: offset=%d is negative", ErrInvalidFetchRange, offset)
		}
		page.Offset = offset
	}
	length, hasLength, err := intMember(members, "max_chars")
	if err != nil {
		return FetchRange{}, err
	}
	if hasLength {
		if length < 1 || length > MaxPagingMaxChars {
			return FetchRange{}, fmt.Errorf("%w: max_chars=%d is outside 1..%d", ErrInvalidFetchRange, length, MaxPagingMaxChars)
		}
		page.MaxChars = length
	}
	links, hasLinks, err := boolMember(members, "include_links")
	if err != nil {
		return FetchRange{}, err
	}
	if hasLinks {
		page.IncludeLinks = &links
	}
	summary, _, err := boolMember(members, "summary")
	if err != nil {
		return FetchRange{}, err
	}
	if summary && (hasOffset || hasLength) {
		return FetchRange{}, fmt.Errorf("%w: summary cannot be combined with offset or max_chars", ErrInvalidFetchRange)
	}
	page.Summary = summary
	if page.Offset > 0 && page.MaxChars == 0 {
		// An offset with no length is a caller reading on from a page it started, so
		// it gets one page-sized answer rather than an unbounded one.
		page.MaxChars = DefaultPagingMaxChars
	}
	return page, nil
}

// WithoutFetchRange removes the paging members from a fetch body, so the request
// an upstream receives is the document it publishes.
func WithoutFetchRange(body []byte) []byte {
	for _, member := range []string{"offset", "max_chars", "include_links", "summary"} {
		body, _ = sjson.DeleteBytes(body, member)
	}
	return body
}

// repeatedFetchRangeMember names a paging member the body writes more than once,
// or "" when each is written at most once.
//
// A JSON object may repeat a key, and a decoder keeps the last value while every
// deleting writer removes the first key it finds. The two disagree, which is how a
// range read as 20 left offset: 20 in the body an upstream received. The names are
// read from the object's own tokens, because that is the only place a repetition
// is still visible.
func repeatedFetchRangeMember(body []byte) (string, error) {
	seen := map[string]bool{}
	decoder := json.NewDecoder(bytes.NewReader(body))
	if _, err := decoder.Token(); err != nil {
		return "", err
	}
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return "", err
		}
		name, _ := token.(string)
		switch name {
		case "offset", "max_chars", "include_links", "summary":
			if seen[name] {
				return name, nil
			}
			seen[name] = true
		}
		var skip json.RawMessage
		if err := decoder.Decode(&skip); err != nil {
			return "", err
		}
	}
	return "", nil
}

// intMember reads one integer member. A member written as a float, a string, a
// boolean or null is refused: it names no count, and a client that wrote null
// stated a paging request it could not finish.
func intMember(members map[string]json.RawMessage, name string) (int, bool, error) {
	raw, present := members[name]
	if !present {
		return 0, false, nil
	}
	if !validInteger(bytes.TrimSpace(raw)) {
		return 0, true, fmt.Errorf("%w: %s=%s is not an integer", ErrInvalidFetchRange, name, raw)
	}
	var value int
	if err := json.Unmarshal(raw, &value); err != nil {
		return 0, true, fmt.Errorf("%w: %s=%s is not an integer", ErrInvalidFetchRange, name, raw)
	}
	return value, true, nil
}

// boolMember reads one boolean member, refusing a string that spells one: a client
// that wrote "true" is not stating a flag this server reads.
func boolMember(members map[string]json.RawMessage, name string) (bool, bool, error) {
	raw, present := members[name]
	if !present {
		return false, false, nil
	}
	// encoding/json reads null into a bool without an error and leaves it false, so
	// a member written as null would pass for a stated false.
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return false, true, fmt.Errorf("%w: %s=%s is not a boolean", ErrInvalidFetchRange, name, raw)
	}
	var value bool
	if err := json.Unmarshal(raw, &value); err != nil {
		return false, true, fmt.Errorf("%w: %s=%s is not a boolean", ErrInvalidFetchRange, name, raw)
	}
	return value, true, nil
}

// validInteger reports whether a JSON value is written as an integer literal,
// which encoding/json accepts for a float member too.
func validInteger(raw json.RawMessage) bool {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return false
	}
	number, ok := value.(json.Number)
	if !ok {
		return false
	}
	_, err := number.Int64()
	return err == nil
}
