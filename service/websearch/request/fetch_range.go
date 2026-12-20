package request

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/tidwall/sjson"
)

// FetchRange is the paging part of a /v1/tools/fetch body. The contract's own
// document is the URL and its answer; these three members describe how much of the
// answer to show, which this server applies after the fetch rather than forwards.
type FetchRange struct {
	Offset       int
	MaxChars     int
	IncludeLinks *bool
}

// ErrInvalidFetchRange reports a paging member a client wrote with a value the
// route cannot use. The message names the member, because the client fixes it.
var ErrInvalidFetchRange = errors.New("websearch: invalid fetch range")

// ReadFetchRange reads the paging members of a fetch body. A member that is
// absent is the whole page; one written with another type is refused rather than
// coerced, because "abc" as an offset is a client bug and a silently read zero
// would answer the wrong range.
func ReadFetchRange(body []byte) (FetchRange, error) {
	var members map[string]json.RawMessage
	if err := json.Unmarshal(body, &members); err != nil {
		return FetchRange{}, fmt.Errorf("%w: the body is not a JSON object", ErrInvalidFetchRange)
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
	for _, member := range []string{"offset", "max_chars", "include_links"} {
		body, _ = sjson.DeleteBytes(body, member)
	}
	return body
}

// intMember reads one integer member. A member written as a float, a string, a
// boolean or null is refused: it names no count.
func intMember(members map[string]json.RawMessage, name string) (int, bool, error) {
	raw, present := members[name]
	if !present || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return 0, false, nil
	}
	if !validInteger(json.RawMessage(bytes.TrimSpace(raw))) {
		return 0, true, fmt.Errorf("%w: %s=%s is not an integer", ErrInvalidFetchRange, name, raw)
	}
	var value int
	if err := json.Unmarshal(raw, &value); err != nil {
		return 0, true, fmt.Errorf("%w: %s=%s is not an integer", ErrInvalidFetchRange, name, raw)
	}
	return value, true, nil
}

// boolMember reads one boolean member, refusing a string that spells one: a
// client that wrote "true" is not stating a flag this server reads.
func boolMember(members map[string]json.RawMessage, name string) (bool, bool, error) {
	raw, present := members[name]
	if !present || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return false, false, nil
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
