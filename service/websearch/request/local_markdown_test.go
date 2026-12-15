package request

import (
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"golang.org/x/net/html"
)

// Every article that carries an article's worth of text is answered, not only the
// densest one. A page that marks its entries as articles lost all but one, so a
// news index answered with a single story.
//
// The articles sit directly in the body: a <main> around them holds all three and
// becomes the one densest container, which leaves the article list below the
// share test and answers the whole page instead of exercising the choice.
func TestLocalFetchKeepsEveryQualifyingArticle(t *testing.T) {
	paragraph := func(seed string) string {
		return strings.Repeat(seed+" This is the entry's own body text. ", 12)
	}
	page := `<html><body>
<article><h2>First entry</h2><p>` + paragraph("First") + `</p></article>
<article><h2>Second entry</h2><p>` + paragraph("Second") + `</p></article>
<article><h2>Third entry</h2><p>` + paragraph("Third") + `</p></article>
</body></html>`

	got := fetchLocalBody(t, page)
	for _, want := range []string{"First entry", "Second entry", "Third entry"} {
		if !strings.Contains(got, want) {
			t.Errorf("an article was dropped for its siblings: %q missing\n%s", want, got)
		}
	}
	for _, want := range []string{"First This is the entry's own body text.",
		"Second This is the entry's own body text.", "Third This is the entry's own body text."} {
		if !strings.Contains(got, want) {
			t.Errorf("an article's body was dropped: %q missing\n%s", want, got)
		}
	}
}

// The fixture above must reach the multi-article path, or the test proves nothing
// about the choice. This one asks the resolver directly: three articles in the
// body all qualify, and the returned roots are the three, not their container.
func TestLocalFetchChoosesEveryQualifyingArticleAsARoot(t *testing.T) {
	body := strings.Repeat("This is the body of an entry. ", 20)
	page := `<html><body>
<article><h2>First entry</h2><p>` + body + `</p></article>
<article><h2>Second entry</h2><p>` + body + `</p></article>
<article><h2>Third entry</h2><p>` + body + `</p></article>
</body></html>`

	doc, err := html.Parse(strings.NewReader(page))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	roots := findLocalContentRoots(doc)
	if len(roots) != 3 {
		t.Fatalf("the resolver chose %d roots, want the three articles", len(roots))
	}
	for index, root := range roots {
		if root.Data != "article" {
			t.Errorf("root %d is <%s>, want an article", index, root.Data)
		}
	}
}

// A data table inside the second article is that article's own, so the walk
// writes it and the table collector must not write it again. Collecting against
// only the first root collected it as "beside the body".
func TestLocalFetchWritesATableInsideTheSecondArticleOnce(t *testing.T) {
	body := strings.Repeat("This is the body of an entry. ", 20)
	page := `<html><body>
<article><h2>First entry</h2><p>` + body + `</p></article>
<article><h2>Second entry</h2><p>` + body + `</p>
<table><tr><th>Name</th><th>Value</th></tr>
<tr><td>alpha</td><td>one</td></tr></table></article>
</body></html>`

	got := fetchLocalBody(t, page)
	if count := strings.Count(got, "| alpha | one |"); count != 1 {
		t.Errorf("the second article's table was written %d times, want once:\n%s", count, got)
	}
	if count := strings.Count(got, "| Name | Value |"); count != 1 {
		t.Errorf("the table header was written %d times, want once:\n%s", count, got)
	}
}

// An article nested in another is that article's section rather than a second one,
// and rendering both writes its text twice. Both articles are large enough to
// qualify on their own, so the nested one reaches the skip rule: with it removed
// the section is written twice.
func TestLocalFetchDoesNotWriteANestedArticleTwice(t *testing.T) {
	inner := strings.Repeat("This is the nested section's text. ", 20)
	page := `<html><body><article><h1>The post</h1>
<p>` + strings.Repeat("This is the body of the post. ", 20) + `</p>
<article><h2>A section</h2><p>` + inner + `</p></article>
</article></body></html>`

	doc, err := html.Parse(strings.NewReader(page))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	roots := findLocalContentRoots(doc)
	if len(roots) != 1 || roots[0].Data != "article" {
		t.Fatalf("the resolver chose %d roots, want the outer article once", len(roots))
	}

	got := fetchLocalBody(t, page)
	if count := strings.Count(got, "This is the nested section's text."); count != 20 {
		t.Errorf("the nested section was written %d times, want its 20 sentences once each:\n%s", count, got)
	}
}

// A news page hands its article a share of a body it shares with the masthead,
// the channel strip and the footer, and on a CJK page that body is short: every
// character is one rune but two or three bytes, so a byte count saw three times
// the page an equivalent English page would show. div.main of jxnews.com.cn holds
// 561 runes of a 2,274-rune body, and the quarter the share test asks for came up
// 1.3% short, so the whole page was served — masthead, advertising strip and 备案
// footer, 37,935 characters where the article is 4,752. The container clears
// localExtractMinStandalone, so the 24% floor applies instead of the quarter:
// 561*100 clears 2,274*24 by 9,924, and the article is the root.
//
// The fixture keeps that shape: a 553-rune article in a 2,270-rune body, with the
// text around it in blocks small enough to lose to it. The quarter test fails by
// 58 runes and the standalone floor is what makes the container the root.
func TestLocalFetchChoosesACJKArticleUnderTheQuarterOfTheBody(t *testing.T) {
	article := strings.Repeat("一年好景君须记，最是橙黄橘绿时。", 34) + "一年好景"
	channel := "错峰秋假让淡季旅游升温 江西永修候鸟经济释放生态富民效能 赣韵越山海 胜友如云来 "
	pad := func(runes int) string {
		text := strings.Repeat(channel, runes/len([]rune(channel))+1)
		return string([]rune(text)[:runes])
	}
	var page strings.Builder
	page.WriteString(`<html><body><div id="masthead"><h1>大江网</h1><p>` + pad(160) + `</p></div>`)
	for i := 0; i < 10; i++ {
		page.WriteString(`<div class="card"><p>` + pad(155) + `</p></div>`)
	}
	page.WriteString(`<div class="main"><h2>时政新闻眼</h2><p>` + article + `</p></div>`)
	page.WriteString(`<div id="footer"><a href="/about">关于我们</a> <a href="/law">版权声明</a></div></body></html>`)

	doc, err := html.Parse(strings.NewReader(page.String()))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	roots := findLocalContentRoots(doc)
	if len(roots) != 1 || localAttrValue(roots[0], "class") != "main" {
		t.Fatalf("the resolver chose %d roots, want the article's container", len(roots))
	}

	got := fetchLocalBody(t, page.String())
	if !strings.Contains(got, "一年好景君须记") {
		t.Errorf("the article was dropped:\n%.400s", got)
	}
	// The strip and the footer are what the whole-body answer carried.
	for _, leaked := range []string{"错峰秋假", "关于我们"} {
		if strings.Contains(got, leaked) {
			t.Errorf("the page's chrome reached the answer: %q present", leaked)
		}
	}
}

// localRepeatToRunes repeats a sentence until it fills the requested number of
// runes, so a fixture can state its sizes in the unit the extractor scores in.
func localRepeatToRunes(sentence string, runes int) string {
	unit := []rune(sentence)
	out := make([]rune, 0, runes+len(unit))
	for len(out) < runes {
		out = append(out, unit...)
	}
	return string(out[:runes])
}

// An index page answers with its entries, not with the one entry that holds the
// most text. Every card of the fixture clears localExtractMinStandalone, so a
// bypass that only asks for size takes the densest card and answers 700 runes of
// a 14,000-rune page. The number in each headline is zero-padded so that no
// headline is a prefix of another and a single card cannot satisfy the check by
// accident.
func TestLocalFetchChoosesAnIndexPageOverOneCard(t *testing.T) {
	const cards = 20
	var page strings.Builder
	page.WriteString(`<html><body>`)
	headlines := make([]string, 0, cards)
	for i := 0; i < cards; i++ {
		headline := fmt.Sprintf("Entry %02d of the index", i)
		headlines = append(headlines, headline)
		page.WriteString(`<div class="entry"><h2>` + headline + `</h2><p>` +
			localRepeatToRunes(fmt.Sprintf("Card %02d carries this excerpt. ", i), 660) + `</p></div>`)
	}
	page.WriteString(`</body></html>`)

	doc, err := html.Parse(strings.NewReader(page.String()))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	roots := findLocalContentRoots(doc)
	if len(roots) != 1 || roots[0].Data != "body" {
		t.Fatalf("the resolver chose %d roots, want the body holding the cards", len(roots))
	}

	got := fetchLocalBody(t, page.String())
	for _, headline := range headlines {
		if !strings.Contains(got, headline) {
			t.Errorf("the index lost an entry: %q missing from a %d-rune answer\n%.200s", headline, len([]rune(got)), got)
		}
	}
}

// A page of running prose followed by a small trailing block answers with the
// prose. The trailing block clears localExtractMinStandalone on its own, and a
// bypass that only asks for size answers it alone: 470 runes of a 10,000-rune
// page.
func TestLocalFetchChoosesAProseBodyOverATrailingNote(t *testing.T) {
	const paragraphs = 30
	var page strings.Builder
	page.WriteString(`<html><body>`)
	markers := make([]string, 0, paragraphs)
	for i := 0; i < paragraphs; i++ {
		marker := fmt.Sprintf("Paragraph %02d says", i)
		markers = append(markers, marker)
		page.WriteString(`<p>` + localRepeatToRunes(marker+" the page's body sentence reads like this. ", 320) + `</p>`)
	}
	page.WriteString(`<div class="note"><p>` +
		localRepeatToRunes("Note text that trails the page. ", 470) + `</p></div>`)
	page.WriteString(`</body></html>`)

	doc, err := html.Parse(strings.NewReader(page.String()))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	roots := findLocalContentRoots(doc)
	if len(roots) != 1 || roots[0].Data != "body" {
		t.Fatalf("the resolver chose %d roots, want the body holding the prose", len(roots))
	}

	got := fetchLocalBody(t, page.String())
	for _, marker := range markers {
		if !strings.Contains(got, marker) {
			t.Errorf("the answer lost a body paragraph: %q missing from a %d-rune answer\n%.200s", marker, len([]rune(got)), got)
		}
	}
	if !strings.Contains(got, "Note text that trails the page.") {
		t.Errorf("the trailing note was dropped:\n%.200s", got)
	}
}

