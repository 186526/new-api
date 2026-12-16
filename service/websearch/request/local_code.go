package request

import (
	"strings"
	"unicode"

	"golang.org/x/net/html"
)

// localCodeLineWrapper reports whether an element is one line of a code sample
// whose line break is carried by the wrapper rather than by a br.
//
// Shiki and GitHub's highlighter write a span class="line" per line, and some
// highlighters copy that name onto a div or use the older "line-content". The
// name decides, because no other element of a sample is a line on its own.
func localCodeLineWrapper(node *html.Node) bool {
	if node.Type != html.ElementNode || !localInsideCodeSample(node) {
		return false
	}
	for _, field := range strings.Fields(strings.ToLower(localAttrValue(node, "class"))) {
		switch field {
		case "line", "line-content", "code-line":
			return true
		}
	}
	return false
}

// localLineNumberCells are the class fragments a highlighter writes on the
// column that holds a code sample's line numbers: Prism's line-numbers plugin
// writes line-numbers-rows, Pygments writes linenos around a linenodiv, and a
// page that builds the column by hand writes line-number.
var localLineNumberCells = []string{"line-numbers-rows", "line-number", "linenodiv", "linenos"}

// localLineNumberCell reports whether an element is the line-number column of a
// code sample rather than part of the sample. A reader copies the code, not its
// gutter, and the numbers reached the fenced block as a run of digits.
//
// The rule reads the element's own class or data-line-number attribute, which is
// the convention every highlighter follows, so no page is named here. Two halves
// must agree: the element must name itself a gutter, and it must hold no letters
// — a column of digits, or the empty span Prism writes per row. The second half
// is what keeps a sample's own wrapper from being taken for its gutter, since a
// wrapper named line-numbers holds the code too.
//
// Shiki names neither: it writes the number as the row's data-line attribute and
// nothing in the text, so the rule does not see it and does not need to. The line
// itself is separated by the line-wrapper rule (localCodeLineWrapper), which is
// why the data-line shape answers the code without its numbers. A test pins both
// rules: the four attributed shapes go red when this rule is disabled, and the
// data-line case is written minified, the way Shiki writes it, so it goes red when
// the wrapper rule is disabled.
func localLineNumberCell(node *html.Node) bool {
	if node.Type != html.ElementNode {
		return false
	}
	_, hasLineNumber := localAttrValuePresent(node, "data-line-number")
	if !hasLineNumber && !localLineNumberNamed(node) {
		return false
	}
	if !localNearCodeSample(node) {
		return false
	}
	if hasLineNumber {
		return true
	}
	return !localHoldsLetter(node)
}

// localNearCodeSample reports whether a numbered element is a code sample's
// gutter. Two layouts carry one: the sample's own markup holds the numbers, which
// is where Shiki, Prism and GitHub put their row numbers, or the sample's table
// puts the code in a cell beside them, which is what Pygments writes.
//
// Only those relations are asked. Asking every ancestor whether its subtree held a
// sample read a whole table once per cell, so a page that named a large table's
// every cell a gutter held the extractor for minutes; the walk here stops at the
// row and reads one neighbouring cell.
func localNearCodeSample(node *html.Node) bool {
	for current := node; current != nil; current = current.Parent {
		if current.Type != html.ElementNode {
			continue
		}
		switch current.Data {
		case "pre", "code":
			return true
		case "td", "th":
			return localRowHoldsCodeSample(current)
		}
		if localSiblingIsCodeSample(current) {
			return true
		}
	}
	return false
}

// localSiblingIsCodeSample reports whether the element beside a node is a code
// sample, which is how a highlighter without a table lays its gutter out.
func localSiblingIsCodeSample(node *html.Node) bool {
	for sibling := node.PrevSibling; sibling != nil; sibling = sibling.PrevSibling {
		if sibling.Type != html.ElementNode {
			continue
		}
		if sibling.Data == "pre" || sibling.Data == "code" {
			return true
		}
		break
	}
	for sibling := node.NextSibling; sibling != nil; sibling = sibling.NextSibling {
		if sibling.Type != html.ElementNode {
			continue
		}
		if sibling.Data == "pre" || sibling.Data == "code" {
			return true
		}
		break
	}
	return false
}

// localRowHoldsCodeSample reports whether the cell beside a numbered cell holds a
// code sample. The gutter and the code are neighbours in one row, so only the
// adjacent cells are read rather than the whole row or the table around it.
func localRowHoldsCodeSample(cell *html.Node) bool {
	for sibling := cell.PrevSibling; sibling != nil; sibling = sibling.PrevSibling {
		if sibling.Type != html.ElementNode {
			continue
		}
		if localHoldsCodeSample(sibling) {
			return true
		}
		break
	}
	for sibling := cell.NextSibling; sibling != nil; sibling = sibling.NextSibling {
		if sibling.Type != html.ElementNode {
			continue
		}
		if localHoldsCodeSample(sibling) {
			return true
		}
		break
	}
	return false
}

