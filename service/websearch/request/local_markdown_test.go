package request

import (
	"strings"
	"testing"
)

// Every article that carries an article's worth of text is answered, not only the
// densest one. A page that marks its entries as articles lost all but one, so a
// news index answered with a single story.
func TestLocalFetchKeepsEveryQualifyingArticle(t *testing.T) {
	paragraph := func(seed string) string {
		return strings.Repeat(seed+" This is the entry's own body text. ", 12)
	}
	page := `<html><body><main>
<article><h2>First entry</h2><p>` + paragraph("First") + `</p></article>
<article><h2>Second entry</h2><p>` + paragraph("Second") + `</p></article>
<article><h2>Third entry</h2><p>` + paragraph("Third") + `</p></article>
</main></body></html>`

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

// An article nested in another is that article's section rather than a second one,
// and rendering both writes its text twice.
func TestLocalFetchDoesNotWriteANestedArticleTwice(t *testing.T) {
	inner := strings.Repeat("This is the nested section's text. ", 12)
	page := `<html><body><article><h1>The post</h1>
<p>` + strings.Repeat("This is the body of the post. ", 20) + `</p>
<article><h2>A section</h2><p>` + inner + `</p></article>
</article></body></html>`

	got := fetchLocalBody(t, page)
	if count := strings.Count(got, "This is the nested section's text."); count != 12 {
		t.Errorf("the nested section was written %d times, want its 12 sentences once each:\n%s", count, got)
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
	for name, fixture := range map[string]string{
		"language_prefix": `<pre class="language-go"><code>x := 1</code></pre>`,
		"lang_prefix":     `<pre><code class="lang-python">x = 1</code></pre>`,
		"highlight_prefix": `<div class="highlight-source-rust"><pre>` +
			`let x = 1;</pre></div>`,
		"data_lang": `<pre data-lang="sql">SELECT 1;</pre>`,
		"bare_name": `<pre><code class="javascript">let x = 1;</code></pre>`,
	} {
		t.Run(name, func(t *testing.T) {
			page := `<html><body><article><h1>Code</h1><p>` +
				strings.Repeat("This is the body of the page. ", 10) + `</p>` + fixture + `</article></body></html>`
			got := fetchLocalPage(t, page)
			for _, language := range []string{"go", "python", "rust", "sql", "javascript"} {
				if strings.Contains(got, "```"+language) {
					return
				}
			}
			t.Errorf("the code block names no language:\n%s", got)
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