// A five-card index gives each card a fifth of the body, and a post followed by
// a comments section puts about a fifth in the comments. Both are the window a
// share floor leaves open from below: a rule that accepts any container at or
// above localExtractMinStandalone holding a fifth of the body answers with one
// card, or with the comments, and loses the page beside it. The floor sits at
// localExtractMinStandaloneShare for exactly this, and both fixtures fail at a
// fifth while the recorded jxnews article at 24.7% keeps passing.
func TestLocalFetchKeepsAFiveCardIndexWhole(t *testing.T) {
	const cards = 5
	var page strings.Builder
	page.WriteString(`<html><body>`)
	headlines := make([]string, 0, cards)
	for i := 0; i < cards; i++ {
		headline := fmt.Sprintf("Card %02d headline", i)
		headlines = append(headlines, headline)
		page.WriteString(`<div class="entry"><h2>` + headline + `</h2><p>` +
			localRepeatToRunes(fmt.Sprintf("Card %02d body text. ", i), 400) + `</p></div>`)
	}
	page.WriteString(`</body></html>`)

	doc, err := html.Parse(strings.NewReader(page.String()))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	roots := findLocalContentRoots(doc)
	if len(roots) != 1 || roots[0].Data != "body" {
		t.Fatalf("the resolver chose %d roots, want the body holding the five cards", len(roots))
	}

	got := fetchLocalBody(t, page.String())
	for _, headline := range headlines {
		if !strings.Contains(got, headline) {
			t.Errorf("the index lost a card: %q missing from a %d-rune answer\n%.200s", headline, len([]rune(got)), got)
		}
	}
}

// The same window from the other side: the post is bare paragraphs, so nothing
// competes with the comments block except the body itself. A comments section
// holding 21% of the body is a block of the page and must not answer alone.
func TestLocalFetchKeepsAPostWholeBesideItsComments(t *testing.T) {
	const paragraphs = 12
	var page strings.Builder
	page.WriteString(`<html><body><h1>The post</h1>`)
	markers := make([]string, 0, paragraphs)
	for i := 0; i < paragraphs; i++ {
		marker := fmt.Sprintf("Paragraph %02d", i)
		markers = append(markers, marker)
		page.WriteString(`<p>` + localRepeatToRunes(marker+" of the post reads like this. ", 130) + `</p>`)
	}
	page.WriteString(`<div class="comments"><h2>Comments</h2><p>` +
		localRepeatToRunes("This is a reader's comment. ", 470) + `</p></div>`)
	page.WriteString(`</body></html>`)

	doc, err := html.Parse(strings.NewReader(page.String()))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	roots := findLocalContentRoots(doc)
	if len(roots) != 1 || roots[0].Data != "body" {
		t.Fatalf("the resolver chose %d roots, want the body holding the post", len(roots))
	}

	got := fetchLocalBody(t, page.String())
	for _, marker := range markers {
		if !strings.Contains(got, marker) {
			t.Errorf("the post lost a paragraph: %q missing from a %d-rune answer\n%.200s", marker, len([]rune(got)), got)
		}
	}
	if !strings.Contains(got, "This is a reader's comment.") {
		t.Errorf("the comments were dropped:\n%.200s", got)
	}
}

// A callout inside an article is the reader's text. Documentation sites put a
// note or a warning in an aside in the middle of the body, and dropping every
// aside inside an article took the note out and left the sentence that introduced
// it pointing at nothing.
func TestLocalFetchKeepsACalloutInsideAnArticle(t *testing.T) {
	page := `<html><body><main><article><h1>A guide</h1>
<p>` + strings.Repeat("This is the body of the guide. ", 20) + `</p>
<aside class="note"><p><strong>Note:</strong> the flag must be set before the first run.</p></aside>
<p>A closing paragraph.</p>
</article></main></body></html>`

	got := fetchLocalBody(t, page)
	if !strings.Contains(got, "the flag must be set before the first run.") {
		t.Errorf("an in-article callout was dropped:\n%s", got)
	}
	if !strings.Contains(got, "A closing paragraph.") {
		t.Errorf("the body around the callout was dropped:\n%s", got)
	}
}

// The widget beside the post is still a widget: a related-posts aside holds its own
// article snippets, and the page names it as a sidebar.
func TestLocalFetchStillDropsARelatedPostsAsideInsideTheArticle(t *testing.T) {
	page := `<html><body><main><article><h1>The post</h1>
<p>` + strings.Repeat("This is the body of the page. ", 40) + `</p>
<aside class="sidebar"><article><p>RELATED_TEASER A related post title.</p></article></aside>
</article></main></body></html>`

	got := fetchLocalBody(t, page)
	if strings.Contains(got, "RELATED_TEASER") {
		t.Errorf("a related-posts aside inside the article reached the body:\n%s", got)
	}
	if !strings.Contains(got, "This is the body of the page.") {
		t.Errorf("the article body was dropped along with the aside:\n%s", got)
	}
}

// A share bar inside an article carries labels but no prose, so it is not a
// callout and stays dropped.
func TestLocalFetchDoesNotKeepALinkWidgetAsACallout(t *testing.T) {
	page := `<html><body><main><article><h1>The post</h1>
<p>` + strings.Repeat("This is the body of the page. ", 20) + `</p>
<aside class="share"><a href="/x">Share on a network</a><a href="/y">Share elsewhere</a></aside>
</article></main></body></html>`

	got := fetchLocalBody(t, page)
	if strings.Contains(got, "Share on a network") {
		t.Errorf("a share bar was kept as a callout:\n%s", got)
	}
}

// A code block keeps the language the page named, and a fence long enough to hold
// the block's own backticks. A hardcoded three-backtick fence closed a sample that
// held three backticks of its own, and everything after it rendered as prose.
func TestLocalFetchWritesTheCodeLanguage(t *testing.T) {
	for name, fixture := range map[string]struct{ tag, want string }{
		"language_prefix":  {`<pre class="language-go"><code>x := 1</code></pre>`, "go"},
		"lang_prefix":      {`<pre><code class="lang-python">x = 1</code></pre>`, "python"},
		"highlight_prefix": {`<div class="highlight-source-rust"><pre>` + `let x = 1;</pre></div>`, "rust"},
		"data_lang":        {`<pre data-lang="sql">SELECT 1;</pre>`, "sql"},
		"bare_name":        {`<pre><code class="javascript">let x = 1;</code></pre>`, "javascript"},
	} {
		t.Run(name, func(t *testing.T) {
			page := `<html><body><article><h1>Code</h1><p>` +
				strings.Repeat("This is the body of the page. ", 10) + `</p>` + fixture.tag + `</article></body></html>`
			got := fetchLocalPage(t, page)
			if !strings.Contains(got, "```"+fixture.want+"\n") {
				t.Errorf("the code block does not open with the fence for %q:\n%s", fixture.want, got)
			}
		})
	}
}

// A sample holding a run of backticks is fenced with a longer run, or its own
// backticks close the block early.
func TestLocalFetchFencesACodeBlockLongerThanItsBackticks(t *testing.T) {
	page := `<html><body><article><h1>Code</h1><p>` +
		strings.Repeat("This is the body of the page. ", 10) + `</p>
<pre class="language-markdown">A sample with ` + "```" + ` three backticks inside it.</pre>
</article></body></html>`

	got := fetchLocalPage(t, page)
	if !strings.Contains(got, "````") {
		t.Fatalf("the fence was not lengthened past the block's own backticks:\n%s", got)
	}
	if !strings.Contains(got, "A sample with ``` three backticks inside it.") {
		t.Errorf("the sample lost its backticks:\n%s", got)
	}
	// The block must be written between one opening and one closing fence of the
	// same run, so the sample appears before the second run.
	opening := strings.Index(got, "````")
	closing := strings.Index(got[opening+4:], "````")
	if closing < 0 {
		t.Errorf("the lengthened fence was not closed:\n%s", got)
	}
}

// Inline markup is written as markup rather than dropped. A sentence's field name,
// bold emphasis and italic aside were all flattened into its words, which lost the
// distinction the page drew.
func TestLocalFetchWritesInlineMarkup(t *testing.T) {
	page := `<html><body><article><h1>Markup</h1>
<p>Set <code>--verbose</code> and read <strong>the output</strong> with <em>care</em>.
An old flag, <del>--old</del>, still works. Water is H<sub>2</sub>O and the note is
marked with a superscript<sup>1</sup>.</p>
<p>` + strings.Repeat("This is the body of the page. ", 20) + `</p>
</article></body></html>`

	got := fetchLocalBody(t, page)
	for _, want := range []string{
		"`--verbose`", "**the output**", "*care*", "~~--old~~",
		"H<sub>2</sub>O", "<sup>1</sup>",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("inline markup %q missing:\n%s", want, got)
		}
	}
}

// Inline code holding a backtick is wrapped in a longer run, which is the only way
// markdown keeps the backtick as code.
func TestLocalFetchWrapsInlineCodeAroundItsBacktick(t *testing.T) {
	page := `<html><body><article><h1>Markup</h1>
<p>The <code>a` + "`" + `b</code> form is the one to use.</p>
<p>` + strings.Repeat("This is the body of the page. ", 20) + `</p>
</article></body></html>`

	got := fetchLocalBody(t, page)
	if !strings.Contains(got, "``a`b``") {
		t.Errorf("inline code holding a backtick was not wrapped in a longer run:\n%s", got)
	}
}

// An ordered list keeps its numbering, and a nested list is indented under its
// item. Writing every list as "- " lost the order a numbered procedure is, and
// gluing a nested list to the item's line lost the nesting.
func TestLocalFetchNumbersAnOrderedList(t *testing.T) {
	page := `<html><body><article><h1>Steps</h1>
<p>` + strings.Repeat("This is the body of the page. ", 10) + `</p>
<ol><li>Install the package.</li><li>Configure the service.</li><li>Start it.</li></ol>
</article></body></html>`

	got := fetchLocalPage(t, page)
	for _, want := range []string{"1. Install the package.", "2. Configure the service.", "3. Start it."} {
		if !strings.Contains(got, want) {
			t.Errorf("ordered list entry %q missing:\n%s", want, got)
		}
	}
	if strings.Contains(got, "- Install the package.") {
		t.Errorf("an ordered list was written as bullets:\n%s", got)
	}
}

// An ordered list that starts at a number keeps it.
func TestLocalFetchKeepsAnOrderedListStart(t *testing.T) {
	page := `<html><body><article><h1>Steps</h1>
<p>` + strings.Repeat("This is the body of the page. ", 10) + `</p>
<ol start="4"><li>Fourth step.</li><li>Fifth step.</li></ol>
</article></body></html>`

	got := fetchLocalPage(t, page)
	for _, want := range []string{"4. Fourth step.", "5. Fifth step."} {
		if !strings.Contains(got, want) {
			t.Errorf("ordered list entry %q missing:\n%s", want, got)
		}
	}
}

// A nested list is indented under its item, so markdown reads it as that item's
// list rather than as its siblings'.
func TestLocalFetchIndentsANestedList(t *testing.T) {
	page := `<html><body><article><h1>Lists</h1>
<p>` + strings.Repeat("This is the body of the page. ", 10) + `</p>
<ul><li>A parent item.
<ul><li>A nested item.</li><li>Another nested item.</li></ul>
</li><li>A second parent item.</li></ul>
</article></body></html>`

	got := fetchLocalPage(t, page)
	for _, want := range []string{"- A parent item.", "  - A nested item.", "  - Another nested item.", "- A second parent item."} {
		if !strings.Contains(got, want) {
			t.Errorf("nested list line %q missing:\n%s", want, got)
		}
	}
}

