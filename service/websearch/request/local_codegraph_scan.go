package request

import "strings"

// The scanner reads a source file's declarations without a grammar.
//
// A real parser is exact and is the wrong tool here: the fetch reads whatever
// bytes the target served, including a file cut at the read limit or a snippet
// pasted without its package clause, and a parser rejects the whole document on
// the first syntax error. What the outline needs is tolerant and cheap — the line
// a declaration starts at and the line its block ends at.
//
// The work is split by what it reads: local_codegraph_languages.go states each
// language's comments, strings and keywords; local_codegraph_mask.go blanks the
// text that is not code; local_codegraph_brace.go walks a braced language;
// local_codegraph_indent.go walks an indented one; local_codegraph_name.go reads
// the declaration a line starts with.

// localScannedSymbols reads a file's declarations. A language the table does not
// name, and a file that looks bundled or generated, answer nothing: the caller
// then writes no outline rather than a map of a file it cannot read.
func localScannedSymbols(content, language string) []localSymbol {
	rules, ok := localScanRuleTable[language]
	if !ok {
		return nil
	}
	if localLooksMinified(content) {
		return nil
	}
	switch language {
	case "shell":
		return localShellSymbols(content, rules)
	case "python":
		return localIndentedSymbols(content, rules)
	}
	return localBracedSymbols(content, language, rules)
}

// localLooksMinified reports whether a file is a handful of very long lines,
// which is what a bundled or generated file looks like. Such a file's
// declarations share one line with everything else, so an outline of them would
// point at the whole file.
func localLooksMinified(content string) bool {
	lines := strings.Count(content, "\n") + 1
	if lines > 50 {
		return false
	}
	return len(content)/lines > 300
}