// localHoldsCodeSample reports whether a subtree contains a pre or a code element.
func localHoldsCodeSample(node *html.Node) bool {
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if child.Type != html.ElementNode {
			continue
		}
		if child.Data == "pre" || child.Data == "code" || localHoldsCodeSample(child) {
			return true
		}
	}
	return false
}

// localLineNumberNamed reports whether an element's class names a line-number
// column. A highlighter may prefix the name with its own, so a suffix counts.
func localLineNumberNamed(node *html.Node) bool {
	class := strings.ToLower(localAttrValue(node, "class"))
	if class == "" {
		return false
	}
	for _, field := range strings.Fields(class) {
		for _, name := range localLineNumberCells {
			if field == name || strings.HasSuffix(field, "-"+name) {
				return true
			}
		}
	}
	return false
}

// localHoldsLetter reports whether a subtree's text holds a letter, which is what
// tells a gutter of digits from a block of code.
func localHoldsLetter(node *html.Node) bool {
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if child.Type == html.TextNode {
			for _, r := range child.Data {
				if unicode.IsLetter(r) {
					return true
				}
			}
			continue
		}
		if child.Type == html.ElementNode && localHoldsLetter(child) {
			return true
		}
	}
	return false
}

// localInsideCodeSample reports whether a node sits within a pre or a code
// element, which is where a numbered row is a line number.
func localInsideCodeSample(node *html.Node) bool {
	for parent := node.Parent; parent != nil; parent = parent.Parent {
		if parent.Type != html.ElementNode {
			continue
		}
		if parent.Data == "pre" || parent.Data == "code" {
			return true
		}
	}
	return false
}

// localHoldsCodeGutter reports whether a subtree holds the line-number column of
// a code sample. A sample written as a table puts the gutter in a cell beside the
// code, so the table is the sample's layout rather than a grid of data.
func localHoldsCodeGutter(node *html.Node) bool {
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if child.Type != html.ElementNode {
			continue
		}
		if localLineNumberCell(child) || localHoldsCodeGutter(child) {
			return true
		}
	}
	return false
}

// localFenceLine reads a fence line: a run of at least three backticks, and the
// language written after it. It reports the run as written so the matching close
// is compared whole, because a fence longer than the run inside the block is what
// keeps a code sample holding three backticks from ending it.
//
// A run followed by more backticks is not a fence. CommonMark forbids a backtick
// in a backtick fence's info string, so a run of three followed by a word and
// then two more backticks is a paragraph that starts with an inline span, not a
// block: reading it as a fence left the block open and swallowed the rest of the
// document.
func localFenceLine(line string) (run, language string, ok bool) {
	ticks := 0
	for ticks < len(line) && line[ticks] == '`' {
		ticks++
	}
	if ticks < 3 {
		return "", "", false
	}
	info := strings.TrimSpace(line[ticks:])
	if strings.Contains(info, "`") {
		return "", "", false
	}
	return line[:ticks], info, true
}

// localCodeFence picks the fence a code block is written with: three backticks,
// or one more than the longest run the code itself holds. A block containing a
// run of three would close its own fence, and everything after it would render as
// prose.
func localCodeFence(code string) string {
	longest := 0
	run := 0
	for _, r := range code {
		if r == '`' {
			run++
			if run > longest {
				longest = run
			}
			continue
		}
		run = 0
	}
	if longest < 3 {
		return "```"
	}
	return strings.Repeat("`", longest+1)
}

// localCodeLanguage reads the language a code block names. A highlighter writes
// it into the class of the pre or of the code inside it, as language-go,
// lang-go, highlight-source-go or go (hljs, Prism and Rouge each add their own),
// and a page may put it in data-lang instead.
func localCodeLanguage(node *html.Node) string {
	candidates := []*html.Node{node}
	if code := findFirstLocalNode(node, "code"); code != nil {
		candidates = append(candidates, code)
	}
	// A highlighter may write the class on a wrapper around the sample instead of
	// on the pre: Rouge holds its wrapper in language-ruby and GitHub in
	// highlight-source-ruby, and the pre then carries only the highlighter's own
	// class.
	for ancestor, depth := node.Parent, 0; ancestor != nil && depth < 3; ancestor, depth = ancestor.Parent, depth+1 {
		if ancestor.Type != html.ElementNode || !localLanguageWrapperElement(ancestor.Data) {
			break
		}
		candidates = append(candidates, ancestor)
	}
	for _, candidate := range candidates {
		if language := localLanguageFromName(localAttrValue(candidate, "class")); language != "" {
			return language
		}
		if language := localLanguageFromName(localAttrValue(candidate, "data-lang")); language != "" {
			return language
		}
	}
	return ""
}

