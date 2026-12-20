package request

// localSourceStyle is how one language writes comments and strings.
type localSourceStyle struct {
	lineComment string
	blockOpen   string
	blockClose  string
	spanning    []string
	quotes      string
}

var localSourceStyles = map[string]localSourceStyle{
	"go":         {lineComment: "//", blockOpen: "/*", blockClose: "*/", spanning: []string{"`"}, quotes: "\"'"},
	"typescript": {lineComment: "//", blockOpen: "/*", blockClose: "*/", spanning: []string{"`"}, quotes: "\"'"},
	"javascript": {lineComment: "//", blockOpen: "/*", blockClose: "*/", spanning: []string{"`"}, quotes: "\"'"},
	"rust":       {lineComment: "//", blockOpen: "/*", blockClose: "*/", quotes: "\"'"},
	"java":       {lineComment: "//", blockOpen: "/*", blockClose: "*/", spanning: []string{`"""`}, quotes: "\"'"},
	"kotlin":     {lineComment: "//", blockOpen: "/*", blockClose: "*/", spanning: []string{`"""`}, quotes: "\"'"},
	"c":          {lineComment: "//", blockOpen: "/*", blockClose: "*/", quotes: "\"'"},
	"cpp":        {lineComment: "//", blockOpen: "/*", blockClose: "*/", quotes: "\"'"},
	"csharp":     {lineComment: "//", blockOpen: "/*", blockClose: "*/", quotes: "\"'"},
	"php":        {lineComment: "//", blockOpen: "/*", blockClose: "*/", quotes: "\"'"},
	"swift":      {lineComment: "//", blockOpen: "/*", blockClose: "*/", spanning: []string{`"""`}, quotes: "\"'"},
	"scala":      {lineComment: "//", blockOpen: "/*", blockClose: "*/", spanning: []string{`"""`}, quotes: "\"'"},
	"dart":       {lineComment: "//", blockOpen: "/*", blockClose: "*/", quotes: "\"'"},
	"python":     {lineComment: "#", spanning: []string{`"""`, `'''`}, quotes: "\"'"},
	"shell":      {lineComment: "#", quotes: "\"'"},
}

// localScanRules is one language's declaration keywords. A kind names what the
// outline prints, and container lists the kinds whose block holds declarations
// rather than statements.
type localScanRules struct {
	keywords       map[string]string
	container      map[string]bool
	parenFunctions bool
}

var localScanRuleTable = map[string]localScanRules{
	"go": {
		keywords: map[string]string{"func": "func", "type": "type", "var": "var", "const": "const"},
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
	},
	"cpp": {
		keywords: map[string]string{
			"class": "class", "struct": "struct", "namespace": "namespace",
			"enum": "enum", "union": "union",
		},
		container: map[string]bool{"class": true, "struct": true, "namespace": true},
	},
	"csharp": {
		keywords: map[string]string{
			"class": "class", "interface": "interface", "struct": "struct",
			"enum": "enum", "record": "record", "namespace": "namespace",
		},
		container: map[string]bool{
			"class": true, "interface": true, "struct": true, "record": true, "namespace": true,
		},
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