// A table cell keeps its link and its inline code. Reading the cell as text dropped
// both, so a table of versions lost the way to each release and a table of flags
// lost the spelling of each flag.
func TestLocalFetchKeepsLinksAndCodeInTableCells(t *testing.T) {
	page := `<html><body><article><h1>Releases</h1>
<table><tr><th>Version</th><th>Flag</th></tr>
<tr><td><a href="/releases/1.0">1.0</a></td><td><code>--release</code></td></tr>
</table>
<p>` + strings.Repeat("This is the body of the page. ", 10) + `</p>
</article></body></html>`

	got := fetchLocalPage(t, page)
	if !strings.Contains(got, "| [1.0](http://") {
		t.Errorf("the cell's link was dropped:\n%s", got)
	}
	if !strings.Contains(got, "| `--release` |") {
		t.Errorf("the cell's inline code was dropped:\n%s", got)
	}
}

// A cell spanning columns keeps the following cells in their own columns, and a
// cell spanning rows leaves the columns it covers empty below it.
func TestLocalFetchKeepsTableSpansInPlace(t *testing.T) {
	page := `<html><body><article><h1>A grid</h1>
<table>
<tr><th colspan="2">Grouped heading</th><th>Third</th></tr>
<tr><td rowspan="2">Tall cell</td><td>First row, second column</td><td>First row, third column</td></tr>
<tr><td>Second row, second column</td><td>Second row, third column</td></tr>
</table>
<p>` + strings.Repeat("This is the body of the page. ", 10) + `</p>
</article></body></html>`

	got := fetchLocalPage(t, page)
	for _, want := range []string{
		"| Grouped heading | | Third |",
		"| Tall cell | First row, second column | First row, third column |",
		"| | Second row, second column | Second row, third column |",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("spanned grid row %q missing:\n%s", want, got)
		}
	}
}

// A merged cell states its own width, and the grid allocates one entry per
// covered column. The page therefore chose the extractor's allocation: a colspan
// of 2000000 asked for 376 MiB, and colspan=MaxInt64 failed the make outright.
// Both values are bounded now, and neither costs more than a page's own reading.
func TestLocalFetchBoundsAMergedCellSpan(t *testing.T) {
	body := strings.Repeat("This is the body of the page. ", 20)
	for name, span := range map[string]string{
		"two_million": "2000000",
		"max_int64":   "9223372036854775807",
	} {
		t.Run(name, func(t *testing.T) {
			// The heading cell and the data cell take different paths through the
			// table writer, and both measured the page's value.
			for cell, markup := range map[string]string{
				"data":    `<td colspan="%[1]s">a</td><td>b</td>`,
				"heading": `<th colspan="%[1]s">a</th><th>b</th>`,
			} {
				page := `<html><body><article><h1>A grid</h1><p>` + body + `</p>
<table><tr>` + fmt.Sprintf(markup, span) + `</tr></table></article></body></html>`
				var before, after runtime.MemStats
				runtime.GC()
				runtime.ReadMemStats(&before)
				got := fetchLocalPage(t, page)
				runtime.ReadMemStats(&after)
				if !strings.Contains(got, "| a |") {
					t.Errorf("the %s cell was not written:\n%s", cell, got)
				}
				// A clamped span pads with at most localMaxTableCellSpan empty
				// cells; the unbounded value allocated 376 MiB and more.
				if allocated := after.TotalAlloc - before.TotalAlloc; allocated > 8<<20 {
					t.Errorf("a colspan of %s allocated %d MiB", span, allocated>>20)
				}
			}
		})
	}
}

// A two-column table without a heading row is data, not the page's layout. Two
// cells that both carry text are a label and a value, and the ratio rule read the
// longer one as the page's column and split the table into blocks.
func TestLocalFetchKeepsATwoColumnTableWithoutAHeading(t *testing.T) {
	page := `<html><body><article><h1>Versions</h1>
<table>
<tr><td>1.0</td><td>Released on the first of January after a long beta period</td></tr>
<tr><td>1.1</td><td>Released on the first of March with the fix for the bug</td></tr>
</table>
<p>` + strings.Repeat("This is the body of the page. ", 10) + `</p>
</article></body></html>`

	got := fetchLocalPage(t, page)
	if !strings.Contains(got, "| --- | --- |") {
		t.Fatalf("a two-column data table was split as layout:\n%s", got)
	}
	if !strings.Contains(got, "| 1.0 | Released on the first of January after a long beta period |") {
		t.Errorf("the table lost a row:\n%s", got)
	}
}

// A lazy-loaded image keeps its address: the loader leaves src empty or parks an
// inline placeholder there and writes the real address into data-src, data-lazy-src
// or srcset.
func TestLocalFetchReadsALazyImageAddress(t *testing.T) {
	for name, fixture := range map[string]struct{ tag, want string }{
		"data_src":      {`<img alt="A" data-src="/lazy/a.png">`, "/lazy/a.png"},
		"data_lazy_src": {`<img alt="B" src="data:image/gif;base64,R0lGODlhAQABAAAAACw=" data-lazy-src="/lazy/b.png">`, "/lazy/b.png"},
		"data_original": {`<img alt="C" src="" data-original="/lazy/c.png">`, "/lazy/c.png"},
		"srcset":        {`<img alt="D" srcset="/lazy/d-320.png 320w, /lazy/d-640.png 640w">`, "/lazy/d-320.png"},
	} {
		t.Run(name, func(t *testing.T) {
			page := `<html><body><article><h1>Pictures</h1>
<p>` + strings.Repeat("This is the body of the page. ", 10) + `</p>` + fixture.tag + `</article></body></html>`
			got := fetchLocalPage(t, page)
			if !strings.Contains(got, "]("+strings.Replace(fixture.want, "/lazy/", "http://", 1)) &&
				!strings.Contains(got, fixture.want) {
				t.Errorf("the lazy image's address %q was not resolved:\n%s", fixture.want, got)
			}
		})
	}
}

// An image with no address is never written as an unclosed image: the alt is the
// page's own label for what sits there, so it is written as text.
func TestLocalFetchNeverWritesAnUnclosedImage(t *testing.T) {
	page := `<html><body><article><h1>Pictures</h1>
<p>` + strings.Repeat("This is the body of the page. ", 10) + `</p>
<img alt="A label with no picture">
<img alt="A placeholder" src="data:image/gif;base64,R0lGODlhAQABAAAAACw=">
</article></body></html>`

	got := fetchLocalBody(t, page)
	if strings.Contains(got, "![A label with no picture]") || strings.Contains(got, "![A placeholder]") {
		t.Errorf("a label with no address was written as an image:\n%s", got)
	}
	if !strings.Contains(got, "A label with no picture") || !strings.Contains(got, "A placeholder") {
		t.Errorf("an image's label was dropped:\n%s", got)
	}
}

// A page that named its block "comment" is chrome. The positive name list
// prefix-matched "com", so the -25 of the chrome list and the +25 of "com"
// cancelled and the comment section counted as the article body.
func TestLocalFetchPrunesACommentBlock(t *testing.T) {
	long := strings.Repeat("This is the body of the page. ", 40)
	page := `<html><body><main><article><h1>The post</h1><p>` + long + `</p></article>
<div class="comment"><p>` + strings.Repeat("A COMMENT_SECTION reply that is not the article. ", 5) +
		`</p></div></main></body></html>`

	got := fetchLocalPage(t, page)
	if strings.Contains(got, "COMMENT_SECTION") {
		t.Errorf("the comment block counted as the article body:\n%s", got)
	}
	if !strings.Contains(got, "This is the body of the page.") {
		t.Errorf("the article body was dropped:\n%s", got)
	}
}

// The chrome list does not carry "com" as a token of its own, so a block named
// after a domain is not read as chrome for the domain's name.
func TestLocalFetchDoesNotReadComAsAChromeName(t *testing.T) {
	long := strings.Repeat("This is the body of the page. ", 40)
	page := `<html><body><main><article><h1>The post</h1><div class="dotcom-story"><p>` + long +
		`</p></div></article></main></body></html>`

	got := fetchLocalPage(t, page)
	if !strings.Contains(got, "This is the body of the page.") {
		t.Errorf("a block named after a domain was pruned as chrome:\n%s", got)
	}
}

// The chrome and article lists are compared whole-token, so a block named after a
// domain is not chrome for the domain's name and a block named "page-com" is an
// article body for "page". Readability.js prefix-matches both ways; the branch
// does not, and no end-to-end fixture pins the difference because a prefix match
// and a whole-token match agree on every name a page actually spells out.
func TestLocalFetchScoresAChromeNameAsAWholeToken(t *testing.T) {
	for name, fixture := range map[string]struct {
		class string
		want  int
	}{
		// "com" is not on either list as a whole token. Readability's own list
		// carries it as a shortening of "comment", which is why a block the page
		// named after a domain used to score -25.
		"domain_name": {"com", 0},
		// "page-com" splits into "page" and "com": the article name scores +25 and
		// the domain name scores nothing.
		"article_page": {"page-com", 25},
		// "comment" is a chrome name, and it scores once rather than -25 from the
		// chrome list and +25 from "com" canceling it.
		"comment": {"comment", -25},
		// A token is compared whole rather than by prefix in both directions, so a
		// word that merely begins with an article name is not one.
		"article_prefix": {"pageant", 0},
		"chrome_prefix":  {"advertisement", 0},
	} {
		t.Run(name, func(t *testing.T) {
			doc, err := html.Parse(strings.NewReader(`<html><body><div class="` + fixture.class + `"></div></body></html>`))
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			var div *html.Node
			var find func(*html.Node)
			find = func(node *html.Node) {
				if node.Type == html.ElementNode && node.Data == "div" {
					div = node
				}
				for child := node.FirstChild; child != nil; child = child.NextSibling {
					find(child)
				}
			}
			find(doc)
			if div == nil {
				t.Fatal("the fixture's div was not parsed")
			}
			if got := localChromeWeight(div); got != fixture.want {
				t.Errorf(`class="%s" scored %d, want %d`, fixture.class, got, fixture.want)
			}
		})
	}
}

// A paragraph holding only a list marker is text. localListLine matches the
// untrimmed line, so "- " reports a two-byte marker while the trimmed line is one
// byte, and the writer sliced past the end of it: an ordinary "no value" dash
// placeholder panicked the whole fetch.
func TestLocalFetchReadsAMarkerOnlyLineAsText(t *testing.T) {
	for name, line := range map[string]string{
		"bullet":   "- ",
		"star":     "* ",
		"plus":     "+ ",
		"numbered": "1. ",
		"wide":     "10.   ",
		"indented": "  - ",
	} {
		t.Run(name, func(t *testing.T) {
			page := `<html><body><article><h1>A table of values</h1>
<p>` + strings.Repeat("This is the body of the page. ", 10) + `</p>
<p>` + line + `</p>
<p>Body text after the placeholder.</p>
</article></body></html>`

			// The panic happened inside the cached fetch, which safeForwardFetch
			// turned into an error rather than a crash, so the failure a caller saw
			// was a whole page lost. The fetch path is what the test walks.
			got := fetchLocalPage(t, page)
			if !strings.Contains(got, "Body text after the placeholder.") {
				t.Errorf("the page after the placeholder was lost:\n%s", got)
			}
			if !strings.Contains(got, strings.TrimSpace(line)) {
				t.Errorf("the placeholder itself was dropped:\n%s", got)
			}
		})
	}
}

