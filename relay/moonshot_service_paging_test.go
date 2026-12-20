package relay

import (
	"strings"
	"testing"

	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/service/websearch"
	"github.com/QuantumNous/new-api/service/websearch/request"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// pageLongEnoughToPage is one rendered page whose length makes a range shorter
// than the whole document.
func pageLongEnoughToPage() string {
	return "# The document\n\n## First section\n\n" +
		strings.Repeat("The body of this section. ", 40) + "\n\n## Second section\n\n" +
		strings.Repeat("The body of this section. ", 40) + "\n"
}

// A bare URL is answered whole by the Moonshot fetch route, which is what the
// Kimi Code client reads.
func TestMoonshotFetchAnswersABareURLWhole(t *testing.T) {
	page := pageLongEnoughToPage()
	body := moonshotServicePagedBody(request.FragmentQuery{}, websearch.Answer{Body: []byte(page)})
	assert.Equal(t, page, body, "a bare URL was cut")
}

// A fragment names the range, and the answer is that range plus the footer that
// continues it. The footer names the address's fragment, because that is the
// argument this client can set, and it does not claim a continuation is free:
// each call on this route is its own request.
func TestMoonshotFetchAnswersTheRangeItsFragmentNames(t *testing.T) {
	page := pageLongEnoughToPage()
	body := moonshotServicePagedBody(request.FragmentQuery{MaxChars: 120, Named: true}, websearch.Answer{Body: []byte(page)})

	require.True(t, strings.HasPrefix(body, "# The document"), "the range does not start the document:\n%s", body[:80])
	assert.Contains(t, body, "[TRUNCATED: showing chars 0..")
	assert.Contains(t, body, "Next: call the fetch again with the same url plus #offset=")
	assert.NotContains(t, body, "not charged again",
		"the footer tells this route's caller a continuation is free, which it is not")
}

// A source file's first answer carries the outline that names its declarations,
// so the caller reads one by fragment instead of paging through the file.
func TestMoonshotFetchAnswersASourceFileWithItsOutline(t *testing.T) {
	source := "package sample\n\nfunc First() {\n\treturn\n}\n\nfunc Second() {\n\treturn\n}\n"
	answer := websearch.Answer{
		Body: []byte("# sample.go\n\n" + source),
		Meta: request.FetchMeta{FinalURL: "https://raw.githubusercontent.com/o/r/main/sample.go"},
	}

	body := moonshotServicePagedBody(request.FragmentQuery{}, answer)
	require.Contains(t, body, "Code outline (go, ")
	assert.Contains(t, body, "func First")
	assert.Contains(t, body, "func Second")
	// The offsets are counted over the answer the caller holds, which opens with
	// the title the renderer wrote over the file.
	title := strings.Index(body, "func Second")
	require.Positive(t, title)
	assert.Less(t, strings.Index(body, "func First"), title)
}

// A page that is not a source file gets no outline, however it is addressed.
func TestMoonshotFetchWritesNoOutlineForAPage(t *testing.T) {
	answer := websearch.Answer{
		Body: []byte(pageLongEnoughToPage()),
		Meta: request.FetchMeta{FinalURL: "https://example.test/article"},
	}
	assert.Empty(t, moonshotServiceSourceOutline(string(answer.Body), answer))
}

// A fragment asking for a range it cannot read is refused before any fetch, so a
// hand-written fragment names the member that is wrong.
func TestMoonshotFetchRefusesAnInvalidFragment(t *testing.T) {
	for _, body := range []string{
		`{"url":"https://a.example/page#offset=-1"}`,
		`{"url":"https://a.example/page#max_chars=0"}`,
		`{"url":"https://a.example/page#offset=abc"}`,
	} {
		recorder, settlement, apiErr := runMoonshotServiceHelper(t, relayconstant.MoonshotFetchPath, body,
			`{"title":"A page","content":"The body."}`, 0)
		require.NotNil(t, apiErr, body)
		assert.Equal(t, 400, apiErr.StatusCode, body)
		assert.Contains(t, apiErr.Error(), "is not a valid", body)
		assert.Empty(t, recorder.Body.String())
		assert.Empty(t, settlement.settled)
	}
}
