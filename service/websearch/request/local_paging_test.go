package request

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/service/websearch/abstract"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/websearch_setting"
)

// pagingPage is one page written with headings, so a reader can page from one
// section to the next. Each section holds enough prose that a small range cuts
// the page well before its end.
func pagingBody() string {
	return strings.Repeat("The body of this section, written to be long enough to page. ", 12)
}

var pagingPage = `<html><head><title>A long page</title></head><body><article>` +
	`<h1>A long page</h1>` +
	`<h2>First section</h2><p>` + pagingBody() + `</p>` +
	`<h2>Second section</h2><p>` + pagingBody() + `</p>` +
	`<h2>Third section</h2><p>` + pagingBody() + `</p>` +
	`</article></body></html>`

// pagingServer answers pagingPage and counts the reads it performed, so a test
// can tell a cache hit from a refetch. The reads are per test because the server
// is closed with it.
func pagingServer(t *testing.T, hits *atomic.Int32, agents *[]string) *httptest.Server {
	t.Helper()
	server := newStubServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits != nil {
			hits.Add(1)
		}
		if agents != nil {
			*agents = append(*agents, r.UserAgent())
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(pagingPage))
	}))
	t.Cleanup(server.Close)
	return server
}

// fetchPage runs one fetch against one page server. The URL is only defaulted to
// the server's own address, so a test that names an address of its own (an anchor
// of the page, say) keeps it.
func fetchPage(t *testing.T, server *httptest.Server, query Query) Upstream {
	t.Helper()
	if query.URL == "" {
		query.URL = server.URL
	}
	upstream, err := localRequesterFor(server).Fetch(context.Background(), abstract.ChannelContext{}, query)
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	return upstream
}

// A fetch with no new argument answers the whole page, which is what every
// caller that predates paging receives.
func TestLocalFetchWithoutPagingAnswersTheWholePage(t *testing.T) {
	body := string(fetchPage(t, pagingServer(t, nil, nil), Query{}).Body)
	if strings.Contains(body, "[TRUNCATED") {
		t.Errorf("an unpaged answer carries a truncation footer:\n%s", body)
	}
	for _, section := range []string{"## First section", "## Second section", "## Third section"} {
		if !strings.Contains(body, section) {
			t.Errorf("the whole page is missing %q:\n%s", section, body)
		}
	}
}

// A range is answered from the page and the whole page stays cached, so reading
// the next range does not read the source again.
func TestLocalFetchSlicesWithoutRefetching(t *testing.T) {
	var hits atomic.Int32
	server := pagingServer(t, &hits, nil)

	first := string(fetchPage(t, server, Query{MaxChars: 80}).Body)
	if !strings.Contains(first, "[TRUNCATED: showing chars 0..80 of ") {
		t.Fatalf("the first range does not name the range it shows:\n%s", first)
	}
	if !strings.Contains(first, "Heading outline (offset | heading):") {
		t.Fatalf("the first range carries no heading outline:\n%s", first)
	}
	if hits.Load() != 1 {
		t.Fatalf("the first fetch read the page %d times", hits.Load())
	}

	second := fetchPage(t, server, Query{Offset: 80, MaxChars: 80})
	if hits.Load() != 1 {
		t.Errorf("turning to the next range read the page again: %d reads", hits.Load())
	}
	if !second.Cached {
		t.Errorf("the second range was not answered from the cache")
	}
	if !strings.Contains(string(second.Body), "[TRUNCATED: showing chars 80..160 of ") {
		t.Errorf("the second range does not name the range it shows:\n%s", string(second.Body))
	}
}

// The cache keeps the whole page whatever range was asked for first, so a later
// whole-page answer is the page rather than the stored slice.
func TestLocalFetchCacheKeepsTheWholePage(t *testing.T) {
	var hits atomic.Int32
	server := pagingServer(t, &hits, nil)

	sliced := fetchPage(t, server, Query{MaxChars: 60})
	whole := fetchPage(t, server, Query{})
	if hits.Load() != 1 {
		t.Errorf("the whole-page answer read the page again: %d reads", hits.Load())
	}
	if strings.Contains(string(whole.Body), "[TRUNCATED") {
		t.Errorf("the whole-page answer is the stored slice rather than the page:\n%s", string(whole.Body))
	}
	if !strings.Contains(string(whole.Body), "## Third section") {
		t.Errorf("the whole-page answer is missing the end of the page:\n%s", string(whole.Body))
	}
	if utf8.RuneCountInString(string(sliced.Body)) >= utf8.RuneCountInString(string(whole.Body)) {
		t.Errorf("the sliced answer is not shorter than the page")
	}
}