// A paragraph between a list's items is the reader's text. writeLocalList walked a
// non-item child into a scratch buffer that was never written out, so a page that
// put a paragraph or a div between its items lost it.
func TestLocalFetchKeepsAParagraphBetweenListItems(t *testing.T) {
	page := `<html><body><article><h1>A list</h1>
<p>` + strings.Repeat("This is the body of the page. ", 10) + `</p>
<ul><li>First item.</li><p>BARE_PARAGRAPH_IN_UL</p><li>Second item.</li>
<div>BARE_DIV_IN_UL</div></ul>
</article></body></html>`

	got := fetchLocalPage(t, page)
	for _, want := range []string{"BARE_PARAGRAPH_IN_UL", "BARE_DIV_IN_UL", "First item.", "Second item."} {
		if !strings.Contains(got, want) {
			t.Errorf("%q was dropped from the list:\n%s", want, got)
		}
	}
}

// A nested list under a numbered item is indented to that item's own text column.
// The item's marker is three columns wide, so indenting the children by two left
// them at the parent's column and markdown read them as the parent's siblings.
func TestLocalFetchIndentsANestedListUnderANumberedItem(t *testing.T) {
	page := `<html><body><article><h1>Steps</h1>
<p>` + strings.Repeat("This is the body of the page. ", 10) + `</p>
<ol start="10"><li>A parent step.
<ul><li>A nested item.</li><li>Another nested item.</li></ul>
</li><li>A second step.</li></ol>
</article></body></html>`

	got := fetchLocalPage(t, page)
	// "10. " is four columns wide, which is where the children start.
	for _, want := range []string{"10. A parent step.", "    - A nested item.", "    - Another nested item.", "11. A second step."} {
		if !strings.Contains(got, want) {
			t.Errorf("nested list line %q missing:\n%s", want, got)
		}
	}
}

// An inline code span is not a fence however it starts a line. localCodeSpan
// wraps a span holding two backticks in a run of three, which puts three backticks
// at the start of the paragraph's line; a renderer reads that as an opening fence
// and holds the rest of the document inside it.
//
// CommonMark 4.5 forbids a backtick in a backtick fence's info string, so a run
// followed by more backticks is a paragraph rather than a block. The renderer in
// this package only normalises whitespace, so the difference is pinned where the
// decision is made and in how the renderer then treats the following line: inside
// a fence a line keeps its own indentation, outside one it is trimmed.
func TestLocalFetchDoesNotOpenAFenceWithAnInlineSpan(t *testing.T) {
	for _, line := range map[string]string{
		"inline_span":      "```a``b``` is the form.",
		"backtick_in_info": "```go`x`",
		"two_runs":         "````a``b````",
	} {
		if run, _, ok := localFenceLine(line); ok {
			t.Errorf("%q was read as a fence with run %q", line, run)
		}
	}
	// A real fence still opens, with its language.
	if run, language, ok := localFenceLine("```go"); !ok || run != "```" || language != "go" {
		t.Errorf("a real fence did not open: run=%q language=%q ok=%v", run, language, ok)
	}

	rendered := renderLocalMarkdown("```a``b``` is the form.\n   an indented line")
	if rendered != "```a``b``` is the form.\nan indented line" {
		t.Errorf("the span line opened a fence, so the next line kept its indent: %q", rendered)
	}
}

