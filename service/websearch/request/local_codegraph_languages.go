package request

// localSourceStyle is how one language writes comments and strings.
//
// The two apostrophe fields exist because the same character that quotes a string
// in most of these languages is part of something else in two of them: Rust marks
// a lifetime with it, and Python writes its own words with it.
type localSourceStyle struct {
	lineComment string
	blockOpen   string
	blockClose  string
	spanning    []string
	quotes      string
	// lifetimeQuotes drops the apostrophe as a string delimiter, which is how
	// Rust writes `<'a>`.
	lifetimeQuotes bool
	// wordApostrophes keeps an apostrophe inside a word as text, which is how
	// Python writes `user's`.
	wordApostrophes bool
	// spanningEscapes is a backslash escaping the delimiter of a multi-line
	// string, which every language here except Go's raw literal does.
	spanningEscapes bool
	regexLiterals   bool
}

var localSourceStyles = map[string]localSourceStyle{
	"go":         {lineComment: "//", blockOpen: "/*", blockClose: "*/", spanning: []string{"`"}, quotes: "\"'"},
	"typescript": {lineComment: "//", blockOpen: "/*", blockClose: "*/", spanning: []string{"`"}, quotes: "\"'", spanningEscapes: true},
	"javascript": {lineComment: "//", blockOpen: "/*", blockClose: "*/", spanning: []string{"`"}, quotes: "\"'", spanningEscapes: true, regexLiterals: true},
	"rust":       {lineComment: "//", blockOpen: "/*", blockClose: "*/", quotes: "\"", lifetimeQuotes: true},
	"java":       {lineComment: "//", blockOpen: "/*", blockClose: "*/", spanning: []string{`"""`}, quotes: "\"'", spanningEscapes: true},
	"kotlin":     {lineComment: "//", blockOpen: "/*", blockClose: "*/", spanning: []string{`"""`}, quotes: "\"'", spanningEscapes: true},
	"c":          {lineComment: "//", blockOpen: "/*", blockClose: "*/", quotes: "\"'"},
	"cpp":        {lineComment: "//", blockOpen: "/*", blockClose: "*/", quotes: "\"'"},
	"csharp":     {lineComment: "//", blockOpen: "/*", blockClose: "*/", quotes: "\"'"},
	"php":        {lineComment: "//", blockOpen: "/*", blockClose: "*/", quotes: "\"'"},
	"swift":      {lineComment: "//", blockOpen: "/*", blockClose: "*/", spanning: []string{`"""`}, quotes: "\"'", spanningEscapes: true},
	"scala":      {lineComment: "//", blockOpen: "/*", blockClose: "*/", spanning: []string{`"""`}, quotes: "\"'", spanningEscapes: true},
	"dart":       {lineComment: "//", blockOpen: "/*", blockClose: "*/", quotes: "\"'"},
	"python":     {lineComment: "#", spanning: []string{`"""`, `'''`}, quotes: "\"'", wordApostrophes: true, spanningEscapes: true},
	"shell":      {lineComment: "#", quotes: "\"'"},
}

// localScanRules is one language's declaration keywords. A kind names what the
// outline prints, and container lists the kinds whose block holds declarations
// rather than statements.
type localScanRules struct {
	keywords       map[string]string
	container      map[string]bool
	parenFunctions bool
	// methods reads a method written inside a container block without a keyword,
	// which is how a JavaScript or TypeScript class declares one: `listen(port) {`.
	methods bool
	// typedFunctions reads a C-family function whose declaration starts with its
	// return type rather than a keyword, such as `int main(int argc, char **argv)`.
	typedFunctions bool
	// forwardDeclarations reads `struct Foo;` as a declaration of a type rather
	// than a definition, which is what C and C++ write ahead of the definition.
	// Rust writes its unit and tuple structs the same way and defines them there.
	forwardDeclarations bool
	// preprocessor reads `#` as the start of a directive, so a macro body's
	// continuation lines are not read as declarations. TypeScript writes a private
	// member with the same character.
	preprocessor bool
	// blockDeclarations lists the keywords that may introduce a run of entries in
	// parentheses instead of naming one: Go writes `const (`, `var (` and `type (`.
	blockDeclarations map[string]bool
}

