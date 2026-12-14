package response

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/service/websearch/abstract"
)

// A page keeps front matter above its title: a breadcrumb trail, the date it was
// published, a cover image. The heading is still the page's own, so the renderer
// must not write a second one above those lines.
func TestMoonshotFetchFindsAHeadingBelowFrontMatter(t *testing.T) {
	cases := []struct {
		name    string
		content string
	}{
		{
			name:    "a breadcrumb trail",
			content: "[Home](/) › [Docs](/docs) › [Fetch](/docs/fetch)\n\n# Fetch a page\n\nSome prose.",
		},
		{
			name:    "a publication date",
			content: "2026-12-15\n\n# Fetch a page\n\nSome prose.",
		},
		{
			name:    "a long-form date with a time",
			content: "Published December 15, 2026 at 09:30 UTC\n\n# Fetch a page\n\nSome prose.",
		},
		{
			name:    "a cover image",
			content: "![A wide cover](https://example.com/cover.png)\n\n# Fetch a page\n\nSome prose.",
		},
		{
			name:    "a cover image that is also a link",
			content: "[![A wide cover](https://example.com/cover.png)](/)\n\n# Fetch a page\n\nSome prose.",
		},
		{
			name:    "breadcrumb, date and image together",
			content: "[Home](/) › [Blog](/blog)\n\nDecember 15, 2026\n\n![Cover](https://example.com/cover.png)\n\n# Fetch a page\n\nSome prose.",
		},
		{
			name:    "a setext heading below the front matter",
			content: "[Home](/) › [Docs](/docs)\n\nFetch a page\n============\n\nSome prose.",
		},
		{
			name:    "breadcrumbs written in Chinese",
			content: "[首页](/) › [文档](/docs)\n\n# 抓取页面\n\n正文。",
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			body, err := For(abstract.ContractMoonshotFetch).RenderFetch(abstract.Fetch{
				Page: abstract.Page{Title: "Fetch a page", Content: testCase.content},
			})
			if err != nil {
				t.Fatalf("RenderFetch returned %v", err)
			}
			if string(body) != testCase.content {
				t.Fatalf("RenderFetch =\n%s\nwant the body unchanged\n%s", body, testCase.content)
			}
		})
	}
}

// A body that never carries a level-1 heading is still titled, because the page's
// name would otherwise be missing from the answer. A deeper heading is the
// article's own structure, not the page's name.
func TestMoonshotFetchTitlesABodyWithoutItsOwnHeading(t *testing.T) {
	cases := []struct {
		name    string
		content string
		want    string
	}{
		{
			name:    "a body that starts with a sentence",
			content: "This page explains how a fetch works.",
			want:    "# Fetch a page\n\nThis page explains how a fetch works.",
		},
		{
			name:    "a level-2 heading does not stand in for the title",
			content: "## Section\n\nSome prose.",
			want:    "# Fetch a page\n\n## Section\n\nSome prose.",
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			body, err := For(abstract.ContractMoonshotFetch).RenderFetch(abstract.Fetch{
				Page: abstract.Page{Title: "Fetch a page", Content: testCase.content},
			})
			if err != nil {
				t.Fatalf("RenderFetch returned %v", err)
			}
			if string(body) != testCase.want {
				t.Fatalf("RenderFetch =\n%s\nwant\n%s", body, testCase.want)
			}
		})
	}
}

// The heading is looked for past the page's front matter, and the first heading
// the body carries is the one that decides. A level-1 heading below a level-2 one
// is part of the article, not the page's name, so the title is written.
func TestMoonshotFetchReadsTheFirstHeadingOfTheBody(t *testing.T) {
	cases := []struct {
		name    string
		content string
		want    string
	}{
		{
			name:    "a heading below a long run of front matter",
			content: strings.Repeat("[Home](/) › [Docs](/docs)\n\nPublished December 15, 2026\n\n![Cover](cover.png)\n\n", 12) + "# Docs\n\nSome prose.",
			want:    strings.Repeat("[Home](/) › [Docs](/docs)\n\nPublished December 15, 2026\n\n![Cover](cover.png)\n\n", 12) + "# Docs\n\nSome prose.",
		},
		{
			name:    "a level-2 heading before a level-1 heading",
			content: "## Overview\n\n# Docs\n\nSome prose.",
			want:    "# Fetch a page\n\n## Overview\n\n# Docs\n\nSome prose.",
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			body, err := For(abstract.ContractMoonshotFetch).RenderFetch(abstract.Fetch{
				Page: abstract.Page{Title: "Fetch a page", Content: testCase.content},
			})
			if err != nil {
				t.Fatalf("RenderFetch returned %v", err)
			}
			if string(body) != testCase.want {
				t.Fatalf("RenderFetch =\n%s\nwant\n%s", body, testCase.want)
			}
		})
	}
}