// A CJK container is measured in characters rather than bytes. localExtractMinChars
// is a character count, and a 119-character Chinese block is 357 bytes: counting
// bytes let a block a third of the stated size clear the floor, so a short menu of
// Chinese headings could win the page.
func TestLocalFetchMeasuresACJKContainerInCharacters(t *testing.T) {
	// 119 characters, 357 bytes: under the 120-character floor, over it in bytes.
	short := strings.Repeat("这是一个用来测试密度的中文句子句。", 7)
	if runes, bytes := utf8.RuneCountInString(short), len(short); runes != 119 || bytes < 350 {
		t.Fatalf("fixture is %d characters and %d bytes, want 119 and over 350", runes, bytes)
	}
	doc, err := html.Parse(strings.NewReader(`<html><body><div id="menu"><p>` + short + `</p></div></body></html>`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	menu := findFirstLocalNode(doc, "div")
	if got := localContentDensity(menu); got != 119 {
		t.Errorf("the container measured %d, want its 119 characters", got)
	}

	// The same reading in the link share: half of 119 characters is 59, not half of
	// the bytes, so a link holding all of it is still the whole block.
	linked := `<html><body><div id="menu"><p><a href="/a">` + short + `</a></p></div></body></html>`
	doc, err = html.Parse(strings.NewReader(linked))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	total, inside := localTextAndLinkDensity(findFirstLocalNode(doc, "div"), false)
	if total != 119 || inside != 119 {
		t.Errorf("the link share measured %d of %d, want 119 of 119", inside, total)
	}
}

// A callout's note is prose, so it stays even when it holds a link. A "read also"
// strip is a link and a heading per teaser, and it is still a widget.
//
// The rule is read on the parsed aside as well as through the page. The chrome
// prune drops a strip of links before the callout test runs, so a page-level
// assertion alone stays green with the teaser rule removed.
func TestLocalFetchTellsACalloutFromATeaserStrip(t *testing.T) {
	body := `<h1>The post</h1><p>` + strings.Repeat("This is the body of the page. ", 40) + `</p>`
	teasers := `<aside class="also-read"><p><a href="/one">A RELATED teardown</a></p><p><a href="/two">A RELATED review</a></p></aside>`
	note := `<aside class="note"><p><strong>Note:</strong> the flag must be set before the first run, as the <a href="/setup">setup guide</a> describes.</p></aside>`

	for name, fixture := range map[string]struct {
		aside   string
		callout bool
	}{
		"teaser_strip":           {aside: teasers, callout: false},
		"callout_holding_a_link": {aside: note, callout: true},
	} {
		t.Run(name, func(t *testing.T) {
			doc, err := html.Parse(strings.NewReader(
				`<html><body><article>` + body + fixture.aside + `</article></body></html>`))
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			aside := findFirstLocalNode(doc, "aside")
			if aside == nil {
				t.Fatalf("the fixture lost its aside")
			}
			if got := localAsideIsACallout(aside); got != fixture.callout {
				t.Errorf("the aside read as a callout=%t, want %t", got, fixture.callout)
			}
		})
	}

	page := `<html><body><main><article>` + body + teasers + note + `</article></main></body></html>`
	got := fetchLocalBody(t, page)
	if strings.Contains(got, "A RELATED") {
		t.Errorf("a related-posts strip was kept as a callout:\n%s", got)
	}
	if !strings.Contains(got, "the flag must be set before the first run") {
		t.Errorf("a callout holding a link was dropped:\n%s", got)
	}
}

// A tabular note inside an article is the reader's text too: an aside holding only
// a table is a spec box rather than a widget beside the post.
func TestLocalFetchKeepsATableInAnAsideInsideAnArticle(t *testing.T) {
	page := `<html><body><main><article><h1>The post</h1>
<p>` + strings.Repeat("This is the body of the page. ", 40) + `</p>
<aside><table><tr><th>Flag</th><th>Meaning</th></tr>
<tr><td>-v</td><td>Writes every request the process makes.</td></tr></table></aside>
</article></main></body></html>`

	got := fetchLocalBody(t, page)
	if !strings.Contains(got, "Writes every request the process makes.") {
		t.Errorf("a spec table in an aside inside the article was dropped:\n%s", got)
	}
}

// A code sample under a numbered step keeps its own indentation. Every line of the
// item used to be trimmed, which flattened the sample onto the item's column and
// lost the nesting markdown reads as the code's structure.
func TestLocalFetchKeepsCodeIndentationInsideAListItem(t *testing.T) {
	page := `<html><body><article><h1>Steps</h1>
<p>` + strings.Repeat("This is the body of the page. ", 10) + `</p>
<ol><li>Add this snippet:<pre><code>func main() {
    println("hi")
}</code></pre></li><li>Run it.</li></ol>
</article></body></html>`

	got := fetchLocalBody(t, page)
	if !strings.Contains(got, "\n       println(\"hi\")\n") {
		t.Errorf("the sample lost the four spaces that indent its body:\n%s", got)
	}
	if !strings.Contains(got, "1. Add this snippet:") || !strings.Contains(got, "2. Run it.") {
		t.Errorf("the item's own text broke around the sample:\n%s", got)
	}
}

// An indented line that is not a list continuation is trimmed like any other.
// Keeping every two-space indent let an ordinary indented line stay indented, and
// markdown then read it as a code block.
//
// The case is written against the renderer rather than a page: the HTML parser
// folds the leading spaces of a paragraph's text, so a page fixture never hands
// the renderer an indented line and cannot see the rule at all.
func TestLocalFetchTrimsAnIndentThatIsNotAListContinuation(t *testing.T) {
	for name, fixture := range map[string]struct{ in, want string }{
		// The item's text starts at column 3, so a line indented by two columns is
		// not under it.
		"two_columns_under_a_numbered_marker": {
			in:   "1. Item\n  two-space line",
			want: "1. Item\ntwo-space line",
		},
		// The same item's text column, and this line does sit under it.
		"three_columns_under_a_numbered_marker": {
			in:   "1. Item\n   three-space line",
			want: "1. Item\n   three-space line",
		},
		// A top-level bullet's marker sits at column zero, and its item's text
		// starts two columns right of it.
		"top_level_bullet_continuation": {
			in:   "- Item\n  continuation",
			want: "- Item\n  continuation",
		},
		// A deeper marker keeps its own indent, and the item's text column is read
		// from the marker rather than from a fixed two columns.
		"nested_bullet_continuation": {
			in:   "  - Item\n    continuation",
			want: "  - Item\n    continuation",
		},
		// A two-digit number is one column wider, so a line indented to the width of
		// a one-digit marker is not its continuation.
		"two_digit_marker": {
			in:   "10. Item\n   three-space line",
			want: "10. Item\nthree-space line",
		},
	} {
		t.Run(name, func(t *testing.T) {
			if got := renderLocalMarkdown(fixture.in); got != fixture.want {
				t.Errorf("rendered %q, want %q", got, fixture.want)
			}
		})
	}
}

// A page controls the class of its own code block, so the language name is taken
// only as a plain token. A backtick in the name ended the opening fence early and
// left the rest of the document inside a block that never closed.
func TestLocalFetchDropsABacktickFromACodeLanguage(t *testing.T) {
	page := `<html><body><article><h1>Code</h1>
<p>` + strings.Repeat("This is the body of the page. ", 10) + `</p>
<pre class="language-` + "`go" + `">x := 1</pre>
<p>A closing paragraph after the sample.</p></article></body></html>`

	got := fetchLocalBody(t, page)
	if strings.Contains(got, "```"+"`") {
		t.Errorf("the page's backtick reached the fence line:\n%s", got)
	}
	if !strings.Contains(got, "A closing paragraph after the sample.") {
		t.Errorf("the rest of the document was swallowed by an unclosed fence:\n%s", got)
	}
}

// A code sample beside a list's items keeps its indentation and its interior
// blank lines. writeLocalListContinuation wrote every line of a non-item child
// through strings.TrimSpace and dropped the empty ones, so a sample pasted between
// two steps lost the columns that are the code's structure and ran its trailing
// lines together. A paragraph or a div between items went through the same writer.
//
// The sample is written by the list's continuation path: a sample inside an <li>
// takes the branch TestLocalFetchKeepsCodeIndentationInsideAListItem covers.
func TestLocalFetchKeepsACodeSampleBetweenListItems(t *testing.T) {
	sample := "func main() {\n    println(\"hi\")\n}\n\nAFTER_BLANK"
	for name, fixture := range map[string]struct {
		between string
		want    []string
	}{
		"bare_pre_between_items": {
			between: `<pre>` + sample + `</pre>`,
			want: []string{
				"```\nfunc main() {\n    println(\"hi\")\n}\n\nAFTER_BLANK\n```",
			},
		},
		"div_between_items": {
			between: `<div><p>P_ONE</p><p>P_TWO</p><pre>` + sample + `</pre></div>`,
			want: []string{
				"P_ONE\n\nP_TWO",
				"```\nfunc main() {\n    println(\"hi\")\n}\n\nAFTER_BLANK\n```",
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			page := `<html><body><article><h1>Steps</h1>
<p>` + strings.Repeat("This is the body of the page. ", 10) + `</p>
<ul><li>First item.</li>` + fixture.between + `<li>Second item.</li></ul>
</article></body></html>`

			got := fetchLocalBody(t, page)
			for _, want := range fixture.want {
				if !strings.Contains(got, want) {
					t.Errorf("the block %q was flattened or lost:\n%s", want, got)
				}
			}
			for _, want := range []string{"- First item.", "- Second item."} {
				if !strings.Contains(got, want) {
					t.Errorf("the list lost %q:\n%s", want, got)
				}
			}
		})
	}
}

// A table whose grid would hold more cells than localMaxTableGridCells is walked
// as blocks instead of expanded into a markdown grid.
//
// The writer pays one entry per column of the widest row for every row, so the
// page states the product: one row of 4000 cells above 4000 short rows is a 2 MiB
// page that asked for 19.6 GiB on the branch, and a merged cell widened every row
// to pay the product again.
func TestLocalFetchBoundsTheTableGrid(t *testing.T) {
	page := func(wide, rows int) string {
		var b strings.Builder
		b.WriteString(`<html><body><article><h1>A grid</h1><table><tr>`)
		b.WriteString(strings.Repeat("<td>x</td>", wide))
		b.WriteString(`</tr>`)
		for r := 0; r < rows; r++ {
			b.WriteString(`<tr><td>y</td></tr>`)
		}
		b.WriteString(`</table><p>` + strings.Repeat("This is the body of the page. ", 10) + `</p>`)
		b.WriteString(`</article></body></html>`)
		return b.String()
	}
	exceeds := func(t *testing.T, fixture string) bool {
		t.Helper()
		doc, err := html.Parse(strings.NewReader(fixture))
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		table := findFirstLocalNode(doc, "table")
		if table == nil {
			t.Fatalf("the fixture lost its table")
		}
		return localTableExceedsGrid(table)
	}

	// The grid is past the budget, so the table is walked as blocks: its text and
	// its paragraphs survive, and no separator row is written.
	got := fetchLocalBody(t, page(4000, 4000))
	if strings.Contains(got, "| --- |") {
		t.Errorf("a grid past the cell budget was expanded into columns")
	}
	if !strings.Contains(got, "x") || !strings.Contains(got, "y") {
		t.Errorf("the page's own text was dropped with the grid:\n%.400s", got)
	}

	// A table inside the budget keeps its grid, merged cells included.
	small := `<html><body><article><h1>A grid</h1>
<table><tr><th>Flag</th><th colspan="2">Meaning</th></tr>
<tr><td>-v</td><td>Writes every request.</td><td>Verbose.</td></tr></table>
<p>` + strings.Repeat("This is the body of the page. ", 10) + `</p></article></body></html>`
	if got := fetchLocalBody(t, small); !strings.Contains(got, "| Flag | Meaning | |") {
		t.Errorf("a small table lost its grid:\n%s", got)
	}

	// The budget bounds the product, not either factor: a real table is wide or
	// tall, rarely both.
	if exceeds(t, page(1, 2000)) {
		t.Errorf("a 2000-row single-column table was read as past the budget")
	}
	if exceeds(t, page(2000, 1)) {
		t.Errorf("a single-row 2000-column table was read as past the budget")
	}
	if got := fetchLocalBody(t, page(2000, 1)); !strings.Contains(got, "| --- |") {
		t.Errorf("a single-row 2000-column table was split as layout")
	}
}

// A fenced sample inside a nested item keeps its interior blank line. The nested
// list is written at its own depth and then shifted to the parent's column, and
// the shift skipped every blank line: the sample's `return 1` and its next `def`
// became adjacent lines, which is a different program.
//
// The blank line inside a fence differs from a separator blank line only by the
// open fence, so the shift carries the fence across the line it decides on.
func TestLocalFetchKeepsACodeSampleInANestedListItem(t *testing.T) {
	python := "def first():\n    return 1\n\ndef second():\n    return 2"
	for name, fixture := range map[string]struct {
		page        string
		sample      string
		fenceIndent int
	}{
		"bullet_in_bullet": {
			page:        `<ul><li>Parent.<ul><li>Nested:<pre>` + python + `</pre></li></ul></li><li>Second.</li></ul>`,
			sample:      python,
			fenceIndent: 4,
		},
		"ordered_in_ordered": {
			page:        `<ol><li>Parent.<ol><li>Nested:<pre>` + python + `</pre></li></ol></li><li>Second.</li></ol>`,
			sample:      python,
			fenceIndent: 6,
		},
		"three_levels": {
			page:        `<ol><li>Outer<ul><li>Mid<ol><li>Deep:<pre>` + "inside()\n    more()\n\ntail()" + `</pre></li></ol></li></ul></li></ol>`,
			sample:      "inside()\n    more()\n\ntail()",
			fenceIndent: 8,
		},
	} {
		t.Run(name, func(t *testing.T) {
			body := `<html><body><article><h1>Lists</h1><p>` +
				strings.Repeat("This is the body of the page. ", 10) + `</p>` + fixture.page + `</article></body></html>`

			blocks := localTestFences(fetchLocalBody(t, body))
			if len(blocks) != 1 {
				t.Fatalf("the page answered %d fenced blocks, want one", len(blocks))
			}
			if blocks[0].body != fixture.sample {
				t.Errorf("the nested sample lost a blank line or an indent, want %q got %q", fixture.sample, blocks[0].body)
			}
			if blocks[0].indent != fixture.fenceIndent {
				t.Errorf("the sample's fence is at column %d, want the item's text column %d", blocks[0].indent, fixture.fenceIndent)
			}
		})
	}
}

// localTestFence is one fenced block of an answered page: the column its opening
// fence sits at, and its lines with that column removed.
type localTestFence struct {
	indent int
	body   string
}

// localTestFences reads every fenced block of an answered page, dedented by its
// opening fence's own indent, so a sample nested in a list compares against the
// text the page wrote rather than against the indent the list added.
func localTestFences(body string) []localTestFence {
	var blocks []localTestFence
	indent := 0
	var lines []string
	open := false
	for _, line := range strings.Split(body, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			if open {
				blocks = append(blocks, localTestFence{indent: indent, body: strings.Join(lines, "\n")})
				lines = nil
				open = false
				continue
			}
			open = true
			indent = countLeadingSpaces(line)
			continue
		}
		if !open {
			continue
		}
		lines = append(lines, strings.TrimPrefix(line, strings.Repeat(" ", indent)))
	}
	return blocks
}

// A paragraph beside a nested list's items is indented to those items' text
// column. The list's own continuation lines were written at the marker's column,
// which is two columns left of the item's text: markdown read the paragraph as the
// end of the nested list and the item after it as a new top-level one.
//
// A bullet and a numbered item start their text at different columns, so the
// indent is read from the item written before the paragraph rather than assumed.
func TestLocalFetchIndentsABareParagraphInANestedList(t *testing.T) {
	for name, fixture := range map[string]struct {
		list    string
		want    string
		notWant string
	}{
		"bullet_in_bullet": {
			list:    `<ul><li>P<ul><li>N1.</li><p>BARE</p><li>N2.</li></ul></li></ul>`,
			want:    "\n    BARE\n",
			notWant: "\nBARE\n",
		},
		"ordered_in_ordered": {
			list:    `<ol start="10"><li>P<ol><li>N1.</li><p>BARE</p><li>N2.</li></ol></li></ol>`,
			want:    "\n       BARE\n",
			notWant: "\nBARE\n",
		},
	} {
		t.Run(name, func(t *testing.T) {
			body := `<html><body><article><h1>Lists</h1><p>` +
				strings.Repeat("This is the body of the page. ", 10) + `</p>` + fixture.list + `</article></body></html>`

			got := fetchLocalBody(t, body)
			if !strings.Contains(got, fixture.want) {
				t.Errorf("the paragraph beside the nested items was not aligned with their text, want %q:\n%s", fixture.want, got)
			}
			if strings.Contains(got, fixture.notWant) {
				t.Errorf("the paragraph stayed at column zero, where markdown ends the nested list:\n%s", got)
			}
		})
	}
}

// Text on both sides of a sub-list keeps document order. writeLocalListItem
// rendered every non-list child first and appended the nested lists afterwards, so
// an item's trailing sentence was written above its own sub-list and, where the
// markup puts no space between the nodes, glued to the word before it:
// "Install the package:Then run x --init."
//
// The order is read from the answer's line indexes rather than as three separate
// substrings, because a rewrite that keeps every line but moves it is exactly the
// defect.
func TestLocalFetchKeepsTextOnBothSidesOfANestedList(t *testing.T) {
	for name, fixture := range map[string]struct {
		list  string
		lines []string
	}{
		"numbered_parent": {
			list: `<ol><li>Install the package:<ul><li>Debian: apt install x</li></ul>Then run x --init.</li><li>Restart.</li></ol>`,
			lines: []string{
				"1. Install the package:",
				"   - Debian: apt install x",
				"   Then run x --init.",
				"2. Restart.",
			},
		},
		"bullet_parent": {
			list: `<ul><li>Intro text.<ul><li>sub item</li></ul>Outro text.</li></ul>`,
			lines: []string{
				"- Intro text.",
				"  - sub item",
				"  Outro text.",
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			page := `<html><body><article><h1>Steps</h1><p>` +
				strings.Repeat("This is the body of the page. ", 10) + `</p>` + fixture.list + `</article></body></html>`

			got := fetchLocalBody(t, page)
			at := 0
			for _, want := range fixture.lines {
				index := strings.Index(got[at:], want)
				if index < 0 {
					t.Fatalf("%q is out of document order or missing:\n%s", want, got)
				}
				at += index + len(want)
			}
			for _, glued := range []string{"package:Then", "text.Outro"} {
				if strings.Contains(got, glued) {
					t.Errorf("%q glued two nodes the page kept apart:\n%s", glued, got)
				}
			}
		})
	}
}

// An item whose first child is a sub-list is written with its marker alone and
// the sentence after the sub-list set at the item's text column. renderLocalMarkdown
// recorded a text column only from a line that carried text, so a marker-only
// line opened none: the sentence after the sub-list was folded back to column
// zero, where markdown ends the item — and for a numbered parent, the whole
// <ol>, so the next item's number was read as an ordinary paragraph.
func TestLocalFetchKeepsASubListFirstItemInItsItem(t *testing.T) {
	for name, fixture := range map[string]struct {
		list  string
		lines []string
	}{
		"numbered_parent": {
			list: `<ol><li><ul><li>Debian: apt install x</li></ul>Then run x --init.</li><li>Restart.</li></ol>`,
			lines: []string{
				"1.\n",
				"   - Debian: apt install x",
				"   Then run x --init.",
				"2. Restart.",
			},
		},
		"bullet_parent": {
			list: `<ul><li><ul><li>sub item</li></ul>Outro text.</li></ul>`,
			lines: []string{
				"-\n",
				"  - sub item",
				"  Outro text.",
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			page := `<html><body><article><h1>Steps</h1><p>` +
				strings.Repeat("This is the body of the page. ", 10) + `</p>` + fixture.list + `</article></body></html>`

			got := fetchLocalBody(t, page)
			at := 0
			for _, want := range fixture.lines {
				index := strings.Index(got[at:], want)
				if index < 0 {
					t.Fatalf("%q is out of document order or missing:\n%s", want, got)
				}
				at += index + len(want)
			}
			for _, escaped := range []string{"\nThen run x --init.", "\nOutro text."} {
				if strings.Contains(got, escaped) {
					t.Errorf("%q left the item at column zero:\n%s", escaped, got)
				}
			}
		})
	}
}

// A <pre> as an item's first child opens its fence on the marker line. The fence
// was recorded only from a line holding nothing but the fence, so the sample's
// body was folded as prose: every line past the first lost the indentation the
// page gave it, and the rule file requires fenced-code whitespace to survive.
func TestLocalFetchKeepsAFenceAsAnItemsFirstChild(t *testing.T) {
	for name, fixture := range map[string]struct {
		list  string
		lines []string
	}{
		"bullet_parent": {
			list: "<ul><li><pre>line one\n  indented two\n      indented four</pre>Text after.</li></ul>",
			lines: []string{
				"- ```",
				"  line one",
				"    indented two",
				"        indented four",
				"  ```",
				"  Text after.",
			},
		},
		"numbered_parent": {
			list: "<ol><li><pre>a\n  b</pre>After.</li></ol>",
			lines: []string{
				"1. ```",
				"   a",
				"     b",
				"   ```",
				"   After.",
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			page := `<html><body><article><h1>Steps</h1><p>` +
				strings.Repeat("This is the body of the page. ", 10) + `</p>` + fixture.list + `</article></body></html>`

			got := fetchLocalBody(t, page)
			at := 0
			for _, want := range fixture.lines {
				index := strings.Index(got[at:], want)
				if index < 0 {
					t.Fatalf("%q is out of document order or missing:\n%s", want, got)
				}
				at += index + len(want)
			}
			for _, escaped := range []string{"\n  indented two", "\n  b"} {
				if strings.Contains(got, escaped) {
					t.Errorf("%q lost the sample's indentation:\n%s", escaped, got)
				}
			}
		})
	}
}

// A <pre> and a sub-list in the same item are written in document order, and the
// sample's fence is closed before the list so neither takes the other in. The
// item's fence state carried across the run boundary: a run that ended inside a
// fence wrote the nested list as its code, and markdown then read the item's
// markers as sample lines. The sample is also kept whole whichever side of the
// list the page put it on.
func TestLocalFetchKeepsACodeSampleBesideASubListInOneItem(t *testing.T) {
	for name, fixture := range map[string]struct {
		list  string
		lines []string
	}{
		"sample_after_list_bullet": {
			list: "<ul><li><ul><li>step</li></ul><pre>a\n  b</pre></li></ul>",
			lines: []string{
				"-\n",
				"  - step",
				"  ```",
				"  a",
				"    b",
				"  ```",
			},
		},
		"sample_after_list_numbered": {
			list: "<ol><li><ul><li>step</li></ul><pre>a\n  b</pre></li></ol>",
			lines: []string{
				"1.\n",
				"   - step",
				"   ```",
				"   a",
				"     b",
				"   ```",
			},
		},
		"sample_before_list_bullet": {
			list: "<ul><li><pre>a\n  b</pre><ul><li>sub one</li></ul>After.</li></ul>",
			lines: []string{
				"- ```",
				"  a",
				"    b",
				"  ```",
				"  - sub one",
				"  After.",
			},
		},
		"sample_before_list_numbered": {
			list: "<ol><li><pre>a\n  b</pre><ul><li>sub one</li></ul>After.</li></ol>",
			lines: []string{
				"1. ```",
				"   a",
				"     b",
				"   ```",
				"   - sub one",
				"   After.",
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			page := `<html><body><article><h1>Steps</h1><p>` +
				strings.Repeat("This is the body of the page. ", 10) + `</p>` + fixture.list + `</article></body></html>`

			got := fetchLocalBody(t, page)
			at := 0
			for _, want := range fixture.lines {
				index := strings.Index(got[at:], want)
				if index < 0 {
					t.Fatalf("%q is out of document order or missing:\n%s", want, got)
				}
				at += index + len(want)
			}
			// Every sample line carries the item's text column; a line that lost it
			// starts at column zero instead.
			for _, escaped := range []string{"\nb\n", "\nsub one\n", "\nAfter.\n"} {
				if strings.Contains(got, escaped) {
					t.Errorf("%q left its item's text column:\n%s", escaped, got)
				}
			}
		})
	}
}

// A run that leaves a fence open hands it to the nested list that follows, and
// the list is written as sample lines: the item's markers land inside the fence.
// The sample is closed at the run's own column before the list is written.
func TestLocalFetchClosesAFenceBeforeANestedList(t *testing.T) {
	for name, fixture := range map[string]struct {
		list string
		item string
	}{
		"bullet_parent": {
			list: `<ul><li>Fence it:<br>` + "```" + `<ul><li>step</li></ul>Done.</li></ul>`,
			item: "  - step",
		},
		"numbered_parent": {
			list: `<ol><li>Fence it:<br>` + "```" + `<ul><li>step</li></ul>Done.</li></ol>`,
			item: "   - step",
		},
	} {
		t.Run(name, func(t *testing.T) {
			page := `<html><body><article><h1>Steps</h1><p>` +
				strings.Repeat("This is the body of the page. ", 10) + `</p>` + fixture.list + `</article></body></html>`

			got := fetchLocalBody(t, page)
			if !strings.Contains(got, fixture.item) {
				t.Errorf("the nested item %q is missing:\n%s", fixture.item, got)
			}
			// Every fence the item opens is closed: an odd count means the sample
			// swallowed the list that follows it, and markdown reads the item's
			// markers as code.
			fences := 0
			for _, line := range strings.Split(got, "\n") {
				if run, _, ok := localFenceLine(strings.TrimSpace(line)); ok && run != "" {
					fences++
				}
			}
			if fences%2 != 0 {
				t.Errorf("the item left a fence open over the nested list (%d fence lines):\n%s", fences, got)
			}
			if !strings.Contains(got, "Done.") {
				t.Errorf("the sentence after the list was dropped:\n%s", got)
			}
		})
	}
}

// A page nested to the parser's own limit costs one pass over its body. The
// nested-list writer used to render the subtree into a fresh builder and re-indent
// every line on the way out, at every level, so cost was the product of depth and
// body: a 2 MiB page 250 levels deep took 40.5 s and 94.9 GB of allocation against
// master's 1.75 s and 2.88 GB, and localFetchTimeout does not cover it because the
// extraction runs after the body is read.
//
// The ceiling is wall time on a max-size page at depth 200, which is the ordering
// the reviewer measured. A machine three times slower than this one still finishes
// far inside localFetchTimeout.
func TestLocalFetchBoundsTheNestedListDepthCost(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and renders a 2 MiB page")
	}
	page := localDeepNestedPage(t, 200)
	start := time.Now()
	got := fetchLocalBody(t, page)
	elapsed := time.Since(start)

	// The page's 2 MiB of prose is capped to localExtractMaxChars on the way out,
	// so the tail of the page is not in the answer. What the test bounds is the
	// cost of writing the nested list, and the answer holding its own cap is what
	// says the list was walked rather than skipped.
	// The page's own 400k-character cap cuts the tail of a 2 MiB answer, so the
	// innermost item is not in it. What the test bounds is the cost of walking the
	// nesting, and the deep levels appearing in the answer is what says the walk
	// happened rather than short-cutting the list.
	for _, want := range []string{"- level 0", "- level 40", "- level 120"} {
		if !strings.Contains(got, want) {
			t.Fatalf("the nested list stopped before %q:\n%.200s", want, got)
		}
	}
	if elapsed > localFetchTimeout/4 {
		t.Errorf("a %d-level, %d MiB page took %s, over a quarter of the %s fetch budget",
			200, len(page)>>20, elapsed, localFetchTimeout)
	}
	t.Logf("depth 200, %d MiB page: %s", len(page)>>20, elapsed)
}