var localScanRuleTable = map[string]localScanRules{
	"go": {
		keywords:          map[string]string{"func": "func", "type": "type", "var": "var", "const": "const"},
		blockDeclarations: map[string]bool{"type": true, "var": true, "const": true},
	},
	"typescript": localJavaScriptScanRules(),
	"javascript": localJavaScriptScanRules(),
	"rust": {
		keywords: map[string]string{
			"fn": "fn", "struct": "struct", "enum": "enum", "trait": "trait",
			"impl": "impl", "mod": "mod", "union": "union", "macro_rules": "macro",
		},
		container: map[string]bool{"trait": true, "impl": true, "mod": true},
	},
	"java": {
		keywords: map[string]string{
			"class": "class", "interface": "interface", "enum": "enum", "record": "record",
		},
		container: map[string]bool{"class": true, "interface": true, "enum": true, "record": true},
	},
	"kotlin": {
		keywords: map[string]string{
			"fun": "fun", "class": "class", "object": "object", "interface": "interface",
		},
		container: map[string]bool{"class": true, "object": true, "interface": true},
	},
	"c": {
		keywords: map[string]string{
			"struct": "struct", "union": "union", "enum": "enum", "typedef": "typedef",
		},
		typedFunctions:      true,
		forwardDeclarations: true,
		preprocessor:        true,
	},
	"cpp": {
		keywords: map[string]string{
			"class": "class", "struct": "struct", "namespace": "namespace",
			"enum": "enum", "union": "union",
		},
		container:           map[string]bool{"class": true, "struct": true, "namespace": true},
		typedFunctions:      true,
		forwardDeclarations: true,
		preprocessor:        true,
	},
	"csharp": {
		keywords: map[string]string{
			"class": "class", "interface": "interface", "struct": "struct",
			"enum": "enum", "record": "record", "namespace": "namespace",
		},
		container: map[string]bool{
			"class": true, "interface": true, "struct": true, "record": true, "namespace": true,
		},
		typedFunctions: true,
		preprocessor:   true,
	},
	"php": {
		keywords: map[string]string{
			"function": "function", "class": "class", "interface": "interface",
			"trait": "trait", "enum": "enum",
		},
		container: map[string]bool{"class": true, "interface": true, "trait": true, "enum": true},
	},
	"python": {
		keywords:  map[string]string{"def": "def", "class": "class"},
		container: map[string]bool{"class": true},
	},
	"shell": {
		keywords:       map[string]string{"function": "function"},
		parenFunctions: true,
	},
	"swift": {
		keywords: map[string]string{
			"func": "func", "class": "class", "struct": "struct", "enum": "enum",
			"protocol": "protocol", "extension": "extension", "actor": "actor",
		},
		container: map[string]bool{
			"class": true, "struct": true, "enum": true, "protocol": true,
			"extension": true, "actor": true,
		},
	},
	"scala": {
		keywords: map[string]string{
			"def": "def", "class": "class", "object": "object", "trait": "trait", "enum": "enum",
		},
		container: map[string]bool{"class": true, "object": true, "trait": true, "enum": true},
	},
	"dart": {
		keywords: map[string]string{
			"class": "class", "mixin": "mixin", "enum": "enum", "extension": "extension",
		},
		container: map[string]bool{"class": true, "mixin": true, "enum": true, "extension": true},
	},
}

func localJavaScriptScanRules() localScanRules {
	return localScanRules{
		keywords: map[string]string{
			"function": "function", "class": "class", "interface": "interface",
			"enum": "enum", "namespace": "namespace", "module": "module",
			"type": "type", "const": "const",
		},
		container: map[string]bool{
			"class": true, "interface": true, "namespace": true, "module": true, "enum": true,
		},
		methods: true,
	}
}

// localScanModifiers may stand between the start of a line and its declaration
// keyword. They carry nothing the outline needs, so the scan steps over them.
var localScanModifiers = map[string]bool{
	"export": true, "default": true, "declare": true, "public": true, "private": true,
	"protected": true, "internal": true, "static": true, "final": true, "abstract": true,
	"async": true, "open": true, "override": true, "pub": true, "sealed": true,
	"data": true, "unsafe": true, "extern": true, "inline": true, "readonly": true,
	"virtual": true, "partial": true, "suspend": true,
}
