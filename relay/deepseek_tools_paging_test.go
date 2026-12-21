package relay

import (
	"net/http"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// toolsFetchPage is one upstream page long enough to be cut into ranges, written
// in the shape the tools-fetch contract answers with.
func toolsFetchPage() string {
	var page strings.Builder
	page.WriteString("## First section\n\n")
	page.WriteString(strings.Repeat("The body of this section. ", 40))
	page.WriteString("\n\n## Second section\n\n")
	// A page longer than the default range, so the tail of it is still a range.
	page.WriteString(strings.Repeat("The body of this section. ", 1200))
	return `{"title":"The document","content":"` + strings.ReplaceAll(page.String(), "\n", `\n`) + `"}`
}

// The tools-fetch route reads a range from its body, cuts the answer to it, and
// forwards the document without the members: they describe how much to show, and
// an upstream that does not page refuses them.
func TestDeepSeekToolsFetchAnswersTheRangeInItsBody(t *testing.T) {
	initLegacyWebsearchTest(t)

	recorder, _, gotPath, gotBody, apiErr := runDeepSeekToolsHelper(t, toolsFetchPath,
		`{"url":"https://a.example/","offset":0,"max_chars":120,"include_links":false}`,
		http.StatusOK, toolsFetchPage(), constant.ChannelTypeDeepSeek)
	require.Nil(t, apiErr)
	assert.Equal(t, "/v1/tools/fetch", gotPath)
	assert.JSONEq(t, `{"url":"https://a.example/"}`, gotBody, "the paging members reached the upstream")
	assert.Contains(t, recorder.Body.String(), "[TRUNCATED: showing chars 0..120 of ")
	assert.Contains(t, recorder.Body.String(), "Heading outline (offset | heading):")
	// This route answers its own request each time, so its footer names the offset
	// rather than a continuation that costs nothing.
	assert.NotContains(t, recorder.Body.String(), "not charged again")
}

// An answer with no range is the upstream's bytes exactly as they arrived: a
// native candidate is forwarded, and the route does not touch it.
func TestDeepSeekToolsFetchLeavesAnUnpagedAnswerAlone(t *testing.T) {
	initLegacyWebsearchTest(t)

	answer := toolsFetchPage()
	recorder, _, _, _, apiErr := runDeepSeekToolsHelper(t, toolsFetchPath,
		`{"url":"https://a.example/"}`, http.StatusOK, answer, constant.ChannelTypeDeepSeek)
	require.Nil(t, apiErr)
	assert.Equal(t, answer, recorder.Body.String())
}

// A paging member written with another type is refused before anything is sent,
// because a coerced zero would answer a different range than the client asked for.
func TestDeepSeekToolsFetchRefusesAMemberOfTheWrongType(t *testing.T) {
	initLegacyWebsearchTest(t)

	for _, body := range []string{
		`{"url":"https://a.example/","offset":"abc"}`,
		`{"url":"https://a.example/","offset":-1}`,
		`{"url":"https://a.example/","max_chars":1.5}`,
		`{"url":"https://a.example/","max_chars":0}`,
		`{"url":"https://a.example/","include_links":"true"}`,
		`{"url":"https://a.example/","offset":null}`,
		`{"url":"https://a.example/","offset":10,"offset":20}`,
	} {
		_, settlement, _, gotBody, apiErr := runDeepSeekToolsHelper(t, toolsFetchPath, body,
			http.StatusOK, toolsFetchPage(), constant.ChannelTypeDeepSeek)
		require.NotNil(t, apiErr, body)
		assert.Equal(t, http.StatusBadRequest, apiErr.StatusCode, body)
		assert.True(t, types.IsSkipRetryError(apiErr), body)
		assert.Empty(t, settlement.settled, body)
		assert.Empty(t, gotBody, "a refused range still reached the upstream")
	}
}

// An offset with no length reads on for one default range, which is the rule the
// web_fetch tool follows.
func TestDeepSeekToolsFetchDefaultsTheLengthOfAnOffset(t *testing.T) {
	initLegacyWebsearchTest(t)

	recorder, _, _, gotBody, apiErr := runDeepSeekToolsHelper(t, toolsFetchPath,
		`{"url":"https://a.example/","offset":80}`, http.StatusOK, toolsFetchPage(), constant.ChannelTypeDeepSeek)
	require.Nil(t, apiErr)
	assert.JSONEq(t, `{"url":"https://a.example/"}`, gotBody)
	assert.Contains(t, recorder.Body.String(), "[TRUNCATED: showing chars 80..")
}

// A paging member is a member of the answer's contract, so the request an
// upstream receives is the document it publishes.
func TestDeepSeekToolsFetchStripsTheRangeFromWhatItForwards(t *testing.T) {
	initLegacyWebsearchTest(t)

	_, _, _, gotBody, apiErr := runDeepSeekToolsHelper(t, toolsFetchPath,
		`{"url":"https://a.example/page","offset":100,"max_chars":50,"include_links":true,"query":"kept"}`,
		http.StatusOK, toolsFetchPage(), constant.ChannelTypeDeepSeek)
	require.Nil(t, apiErr)
	assert.JSONEq(t, `{"url":"https://a.example/page","query":"kept"}`, gotBody,
		"a paging member reached the upstream")
}