// A page of nested two-column tables costs one pass over its cells. The layout
// decision read the table's rows to see how the text was spread across the
// columns, and each row was collected by rendering the cell's whole subtree as
// markdown. A cell holding a table therefore walked the inner table's rows, which
// asked the decision again one level down: depth N cost 2^N. Depth 10 on a 1.9 MiB
// page took 84 s and 37.2 GB against master's 0.84 s and 268 MB, and depth 23 on a
// 1.4 KB page took 28.9 s.
//
// The test does not time the run: what it checks is that the answer reaches the
// innermost cell and comes back. The exponential walk never did either, so the
// cost of the run is recorded with the change rather than asserted here.
func TestLocalFetchBoundsTheNestedTableDepthCost(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and renders a 2 MiB page")
	}
	page := localDeepNestedTablePage(t, 20)
	start := time.Now()
	got := fetchLocalBody(t, page)
	elapsed := time.Since(start)

	// The innermost cell opens with this text, so it sits inside the page's own
	// 400k-character cap, well ahead of the bulk; its arrival is what says the walk
	// reached the bottom rather than short-cutting the table.
	if !strings.Contains(got, "the innermost cell") {
		t.Fatalf("the nested table stopped before its innermost cell:\n%.200s", got)
	}
	t.Logf("depth 20, %d MiB page: %s", len(page)>>20, elapsed)
}