// An offset past the end of the page answers nothing rather than a part of the
// page, and an offset with no length answers the rest of it.
func TestLocalFetchAnswersAnOffsetPastTheEnd(t *testing.T) {
	total := utf8.RuneCountInString(string(fetchPage(t, pagingServer(t, nil, nil), Query{}).Body))

	server := pagingServer(t, nil, nil)
	past := fetchPage(t, server, Query{Offset: total + 100, MaxChars: 100})
	if len(past.Body) != 0 {
		t.Errorf("an offset past the end answered %d characters", utf8.RuneCountInString(string(past.Body)))
	}

	rest := fetchPage(t, server, Query{Offset: total / 2})
	if len(rest.Body) == 0 {
		t.Fatalf("an offset with no length answered nothing")
	}
	whole := string(fetchPage(t, server, Query{}).Body)
	if !strings.HasPrefix(string(rest.Body), string([]rune(whole)[total/2:total/2+10])) {
		t.Errorf("an offset with no length does not start where it was asked to: %q", string(rest.Body)[:min(40, len(rest.Body))])
	}
}

// A page is cut on a rune boundary, so a range never splits a character.
func TestLocalFetchSlicesOnARuneBoundary(t *testing.T) {
	page := `<html><body><article><h1>中文标题</h1><p>` + strings.Repeat("这是一段用来测试翻页的中文正文。", 40) + `</p></article></body></html>`
	server := newStubServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(page))
	}))
	t.Cleanup(server.Close)

	for offset := 0; offset < 120; offset += 7 {
		upstream := fetchPage(t, server, Query{Offset: offset, MaxChars: 11})
		if !utf8.Valid(upstream.Body) {
			t.Fatalf("the range at %d is not valid UTF-8", offset)
		}
		if strings.ContainsRune(string(upstream.Body), utf8.RuneError) {
			t.Errorf("the range at %d carries a replacement character", offset)
		}
	}
}

// A caller that does not want the page's links keeps the body and loses the
// appendix, and the two readings are two cache entries because the appendix is
// joined into the body before it is stored.
func TestLocalFetchDropsTheLinkAppendixWhenAsked(t *testing.T) {
	page := `<html><head><title>An article</title></head><body><article><h1>An article</h1><p>` + strings.Repeat("The body of the page. ", 20) + `</p></article>` +
		`<footer><a href="https://example.test/archive">The archive of this site</a></footer></body></html>`
	var hits atomic.Int32
	server := newStubServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(page))
	}))
	t.Cleanup(server.Close)

	withLinks := string(fetchPage(t, server, Query{IncludeLinks: boolPointer(true)}).Body)
	if !strings.Contains(withLinks, "The archive of this site") {
		t.Fatalf("the page's link appendix is missing:\n%s", withLinks)
	}
	withoutLinks := string(fetchPage(t, server, Query{}).Body)
	if strings.Contains(withoutLinks, "The archive of this site") {
		t.Errorf("the answer keeps the link appendix when it was not asked for:\n%s", withoutLinks)
	}
	if hits.Load() != 2 {
		t.Errorf("the two modes share one cache entry: %d reads", hits.Load())
	}
}

// The cache key drops a bare #fragment, so two anchors of one page are one entry,
// and folds in the user agent, so changing the agent reads the page again.
func TestLocalFetchCacheKeyFollowsTheFragmentAndTheAgent(t *testing.T) {
	var hits atomic.Int32
	var agents []string
	server := pagingServer(t, &hits, &agents)

	fetchPage(t, server, Query{URL: server.URL + "#first"})
	second := fetchPage(t, server, Query{URL: server.URL + "#second"})
	if hits.Load() != 1 {
		t.Errorf("two anchors of one page read the source %d times", hits.Load())
	}
	if !second.Cached {
		t.Errorf("the second anchor was not answered from the same entry")
	}
	if len(agents) != 1 || strings.HasSuffix(agents[0], "#") {
		t.Errorf("the fetch sent the fragment to the source: %q", agents)
	}

	settings := config.GlobalConfig.Get("websearch_setting").(*websearch_setting.WebSearchSetting)
	previous := *settings
	t.Cleanup(func() {
		*settings = previous
		if err := websearch_setting.UpdateAndSync(); err != nil {
			t.Fatalf("restore the local fetch agent: %v", err)
		}
	})
	settings.LocalFetchUserAgent = "a custom agent"
	if err := websearch_setting.UpdateAndSync(); err != nil {
		t.Fatalf("set the local fetch agent: %v", err)
	}

	fetchPage(t, server, Query{})
	if hits.Load() != 2 {
		t.Errorf("a changed user agent answered from the old entry: %d reads", hits.Load())
	}
	if len(agents) != 2 || agents[1] != "a custom agent" {
		t.Errorf("the fetch did not name itself with the new agent: %q", agents)
	}
}

