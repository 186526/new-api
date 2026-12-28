package request

import (
	"net/url"
	"strings"
	"testing"

	"github.com/186526/new-api/service/websearch/abstract"
	"github.com/stretchr/testify/require"
)

func TestFetchSourceClassification(t *testing.T) {
	for _, test := range []struct {
		path, mime, text, language string
		outline                    localOutlineMode
	}{
		{"", "text/plain", "#!/bin/sh\nrun() { :; }", "shell", localOutlineCode},
		{"script", "text/plain", "#!/usr/bin/env bash\nrun() { :; }", "shell", localOutlineCode},
		{"script", "", "#!/bin/sh -e\necho '<tag>'", "shell", localOutlineCode},
		{"tool", "application/octet-stream", "#!/usr/bin/env -S python3 -u\nprint(1)", "python", localOutlineCode},
		{"cli", "text/plain", "#!/usr/bin/env node\nfunction run() {}", "javascript", localOutlineCode},
		{"download", "text/x-shellscript", "run() { :; }", "shell", localOutlineCode},
		{"library", "text/javascript; charset=UTF-8", "function run() {}", "javascript", localOutlineCode},
		{"app.ts", "application/javascript", "function run() {}", "typescript", localOutlineCode},
		{"notes.txt", "text/plain", "#!/bin/sh\nrun() { :; }", "", localOutlineNone},
		{"notes", "text/markdown", "#!/bin/sh\n## Commands", "", localOutlineHeadings},
		{"notes", "text/plain", "See\n#!/bin/sh\nrun() { :; }", "", localOutlineNone},
		{"other", "text/plain", "#!/usr/bin/env bashful\nrun() { :; }", "", localOutlineNone},
		{"notes", "text/plain", "function a() {}", "", localOutlineNone},
	} {
		t.Run(test.path+"-"+test.mime, func(t *testing.T) {
			address := &url.URL{Scheme: "https", Host: "example.test", Path: "/" + test.path}
			page, err := localReadResponse([]byte(test.text), test.mime, address, address, localFetchMode{limit: 4096})
			require.NoError(t, err)
			require.Equal(t, test.text, page.Content)
			require.Equal(t, test.language, page.Language)
			require.Equal(t, test.outline, page.Outline)
		})
	}
}

func TestFetchSourceOutlineBudget(t *testing.T) {
	for width := 55; width <= 100; width++ {
		source := strings.Repeat("exports."+strings.Repeat("x", width)+" = () => 1;\n", 100)
		outline, found := buildLocalOutline(source, "javascript")
		require.True(t, found)
		block := buildLocalOutlineBlock(outline, newLocalLineOffsets(source), 0)
		require.LessOrEqual(t, len(block.Text), maxCodeOutlineBytes, "width=%d", width)
		require.LessOrEqual(t, len(block.Entries), maxCodeOutlineSymbols)
		require.Equal(t, len(block.Entries), strings.Count(block.Text, " offset="))
		require.Contains(t, block.Text, "more declarations")
	}
}

func TestFetchScriptMetaAndCachedRange(t *testing.T) {
	const source = "#!/usr/bin/env bash\n# 中文\nfirst() { :; }\nsecond() { :; }\n"
	server := sourceServer(t, source, "text/plain")
	query := Query{Contract: abstract.ContractToolsFetch, URL: server.URL + "/install", Surface: SurfaceMCP}
	first := fetchPage(t, server, query)
	require.Len(t, first.Meta.Outline, 2)
	entry := first.Meta.Outline[1]
	require.Equal(t, "second", entry.Name)
	query.Offset, query.MaxChars = entry.Offset, entry.Length
	second := fetchPage(t, server, query)
	require.True(t, second.Cached)
	require.Empty(t, second.Meta.Outline)
	require.Equal(t, "second() { :; }\n", string(second.Body))
	query.Offset, query.MaxChars, query.Summary = 0, 0, true
	full := fetchPage(t, server, query)
	require.Equal(t, source, string(full.Body))
	for _, result := range []Upstream{first, second, full} {
		language, known := result.Meta.LocalLanguage()
		require.True(t, known)
		require.Equal(t, "shell", language)
	}
}