// A table that names every cell a code gutter costs one pass over its cells.
// localNearCodeSample asked each ancestor whether its subtree held a sample, and
// the table collector asks it once per cell, so the whole table was read once per
// cell. On the page this test builds, 24,000 rows of named cells at 1.1 MiB, that
// scan took 48 s and the bounded rule takes about 80 ms. localFetchTimeout does
// not cover it because the extraction runs after the body is read.
//
// The page carries one real sample in its last row, which is what makes the table
// a sample's layout rather than a grid. The ceiling is the same quarter of the
// fetch budget the two depth tests above use: a machine three times slower than
// this one still finishes far inside it, where the subtree scan takes minutes.
//
// Unlike the two depth tests, this case runs under -short too: the bounded page
// costs well under a second, so a short run has nothing to spare it from.
func TestLocalFetchBoundsTheGutterTableScanCost(t *testing.T) {
	page := localGutterTablePage(t)
	start := time.Now()
	got := fetchLocalBody(t, page)
	elapsed := time.Since(start)

	// The sample sits in the last row, so its text arriving is what says the walk
	// read the whole table rather than giving up on it. The page's own 400k
	// characters hold every row, so the tail is in the answer even at this size.
	if !strings.Contains(got, "package main") {
		t.Fatalf("the sample in the table's last row was not reached:\n%.200s", got)
	}
	if elapsed > localFetchTimeout/4 {
		t.Errorf("a 24000-row gutter table, %d KiB page, took %s, over a quarter of the %s fetch budget",
			len(page)>>10, elapsed, localFetchTimeout)
	}
	t.Logf("24000 rows, %d KiB page: %s", len(page)>>10, elapsed)
}

// localGutterTablePage builds the page the gutter-table ceiling is measured on: a
// table of 24,000 rows whose every cell names itself a line-number column, the
// way a highlighter that numbers each block writes one, at about 1.1 MiB. The one
// row holding a sample comes last, so a walk that bounds its cost per cell still
// has to reach the end of the table, and the sample's text is small enough to sit
// inside the page's own character cap.
func localGutterTablePage(t *testing.T) string {
	t.Helper()
	const rows = 24000
	var table strings.Builder
	for index := 0; index < rows-1; index++ {
		table.WriteString(`<tr><td class="line-number">x</td><td>y</td></tr>`)
	}
	head := `<html><body><article><h1>A gutter page</h1><table>`
	tail := `<tr><td class="line-number">x</td><td><pre><code>package main</code></pre></td></tr>` +
		`</table></article></body></html>`
	return head + table.String() + tail
}

// localDeepNestedTablePage builds a page of about 2 MiB whose two-column tables
// nest depth levels deep. No cell carries a heading, so the layout decision reads
// the rows rather than taking the heading row's word, and the bulk of the page
// sits in the innermost cell: a decision that renders a cell's subtree once per
// level copies that bulk once per level. The innermost cell opens with a marker
// before that bulk, so the marker survives the page's own character cap.
func localDeepNestedTablePage(t *testing.T, depth int) string {
	t.Helper()
	var nested strings.Builder
	for level := 0; level < depth; level++ {
		nested.WriteString("<table><tr><td>left ")
		nested.WriteString(strconv.Itoa(level))
		nested.WriteString("</td><td>")
	}
	head := `<html><body><article><h1>A deep page</h1>` + nested.String() + `the innermost cell `
	tail := strings.Repeat("</td></tr></table>", depth) + `</article></body></html>`
	need := (2 << 20) - len(head) - len(tail)
	return head + strings.Repeat("cell text ", need/10) + tail
}

// localDeepNestedPage builds a page of about 2 MiB whose text sits at the bottom
// of a list nested depth levels deep. The bulk is inside the innermost item, which
// is what makes the page pay for its nesting: a writer that re-indents the whole
// subtree once per level copies that bulk once per level.
func localDeepNestedPage(t *testing.T, depth int) string {
	t.Helper()
	var nested strings.Builder
	for level := 0; level < depth; level++ {
		nested.WriteString("<ul><li>level ")
		nested.WriteString(strconv.Itoa(level))
	}
	head := `<html><body><article><h1>A deep page</h1>` + nested.String() + `<pre>`
	tail := `</pre>the innermost item` + strings.Repeat("</li></ul>", depth) + `</article></body></html>`
	need := (2 << 20) - len(head) - len(tail)
	return head + strings.Repeat("code line\n", need/10) + tail
}

// localFormulaBodyPage wraps one paragraph of inline content in an article large
// enough to be chosen as the page, so a test about a formula reads only the
// sentence the formula sits in.
func localFormulaBodyPage(t *testing.T, sentence string) string {
	t.Helper()
	return `<html><body><article><h1>A formula</h1><p>` + sentence + `</p>
<p>` + strings.Repeat("This is the body of the page. ", 20) + `</p></article></body></html>`
}

// A KaTeX sample is two halves, and only one of them is readable: the mathml half
// holds the MathML plus an annotation repeating the TeX source, and the html half
// is a per-glyph copy a browser shows. Reading the subtree wrote the formula
// twice in pieces, so the source the annotation carries is what is answered.
func TestLocalFetchWritesAKaTeXFormulaFromItsAnnotation(t *testing.T) {
	sentence := `Bayes' theorem says <span class="katex">` +
		`<span class="katex-mathml"><math xmlns="http://www.w3.org/1998/Math/MathML">` +
		`<semantics><mrow><mi>P</mi><mo>(</mo><mi>A</mi><mo>&#x2223;</mo><mi>B</mi><mo>)</mo></mrow>` +
		`<annotation encoding="application/x-tex">P(A\mid B)</annotation></semantics></math></span>` +
		`<span class="katex-html" aria-hidden="true"><span class="base">` +
		`<span class="mord mathnormal">P</span><span class="mopen">(</span>` +
		`<span class="mord mathnormal">A</span><span class="mrel">&#x2223;</span>` +
		`<span class="mord mathnormal">B</span><span class="mclose">)</span>` +
		`</span></span></span> holds.`

	got := fetchLocalBody(t, localFormulaBodyPage(t, sentence))
	if !strings.Contains(got, "Bayes' theorem says $P(A\\mid B)$ holds.") {
		t.Errorf("the formula's TeX source was not written as inline math:\n%s", got)
	}
	for _, unwanted := range []string{"application/x-tex", "semantics", "mord", "mathnormal"} {
		if strings.Contains(got, unwanted) {
			t.Errorf("the formula's markup leaked %q:\n%s", unwanted, got)
		}
	}
}

// MathJax 2 keeps a formula's source in a script the browser never runs. The
// script element rule deletes every other script, so the source is read before
// the rule applies; the "; mode=display" suffix marks the block form.
func TestLocalFetchKeepsAMathJaxScriptFormula(t *testing.T) {
	page := `<html><body><article><h1>A formula</h1>
<p>The rate is <script type="math/tex">r = 0.05</script> a year.</p>
<p><script type="math/tex; mode=display">\int_0^1 x\,dx = \frac{1}{2}</script></p>
<p>` + strings.Repeat("This is the body of the page. ", 20) + `</p></article></body></html>`

	got := fetchLocalBody(t, page)
	if !strings.Contains(got, "The rate is $r = 0.05$ a year.") {
		t.Errorf("the inline MathJax source was dropped:\n%s", got)
	}
	if !strings.Contains(got, "$$\\int_0^1 x\\,dx = \\frac{1}{2}$$") {
		t.Errorf("the display MathJax source was not written as a block:\n%s", got)
	}
	if strings.Contains(got, "math/tex") {
		t.Errorf("the script's own type leaked into the answer:\n%s", got)
	}
}

// A formula the page builds without TeX falls back to its alttext, which is the
// readable form MathML itself carries.
func TestLocalFetchFallsBackToAMathElementAltText(t *testing.T) {
	sentence := `Then <math alttext="E=mc^2"><mi>E</mi><mo>=</mo><mi>m</mi><msup><mi>c</mi><mn>2</mn></msup></math> follows.`

	got := fetchLocalBody(t, localFormulaBodyPage(t, sentence))
	if !strings.Contains(got, "Then $E=mc^2$ follows.") {
		t.Errorf("the math element's alttext was not written:\n%s", got)
	}
}

// A footnote is a raised anchor to a fragment. Writing the fragment as flat text
// dropped the address and glued the number to the word it follows, so the marker
// keeps both the link and the superscript.
func TestLocalFetchKeepsAFootnoteReferenceAndItsMarker(t *testing.T) {
	sentence := `Bayes' theorem<sup id="cite_ref-1"><a href="#cite_note-1">1</a></sup> ` +
		`is named after Thomas Bayes.<sup><a href="#cite_note-2">2</a></sup>`

	got := fetchLocalBody(t, localFormulaBodyPage(t, sentence))
	if !strings.Contains(got, `Bayes' theorem<sup>[1](#cite_note-1)</sup> is named after Thomas Bayes.`) {
		t.Errorf("the footnote marker lost its link or its superscript:\n%s", got)
	}
	if strings.Contains(got, "theorem1") || strings.Contains(got, "Bayes.2") {
		t.Errorf("the footnote number was glued to the word:\n%s", got)
	}
	// The reference the page writes the other way round, with the superscript
	// inside the anchor, is the same marker.
	if !strings.Contains(got, `<sup>[2](#cite_note-2)</sup>`) {
		t.Errorf("the inverted footnote reference was not kept:\n%s", got)
	}
}

// A code sample keeps its own lines and loses the column of line numbers. Shiki
// and GitHub write one span per line holding a numbered span, Pygments writes a
// gutter cell per line beside the code, and Prism writes the whole gutter as an
// element of its own.
//
// Every case states the block the sample must answer exactly, because an earlier
// version only checked that the gutter's class names were absent: three of the
// five shapes already lost the numbers to the line-wrapper rule, so only the
// Pygments cell proved localLineNumberCell did anything.
func TestLocalFetchDropsCodeLineNumbers(t *testing.T) {
	body := strings.Repeat("This is the body of the page. ", 20)
	cases := []struct {
		name   string
		sample string
		block  string
	}{
		{
			name: "Shiki span per line",
			sample: `<pre class="shiki"><code>` +
				`<span class="line"><span class="line-number">1</span><span class="token">package</span> main</span>
<span class="line"><span class="line-number">2</span><span class="token">func</span> main() {}</span>` +
				`</code></pre>`,
			block: "```\npackage main\nfunc main() {}\n```",
		},
		{
			name: "Shiki div per line",
			sample: `<pre><code>` +
				`<div class="line"><div class="line-number">1</div><span>package main</span></div>` +
				`<div class="line"><div class="line-number">2</div><span>func main() {}</span></div>` +
				`</code></pre>`,
			block: "```\npackage main\nfunc main() {}\n```",
		},
		{
			// Prism's gutter spans are empty, so the numbers it writes are the
			// row's own index; the shape here holds digits, which is what a
			// highlighter that numbers its rows in the markup emits.
			name: "Prism gutter element",
			sample: `<pre class="language-go line-numbers"><code>package main
func main() {
}</code><span class="line-numbers-rows"><span>1</span><span>2</span><span>3</span></span></pre>`,
			block: "```go\npackage main\nfunc main() {\n}\n```",
		},
		{
			name: "Pygments gutter cell",
			sample: `<div class="highlight"><table class="highlighttable"><tr>` +
				`<td class="linenos"><div class="linenodiv"><pre>1
2</pre></div></td>` +
				`<td class="code"><div class="highlight"><pre><span></span><span class="k">def</span><span class="nf"> f</span><span class="p">():</span>
    <span class="k">pass</span>
</pre></div>
</td></tr></table></div>`,
			block: "```\ndef f():\n    pass\n```",
		},
		{
			name:   "data-line-number rows",
			sample: "<pre><code><span data-line-number=\"1\">1</span>alpha\n<span data-line-number=\"2\">2</span>beta</code></pre>",
			block:  "```\nalpha\nbeta\n```",
		},
		{
			// Shiki writes its line number as the row's data-line attribute rather
			// than as text, so nothing here is removed from the sample. The case
			// is minified, the way Shiki writes it: the two spans sit with no
			// whitespace between them, so the line-wrapper rule is the only thing
			// that separates the lines, and removing it joins them into one.
			name:   "data-line attribute",
			sample: `<pre class="shiki"><code><span class="line" data-line="1">alpha</span><span class="line" data-line="2">beta</span></code></pre>`,
			block:  "```\nalpha\nbeta\n```",
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			got := fetchLocalBody(t, `<html><body><article><h1>Code</h1>`+testCase.sample+
				`<p>`+body+`</p></article></body></html>`)
			block := got
			if start := strings.Index(block, "```"); start >= 0 {
				block = block[start:]
				if end := strings.Index(block[3:], "```"); end >= 0 {
					block = block[:end+6]
				}
			}
			if block != testCase.block {
				t.Errorf("the sample answered %q, want %q\n%s", block, testCase.block, got)
			}
		})
	}
}

