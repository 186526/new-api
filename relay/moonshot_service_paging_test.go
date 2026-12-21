package relay

import (
	"strconv"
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
	body := moonshotServicePagedBody(request.FragmentQuery{}, websearch.Answer{Body: []byte(page)}, "")
	assert.Equal(t, page, body, "a bare URL was cut")
}

// A fragment names the range, and the answer is that range plus the footer that
// continues it. The footer names the address's fragment, because that is the
// argument this client can set, and it does not claim a continuation is free:
// each call on this route is its own request.
func TestMoonshotFetchAnswersTheRangeItsFragmentNames(t *testing.T) {
	page := pageLongEnoughToPage()
	body := moonshotServicePagedBody(request.FragmentQuery{MaxChars: 120, Named: true}, websearch.Answer{Body: []byte(page)}, "")

	require.True(t, strings.HasPrefix(body, "# The document"), "the range does not start the document:\n%s", body[:80])
	assert.Contains(t, body, "[TRUNCATED: showing chars 0..")
	assert.Contains(t, body, "Next: call the fetch again with the same url plus #offset=")
	assert.NotContains(t, body, "not charged again",
		"the footer tells this route's caller a continuation is free, which it is not")
}

// The outline a source file's first answer carries names each declaration by the
// character range it occupies in that answer. The range is read back from the
// answer itself and must hold the declaration it names: an outline counted over
// the file instead of over the titled page lands two lines short.
func TestMoonshotFetchAnswersASourceFileWithItsOutline(t *testing.T) {
	source := "package sample\n\nfunc First() {\n\treturn\n}\n\nfunc Second() {\n\treturn\n}\n"
	answer := websearch.Answer{
		Body: []byte("# sample.go\n\n" + source),
		Meta: request.FetchMeta{
			Title:    "sample.go",
			FinalURL: "https://raw.githubusercontent.com/o/r/main/sample.go",
		},
	}

	body := moonshotServicePagedBody(request.FragmentQuery{}, answer, answer.Meta.FinalURL)
	require.Contains(t, body, "Code outline (go, ")

	for _, declaration := range []string{"func First", "func Second"} {
		offset, length := outlineRangeOf(t, body, declaration)
		require.NotZero(t, length, declaration)
		require.LessOrEqual(t, offset+length, len([]rune(body)), declaration)
		assert.Equal(t, declaration, string([]rune(body)[offset:offset+len([]rune(declaration))]),
			"the outline of %s names characters %d..%d, which are not it", declaration, offset, offset+length)
	}
	// The line numbers are the file's own, so the first function is on line 3 of
	// sample.go although the answer opens with the title above it.
	assert.Equal(t, "3", outlineLineOf(t, body, "func First"))
}

// outlineRangeOf reads the offset and len an outline entry names, and its line.
func outlineRangeOf(t *testing.T, body, declaration string) (int, int) {
	t.Helper()
	line := outlineLineOfEntry(t, body, declaration)
	return memberAfter(t, line, "offset="), memberAfter(t, line, "len=")
}

func outlineLineOf(t *testing.T, body, declaration string) string {
	t.Helper()
	return strconv.Itoa(memberAfter(t, outlineLineOfEntry(t, body, declaration), "line="))
}

func outlineLineOfEntry(t *testing.T, body, declaration string) string {
	t.Helper()
	for _, line := range strings.Split(body, "\n") {
		if strings.Contains(line, declaration) && strings.Contains(line, "offset=") {
			return line
		}
	}
	t.Fatalf("no outline entry names %s:\n%s", declaration, body)
	return ""
}

func memberAfter(t *testing.T, line, member string) int {
	t.Helper()
	start := strings.Index(line, member)
	require.GreaterOrEqual(t, start, 0, "%q is not in %q", member, line)
	rest := line[start+len(member):]
	end := strings.IndexAny(rest, " |")
	if end < 0 {
		end = len(rest)
	}
	value, err := strconv.Atoi(rest[:end])
	require.NoError(t, err, "%s in %q", member, line)
	return value
}

// A page that is not a source file gets no outline, however it is addressed.
func TestMoonshotFetchWritesNoOutlineForAPage(t *testing.T) {
	answer := websearch.Answer{
		Body: []byte(pageLongEnoughToPage()),
		Meta: request.FetchMeta{FinalURL: "https://example.test/article"},
	}
	assert.Empty(t, moonshotServiceSourceOutline(string(answer.Body), answer, ""))
}

// A range asked of a source file keeps the code outline, and a line that is a
// comment in the file's own language is not a section of it.
func TestMoonshotFetchKeepsTheCodeOutlineOnARange(t *testing.T) {
	source := "package sample\n\n// helper reads one value.\nfunc First() {\n\treturn\n}\n\nfunc Second() {\n\treturn\n}\n"
	answer := websearch.Answer{
		Body: []byte("# sample.go\n\n" + source),
		Meta: request.FetchMeta{
			Title:    "sample.go",
			FinalURL: "https://raw.githubusercontent.com/o/r/main/sample.go",
		},
	}

	body := moonshotServicePagedBody(request.FragmentQuery{MaxChars: 40, Named: true}, answer, answer.Meta.FinalURL)
	require.Contains(t, body, "[TRUNCATED")
	assert.Contains(t, body, "Code outline (go, ", "a range of a source file named no declaration")
	assert.Contains(t, body, "func First")
	assert.NotContains(t, body, "Heading outline")
}

// A fragment asking for a range it cannot read is refused before any fetch, so a
// hand-written fragment names the member that is wrong. An escape the address
// itself cannot hold never reaches this route: the request's own URL check refuses
// it first, with a 400 of its own.
func TestMoonshotFetchRefusesAnInvalidFragment(t *testing.T) {
	for _, tc := range []struct{ body, message string }{
		{`{"url":"https://a.example/page#offset=-1"}`, "is not a valid offset"},
		{`{"url":"https://a.example/page#max_chars=0"}`, "is not a valid max_chars"},
		{`{"url":"https://a.example/page#offset=abc"}`, "is not a valid offset"},
		{`{"url":"https://a.example/page#offset=10&offset=20"}`, "is not a valid offset"},
	} {
		recorder, settlement, apiErr := runMoonshotServiceHelper(t, relayconstant.MoonshotFetchPath, tc.body,
			`{"title":"A page","content":"The body."}`, 0)
		require.NotNil(t, apiErr, tc.body)
		assert.Equal(t, 400, apiErr.StatusCode, tc.body)
		assert.Contains(t, apiErr.Error(), tc.message, tc.body)
		assert.Empty(t, recorder.Body.String())
		assert.Empty(t, settlement.settled)
	}
}

// A provider that bridged a source file into this contract reports no final
// address of its own, so the language is read from the address the fetch asked
// for; without it the page answered no outline at all.
func TestMoonshotFetchReadsTheLanguageFromTheRequestedAddress(t *testing.T) {
	source := "package sample\n\nfunc First() {\n\treturn\n}\n"
	answer := websearch.Answer{Body: []byte("# sample.go\n\n" + source)}

	body := moonshotServicePagedBody(request.FragmentQuery{}, answer, "https://example.test/files/sample.go")
	require.Contains(t, body, "Code outline (go, ")
	assert.Contains(t, body, "func First")
}