// A dense-CJK page spends about three bytes per character, so the default range
// of 24,000 characters is more encoded bytes than one server tool result holds.
// The range is trimmed to the byte budget instead, and the footer has to survive
// that: a footer cut off by the tool result limit would leave the model reading a
// silently shortened page, which is the failure paging exists to prevent.
func TestLocalFetchKeepsTheFooterOfADenseCJKDefaultRange(t *testing.T) {
	var body strings.Builder
	for index := 0; index < 120; index++ {
		body.WriteString("## 第")
		body.WriteString(string(rune('一' + index%40)))
		body.WriteString("部分 认证与令牌\n\n")
		body.WriteString(strings.Repeat("这是一段用来测试翻页的中文正文，内容足够长以进入下一页。", 12))
		body.WriteString("\n\n")
	}
	page := body.String()
	if bytesPerRune := len(page) / utf8.RuneCountInString(page); bytesPerRune < 2 {
		t.Fatalf("the fixture is not dense CJK: %d bytes over %d characters", len(page), utf8.RuneCountInString(page))
	}

	server := newStubServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(page))
	}))
	t.Cleanup(server.Close)

	cut := string(fetchPage(t, server, Query{MaxChars: DefaultPagingMaxChars}).Body)
	if !strings.Contains(cut, "[TRUNCATED: showing chars 0..") {
		t.Fatalf("the default range carries no footer:\n%s", cut[max(0, len(cut)-200):])
	}
	if !strings.Contains(cut, "Heading outline (offset | heading):") {
		t.Errorf("the default range carries no heading outline:\n%s", cut[max(0, len(cut)-200):])
	}
	// The budget is checked on the serialized answer, because that is the form the
	// tool result limit measures.
	if size := fetchPageEnvelopeBytes(t, "A long page", cut); size > maxToolResultBytesForTest {
		t.Errorf("the default range of a dense CJK page takes %d serialized bytes, past the %d a tool result holds", size, maxToolResultBytesForTest)
	}
}

// A caller may ask for up to MaxPagingMaxChars characters, and on a page of
// multibyte text that many characters is far more bytes than one answer holds, so
// the range is trimmed rather than losing its footer to the tool result limit.
func TestLocalFetchTrimsARangeAboveTheByteBudget(t *testing.T) {
	page := strings.Repeat("这是一段用来测试翻页的中文正文，内容足够长。", 3000)
	cut := SlicePage("", page, 0, MaxPagingMaxChars).Content

	if !strings.Contains(cut, "[TRUNCATED: showing chars 0..") {
		t.Fatalf("the largest range carries no footer:\n%s", cut[max(0, len(cut)-200):])
	}
	if shown := utf8.RuneCountInString(cut); shown >= utf8.RuneCountInString(page) {
		t.Errorf("the largest range answered the whole page: %d of %d characters", shown, utf8.RuneCountInString(page))
	}
	if size := fetchPageEnvelopeBytes(t, "A long page", cut); size > maxToolResultBytesForTest {
		t.Errorf("the largest range takes %d serialized bytes, past the %d a tool result holds", size, maxToolResultBytesForTest)
	}
	// The next offset the footer names is where the next range starts, so a caller
	// that follows it reads on rather than reading the same range again.
	next := pagedNextOffset(t, cut)
	if next <= 0 {
		t.Fatalf("the footer names no next offset:\n%s", cut[max(0, len(cut)-200):])
	}
	rest := SlicePage("", page, next, 40).Content
	if rest == "" || rest == cut {
		t.Errorf("the next offset %d answered nothing new", next)
	}
	if !strings.Contains(cut, "offset="+strconv.Itoa(next)+" | 第") && !strings.Contains(page, rest[:1]) {
		t.Errorf("the next offset %d does not land in the page", next)
	}
}

// The outline's offsets are character offsets into the whole page even when the
// page before the heading is multibyte text: counting bytes instead would name an
// offset that lands in the middle of a character.
func TestPagingOutlineOffsetsOfAMultibytePageAreCharacters(t *testing.T) {
	content := "第一部分 安装\n\n" + strings.Repeat("这是一段中文说明。", 10) + "\n\n" +
		"## 第二部分 配置\n\n" + strings.Repeat("这是另一段中文说明。", 10) + "\n\n" +
		"## 第三部分 认证与令牌\n\n" + strings.Repeat("这又是一段中文说明。", 10)
	second := len([]rune(content[:strings.Index(content, "## 第二部分 配置")]))
	third := len([]rune(content[:strings.Index(content, "## 第三部分 认证与令牌")]))

	cut := SlicePage("", content, 0, 30).Content
	for _, want := range []int{second, third} {
		if !strings.Contains(cut, "- offset="+strconv.Itoa(want)+" |") {
			t.Errorf("the outline does not name the character offset %d:\n%s", want, footerOf(cut))
		}
		// Reading from that offset starts at the heading, which is what makes the
		// outline a map rather than a list of numbers.
		at := SlicePage("", content, want, 6).Content
		if !strings.HasPrefix(at, "## 第") {
			t.Errorf("offset %d does not start a heading: %q", want, at)
		}
	}
}