// localLanguagePrefixes are the class-name prefixes a highlighter writes ahead of
// the language itself, and the names that are the whole class when a sample has
// no language.
var localLanguagePrefixes = []string{
	"language-", "lang-", "highlight-source-", "highlight-", "brush:", "hljs-",
}

// localLanguageToken keeps a declared language name only when it is a plain
// token. The name is page-controlled text that goes straight after the opening
// fence, so a backtick or a space in it would end the fence early and let the
// page's markup swallow the rest of the document.
func localLanguageToken(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return ""
	}
	for _, r := range name {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' ||
			r == '+' || r == '#' || r == '-' || r == '_' || r == '.' {
			continue
		}
		return ""
	}
	return name
}

// localLanguageWrapperElement reports whether an element wraps a code sample
// rather than holding one of its own, so a highlighter's class on it names the
// sample's language.
func localLanguageWrapperElement(name string) bool {
	switch name {
	case "div", "figure", "section":
		return true
	}
	return false
}

// localLanguageClassNames are the classes that only ever mean "this is a code
// sample", so they name no language and are skipped.
var localLanguageClassNames = map[string]bool{
	"highlight": true, "hljs": true, "code": true, "codehilite": true,
	"prettyprint": true, "linenums": true, "sourcecode": true, "syntax": true,
	"prism": true, "rouge": true, "language": true, "lang": true,
}

// localLanguageFromName reads the language out of a class list or a data-lang
// value. The first field that names one wins, so a sample tagged both
// "hljs" and "language-go" answers go.
func localLanguageFromName(value string) string {
	for _, field := range strings.Fields(value) {
		lowered := strings.ToLower(field)
		if localLanguageClassNames[lowered] {
			continue
		}
		for _, prefix := range localLanguagePrefixes {
			if strings.HasPrefix(lowered, prefix) {
				if name := localLanguageToken(strings.TrimPrefix(lowered, prefix)); name != "" {
					return name
				}
			}
		}
	}
	// A bare class such as "go" or "python" is the language when nothing else in
	// the attribute says what it is.
	for _, field := range strings.Fields(value) {
		lowered := strings.ToLower(field)
		if !localLanguageClassNames[lowered] && localKnownLanguage(lowered) {
			return lowered
		}
	}
	return ""
}

// localKnownLanguage names the languages a highlighter class may hold bare. The
// list exists so a layout class ("line-numbers") is not read as the language,
// because a bare name only counts when it is one a sample is written in.
var localKnownLanguage = func(name string) bool {
	switch name {
	case "go", "golang", "python", "py", "javascript", "js", "typescript", "ts",
		"jsx", "tsx", "json", "yaml", "yml", "toml", "xml", "html", "css", "scss",
		"sass", "less", "sql", "bash", "sh", "shell", "zsh", "fish", "powershell",
		"ps1", "dockerfile", "docker", "makefile", "make", "cmake", "c", "cpp",
		"c++", "csharp", "c#", "cs", "java", "kotlin", "kt", "swift", "rust", "rs",
		"ruby", "rb", "php", "perl", "lua", "r", "scala", "elixir", "erlang",
		"haskell", "ocaml", "clojure", "dart", "julia", "zig", "nim", "v", "nix",
		"protobuf", "proto", "graphql", "diff", "patch", "ini", "conf", "nginx",
		"apache", "markdown", "md", "latex", "tex", "plaintext", "text", "console",
		"terminal", "vim", "emacs":
		return true
	}
	return false
}

// localCodeSpan writes inline code. A span holding a backtick is wrapped in one
// more backtick than the longest run inside it, which is the only way markdown
// keeps the backtick as code rather than as the end of the span.
func localCodeSpan(text string) string {
	longest := 0
	run := 0
	for _, r := range text {
		if r == '`' {
			run++
			if run > longest {
				longest = run
			}
			continue
		}
		run = 0
	}
	if longest == 0 {
		return "`" + text + "`"
	}
	ticks := strings.Repeat("`", longest+1)
	// CommonMark trims one space from each end only when the span starts and ends
	// with one, so a span itself beginning or ending with a backtick needs the
	// spacing to keep that backtick inside the span.
	if strings.HasPrefix(text, "`") || strings.HasSuffix(text, "`") {
		return ticks + " " + text + " " + ticks
	}
	return ticks + text + ticks
}
