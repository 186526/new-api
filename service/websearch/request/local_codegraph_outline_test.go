package request

import (
	"context"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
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
// line a declaration starts on holds the character offset the outline names. The
// entry prints that line beside the range, and its first entry is on line 3.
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
	if !strings.Contains(rendered, "line is a landmark only") {
		t.Errorf("the outline does not say what line is for:\n%s", rendered)
	}
	first, _, _ := strings.Cut(rendered, "\n")
	if !strings.Contains(first, "read one with offset and max_chars") {
		t.Errorf("the outline does not say how to read an entry:\n%s", rendered)
	}
	content := []rune(codegraphGoSource)
	for _, symbol := range outline.Symbols {
		offset, length := offsets.span(symbol.StartLine, symbol.EndLine)
		entry := "line=" + strconv.Itoa(symbol.StartLine) + " offset=" + strconv.Itoa(offset) + " len=" + strconv.Itoa(length)
		if !strings.Contains(rendered, entry) {
			t.Errorf("%s is not printed with %s:\n%s", symbol.Name, entry, rendered)
		}
		got := string(content[offset : offset+length])
		if !strings.Contains(got, "func ") && !strings.Contains(got, "type ") {
			t.Errorf("%s at offset=%d len=%d answers %q, which is not the declaration", symbol.Name, offset, length, got)
		}
	}
	config := localScannedRange(t, codegraphGoSource, "go", "Config")
	if entry := "type Config | line=" + strconv.Itoa(config.StartLine) + " offset="; !strings.Contains(rendered, entry) {
		t.Errorf("the entry prints no line before its range:\n%s", rendered)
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

// localScannedRange reads one symbol out of a scan, so a test states the defect
// as a line range rather than as a structure.
func localScannedRange(t *testing.T, content, language, name string) localSymbol {
	t.Helper()
	for _, symbol := range localScannedSymbols(content, language) {
		if symbol.Name == name {
			return symbol
		}
	}
	t.Fatalf("%s is not in the outline of:\n%s", name, content)
	return localSymbol{}
}

// localScannedRangeOf reads the outline entry of one kind and name. A file names
// the same word as a class and as its constructor, so the kind tells them apart.
func localScannedRangeOf(t *testing.T, content, language, kind, name string) localSymbol {
	t.Helper()
	for _, symbol := range localScannedSymbols(content, language) {
		if symbol.Kind == kind && symbol.Name == name {
			return symbol
		}
	}
	t.Fatalf("no %s named %s is in the outline of:\n%s", kind, name, content)
	return localSymbol{}
}

// A file cut at the read limit ends inside its last declaration's body. What was
// read is that body, so the declaration's range reaches the last line rather than
// stopping at its signature.
func TestLocalCodeOutlineReachesTheEndOfACutFile(t *testing.T) {
	cut := "package sample\n\nfunc Foo() {\n\tvar a = 1\n"
	symbol := localScannedRange(t, cut, "go", "Foo")
	offset, length := newLocalLineOffsets(cut).span(symbol.StartLine, symbol.EndLine)
	if end := offset + length; end != utf8.RuneCountInString(cut) {
		t.Errorf("the cut declaration covers characters %d..%d, want the document's own end at %d",
			offset, end, utf8.RuneCountInString(cut))
	}
	if symbol.StartLine != 3 {
		t.Errorf("the cut declaration starts at line %d, want 3", symbol.StartLine)
	}
}

// A brace inside a signature is part of the signature. Reading it as the body
// closed the declaration on its own line and left the rest of its body looking
// like top-level code.
func TestLocalCodeOutlineIgnoresABraceInsideASignature(t *testing.T) {
	interfaces := "package sample\n\nfunc Foo(v interface{}) {\n\tvar a = 1\n\tconst b = 2\n}\n"
	if got := localScannedRange(t, interfaces, "go", "Foo"); got.EndLine != 6 {
		t.Errorf("a func taking an interface{} ends at line %d, want its closing brace at 6", got.EndLine)
	}
	if symbols := localScannedSymbols(interfaces, "go"); len(symbols) != 1 {
		t.Errorf("the function's own statements were listed as declarations: %+v", symbols)
	}

	destructured := "export function render({ title, body }: { title: string }) {\n  const x = 1;\n}\n"
	if got := localScannedRange(t, destructured, "typescript", "render"); got.EndLine != 3 {
		t.Errorf("a destructured parameter ends the declaration at line %d, want 3", got.EndLine)
	}
}

// C and C# write a declaration's opening brace under its signature. The brace is
// still the declaration's own, so its body ends at the matching close.
func TestLocalCodeOutlineReadsAnAllmanBrace(t *testing.T) {
	source := "class Foo\n{\npublic:\n  int a;\n};\n\nclass Bar {\n  int b;\n};\n"
	foo := localScannedRange(t, source, "cpp", "Foo")
	if foo.StartLine != 1 || foo.EndLine != 5 {
		t.Errorf("the Allman class spans %d..%d, want 1..5", foo.StartLine, foo.EndLine)
	}
	bar := localScannedRange(t, source, "cpp", "Bar")
	if bar.EndLine != 9 {
		t.Errorf("the braced class ends at line %d, want 9", bar.EndLine)
	}
}

// A Rust lifetime is written with the character that quotes a string. Reading
// one as a string blanked the rest of the signature, and the closing brace of a
// `'}'` literal did not close the block it was in.
func TestLocalCodeOutlineReadsRustLifetimesAndCharLiterals(t *testing.T) {
	lifetime := "pub fn parse<'a>(input: &'a str) -> Result<&'a str> {\n    input\n}\n\nfn next() {}\n"
	parse := localScannedRange(t, lifetime, "rust", "parse")
	if parse.StartLine != 1 || parse.EndLine != 3 {
		t.Errorf("the lifetimed function spans %d..%d, want 1..3", parse.StartLine, parse.EndLine)
	}
	implementation := "impl<'a> Parser<'a> {\n    pub fn get(&self) -> &'a str {\n        self.x\n    }\n}\n"
	if got := localScannedRange(t, implementation, "rust", "Parser<'a>"); got.EndLine != 5 {
		t.Errorf("the impl spans lines 1..%d, want 1..5", got.EndLine)
	}

	literals := "fn check(ch: char) {\n    if ch == '{' {\n        return;\n    }\n    if ch == '}' {\n        return;\n    }\n}\n\nfn next() {}\n"
	if got := localScannedRange(t, literals, "rust", "check"); got.EndLine != 8 {
		t.Errorf("the function holding brace literals ends at line %d, want 8", got.EndLine)
	}
}

// A backslash escapes the delimiter of a template literal. Reading the escaped
// backtick as the end of the string turned the rest of the file into code and
// then swallowed the declaration after it.
func TestLocalCodeOutlineReadsAnEscapedTemplateDelimiter(t *testing.T) {
	source := "const s = `a \\` } b`;\nfunction next() {}\n"
	if got := localScannedRange(t, source, "javascript", "next"); got.StartLine != 2 {
		t.Errorf("the declaration after the literal starts at line %d, want 2", got.StartLine)
	}
}

// A Python docstring and a trailing comment are blanked by the mask, so the
// scanner skipped them and the declaration ended above its own body.
func TestLocalCodeOutlineKeepsAPythonDocstringInTheDeclaration(t *testing.T) {
	docstring := "def foo():\n    \"\"\"doc\"\"\"\n\ndef bar():\n    return 1\n"
	if got := localScannedRange(t, docstring, "python", "foo"); got.EndLine != 2 {
		t.Errorf("the function spans lines 1..%d, want its docstring line 2", got.EndLine)
	}
	trailing := "def foo():\n    return 1\n    # trailing\n\ndef bar():\n    return 2\n"
	if got := localScannedRange(t, trailing, "python", "foo"); got.EndLine != 3 {
		t.Errorf("the function spans lines 1..%d, want its last comment line 3", got.EndLine)
	}
}

// A block declaration is listed once, under the first name its parentheses hold,
// so the outline does not read `const (` itself as a constant called const.
func TestLocalCodeOutlineReadsABlockDeclarationOnce(t *testing.T) {
	source := "package sample\n\nconst (\n\t// a comment ahead of the first entry\n\tDefaultTimeout = 30\n\tMaxRetries     = 3\n)\n\nvar (\n\tErrNotReady = errors.New(\"not ready\")\n)\n\ntype (\n\tConfig struct{ Name string }\n)\n"
	symbols := localScannedSymbols(source, "go")
	want := []localSymbol{
		{Kind: "const", Name: "DefaultTimeout", StartLine: 3, EndLine: 7},
		{Kind: "var", Name: "ErrNotReady", StartLine: 9, EndLine: 11},
		{Kind: "type", Name: "Config", StartLine: 13, EndLine: 15},
	}
	if len(symbols) != len(want) {
		t.Fatalf("the outline lists %d declarations, want %d: %+v", len(symbols), len(want), symbols)
	}
	for index, expected := range want {
		if symbols[index] != expected {
			t.Errorf("entry %d = %+v, want %+v", index, symbols[index], expected)
		}
	}
}

// A method a JavaScript class declares without a keyword is a declaration, and
// the statements in its body are not. A local variable inside a method used to be
// listed at the class's depth because the method's brace was not recognised.
func TestLocalCodeOutlineReadsClassMethodsWithoutAKeyword(t *testing.T) {
	source := "export class Server {\n" +
		"  private port: number;\n\n" +
		"  listen(port: number) {\n    const local = 1;\n    return local;\n  }\n\n" +
		"  async handleRequest(req: Request) {\n    for (const item of req) {\n      call(item);\n    }\n  }\n\n" +
		"  get body() {\n    return this._body;\n  }\n\n" +
		"  set body(v: string) {\n    this._body = v;\n  }\n\n" +
		"  static create(): Foo {\n    return new Foo();\n  }\n\n" +
		"  #privateMethod() {\n    let hidden = 1;\n  }\n}\n"
	symbols := localScannedSymbols(source, "typescript")
	want := []localSymbol{
		{Kind: "class", Name: "Server", Depth: 0, StartLine: 1, EndLine: 30},
		{Kind: "method", Name: "Server.listen", Depth: 1, StartLine: 4, EndLine: 7},
		{Kind: "method", Name: "Server.handleRequest", Depth: 1, StartLine: 9, EndLine: 13},
		{Kind: "method", Name: "Server.body", Depth: 1, StartLine: 15, EndLine: 17},
		{Kind: "method", Name: "Server.body", Depth: 1, StartLine: 19, EndLine: 21},
		{Kind: "method", Name: "Server.create", Depth: 1, StartLine: 23, EndLine: 25},
		{Kind: "method", Name: "Server.#privateMethod", Depth: 1, StartLine: 27, EndLine: 29},
	}
	if len(symbols) != len(want) {
		t.Fatalf("the outline lists %d declarations, want %d: %+v", len(symbols), len(want), symbols)
	}
	for index, expected := range want {
		if symbols[index] != expected {
			t.Errorf("entry %d = %+v, want %+v", index, symbols[index], expected)
		}
	}
}

// A control-flow statement opens a body, not a declaration: the local variables
// and constants inside an if, a for or a switch belong to the function, and a
// C-family condition is not a function signature.
func TestLocalCodeOutlineDoesNotReadControlFlowAsDeclarations(t *testing.T) {
	goSource := "package sample\n\nfunc Run() {\n\tif err != nil {\n\t\tconst local = 1\n\t\t_ = local\n\t}\n\tswitch kind {\n\tcase 1:\n\t\tvar another = 2\n\t\t_ = another\n\t}\n}\n"
	if symbols := localScannedSymbols(goSource, "go"); len(symbols) != 1 || symbols[0].Name != "Run" {
		t.Errorf("Go control flow was read as declarations: %+v", symbols)
	}
	cSource := "int run(int a) {\n    if (a > 0) {\n        int local = 1;\n    }\n    while (a > 0) {\n        a--;\n    }\n    return a;\n}\n"
	symbols := localScannedSymbols(cSource, "c")
	if len(symbols) != 1 || symbols[0].Name != "run" || symbols[0].StartLine != 1 || symbols[0].EndLine != 9 {
		t.Errorf("C control flow was read as declarations: %+v", symbols)
	}
}

// A brace in a signature is part of the signature even after a colon: TypeScript
// writes a returned object type there, and C++ writes its constructor's
// initializers there. The body's brace is the one after them.
func TestLocalCodeOutlineFindsTheBodyAfterASignatureBrace(t *testing.T) {
	typescript := "export function box(): { a: number } {\n  const inner = 1;\n  return { a: inner };\n}\n"
	box := localScannedRange(t, typescript, "typescript", "box")
	if box.StartLine != 1 || box.EndLine != 4 {
		t.Errorf("the returned object type ended the declaration at %d..%d, want 1..4", box.StartLine, box.EndLine)
	}
	// A body written on the signature's own line closes with its statement's
	// semicolon, which must not read as the signature ending.
	oneLine := "export function answer(): number { return 42; }\nexport function after(): void {\n}\n"
	if got := localScannedRange(t, oneLine, "typescript", "answer"); got.EndLine != 1 {
		t.Errorf("a one-line body ends at line %d, want 1", got.EndLine)
	}
	localScannedRange(t, oneLine, "typescript", "after")

	cpp := "class Foo {\npublic:\n    Foo(int x) : a{x}, b(x) {\n        int local = 1;\n    }\n};\n"
	foo := localScannedRange(t, cpp, "cpp", "Foo")
	if foo.EndLine != 6 {
		t.Errorf("the initializer list ended the class at line %d, want 6", foo.EndLine)
	}
	// The constructor the initializer list belongs to is a declaration of its own,
	// and its body reaches past the line the list was written on.
	constructor := localScannedRangeOf(t, cpp, "cpp", "function", "Foo")
	if constructor.StartLine != 3 || constructor.EndLine != 5 {
		t.Errorf("the constructor spans %d..%d, want 3..5", constructor.StartLine, constructor.EndLine)
	}
	for _, symbol := range localScannedSymbols(cpp, "cpp") {
		if symbol.Name == "local" {
			t.Errorf("a local variable in an initialised constructor was listed: %+v", symbol)
		}
	}
}

// A C++ initializer list wraps onto the lines below the signature, and the body's
// brace then sits on a line of its own. The declaration is still being written
// there, so the scan keeps waiting for its brace.
func TestLocalCodeOutlineFollowsAnInitializerListOntoTheNextLine(t *testing.T) {
	source := "class Foo {\npublic:\n    Foo(int x, int y)\n        : a(x)\n        , b(y)\n    {\n        int local = 1;\n    }\n};\n"
	constructor := localScannedRangeOf(t, source, "cpp", "function", "Foo")
	if constructor.StartLine != 3 || constructor.EndLine != 8 {
		t.Errorf("the constructor spans %d..%d, want 3..8", constructor.StartLine, constructor.EndLine)
	}
}

// A function declared outside its class names its own class before its own name,
// and it is a definition like any other: most C++ constructors and every
// destructor are written that way.
func TestLocalCodeOutlineReadsAnOutOfClassConstructor(t *testing.T) {
	source := "Foo::Foo(int x)\n    : a(x)\n{\n}\n\nFoo::~Foo() { }\n"
	if got := localScannedRangeOf(t, source, "cpp", "function", "Foo"); got.EndLine != 4 {
		t.Errorf("the out-of-class constructor ends at line %d, want 4", got.EndLine)
	}
	if got := localScannedRangeOf(t, source, "cpp", "function", "~Foo"); got.EndLine != 6 {
		t.Errorf("the out-of-class destructor ends at line %d, want 6", got.EndLine)
	}
}

// A class inside a namespace is still a class, and its methods are still
// declarations. The scan used to stop one container deep, so ClickHouse's
// namespace-wrapped classes answered no outline at all.
func TestLocalCodeOutlineReadsContainersNestedTwoDeep(t *testing.T) {
	source := "namespace DB\n{\nclass Server : public IServer\n{\npublic:\n    void start()\n    {\n        int local = 1;\n    }\n};\n}\n"
	symbols := localScannedSymbols(source, "cpp")
	got := map[string]localSymbol{}
	for _, symbol := range symbols {
		got[symbol.Name] = symbol
	}
	class, listed := got["Server"]
	if !listed || class.StartLine != 3 || class.EndLine != 10 || class.Depth != 1 {
		t.Errorf("the class inside the namespace = %+v (listed %v), want lines 3..10 at depth 1", class, listed)
	}
	start, listed := got["start"]
	if !listed || start.StartLine != 6 || start.EndLine != 9 || start.Depth != 2 {
		t.Errorf("the method inside the class = %+v (listed %v), want lines 6..9 at depth 2", start, listed)
	}
}

// A C-family function's declaration starts with its return type, not a keyword.
// A prototype is not a declaration of its own, and does not spend an outline
// entry: a header lists hundreds of them above the definitions.
func TestLocalCodeOutlineReadsTypedCFunctions(t *testing.T) {
	source := "#include <stdio.h>\n\n" +
		"int square(int a);\n\n" +
		"static void *persist_malloc(size_t n)\n{\n    return malloc(n);\n}\n\n" +
		"unsigned long long compute(int a, int b) {\n    return a + b;\n}\n\n" +
		"int main(int argc, char **argv) {\n    return 0;\n}\n\n" +
		"typedef struct {\n    int x;\n} Point;\n"
	symbols := localScannedSymbols(source, "c")
	want := []localSymbol{
		{Kind: "function", Name: "persist_malloc", StartLine: 5, EndLine: 8},
		{Kind: "function", Name: "compute", StartLine: 10, EndLine: 12},
		{Kind: "function", Name: "main", StartLine: 14, EndLine: 16},
		{Kind: "typedef", Name: "Point", StartLine: 18, EndLine: 20},
	}
	if len(symbols) != len(want) {
		t.Fatalf("the outline lists %d declarations, want %d: %+v", len(symbols), len(want), symbols)
	}
	for index, expected := range want {
		if symbols[index] != expected {
			t.Errorf("entry %d = %+v, want %+v", index, symbols[index], expected)
		}
	}

	header := strings.Repeat("int header_decl(int a);\n", maxCodeOutlineSymbols)
	header += "int defined(int a) {\n    return a;\n}\n"
	defined := localScannedSymbols(header, "c")
	if len(defined) != 1 || defined[0].Name != "defined" {
		t.Errorf("prototypes spent outline entries above the definition: %d listed, %+v", len(defined), defined)
	}

	csharp := "public class Widget {\n    public HRESULT STDMETHODCALLTYPE foo() {\n        return 0;\n    }\n}\n"
	if got := localScannedRange(t, csharp, "csharp", "foo"); got.StartLine != 2 || got.EndLine != 4 {
		t.Errorf("a C# method with a calling-convention macro spans %d..%d, want 2..4", got.StartLine, got.EndLine)
	}
}

// A file written the way GNU-style C projects do declares every function in two
// lines, with the return type on the line above the name, and names its types
// after the closing brace. Neither shape was read: the two-line functions were
// missing and every typedef was listed as `typedef typedef`.
func TestLocalCodeOutlineReadsGNUCStyleDeclarations(t *testing.T) {
	source := "typedef struct\n{\n  int x;\n} Point;\n\n" +
		"typedef const EVP_MD *(*openssl_md_fn_t) (void);\n\n" +
		"static_always_inline u32\n" +
		"openssl_ops_enc (vnet_crypto_op_t *ops[], u32 n_ops,\n" +
		"                 clib_thread_index_t thread_index)\n" +
		"{\n  return 0;\n}\n\n" +
		"static void\n" +
		"openssl_ctx_del (vnet_crypto_ctx_t *ctx)\n" +
		"{\n}\n"
	symbols := localScannedSymbols(source, "c")
	want := []localSymbol{
		{Kind: "typedef", Name: "Point", StartLine: 1, EndLine: 4},
		{Kind: "typedef", Name: "openssl_md_fn_t", StartLine: 6, EndLine: 6},
		{Kind: "function", Name: "openssl_ops_enc", StartLine: 9, EndLine: 13},
		{Kind: "function", Name: "openssl_ctx_del", StartLine: 16, EndLine: 18},
	}
	if len(symbols) != len(want) {
		t.Fatalf("the outline lists %d declarations, want %d: %+v", len(symbols), len(want), symbols)
	}
	for index, expected := range want {
		if symbols[index] != expected {
			t.Errorf("entry %d = %+v, want %+v", index, symbols[index], expected)
		}
	}
}

// A macro body is a template the preprocessor expands, not a declaration the file
// defines. VPP writes a whole family of functions inside `#define _(m, a, ...)`
// and the outline used to list the template once per continuation line.
func TestLocalCodeOutlineLeavesAMacroBodyOut(t *testing.T) {
	source := "#define _(m, a, b)                                                        \\\n" +
		"  static u32 openssl_ops_enc_##a (vnet_crypto_op_t *ops[], u32 n_ops)     \\\n" +
		"  {                                                                        \\\n" +
		"    return 0;                                                              \\\n" +
		"  }\n" +
		"foreach_openssl_aes_evp_op;\n\n" +
		"static u32\n" +
		"defined_here (u32 n_ops)\n" +
		"{\n  return n_ops;\n}\n"
	symbols := localScannedSymbols(source, "c")
	if len(symbols) != 1 || symbols[0].Name != "defined_here" {
		t.Errorf("the macro body was listed as a declaration: %+v", symbols)
	}
}

// An `else` on a line of its own is followed by a call, and a call is not a
// function definition named by the line above it.
func TestLocalCodeOutlineLeavesAnElseLineAlone(t *testing.T) {
	source := "static u32\nrun (u32 n)\n{\n  if (n)\n    one (n);\n  else\n    two (n);\n  return n;\n}\n"
	if symbols := localScannedSymbols(source, "c"); len(symbols) != 1 || symbols[0].Name != "run" {
		t.Errorf("a call under else was read as a definition: %+v", symbols)
	}
}

// A declaration's name is read by character, so a name outside ASCII is the name
// rather than the first byte of one.
func TestLocalCodeOutlineKeepsANonASCIIIdentifier(t *testing.T) {
	if got := localLeadingName("计算() {"); got != "计算" {
		t.Errorf("the name read as %q, want 计算", got)
	}
	if got := localLeadingWord("计算()"); got != "计算" {
		t.Errorf("the word read as %q, want 计算", got)
	}
}

// A C function that starts with the type it returns is a function, not a type:
// `struct Node *create_node(int x)` names the type after the keyword rather than
// the declaration, and `struct Node;` is a declaration the definition repeats.
func TestLocalCodeOutlineReadsATypeKeywordFunction(t *testing.T) {
	source := "struct Node;\nclass Impl;\nstruct Node *create_node(int x) {\n    return 0;\n}\nstruct Node *head;\n"
	if got := localScannedRangeOf(t, source, "cpp", "function", "create_node"); got.EndLine != 5 {
		t.Errorf("the type-keyword function spans %d..%d, want 3..5", got.StartLine, got.EndLine)
	}
	for _, symbol := range localScannedSymbols(source, "cpp") {
		if symbol.Kind == "struct" || symbol.Kind == "class" {
			t.Errorf("a line that defines no type was listed: %+v", symbol)
		}
	}
}

// A type expression whose arguments are objects is the last thing on a member's
// line, and the member declares no body: an interface's `Promise<{ a: number }>`
// and `Foo & { ok: boolean }` are types, not methods.
func TestLocalCodeOutlineLeavesAnInterfaceMemberWithoutABody(t *testing.T) {
	source := "interface API {\n  render(): Promise<{ a: number }>;\n  fetch(): Foo & { ok: boolean };\n  handle(x: number): void;\n}\n"
	for _, symbol := range localScannedSymbols(source, "typescript") {
		if symbol.Kind == "method" {
			t.Errorf("a member with no body was listed as a method: %+v", symbol)
		}
	}
}

// A return type written under the colon is still the signature, so the body's
// brace is the last one on its line rather than the type's.
func TestLocalCodeOutlineFollowsAReturnTypeOntoTheNextLine(t *testing.T) {
	source := "export function render():\n    { a: number } {\n    return { a: 1 };\n}\n"
	if got := localScannedRangeOf(t, source, "typescript", "function", "render"); got.EndLine != 4 {
		t.Errorf("the function spans %d..%d, want 1..4", got.StartLine, got.EndLine)
	}
}

// A declaration without a body ends at its semicolon even when its type is an
// object written under the colon, which is what an overload signature and
// `declare function` look like. The type's brace is not the body's.
func TestLocalCodeOutlineLeavesADeclarationWithoutABodyUnderItsColon(t *testing.T) {
	source := "export declare function render():\n    { a: number };\nexport function next() {\n}\n"
	render := localScannedRangeOf(t, source, "typescript", "function", "render")
	if render.EndLine != 1 {
		t.Errorf("the declaration spans %d..%d, want 1..1", render.StartLine, render.EndLine)
	}
	localScannedRangeOf(t, source, "typescript", "function", "next")
}

// A C++ class writes its base class under a colon that wraps onto the next line,
// and that line's brace opens the class rather than a body inside it.
func TestLocalCodeOutlineReadsAContainerWhoseColonWraps(t *testing.T) {
	source := "class Derived\n    : public Base {\npublic:\n    void f() {}\n};\n"
	derived := localScannedRange(t, source, "cpp", "Derived")
	if derived.EndLine != 5 {
		t.Errorf("the class spans %d..%d, want 1..5", derived.StartLine, derived.EndLine)
	}
	if got := localScannedRangeOf(t, source, "cpp", "function", "f"); got.Depth != 1 {
		t.Errorf("the method sits at depth %d, want 1", got.Depth)
	}
}

// A C++ label ends with a colon, and it does not wrap a signature: the line under
// `public:` opens a container at its first brace, not at the last brace on the
// line, which may belong to a member's initializer.
func TestLocalCodeOutlineLeavesALabelOutOfTheSignature(t *testing.T) {
	source := "class Outer {\npublic:\n    struct Inner : Base {} inst{\n        1};\n};\n"
	if got := localScannedRangeOf(t, source, "cpp", "struct", "Inner"); got.EndLine != 3 {
		t.Errorf("the struct spans %d..%d, want 3..3", got.StartLine, got.EndLine)
	}
}

// An `&` after a parameter list is C++'s ref-qualifier, and the brace under it is
// the body, not a type expression.
func TestLocalCodeOutlineReadsARefQualifiedBody(t *testing.T) {
	source := "struct Foo {\n    void f() &\n    {\n        int local = 1;\n    }\n};\n"
	if got := localScannedRangeOf(t, source, "cpp", "function", "f"); got.EndLine != 5 {
		t.Errorf("the method spans %d..%d, want 2..5", got.StartLine, got.EndLine)
	}
}

// Rust writes a tuple struct with a trailing semicolon and no braces, which is a
// definition rather than the forward declaration C writes in the same shape.
func TestLocalCodeOutlineReadsARustTupleStruct(t *testing.T) {
	source := "mod m {\n    pub struct Wrapper(pub i32);\n}\n"
	if got := localScannedRangeOf(t, source, "rust", "struct", "Wrapper"); got.EndLine != 2 {
		t.Errorf("the struct spans %d..%d, want 2..2", got.StartLine, got.EndLine)
	}
}