// The outline lists at most forty headings and counts the rest, so a listing
// page's hundreds of headings do not spend the answer's budget on the map. The
// fixture's 200 headings and the assertion's 40 are literals rather than the
// constant, because a fixture built from maxPagedHeadings and an assertion
// against maxPagedHeadings move together: raising the cap to 1<<20 left both
// green.
func TestPagingOutlineStopsAtTheHeadingCap(t *testing.T) {
	var content strings.Builder
	content.WriteString("# A listing page\n\n")
	for index := 0; index < 200; index++ {
		content.WriteString("## Entry ")
		content.WriteString(strconv.Itoa(index))
		content.WriteString("\n\nshort entry\n\n")
	}
	cut := SlicePage("", content.String(), 0, 60).Content

	if listed := strings.Count(cut, "- offset="); listed != 40 {
		t.Errorf("the outline lists %d headings, want the 40 the cap allows:\n%s", listed, footerOf(cut))
	}
	if !strings.Contains(cut, "- … 160 more headings") {
		t.Errorf("the outline does not count the 160 headings it left out:\n%s", footerOf(cut))
	}
}

// A level-1 heading is the page's own title rather than a section, so the outline
// does not list it; a page whose only heading is level 1 answers without one.
func TestPagingOutlineLeavesOutTheDocumentTitle(t *testing.T) {
	content := "# The document title\n\n" + strings.Repeat("The body of the page. ", 40)
	cut := SlicePage("", content, 0, 60).Content

	if strings.Contains(cut, "| The document title") {
		t.Errorf("the outline lists the document title:\n%s", footerOf(cut))
	}
	if strings.Contains(cut, "Heading outline") {
		t.Errorf("a page whose only heading is its title carries an outline:\n%s", footerOf(cut))
	}
	// The footer itself is still there: a page can be truncated without having a
	// section to name.
	if !strings.Contains(cut, "[TRUNCATED: showing chars 0..60 of ") {
		t.Errorf("the range carries no footer:\n%s", footerOf(cut))
	}
}

// A `#` line inside a fenced code block is a comment in the page's own code, so it
// is not a section and the outline does not list it. CommonMark closes a fence on
// the same character with at least the opening run's length, so a longer close
// ends the block and a shorter one or another character leaves it open. Reading
// only an equal close left every heading after a four-backtick close inside the
// fenced block, and the outline of such a page named no section past it.
//
// Only a bare run closes a fence. A run with trailing text is an opening fence's
// info string (` ```python `), so the block it starts runs on to the next bare
// run. Treating that line as a close cut the sample short: the `## ` lines after
// it were listed as sections and the page's real headings were swallowed by the
// fence it reopened.
func TestPagingOutlineSkipsHeadingsInsideFences(t *testing.T) {
	body := strings.Repeat("The body of the page. ", 20)
	for _, test := range []struct {
		name, open, inside, close string
		listed, skipped           []string
	}{
		{
			name: "an equal close ends the block", open: "```", close: "```",
			inside:  "# a shell comment\n## another comment",
			listed:  []string{"Real section", "Second real section"},
			skipped: []string{"a shell comment", "another comment"},
		},
		{
			name: "a longer backtick close ends the block", open: "```", close: "````",
			inside:  "# a shell comment\n## another comment",
			listed:  []string{"Real section", "Second real section"},
			skipped: []string{"a shell comment", "another comment"},
		},
		{
			name: "a longer tilde close ends the block", open: "~~~", close: "~~~~",
			inside:  "# a shell comment\n## another comment",
			listed:  []string{"Real section", "Second real section"},
			skipped: []string{"a shell comment", "another comment"},
		},
		{
			name: "a shorter close leaves the block open", open: "````", close: "```",
			inside:  "# a shell comment",
			listed:  []string{"Real section"},
			skipped: []string{"a shell comment", "Second real section"},
		},
		{
			name: "another character leaves the block open", open: "```", close: "```",
			inside:  "~~~\n# still a fenced comment",
			listed:  []string{"Real section", "Second real section"},
			skipped: []string{"still a fenced comment"},
		},
		{
			name: "an info string does not close the block", open: "```", close: "````",
			inside:  "print(1)\n```python\n## a sample line",
			listed:  []string{"Real section", "Second real section"},
			skipped: []string{"a sample line"},
		},
		{
			name: "an info string opens the block", open: "```python", close: "```",
			inside:  "print(1)\n## a sample line",
			listed:  []string{"Real section", "Second real section"},
			skipped: []string{"a sample line"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			content := "## Real section\n\n" + body + "\n\n" +
				test.open + "\n" + test.inside + "\n" + test.close + "\n\n" +
				"## Second real section\n\n" + body
			cut := SlicePage("", content, 0, 40).Content

			for _, section := range test.listed {
				if !strings.Contains(cut, "| "+section) {
					t.Errorf("the outline does not list %q:\n%s", section, footerOf(cut))
				}
			}
			for _, heading := range test.skipped {
				if strings.Contains(cut, heading) {
					t.Errorf("the outline lists %q from inside a fence:\n%s", heading, footerOf(cut))
				}
			}
		})
	}
}