// A "#" line inside a fenced code block is a comment the page shows as code. It
// is not the page's heading, so the title is still written above the body.
func TestMoonshotFetchDoesNotReadAHeadingInsideACodeFence(t *testing.T) {
	content := "```\n# install the tool\n```\n\nSome prose."
	body, err := For(abstract.ContractMoonshotFetch).RenderFetch(abstract.Fetch{
		Page: abstract.Page{Title: "Fetch a page", Content: content},
	})
	if err != nil {
		t.Fatalf("RenderFetch returned %v", err)
	}
	want := "# Fetch a page\n\n" + content
	if string(body) != want {
		t.Fatalf("RenderFetch =\n%s\nwant\n%s", body, want)
	}
}

// A "    #" line indented by four columns is a code block, and a fence closes only
// on a run as long as the one that opened it. Neither line names the page, so the
// title is written even though a deeper heading appears further down.
func TestMoonshotFetchDoesNotReadCodeAsAHeading(t *testing.T) {
	cases := []struct {
		name    string
		content string
	}{
		{
			name:    "an indented shell comment above a level-2 heading",
			content: "Install:\n\n    # as root\n    make install\n\n## Usage\n",
		},
		{
			name:    "an indented shell comment with no heading below it",
			content: "Run:\n\n    # as root\n    make install\n",
		},
		{
			name:    "a three-backtick fence inside a four-backtick one",
			content: "````\n```\n# install the tool\n```\n````\n\nThen prose.",
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			body, err := For(abstract.ContractMoonshotFetch).RenderFetch(abstract.Fetch{
				Page: abstract.Page{Title: "Fetch a page", Content: testCase.content},
			})
			if err != nil {
				t.Fatalf("RenderFetch returned %v", err)
			}
			want := "# Fetch a page\n\n" + testCase.content
			if string(body) != want {
				t.Fatalf("RenderFetch =\n%s\nwant\n%s", body, want)
			}
		})
	}
}

// A raw HTML block is passed to the browser as written, so a "#" line inside one
// is the page's own text and names nothing: <pre> shows it as code, a comment
// keeps it out of the document. The scan skips to the block's terminator and
// resumes below it, so a block that ends at a blank line still lets the heading
// below it stand in for the title.
func TestMoonshotFetchDoesNotReadRawHTMLAsAHeading(t *testing.T) {
	titled := []struct {
		name    string
		content string
	}{
		{
			name:    "a shell comment inside pre",
			content: "<pre>\n# yum install\n</pre>\n\nprose",
		},
		{
			name:    "a hash line inside a bare div",
			content: "<div>\n# x\n</div>\n\nprose",
		},
		{
			name:    "a hash line inside an HTML comment",
			content: "<!--\n# note\n-->\n\nprose",
		},
		{
			name:    "a hash line inside a script element",
			content: "<script>\n# x\n</script>",
		},
	}

	for _, testCase := range titled {
		t.Run(testCase.name, func(t *testing.T) {
			body, err := For(abstract.ContractMoonshotFetch).RenderFetch(abstract.Fetch{
				Page: abstract.Page{Title: "Fetch a page", Content: testCase.content},
			})
			if err != nil {
				t.Fatalf("RenderFetch returned %v", err)
			}
			want := "# Fetch a page\n\n" + testCase.content
			if string(body) != want {
				t.Fatalf("RenderFetch =\n%s\nwant\n%s", body, want)
			}
		})
	}

	// A block whose blank line ends it leaves the heading below outside the block,
	// where it really is a heading.
	untitled := []struct {
		name    string
		content string
	}{
		{
			name:    "a bare div followed by a blank line and a real heading",
			content: "<div align=\"center\">\n\n![logo](x.png)\n\n# New API",
		},
		{
			name:    "a one-line comment followed by a real heading",
			content: "<!-- markdownlint-disable -->\n\n# Real",
		},
	}

	for _, testCase := range untitled {
		t.Run(testCase.name, func(t *testing.T) {
			body, err := For(abstract.ContractMoonshotFetch).RenderFetch(abstract.Fetch{
				Page: abstract.Page{Title: "Fetch a page", Content: testCase.content},
			})
			if err != nil {
				t.Fatalf("RenderFetch returned %v", err)
			}
			if string(body) != testCase.content {
				t.Fatalf("RenderFetch =\n%s\nwant the body unchanged\n%s", body, testCase.content)
			}
		})
	}
}

