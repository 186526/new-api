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