// A heading written with a closing run of markers is listed by its text, without
// the markers: the offset is what a caller asks for, and the markers are syntax.
func TestPagingOutlineDropsTheClosingMarkersOfAHeading(t *testing.T) {
	content := "## Configuration ##\n\n" + strings.Repeat("The body of the page. ", 30)
	outline := footerOf(SlicePage("", content, 0, 40).Content)
	outline = outline[strings.Index(outline, "Heading outline"):]

	if !strings.Contains(outline, "| Configuration") {
		t.Errorf("the outline does not list the heading by its text:\n%s", outline)
	}
	if strings.Contains(outline, "Configuration ##") {
		t.Errorf("the outline keeps the heading's closing markers:\n%s", outline)
	}
}

// A `#` that ends a heading's text is that text, not a closing marker: the
// CommonMark closing run needs whitespace before it, so `C#` and `F#` are
// section names a model navigates by. Stripping the run unconditionally listed
// them as `C` and `F`.
func TestPagingOutlineKeepsATrailingHashThatIsText(t *testing.T) {
	page := `<html><head><title>A language page</title></head><body><article>` +
		`<h1>A language page</h1>` +
		`<h2>C#</h2><p>` + pagingBody() + `</p>` +
		`<h2>F#</h2><p>` + pagingBody() + `</p>` +
		`<h2>C# and .NET</h2><p>` + pagingBody() + `</p>` +
		`</article></body></html>`
	server := newStubServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(page))
	}))
	t.Cleanup(server.Close)

	outline := footerOf(string(fetchPage(t, server, Query{MaxChars: 80}).Body))
	for _, heading := range []string{"| C#", "| F#", "| C# and .NET"} {
		if !strings.Contains(outline, heading) {
			t.Errorf("the outline does not list %q:\n%s", strings.TrimPrefix(heading, "| "), outline)
		}
	}
	if strings.Contains(outline, "| C\n") || strings.Contains(outline, "| F\n") {
		t.Errorf("the outline dropped a trailing # that belongs to the heading's text:\n%s", outline)
	}
}

