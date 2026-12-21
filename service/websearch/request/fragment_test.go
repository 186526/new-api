package request

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A fragment names a range in the form the Moonshot route's client can set, and
// the control fragment is removed from the address before anything else reads it.
func TestReadFragmentReadsARangeAndStripsTheControlFragment(t *testing.T) {
	target, bounds, err := ReadFragment("https://a.example/page#offset=24000&max_chars=8000")
	require.NoError(t, err)
	assert.Equal(t, "https://a.example/page", target)
	assert.True(t, bounds.Named)
	assert.Equal(t, 24000, bounds.Offset)
	assert.Equal(t, 8000, bounds.MaxChars)
}

// An ordinary anchor is the page's own, so it is not a range.
func TestReadFragmentLeavesAnAnchorAlone(t *testing.T) {
	target, bounds, err := ReadFragment("https://a.example/page#section-2")
	require.NoError(t, err)
	assert.Equal(t, "https://a.example/page#section-2", target)
	assert.False(t, bounds.Named)
}

// An offset alone asks for one default range.
func TestReadFragmentDefaultsTheLengthOfAnOffset(t *testing.T) {
	_, bounds, err := ReadFragment("https://a.example/page#offset=500")
	require.NoError(t, err)
	assert.Equal(t, DefaultPagingMaxChars, bounds.MaxChars)
}

// url.Parse decodes the fragment once, so an escape that is valid in the address
// can still be invalid in the fragment itself. A fragment that names a range and
// then fails to parse is refused; an anchor that names none stays the page's,
// even when its own text holds the word.
func TestReadFragmentRefusesARangeThatFailsToDecodeTwice(t *testing.T) {
	_, _, err := ReadFragment("https://a.example/page#offset=10%25ZZ")
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrInvalidFragment)

	for _, address := range []string{
		"https://a.example/page#section%25ZZ",
		"https://a.example/page#utc-offset-100%25",
		"https://a.example/page#byte-offset;v2",
	} {
		target, bounds, err := ReadFragment(address)
		require.NoError(t, err, address)
		assert.Equal(t, address, target)
		assert.False(t, bounds.Named, address)
	}
}

// A range the fragment cannot read is refused rather than read as zero.
func TestReadFragmentRefusesARangeItCannotRead(t *testing.T) {
	for _, address := range []string{
		"https://a.example/page#offset=-1",
		"https://a.example/page#max_chars=0",
		"https://a.example/page#offset=abc",
		"https://a.example/page#max_chars=500000",
	} {
		_, _, err := ReadFragment(address)
		require.Error(t, err, address)
		assert.ErrorIs(t, err, ErrInvalidFragment, address)
	}
}

// The fetch body names its range as members, and a member written with another
// type is refused.
func TestReadFetchRangeReadsOnlyWellTypedMembers(t *testing.T) {
	bounds, err := ReadFetchRange([]byte(`{"url":"https://a.example/","offset":30,"max_chars":40,"include_links":true}`))
	require.NoError(t, err)
	assert.Equal(t, 30, bounds.Offset)
	assert.Equal(t, 40, bounds.MaxChars)
	require.NotNil(t, bounds.IncludeLinks)
	assert.True(t, *bounds.IncludeLinks)

	for _, body := range []string{
		`{"url":"https://a.example/","offset":"1"}`,
		`{"url":"https://a.example/","offset":1.5}`,
		`{"url":"https://a.example/","max_chars":-2}`,
		`{"url":"https://a.example/","include_links":1}`,
	} {
		_, err := ReadFetchRange([]byte(body))
		require.Error(t, err, body)
	}
}

// The members are removed from the body the upstream receives.
func TestWithoutFetchRangeLeavesTheDocument(t *testing.T) {
	got := string(WithoutFetchRange([]byte(`{"url":"https://a.example/","offset":5,"max_chars":6,"include_links":false}`)))
	assert.JSONEq(t, `{"url":"https://a.example/"}`, got)
}

// A body that is not an object, and a paging member written with a value the
// route cannot use, are refused before anything is fetched. A member written
// twice is refused as well: the decoder reads the last value while the delete
// that prepares the upstream request removes the first.
func TestFetchRangeRefusesWhatItCannotRead(t *testing.T) {
	for _, body := range []string{
		"null",
		`[]`,
		`{"offset":null}`,
		`{"max_chars":null}`,
		`{"include_links":null}`,
		`{"offset":1.0}`,
		`{"offset":1e3}`,
		`{"offset":"10"}`,
		`{"offset":99999999999999999999}`,
		`{"max_chars":0}`,
		`{"max_chars":400001}`,
		`{"include_links":"true"}`,
		`{"offset":10,"offset":20}`,
		`{"max_chars":10,"max_chars":20}`,
		`{"include_links":true,"include_links":false}`,
	} {
		if _, err := ReadFetchRange([]byte(body)); err == nil {
			t.Errorf("%s was read as a range", body)
		}
	}
	for _, body := range []string{
		`{"url":"https://a.example/"}`,
		`{"offset":0}`,
		`{"include_links":false}`,
	} {
		if _, err := ReadFetchRange([]byte(body)); err != nil {
			t.Errorf("%s is a readable body: %v", body, err)
		}
	}
}
