package request

import (
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/net/html"
)

func readFileView(t *testing.T, address, markup string) (localFileView, bool) {
	t.Helper()
	document, err := html.Parse(strings.NewReader(markup))
	require.NoError(t, err)
	base, err := url.Parse(address)
	require.NoError(t, err)
	return detectLocalFileView(document, base)
}

func TestLocalFileViewLayouts(t *testing.T) {
	for name, test := range map[string]struct{ markup, file, source string }{
		"pre with line prefixes": {
			"<article><h1>Source file <a>src</a>/<a>pkg</a>/<span>print.go</span></h1>" +
				"<pre><span id=L1> 1&nbsp;</span>package a\n<span id=L2> 2&nbsp;</span>\t// 帐户  \n<span id=L3> 3&nbsp;</span>\n</pre></article>",
			"print.go", "package a\n\t// 帐户  \n",
		},
		"highlighted tokens with a separate gutter": {
			"<div><a href='#L1'>1</a><a href='#L2'>2</a><a href='#L3'>3</a></div>" +
				"<div class='arbitrary whitespace-pre'><span>if (<b>a</b> &lt; b)</span> \n\tcall(&amp;x);\n</div>",
			"main.js", "if (a < b) \n\tcall(&x);\n",
		},
		"highlighted tokens without a style": {
			"<div class=unrelated><span>const</span> <span>n</span> = 1;\n\n<span>return</span> n;\n</div>",
			"main.js", "const n = 1;\n\nreturn n;\n",
		},
		"code rows": {
			"<table><tr><th id=1>1</th><td>\tx(<span class=inlayHint>param:&nbsp;</span><a>n</a>);</td></tr>" +
				"<tr><th id=2>2</th><td></td></tr><tr><th id=3>3</th><td>}</td></tr><tr><th id=4>4</th><td></td></tr></table>",
			"main.c", "\tx(n);\n\n}\n",
		},
		"one row for both columns": {
			"<table><tr><td><pre><a id='n1'>1</a>\n<a id='n2'>2</a>\n</pre></td>" +
				"<td><pre><code class='language-markdown'># Guide\nexample\n</code></pre></td></tr></table>",
			"README.md", "# Guide\nexample\n",
		},
		"plain number column": {
			"<table><tr><td><pre>1\n2\n</pre></td><td><pre>uno\ndos\n</pre></td></tr></table>",
			"sample.txt", "uno\ndos\n",
		},
		"chrome around file": {
			"<table><tr><td><a href='/project/'>project.git</a></td></tr></table>" +
				"<pre>data</pre><section class=cookie-notice><div>This website uses cookies for analytics.</div></section>",
			"example.txt", "data",
		},
		"source rows with numeric data": {
			"<div><div data-line-number=1>\t1</div><div data-line-number=2></div><div data-line-number=3>  </div><div data-line-number=4>2</div></div>",
			"sample.py", "\t1\n\n  \n2",
		},
		"line wrappers separated by newlines": {
			"<pre><code><span class=line data-line=1>one</span>\n<span class=line data-line=2></span>\n<span class=line data-line=3>  three</span>\n</code></pre>",
			"main.rs", "one\n\n  three\n",
		},
		"line wrappers without separators": {
			"<div><div id=LC1> start</div><div id=LC2></div><div id=LC3>finish  </div><div id=LC4></div></div>",
			"cli.sh", " start\n\nfinish  \n",
		},
		"line wrappers with matching nested numbers": {
			"<pre><div data-line=1><span class=line-number>1</span>first</div><div data-line=2><div class=line-number>2</div>second</div></pre>",
			"test.go", "first\nsecond",
		},
		"numeric rows identified by data attributes": {
			"<pre><span data-line=1>1</span><span data-line=2>2</span></pre>",
			"numbers.txt", "1\n2",
		},
		"line wrappers containing matching numbers": {
			"<code><span id=LC1>1</span><span id=LC2>2</span></code>",
			"numbers.txt", "1\n2",
		},
		"extensionless source with language tag": {
			"<pre><code class=language-js>return x;\n</code></pre>",
			"script", "return x;\n",
		},
		"separate nested line number column": {
			"<pre><code>alpha\nbeta\n</code><span class=line-numbers-rows><span>1</span><span>2</span></span></pre>",
			"lines.txt", "alpha\nbeta\n",
		},
		"code with breaks and hidden controls": {
			"<code><button>Copy</button>if (x &lt; 0)<br><br>\t<span hidden>line</span>run();</code>",
			"main.js", "if (x < 0)\n\n\trun();",
		},
	} {
		t.Run(name, func(t *testing.T) {
			for _, base := range []string{"https://source.example/a/", "https://static.invalid/files/b/"} {
				view, found := readFileView(t, base+test.file, test.markup)
				require.True(t, found)
				require.Equal(t, test.file, view.name)
				require.False(t, view.incomplete)
				require.Equal(t, test.source, view.source)
			}
		})
	}
}