// A page writes its own <title>, and a long one is written into the same JSON
// document as the text. It is clamped, because an unbudgeted title measured
// 99,151 serialized bytes at 17,000 characters and pushed the truncation footer
// past the tool result limit.
func TestLocalFetchKeepsTheFooterUnderALongTitle(t *testing.T) {
	var body strings.Builder
	for index := 0; index < 300; index++ {
		body.WriteString("## 第")
		body.WriteString(string(rune('一' + index%40)))
		body.WriteString("部分 认证与令牌\n\n")
		body.WriteString(strings.Repeat("这是一段用来测试翻页的中文正文，内容足够长以进入下一页。", 12))
		body.WriteString("\n\n")
	}
	page := strings.ReplaceAll(body.String(), "\n", "<br>")
	// Well past any real title and past the length at which an unbudgeted title
	// pushed the answer over the limit.
	title := strings.Repeat("T", 40_000)
	server := newStubServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<html><head><title>` + title + `</title></head><body><article><h1>A page</h1><p>` + page + `</p></article></body></html>`))
	}))
	t.Cleanup(server.Close)

	upstream := fetchPage(t, server, Query{MaxChars: DefaultPagingMaxChars})
	if !strings.Contains(string(upstream.Body), "[TRUNCATED: showing chars 0..") {
		t.Fatalf("the range carries no footer under a long title:\n%s", string(upstream.Body)[max(0, len(upstream.Body)-200):])
	}
	if !strings.Contains(string(upstream.Body), "Heading outline (offset | heading):") {
		t.Errorf("the range carries no heading outline under a long title")
	}
	if runes := utf8.RuneCountInString(upstream.Title); runes > maxPagedTitleChars {
		t.Errorf("the answer carries a %d-character title, past the %d it clamps to", runes, maxPagedTitleChars)
	}
	if runes := utf8.RuneCountInString(upstream.Title); runes == 0 {
		t.Errorf("the answer dropped its title instead of shortening it")
	}
	if size := fetchPageEnvelopeBytes(t, upstream.Title, string(upstream.Body)); size > maxToolResultBytesForTest {
		t.Errorf("a long title takes %d serialized bytes, past the %d a tool result holds", size, maxToolResultBytesForTest)
	}
}

// The title is clamped, not budgeted against the content, so the clamp has to
// keep the title small enough that the content budget's 17 KiB remainder still
// covers it. The widest a clamped title can encode is six bytes per character, and
// this checks that against the room the answer leaves.
func TestPagingTitleCostFitsTheEnvelopeRemainder(t *testing.T) {
	widest := jsonEncodedLen(strings.Repeat("\x01", maxPagedTitleChars))
	remainder := maxToolResultBytesForTest - maxPagedAnswerBytes
	if widest >= remainder {
		t.Fatalf("a clamped title can take %d bytes, past the %d the answer leaves for it", widest, remainder)
	}
	// The clamp is above a real title: a search result shows about 60 characters,
	// and the recorded corpus titles are all shorter than 100.
	if maxPagedTitleChars < 100 {
		t.Errorf("the title clamp %d cuts titles a real page writes", maxPagedTitleChars)
	}
}

// A title a real page writes is carried whole: the clamp only guards against a
// page that names itself in a paragraph, not against ordinary document names.
func TestPagedTitleKeepsARealisticTitleWhole(t *testing.T) {
	title := "AS47778 - Authentication, tokens and the deployment of a self-hosted gateway"
	if got := SlicePage(title, strings.Repeat("The body of the page. ", 40), 0, 60).Title; got != title {
		t.Errorf("a %d-character title was cut to %q", utf8.RuneCountInString(title), got)
	}
	if got := clipText(
		strings.Repeat("T", maxPagedTitleChars+10), maxPagedTitleChars,
	); utf8.RuneCountInString(got) != maxPagedTitleChars || !strings.HasSuffix(got, "…") {
		t.Errorf("a long title is %d characters %q, want %d ending in an ellipsis", utf8.RuneCountInString(got), got[max(0, len(got)-3):], maxPagedTitleChars)
	}
}

// The outline is capped at maxPagedOutlineBytes, so a page of very long headings
// cannot spend the answer on its map and leave the text it describes out. The cap
// is what makes the body of a heading-heavy page longer than its outline.
func TestPagingOutlineStopsAtTheByteCap(t *testing.T) {
	// Multibyte headings: each line clips to maxPagedHeadingChars characters, which
	// is three bytes per character here, so forty of them would take about 12 KiB —
	// past the cap, while the heading count alone stays inside its own bound.
	var content strings.Builder
	for index := 0; index < maxPagedHeadings; index++ {
		content.WriteString("## ")
		content.WriteString(strings.Repeat("章节的标题写得像一个段落一样长", 10))
		content.WriteString("\n\n短条目\n\n")
	}
	cut := SlicePage("", content.String(), 0, 60).Content
	outline := footerOf(cut)
	outline = outline[strings.Index(outline, "Heading outline"):]

	if len(outline) > maxPagedOutlineBytes+200 {
		t.Errorf("the outline takes %d bytes, past the %d it may spend", len(outline), maxPagedOutlineBytes)
	}
	if !strings.Contains(outline, " more headings") {
		t.Errorf("the outline does not count the headings the byte cap left out:\n%s", outline[:min(400, len(outline))])
	}
	// The body survives the outline: the answer still carries the text it shows.
	if !strings.HasPrefix(cut, "## 章") {
		t.Errorf("the answer does not start with the page's text: %q", cut[:min(20, len(cut))])
	}
}

// maxPagedHeadingChars bounds one outline line, so a heading written as a
// paragraph takes one line rather than filling the outline by itself.
func TestPagingOutlineShortensALongHeading(t *testing.T) {
	heading := strings.Repeat("A heading written as a paragraph. ", 20)
	content := "## " + heading + "\n\n" + strings.Repeat("The body of the page. ", 40)
	cut := SlicePage("", content, 0, 40).Content
	outline := footerOf(cut)

	line := ""
	for _, candidate := range strings.Split(outline, "\n") {
		if strings.Contains(candidate, "| ") {
			line = candidate
		}
	}
	if line == "" {
		t.Fatalf("the outline has no heading line:\n%s", outline)
	}
	if listed := strings.SplitN(line, "| ", 2)[1]; utf8.RuneCountInString(listed) > maxPagedHeadingChars {
		t.Errorf("the outline lists a %d-character heading, past the %d it keeps", utf8.RuneCountInString(listed), maxPagedHeadingChars)
	}
	if !strings.HasSuffix(line, "…") {
		t.Errorf("the shortened heading is not marked as cut: %q", line)
	}
	if strings.Contains(line, heading) {
		t.Errorf("the outline kept the heading whole")
	}
}

// fetchPageEnvelopeBytes is the size the answer takes once written into the
// fetch document, which is the form the server tool result limit measures.
func fetchPageEnvelopeBytes(t *testing.T, title, content string) int {
	t.Helper()
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(struct {
		Title   string `json:"title"`
		Content string `json:"content"`
	}{Title: title, Content: content}); err != nil {
		t.Fatalf("encode the answer: %v", err)
	}
	return buffer.Len()
}

// maxToolResultBytesForTest is the server tool result budget
// relay.limitToolResult enforces. It is restated here because relay imports this
// package: a slice that fits this budget cannot be cut by that layer.
const maxToolResultBytesForTest = 64 << 10

// pagedNextOffset reads the offset the footer names as the next range's start.
func pagedNextOffset(t *testing.T, content string) int {
	t.Helper()
	index := strings.Index(content, "offset=")
	if index < 0 {
		return 0
	}
	rest := content[index+len("offset="):]
	end := strings.IndexAny(rest, " |")
	if end < 0 {
		return 0
	}
	value, err := strconv.Atoi(strings.TrimSpace(rest[:end]))
	if err != nil {
		return 0
	}
	return value
}

// footerOf returns the part of an answer from its footer, so a failure prints what
// the caller reads last instead of the whole page.
func footerOf(content string) string {
	if index := strings.Index(content, "[TRUNCATED"); index >= 0 {
		return content[index:]
	}
	return content
}

// A fetch that names a URL with a fragment is invalidated by that URL, which is
// the form a browser shows, because the cache subject drops the fragment the same
// way the fetch address does.
func TestLocalFetchCacheInvalidationAcceptsAFragment(t *testing.T) {
	var hits atomic.Int32
	server := pagingServer(t, &hits, nil)

	fetchPage(t, server, Query{})
	if hits.Load() != 1 {
		t.Fatalf("the first fetch read the page %d times", hits.Load())
	}
	subject, err := (CacheSelection{Scope: "forward", URL: server.URL + "#section"}).target(&forwardGenerations)
	if err != nil {
		t.Fatalf("clear the page: %v", err)
	}
	if want := forwardSubject("", server.URL); subject != want {
		t.Fatalf("the invalidation names %q, but the fetch filed its answer under %q", subject, want)
	}
	if err := forwardGenerations.invalidate(context.Background(), nil, subject); err != nil {
		t.Fatalf("clear the cache generation: %v", err)
	}
	// The invalidated answer is behind a new generation, so the next fetch reads the
	// source again rather than answering from the entry the operator cleared.
	if results, err := forwardGenerations.status(context.Background(), nil); err != nil || results.ExactInvalidations == 0 {
		t.Fatalf("the exact invalidation was not recorded: %+v %v", results, err)
	}
	fetchPage(t, server, Query{})
	if hits.Load() != 2 {
		t.Errorf("the page was cleared by its fragment-bearing URL but answered from the old entry: %d reads", hits.Load())
	}
}

// An unpaged answer is the page itself, answered from the cache entry without
// copying it: the callers that predate paging answer every fetch, and copying a
// page through a string cost 165,793 bytes at 80 KB and 1.6 MB at 800 KB for the
// identical bytes back. The pin runs the real Fetch, because the conversions this
// guards against lived in Fetch rather than in the slice, and it compares two page
// sizes rather than fixing an allocation count: a copy grows with the page, while
// the answer's own work does not. The allocation count is not compared because the
// race detector's own bookkeeping moves it by one.
func TestLocalFetchUnpagedAnswerSpendsNoPageSizedCopy(t *testing.T) {
	// spent answers one page of the given size from the cache, repeatedly, and
	// reports what one cached fetch costs.
	spent := func(words int) int64 {
		body := strings.Repeat("The body of the page. ", words)
		server := newStubServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<html><body><article><h1>A page</h1><p>` + body + `</p></article></body></html>`))
		}))
		t.Cleanup(server.Close)
		if _, err := localRequesterFor(server).Fetch(context.Background(), abstract.ChannelContext{}, Query{URL: server.URL}); err != nil {
			t.Fatalf("the warm fetch: %v", err)
		}
		result := testing.Benchmark(func(b *testing.B) {
			for index := 0; index < b.N; index++ {
				upstream, err := localRequesterFor(server).Fetch(context.Background(), abstract.ChannelContext{}, Query{URL: server.URL})
				if err != nil || !upstream.Cached || len(upstream.Body) == 0 {
					t.Fatalf("the cached fetch: cached=%v body=%d err=%v", upstream.Cached, len(upstream.Body), err)
				}
			}
		})
		return result.AllocedBytesPerOp()
	}
	// The page grows sixtyfold; a per-page copy would make the spend grow with it.
	// The fixed path spends about 2 KB per cached fetch at either size — the tree
	// before paging spent 1,392 bytes, and this path does its own cache-key work on
	// top of that — while a copy of the larger page alone is 660 KB.
	smallBytes := spent(500)
	largeBytes := spent(30_000)
	if largeBytes > smallBytes+(64<<10) {
		t.Errorf("a 60x larger page spends %d bytes per fetch against %d, so the answer copies the page", largeBytes, smallBytes)
	}
}

