package request

import (
	"context"
	"net/url"
	"strings"
	"testing"
)

const codegraphGoSource = `package sample

// A comment with a brace in it: { and a keyword func notAFunction() {
type Config struct {
	Name string
}

// Run does the work. Its body holds a brace in a string: "}" and a comment {.
func (c *Config) Run() error {
	if c.Name == "" {
		return nil
	}
	return nil
}

func helper() {
	println("}")
}
`

// A brace inside a comment or a string does not end a declaration, and a
// declaration nested in a function body is not a place a reader pages to.
func TestLocalCodeOutlineIgnoresBracesInCommentsAndStrings(t *testing.T) {
	outline, ok := buildLocalOutline(codegraphGoSource, "go")
	if !ok {
		t.Fatal("the file answered no outline")
	}
	ranges := map[string]localSymbol{}
	for _, symbol := range outline.Symbols {
		ranges[symbol.Name] = symbol
	}
	run, ok := ranges["Config.Run"]
	if !ok {
		t.Fatalf("the method is not listed: %+v", outline.Symbols)
	}
	helper, ok := ranges["helper"]
	if !ok {
		t.Fatalf("the function is not listed: %+v", outline.Symbols)
	}
	if run.Depth != 0 {
		t.Errorf("the method's depth = %d, want 0: a Go method is declared at the file's top level", run.Depth)
	}
	if run.EndLine >= helper.StartLine {
		t.Errorf("the method ends at line %d, which reaches the next declaration at %d", run.EndLine, helper.StartLine)
	}
	if got := run.EndLine - run.StartLine + 1; got != 6 {
		t.Errorf("the method spans %d lines, want the 6 from its signature to its closing brace", got)
	}
}

// A Python file's declarations end where the indent returns, so a method's range is
// its body rather than the rest of the file.
func TestLocalCodeOutlineReadsPythonByIndent(t *testing.T) {
	source := "import os\n\n" +
		"class Store:\n" +
		"    def load(self, key):\n" +
		"        if key:\n" +
		"            return key\n" +
		"        return None\n\n" +
		"def main():\n" +
		"    return Store()\n"
	outline, ok := buildLocalOutline(source, "python")
	if !ok {
		t.Fatal("the Python file answered no outline")
	}
	want := map[string]int{"Store": 5, "load": 4, "main": 2}
	if len(outline.Symbols) != len(want) {
		t.Fatalf("the outline lists %d declarations, want %d: %+v", len(outline.Symbols), len(want), outline.Symbols)
	}
	for _, symbol := range outline.Symbols {
		lines, listed := want[symbol.Name]
		if !listed {
			t.Errorf("unexpected declaration %q", symbol.Name)
			continue
		}
		if lines != symbol.EndLine-symbol.StartLine+1 {
			t.Errorf("%s spans %d lines, want %d", symbol.Name, symbol.EndLine-symbol.StartLine+1, lines)
		}
	}
}

// A file that is one long line is bundled or generated: its declarations share the
// line with everything else, so an outline would point at the whole file.
func TestLocalCodeOutlineRefusesABundledFile(t *testing.T) {
	bundled := strings.Repeat(`function a(){return 1};`, 200)
	if _, ok := buildLocalOutline(bundled, "javascript"); ok {
		t.Fatal("a bundled file answered an outline")
	}
}

// The outline and the range a caller reads by are one coordinate system, so the
// line a declaration starts on holds the character offset the outline names.
func TestLocalCodeOutlineNamesCharacterOffsets(t *testing.T) {
	outline, ok := buildLocalOutline(codegraphGoSource, "go")
	if !ok {
		t.Fatal("the file answered no outline")
	}
	offsets := newLocalLineOffsets(codegraphGoSource)
	rendered := renderLocalCodeOutline(outline, offsets)
	if !strings.Contains(rendered, "Code outline (go, ") {
		t.Fatalf("the outline names no language:\n%s", rendered)
	}
	content := []rune(codegraphGoSource)
	for _, symbol := range outline.Symbols {
		offset, length := offsets.span(symbol.StartLine, symbol.EndLine)
		got := string(content[offset : offset+length])
		if !strings.Contains(got, "func ") && !strings.Contains(got, "type ") {
			t.Errorf("%s at offset=%d len=%d answers %q, which is not the declaration", symbol.Name, offset, length, got)
		}
	}
}

// A URL names the document a text answer has no <title> for.
func TestLocalSourceTitleNamesTheFileOrTheHost(t *testing.T) {
	cases := map[string]string{
		"https://raw.githubusercontent.com/owner/repo/main/index.server.ts": "index.server.ts",
		"https://raw.githubusercontent.com/owner/repo/main/":                "raw.githubusercontent.com",
		"https://example.com/a%20file.md":                                   "a file.md",
	}
	for address, want := range cases {
		finalURL, err := url.Parse(address)
		if err != nil {
			t.Fatalf("%s: %v", address, err)
		}
		if got := localSourceTitle(finalURL); got != want {
			t.Errorf("title of %s = %q, want %q", address, got, want)
		}
	}
}

// The language comes from the address, because that is what a cache hit still has.
func TestLocalSourceLanguageFollowsTheAddress(t *testing.T) {
	cases := map[string]string{
		"https://a.example/x/index.server.ts":      "typescript",
		"https://a.example/x/main.go?plain=1":      "go",
		"https://a.example/x/":                     "",
		"https://a.example/build/notes.txt":        "",
		"https://unpkg.com/@types/node/index.d.ts": "typescript",
	}
	for address, want := range cases {
		if got := localSourceLanguage(address); got != want {
			t.Errorf("language of %s = %q, want %q", address, got, want)
		}
	}
}

var _ = context.Background