// A raw-text element closes on any of its four end tags, in any case, and only an
// opening tag starts the block, so the heading below the block is read and the
// title is not repeated. A page that carries no heading of its own is still titled,
// and a blockquote or a list continues into the lines below it, so an underline
// there makes no heading.
func TestMoonshotFetchMatchesCommonMarkOnRawTextAndContainers(t *testing.T) {
	untitled := []struct {
		name    string
		content string
	}{
		{
			name:    "an uppercase pre block closes and the real heading below it stands",
			content: "<PRE>\n# cmd\n</PRE>\n\n# Real title",
		},
		{
			name:    "a mixed-case pre block closes and the real heading below it stands",
			content: "<Pre>\n# cmd\n</Pre>\n\n# Real title",
		},
		{
			name:    "a heading below a blockquote",
			content: "> quote\n\n# Real",
		},
		{
			name:    "a heading below a list",
			content: "- item\n\n# Real",
		},
	}

	for _, testCase := range untitled {
		t.Run(testCase.name, func(t *testing.T) {
			body, err := For(abstract.ContractMoonshotFetch).RenderFetch(abstract.Fetch{
				Page: abstract.Page{Title: "Fetch a page", Content: testCase.content},
			})
			if err != nil {
				t.Fatalf("RenderFetch returned %v", err)
			}
			if string(body) != testCase.content {
				t.Fatalf("RenderFetch =\n%s\nwant the body unchanged\n%s", body, testCase.content)
			}
		})
	}

	titled := []struct {
		name    string
		content string
	}{
		{
			name:    "a lone closing tag is no opening block",
			content: "</PRE>\nSetext title\n===",
		},
		{
			name:    "an instruction block ends on its own terminator",
			content: "<?php\n$user->name = 'a';\n# TODO fix\n?>\n\nprose with no heading",
		},
		{
			name:    "a setext underline inside a blockquote",
			content: "> quote\nSetext title\n===",
		},
		{
			name:    "a setext underline inside a bullet list",
			content: "- item\nSetext title\n===",
		},
		{
			name:    "a setext underline inside an ordered list",
			content: "1. item\nSetext title\n===",
		},
	}

	for _, testCase := range titled {
		t.Run(testCase.name, func(t *testing.T) {
			body, err := For(abstract.ContractMoonshotFetch).RenderFetch(abstract.Fetch{
				Page: abstract.Page{Title: "Fetch a page", Content: testCase.content},
			})
			if err != nil {
				t.Fatalf("RenderFetch returned %v", err)
			}
			want := "# Fetch a page\n\n" + testCase.content
			if string(body) != want {
				t.Fatalf("RenderFetch =\n%s\nwant\n%s", body, want)
			}
		})
	}
}

// A native answer is the upstream's own document, and the front matter rule does
// not change that: the renderer returns the bytes it was handed.
func TestMoonshotFetchNativeAnswerIsNotTitled(t *testing.T) {
	raw := []byte("[Home](/) › [Docs](/docs)\n\nOnly prose follows, with no heading.\n")
	body, err := For(abstract.ContractMoonshotFetch).RenderFetch(abstract.Fetch{
		Page:        abstract.Page{Title: "Fetch a page", Content: "ignored"},
		Raw:         raw,
		RawContract: abstract.ContractMoonshotFetch,
	})
	if err != nil {
		t.Fatalf("RenderFetch returned %v", err)
	}
	if string(body) != string(raw) {
		t.Fatalf("RenderFetch = %q, want the native bytes %q", body, raw)
	}
}