// A sample written as a table puts its line numbers in the cell beside the code.
// The table is the sample's layout rather than a grid of data, so the numbers are
// dropped with the gutter instead of standing as a column of their own.
func TestLocalFetchDropsACodeGutterFromATable(t *testing.T) {
	sample := `<table><tr><th>line</th><th>code</th></tr><tr>` +
		`<td class="linenos"><div class="linenodiv"><pre>1
2</pre></div></td>` +
		`<td class="code"><pre>def f():
    pass</pre></td></tr></table>`
	body := strings.Repeat("This is the body of the page. ", 20)

	got := fetchLocalBody(t, `<html><body><article><h1>Code</h1>`+sample+
		`<p>`+body+`</p></article></body></html>`)
	if !strings.Contains(got, "```\ndef f():\n    pass\n```") {
		t.Errorf("the code sample was not written as a block:\n%s", got)
	}
	if strings.Contains(got, "| line | code |") || strings.Contains(got, "| | ```") {
		t.Errorf("the sample's gutter was written as a column of a grid:\n%s", got)
	}
}

// A class merely containing a renderer's name wraps no formula: KaTeX names its
// glyph copy katex-html, its parse error katex-error, and a page names a demo
// grid katex-examples, while MathJax 2 wraps every formula in a preview span and a
// painted frame. Reading the source out of those answered a nil node, which failed
// the whole fetch where the page's text was readable.
func TestLocalFetchReadsNoSourceOutOfAMathWrapper(t *testing.T) {
	body := strings.Repeat("This is the body of the page. ", 20)
	cases := []struct {
		name   string
		sample string
		want   string
	}{
		{
			name:   "MathJax 2 preview beside its source",
			sample: `<span class="MathJax_Preview">[MathJax]</span><script type="math/tex">r=0.05</script>`,
			want:   "The rate is [MathJax]$r=0.05$ a year.",
		},
		{
			name:   "MathJax 2 painted frame",
			sample: `<span class="MathJax" id="MathJax-Element-1-Frame">r=0.05</span>`,
			want:   "The rate is r=0.05 a year.",
		},
		{
			name:   "KaTeX html half without its mathml half",
			sample: `<span class="katex"><span class="katex-html" aria-hidden="true">r=0.05</span></span>`,
			want:   "The rate is a year.",
		},
		{
			name:   "KaTeX parse error",
			sample: `<span class="katex-error" title="ParseError">r=0.05</span>`,
			want:   "The rate is r=0.05 a year.",
		},
		{
			name:   "MathJax 3 container without assistive mathml",
			sample: `<mjx-container class="MathJax" jax="CHTML"><mjx-math><mi>x</mi></mjx-math></mjx-container>`,
			want:   "The rate is $x$ a year.",
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			page := `<html><body><article><h1>A formula</h1><p>The rate is ` +
				testCase.sample + ` a year.</p><p>` + body + `</p></article></body></html>`
			got := fetchLocalBody(t, page)
			if !strings.Contains(got, testCase.want) {
				t.Errorf("the wrapper answered %q, want it to hold %q\n%s", got, testCase.want, got)
			}
		})
	}
	// A demo grid named after a renderer holds prose, not a formula. The class is
	// the only thing that resembles one, so the prose has to survive.
	grid := `<div class="katex-examples"><p>An example without any formula.</p></div>`
	page := `<html><body><article><h1>A formula</h1>` + grid + `<p>` + body + `</p></article></body></html>`
	if got := fetchLocalBody(t, page); !strings.Contains(got, "An example without any formula.") {
		t.Errorf("a wrapper named after a renderer lost its text:\n%s", got)
	} else if strings.Contains(got, "$An example") {
		t.Errorf("the prose was written as a formula:\n%s", got)
	}
}

// A hidden formula contributes nothing, the same as any other hidden subtree. The
// renderers hide their own machinery: MathJax 2 keeps a [MathJax] placeholder in a
// hidden preview span beside the real source, and KaTeX hides its html half from
// assistive technology. Reading the source before the hidden test wrote the
// placeholder into the body as a formula.
func TestLocalFetchDropsAHiddenFormula(t *testing.T) {
	body := strings.Repeat("This is the body of the page. ", 20)
	mathml := `<math><semantics><mrow><mi>x</mi></mrow>` +
		`<annotation encoding="application/x-tex">hidden</annotation></semantics></math>`
	cases := []struct {
		name   string
		sample string
	}{
		{name: "display none", sample: `<span class="katex" style="display:none">` + mathml + `</span>`},
		{name: "aria hidden", sample: `<span class="katex" aria-hidden="true">` + mathml + `</span>`},
		{name: "hidden attribute", sample: `<span class="katex" hidden>` + mathml + `</span>`},
		{name: "visibility hidden", sample: `<span class="katex" style="visibility:hidden">` + mathml + `</span>`},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			page := `<html><body><article><h1>A formula</h1><p>Shown ` +
				testCase.sample + ` end.</p><p>` + body + `</p></article></body></html>`
			got := fetchLocalBody(t, page)
			if !strings.Contains(got, "Shown end.") {
				t.Errorf("the hidden formula reached the body:\n%s", got)
			}
			if strings.Contains(got, "hidden") {
				t.Errorf("the hidden formula's source was written:\n%s", got)
			}
		})
	}
	// MathJax 2's preview span is hidden and holds the placeholder; the source
	// script beside it is not, so only the formula is written.
	preview := `<span class="MathJax_Preview" style="display:none">[MathJax]</span>` +
		`<script type="math/tex">r=0.05</script>`
	page := `<html><body><article><h1>A formula</h1><p>The rate is ` + preview +
		` a year.</p><p>` + body + `</p></article></body></html>`
	got := fetchLocalBody(t, page)
	if !strings.Contains(got, "The rate is $r=0.05$ a year.") {
		t.Errorf("the hidden preview span became part of the body:\n%s", got)
	}
}

// A raised anchor is not a footnote on its own. A page raises a "back to top" link
// and writes a chemical subscript the same way, and those fragments lead into the
// page already at hand, so they stay text; a marker that is a number or points at
// a named note keeps its address.
func TestLocalFetchKeepsOnlyAMarkerAsAFootnote(t *testing.T) {
	sentence := `Jump <sup><a href="#top">top</a></sup> up, ` +
		`Water H<sub><a href="#ref-2">2</a></sub>O, ` +
		`Ref<sup><a href="#cite_note-1">1</a></sup>, ` +
		`and plain x<sup>2</sup>.`

	got := fetchLocalBody(t, localFormulaBodyPage(t, sentence))
	for _, want := range []string{
		`Jump <sup>top</sup> up,`,
		`Water H<sub>2</sub>O,`,
		`Ref<sup>[1](#cite_note-1)</sup>,`,
		`plain x<sup>2</sup>.`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the sentence answered %q, want it to hold %q\n%s", got, want, got)
		}
	}
	for _, unwanted := range []string{"(#top)", "(#ref-2)"} {
		if strings.Contains(got, unwanted) {
			t.Errorf("a fragment that leads into the page was kept as a link %q:\n%s", unwanted, got)
		}
	}
}

// MediaWiki renders a formula through its own parser, which keeps the source in
// the data-mw JSON attribute of the math element as body.extsrc and writes no
// annotation and no alttext. The presentation markup it does write repeats the
// formula glyph by glyph, so the source is what is read: en.wikipedia.org's
// Bayes' theorem page is the shape, and reading its markup answered 1/2 as
// "1P(B|A)". Only the JSON member counts, since the same attribute carries the
// template parameters whose strings are not the formula.
func TestLocalFetchReadsAMediaWikiFormulaSource(t *testing.T) {
	sentence := `It is stated as <math class="mwe-math-element" typeof="mw:Extension/math" ` +
		`data-mw='{"name":"math","attrs":{},"body":{"extsrc":"P(A\\vert B) = \\frac{P(B \\vert A) P(A)}{P(B)}"}}'` +
		`><mrow><mstyle displaystyle="true"><mi>P</mi><mo>(</mo><mi>A</mi><mo>|</mo><mi>B</mi><mo>)</mo>` +
		`<mo>=</mo><mfrac><mrow><mi>P</mi><mo>(</mo><mi>B</mi><mo>|</mo><mi>A</mi><mo>)</mo><mi>P</mi><mo>(</mo><mi>A</mi><mo>)</mo></mrow>` +
		`<mrow><mi>P</mi><mo>(</mo><mi>B</mi><mo>)</mo></mrow></mfrac></mstyle></mrow></math> below.`

	got := fetchLocalBody(t, localFormulaBodyPage(t, sentence))
	if !strings.Contains(got, `It is stated as $P(A\vert B) = \frac{P(B \vert A) P(A)}{P(B)}$ below.`) {
		t.Errorf("the MediaWiki formula source was not read:\n%s", got)
	}
	for _, unwanted := range []string{"mfrac", "mstyle", "extsrc", "displaystyle"} {
		if strings.Contains(got, unwanted) {
			t.Errorf("the formula's markup leaked %q:\n%s", unwanted, got)
		}
	}
}

// MediaWiki does not always write the MathML. A page whose math rendering is set
// to images, a page behind a proxy that strips the MathML, and an old revision
// whose math element was replaced after rendering all carry the image fallback
// alone, with the source in its alt. The wrapper is a formula container, so it
// was consumed for a formula that spelled out no text, and the image with its alt
// was lost; the wrapper must instead fall through to the image rule.
func TestLocalFetchKeepsAMediaWikiImageFallbackFormula(t *testing.T) {
	sentence := `It is written as <span class="mwe-math-element">` +
		`<img class="mwe-math-fallback-image-inline" alt="{\displaystyle x=1}" src="/math/x.png">` +
		`</span> below.`

	got := fetchLocalBody(t, localFormulaBodyPage(t, sentence))
	if !strings.Contains(got, `![{\displaystyle x=1}](`) || !strings.Contains(got, `/math/x.png)`) {
		t.Errorf("the image fallback formula was not written as an image with its alt:\n%s", got)
	}
	for _, want := range []string{"It is written as", "below."} {
		if !strings.Contains(got, want) {
			t.Errorf("the sentence lost %q:\n%s", want, got)
		}
	}
}