func boolPointer(value bool) *bool {
	return &value
}

// The budget one answer spends is a byte count below the tool result limit,
// because that limit keeps the head of an overlong content: an answer past it
// loses the footer rather than the middle of the page.
func TestPagingByteBudgetFitsTheToolResultLimit(t *testing.T) {
	if maxPagedAnswerBytes >= maxToolResultBytesForTest {
		t.Fatalf("the answer budget %d leaves no room in the %d a tool result holds", maxPagedAnswerBytes, maxToolResultBytesForTest)
	}
	if maxPagedAnswerBytes+8<<10 > maxToolResultBytesForTest {
		t.Errorf("the answer budget %d leaves less than 8 KiB for the JSON envelope", maxPagedAnswerBytes)
	}
}

// The footer is a member of the answer it travels in, so the byte budget pays
// for it before the text: pagedAnswerEnd subtracts the footer's encoded length
// from what the range may spend. On a page whose footer is large — forty
// headings fill the 8 KiB outline — that subtraction is the difference between
// an answer that lands on the budget and one that carries the text as if the
// footer were free and then loses the footer to the tool result limit.
//
// The pin runs the production fetch and measures its answer with the real
// encoder rather than restating the arithmetic: the shown text and the footer,
// encoded, land on maxPagedAnswerBytes. Deleting the subtraction keeps the text
// on the budget and adds the footer on top, so the answer passes the budget by
// the footer's whole length.
func TestPagedAnswerChargesTheFooterToTheBudget(t *testing.T) {
	var body strings.Builder
	for index := 0; index < maxPagedHeadings; index++ {
		body.WriteString("## 第")
		body.WriteString(strconv.Itoa(index))
		body.WriteString("部分 ")
		// Each heading clips to maxPagedHeadingChars characters, so forty of them
		// spend the outline's whole byte cap on the footer.
		body.WriteString(strings.Repeat("认证与令牌的部署说明", 10))
		body.WriteString("\n\n")
		body.WriteString(strings.Repeat("这是一段用来测试翻页的中文正文，内容足够长以进入下一页。", 20))
		body.WriteString("\n\n")
	}
	// The extractor joins the lines it reads, so the fixture writes them as line
	// breaks of its own; a heading has to start a line to be one.
	page := strings.ReplaceAll(body.String(), "\n", "<br>")
	server := newStubServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<html><head><title>中文页面</title></head><body><article><h1>中文页面</h1>` + page + `</article></body></html>`))
	}))
	t.Cleanup(server.Close)

	upstream := fetchPage(t, server, Query{MaxChars: DefaultPagingMaxChars})
	content := string(upstream.Body)
	split := strings.Index(content, "\n\n[TRUNCATED")
	if split < 0 {
		t.Fatalf("the answer carries no footer, so the budget never paid for one")
	}
	footerBytes := jsonEncodedLen(content[split:])
	if footerBytes < 8<<10 {
		t.Fatalf("the fixture's footer is %d encoded bytes, too light to show what the subtraction pays for", footerBytes)
	}

	// The answer's own content — the text it shows, the blank line, and the footer —
	// is what pagedAnswerEnd spends the budget on, encoded as one JSON string.
	measured := jsonEncodedLen(content)
	if measured > maxPagedAnswerBytes {
		t.Errorf("the answer's content takes %d encoded bytes, past the %d budget it may spend", measured, maxPagedAnswerBytes)
	}
	// The trim keeps one character less than would fit, so the gap to the budget is
	// shorter than the next character costs.
	if slack := maxPagedAnswerBytes - measured; slack >= 3 {
		t.Errorf("the answer's content takes %d of the %d budget, %d bytes short: the range was not trimmed to the budget", measured, maxPagedAnswerBytes, slack)
	}
	// The footer survives the tool result limit, which is what the subtraction
	// exists for: the whole answer is under the limit, so the limit never cuts it.
	if size := fetchPageEnvelopeBytes(t, upstream.Title, content); size > maxToolResultBytesForTest {
		t.Errorf("the answer takes %d serialized bytes, past the %d a tool result holds", size, maxToolResultBytesForTest)
	}
	t.Logf("footer %d bytes, text+footer %d of %d, document %d",
		footerBytes, measured, maxPagedAnswerBytes, fetchPageEnvelopeBytes(t, upstream.Title, content))
}

// A paged answer describes the range it holds as data, so a caller that answers
// with a result document reads the range instead of parsing the footer a model
// reads.
func TestPagedAnswerDescribesItsRangeAsData(t *testing.T) {
	page := "# The document\n\n## First\n\n" + strings.Repeat("The body of this section. ", 40) +
		"\n\n## Second\n\n" + strings.Repeat("The body of this section. ", 40) + "\n"

	first := SlicePage("The document", page, 0, 200)
	if !first.Meta.Truncated {
		t.Fatalf("a range that stops before the page does not say it is truncated")
	}
	if first.Meta.NextOffset != 200 {
		t.Errorf("next_offset = %d, want the end of the range 200", first.Meta.NextOffset)
	}
	total := utf8.RuneCountInString(page)
	if first.Meta.TotalChars != total {
		t.Errorf("total_chars = %d, want the page's %d", first.Meta.TotalChars, total)
	}
	if len(first.Meta.Outline) == 0 {
		t.Errorf("the answer carries no outline as data:\n%+v", first.Meta)
	}
	// A later range carries no outline: the caller already holds the map it used
	// to choose this offset, and the footer that continues it spends no part of the
	// budget on a block it read on the first answer.
	later := SlicePage("The document", page, 200, 200)
	if len(later.Meta.Outline) != 0 {
		t.Errorf("a continuation repeats the outline as data:\n%+v", later.Meta.Outline)
	}
	if strings.Contains(later.Content, "Heading outline") {
		t.Errorf("a continuation repeats the outline in its footer:\n%s", later.Content[max(0, len(later.Content)-300):])
	}
}
