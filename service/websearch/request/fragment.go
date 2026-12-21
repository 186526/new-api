package request

import (
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// FragmentQuery is a range asked for in a URL's fragment, which is how the
// Moonshot fetch route takes paging arguments: its request body carries one
// member, the URL, so the range travels inside the address the client already
// builds.
//
// The fragment is read as a query string: `#offset=24000&max_chars=24000`. Any
// other fragment — an anchor a page wrote, a code host's `#L10` — names a place
// in the document rather than a range, and is left to the page.
type FragmentQuery struct {
	Offset   int
	MaxChars int
	// Named reports whether the fragment asked for a range at all. A client that
	// writes an ordinary anchor is answered the whole page, as it always was.
	Named bool
}

// ErrInvalidFragment reports a range the fragment asked for and cannot be read.
// The message names the member, because the client wrote it by hand.
var ErrInvalidFragment = errors.New("websearch: invalid range in the url fragment")

// ReadFragment returns the address to fetch and the range its fragment asked for.
// The control fragment is removed from the address in every case, so a range
// never reaches an upstream as part of the path and never splits the fetch cache
// into one entry per range.
func ReadFragment(raw string) (string, FragmentQuery, error) {
	trimmed := strings.TrimSpace(raw)
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Fragment == "" {
		return trimmed, FragmentQuery{}, nil
	}
	range_, named, err := parseFragmentRange(parsed.Fragment)
	if err != nil {
		return trimmed, FragmentQuery{}, err
	}
	if !named {
		return trimmed, FragmentQuery{}, nil
	}
	parsed.Fragment = ""
	parsed.RawFragment = ""
	range_.Named = true
	if range_.Offset > 0 && range_.MaxChars == 0 {
		// An offset with no length is a caller reading on from a page it started, so
		// it gets one page-sized answer rather than an unbounded one.
		range_.MaxChars = DefaultPagingMaxChars
	}
	return parsed.String(), range_, nil
}

// parseFragmentRange reads the range a fragment names. A fragment with neither
// member is an anchor; one with a member it cannot read is an error.
//
// The fragment arrives already decoded once by url.Parse, so a client can write an
// escape that is valid there and invalid here: `#offset=10%25ZZ` decodes to
// `offset=10%ZZ`, which this reader refuses. A fragment that names no member is an
// anchor whatever it holds, and a semicolon is a separator this reader no longer
// accepts rather than an anchor character.
func parseFragmentRange(fragment string) (FragmentQuery, bool, error) {
	values, err := url.ParseQuery(fragment)
	if err != nil {
		if namesFragmentRange(fragment) {
			return FragmentQuery{}, true, invalidFragmentMember("fragment", fragment)
		}
		return FragmentQuery{}, false, nil
	}
	offsetText, hasOffset := singleFragmentValue(values, "offset")
	lengthText, hasLength := singleFragmentValue(values, "max_chars")
	if !hasOffset && !hasLength {
		return FragmentQuery{}, false, nil
	}
	range_ := FragmentQuery{}
	if hasOffset {
		offset, err := strconv.Atoi(offsetText)
		if err != nil || offset < 0 {
			return FragmentQuery{}, true, invalidFragmentMember("offset", offsetText)
		}
		range_.Offset = offset
	}
	if hasLength {
		length, err := strconv.Atoi(lengthText)
		if err != nil || length < 1 || length > MaxPagingMaxChars {
			return FragmentQuery{}, true, invalidFragmentMember("max_chars", lengthText)
		}
		range_.MaxChars = length
	}
	return range_, true, nil
}

// namesFragmentRange reports whether a fragment a query parser refused was written
// as a range: it names one of the range's own members as a member. An anchor that
// carries neither is a place in the page, and its escapes are the page's business:
// `#utc-offset-100%` mentions the word without naming the member.
func namesFragmentRange(fragment string) bool {
	for _, name := range []string{"offset", "max_chars"} {
		if strings.HasPrefix(fragment, name+"=") || strings.Contains(fragment, "&"+name+"=") {
			return true
		}
	}
	return false
}

// singleFragmentValue reads one member's value. A member written twice is the
// same as one written with a value the reader cannot use.
func singleFragmentValue(values url.Values, name string) (string, bool) {
	list, ok := values[name]
	if !ok {
		return "", false
	}
	if len(list) != 1 {
		return strings.Join(list, ","), true
	}
	return list[0], true
}

// invalidFragmentMember names the member and the value it was given, so the
// client that wrote the fragment by hand can correct it.
func invalidFragmentMember(name, value string) error {
	return fmt.Errorf("%w: %s=%q is not a valid %s", ErrInvalidFragment, name, value, name)
}