func TestLocalFileViewIndependentOfAddressAndStyling(t *testing.T) {
	const markup = `<h1>src/example.js</h1><div class="palette"><span>const</span> <span>text</span> = "&amp;";
</div>`
	for address, class := range map[string]string{
		"https://files.example/src/example.js": "highlight-3849",
		"https://demo.invalid/x/17":            "color_theme",
		"https://demo.invalid/read.php":        "arbitrary",
		"https://other.example.org/?id=19":     "v25a",
	} {
		view, found := readFileView(t, address, strings.Replace(markup, "palette", class, 1))
		require.True(t, found)
		require.Equal(t, "example.js", view.name)
		require.Equal(t, "javascript", view.filePage("").Language)
		require.Equal(t, "const text = \"&\";\n", view.source)
	}
}

func TestLocalFileViewFilenameFromHeading(t *testing.T) {
	view, ok := readFileView(t, "https://example.org/blob/172", "<h1>src/main.c</h1><pre data-lang=c>int x;</pre>")
	require.True(t, ok)
	require.Equal(t, "main.c", view.name)
	require.Equal(t, "c", view.language)
}

func TestLocalFileViewExtensionless(t *testing.T) {
	view, ok := readFileView(t, "https://example.org/files/install", "<pre>#!/bin/sh\n  echo hello\n</pre>")
	require.True(t, ok)
	require.Equal(t, "install", view.name)
	require.Equal(t, "shell", view.filePage("").Language)
}

func TestLocalFileViewTitleIsNotAFilename(t *testing.T) {
	for _, label := range []string{"Example v1.0 examples with tutorial", "v1.0", "A sentence.", "Some tutorial.js"} {
		_, ok := readFileView(t, "https://example.org/overview", "<title>"+label+"</title><pre>run()</pre>")
		require.False(t, ok, label)
	}
}

func TestLocalFileViewRequiresEvidenceBeyondDownloadLink(t *testing.T) {
	const markup = `<h1>Welcome</h1><a download href="/manual/help">Download</a>`
	_, found := readFileView(t, "https://example.org/help", markup)
	require.False(t, found)
}

func TestLocalFileViewIncomplete(t *testing.T) {
	for _, markup := range []string{
		"<pre aria-busy=true>Loading...</pre>",
		"<div>Loading…</div>",
		"<pre data-truncated=true>partial</pre>",
		"<pre>partial<span class='folded'>…</span></pre>",
		"<div><div id=LC1>start</div><div id=LC3>end</div></div>",
		"<pre><span id=L9>9</span>partial</pre>",
		"<div><a href='#L1'>1</a><a href='#L3'>3</a></div><pre>start\nend</pre>",
		"<table><tr><th>1</th><td>x</td></tr><tr><th>4</th><td>y</td></tr></table>",
	} {
		view, ok := readFileView(t, "https://example.org/view/file.js", markup+"<a href='/source/file.js'>Raw</a>")
		require.True(t, ok, markup)
		require.True(t, view.incomplete, markup)
	}
}

func TestLocalFileViewDistinguishesRankedTables(t *testing.T) {
	const ranking = "<table><tr><td>1</td><td>Apple</td></tr><tr><td>2</td><td>Banana</td></tr></table>"
	const listing = "<table><tr><td>1</td><td> <a href='/one'>one.js</a></td></tr><tr><td>2</td><td> <a href='/two'>two.js</a></td></tr></table>"
	for _, page := range []string{ranking, listing} {
		_, found := readFileView(t, "https://host.example/ranking", page)
		require.False(t, found)
	}
	const lines = "<table><tr><th id=1>1</th><td>run()</td></tr><tr><th id=2>2</th><td>done()</td></tr></table>"
	view, found := readFileView(t, "https://host.example/preview", lines)
	require.True(t, found)
	require.Equal(t, "run()\ndone()", view.source)
}

func TestLocalFileViewRejectsDocuments(t *testing.T) {
	for _, markup := range []string{
		"<article><p>Try this.</p><pre>run()</pre></article>",
		"<article><p><span>Try this.</span></p><pre>run()</pre></article>",
		"<div>本文讲解如何运行脚本。</div><pre>run()</pre>",
		"<p>These lines show how the example works.</p><pre>run()</pre>",
		"<table><tr><td>1</td><td>2</td></tr><tr><td>2</td><td>4</td></tr></table>",
		"<table><tr><td>1</td><td><a href='a.js'>a.js</a></td></tr><tr><td>2</td><td><a href='b.js'>b.js</a></td></tr></table>",
		"<h1>Guide</h1><pre>run()</pre><p>Explanation.</p>",
		"<div>A second version of the example.</div><pre>run()</pre>",
		"<p>Use <code>run()</code> to run the test.</p>",
		"<pre>old()</pre><pre>new()</pre>",
		"<article><h1>README</h1><h2>Install</h2><pre>go install</pre></article>",
		"<div class=diff><pre>old() <ins>new()</ins></pre></div>",
		"<table><tr><td><a href='a.js'>a.js</a></td><td>today</td></tr></table><pre>run()</pre>",
		"<table><tr><th>1</th><td>2</td><th>3</th><td>4</td></tr></table>",
		"<div hidden><pre>secret</pre></div>",
		"<div><script>console.log('x')</script></div>",
	} {
		_, ok := readFileView(t, "https://example.org/file.js", markup)
		require.False(t, ok, markup)
	}
}
