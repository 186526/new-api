package request

import "strings"

// localMethodAt reads a method a JavaScript or TypeScript class declares without
// a keyword: `listen(port: number) {`, `async handleRequest(req) {`, `get body()
// {`, `static create(): Foo {`. It is named after its container, since a file has
// one `listen` per class and the outline has to tell them apart.
//
// Only a method on the same line as its body is read. A signature split across
// lines keeps the class's contents at the container's depth, which is where they
// already were before methods were listed.
func localMethodAt(code string, rules localScanRules, blocks []localBlock, symbols []localSymbol) (string, bool) {
	if !rules.methods {
		return "", false
	}
	container := localInnermostContainerSymbol(blocks)
	if container < 0 || !localMethodContainerKinds[symbols[container].Kind] {
		return "", false
	}
	trimmed := strings.TrimLeft(code, " \t")
	for {
		word := localLeadingWord(trimmed)
		if !localScanModifiers[word] && word != "get" && word != "set" {
			break
		}
		trimmed = strings.TrimLeft(trimmed[len(word):], " \t")
	}
	name := localJavaScriptIdentifier(trimmed)
	if name == "" {
		return "", false
	}
	rest := strings.TrimLeft(trimmed[len(name):], " \t")
	if !strings.HasPrefix(rest, "(") {
		return "", false
	}
	end := localMatchingParen(rest)
	if end < 0 {
		return "", false
	}
	// A method's declaration ends at its body's brace. A member an interface
	// declares with a type expression has a brace of its own — `render(): { a:
	// number };` — and no body, so the brace is read rather than merely looked for.
	if localBodyBraceIndex([]rune(code), 0, localBraceHints{}) < 0 {
		return "", false
	}
	return symbols[container].Name + "." + name, true
}

// localMethodContainerKinds are the blocks a keyword-less method may be declared
// in. A namespace holds statements rather than members, so a call written inside
// one is not read as a declaration.
var localMethodContainerKinds = map[string]bool{
	"class": true, "interface": true, "record": true, "trait": true,
	"object": true, "actor": true, "extension": true, "mixin": true,
}

// localInnermostContainerSymbol reports the symbol of the nearest open container
// block, or -1 when there is none.
func localInnermostContainerSymbol(blocks []localBlock) int {
	for index := len(blocks) - 1; index >= 0; index-- {
		if blocks[index].container && blocks[index].symbol >= 0 {
			return blocks[index].symbol
		}
	}
	return -1
}

// localJavaScriptIdentifier reads a JavaScript identifier, which may be a private
// name written with a leading `#`, and may hold `$`.
func localJavaScriptIdentifier(text string) string {
	for index, character := range text {
		switch {
		case character == '_' || character == '$' || character == '#':
		case character >= 'a' && character <= 'z':
		case character >= 'A' && character <= 'Z':
		case character >= '0' && character <= '9':
		default:
			if index > 0 {
				return text[:index]
			}
			return ""
		}
	}
	return text
}

// localBlockDeclarationAt reads a block declaration, the form Go writes a run of
// constants, variables or types in: `const (`, `var (` and `type (`. It answers
// the keyword's kind; the block holds its own entries and is listed once.
func localBlockDeclarationAt(code string, rules localScanRules) (string, bool) {
	trimmed := strings.TrimLeft(code, " \t")
	for {
		word := localLeadingWord(trimmed)
		if !localScanModifiers[word] {
			break
		}
		trimmed = strings.TrimLeft(trimmed[len(word):], " \t")
	}
	keyword := localLeadingWord(trimmed)
	kind, ok := rules.keywords[keyword]
	if !ok || !rules.blockDeclarations[keyword] {
		return "", false
	}
	rest := strings.TrimLeft(trimmed[len(keyword):], " \t")
	if !strings.HasPrefix(rest, "(") {
		return "", false
	}
	return kind, true
}

// localBlockDeclarationName reads the name a block declaration is listed under:
// the first name inside its parentheses. A block holding only comments answers
// "", and the block is then listed by its kind alone.
func localBlockDeclarationName(lines []string, from int) string {
	if open := strings.IndexByte(lines[from], '('); open >= 0 {
		if name := localLeadingName(strings.TrimLeft(lines[from][open+1:], " \t")); name != "" {
			return name
		}
	}
	for index := from + 1; index < len(lines); index++ {
		trimmed := strings.TrimLeft(lines[index], " \t")
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, ")") {
			return ""
		}
		return localLeadingName(trimmed)
	}
	return ""
}

// localTypedFunctionAt reads a C-family function declared by its return type
// rather than a keyword: `int main(int argc, char **argv)`, `static void
// *persist_malloc(size_t n)`, `HRESULT STDMETHODCALLTYPE foo()`. A constructor
// writes no return type at all and is read when its name matches its class.
//
// The name is the field before the parameter list, which a namespace or a class
// may prefix as `Foo::bar` or `Foo<T>::bar`; a return type may carry `*`, `&`,
// `const` or a templated type. The declaration is not recorded here: the caller
// records it only when the body's brace arrives, because a prototype ends at its
// semicolon and belongs to no outline entry.
func localTypedFunctionAt(code string, rules localScanRules, blocks []localBlock, symbols []localSymbol) (string, bool) {
	if !rules.typedFunctions {
		return "", false
	}
	trimmed := strings.TrimLeft(code, " \t")
	if trimmed == "" || trimmed[0] == '#' {
		return "", false
	}
	open := strings.IndexByte(trimmed, '(')
	if open <= 0 {
		return "", false
	}
	head := strings.TrimSpace(trimmed[:open])
	if head == "" || strings.ContainsAny(head, "=;{}") {
		return "", false
	}
	fields := strings.Fields(head)
	if len(fields) == 0 {
		return "", false
	}
	if localControlFlowWords[fields[0]] && !(localTypeKeywords[fields[0]] && len(fields) > 1) {
		// A line that starts with a statement's word is not a declaration. A type
		// keyword is the exception when a return type follows it, as C writes
		// `struct Node *create_node(int x)`.
		return "", false
	}
	last := fields[len(fields)-1]
	if localControlFlowWords[last] {
		return "", false
	}
	name := ""
	if operator := localIndexOfField(fields, "operator"); operator >= 0 {
		name = strings.Join(fields[operator:], " ")
	} else {
		qualified := strings.Contains(last, "::")
		name = strings.TrimLeft(last, "*&")
		if separator := strings.LastIndex(name, "::"); separator >= 0 {
			name = name[separator+2:]
		}
		if name == "" || !localNameRune([]rune(name)[0]) {
			return "", false
		}
		if len(fields) == 1 && !qualified {
			// A constructor writes only its own name, unqualified and inside its class.
			// A qualified `Foo::Foo(int x)` is a definition written outside the class,
			// which is where most C++ constructors and every destructor live.
			container := localInnermostContainerSymbol(blocks)
			if container < 0 || strings.TrimLeft(name, "~") != symbols[container].Name {
				return "", false
			}
		}
	}
	return name, true
}

// localTypeKeywordFunction reports whether a line starts with a type keyword and
// names a function after it: `static struct Node *create_node(int x)`. The keyword
// opens a declaration of the type in every other shape, so only a parameter list
// before the body reads as a function.
func localTypeKeywordFunction(code string, rules localScanRules) bool {
	if !rules.typedFunctions {
		return false
	}
	trimmed := strings.TrimLeft(code, " \t")
	for {
		word := localLeadingWord(trimmed)
		if !localScanModifiers[word] {
			break
		}
		trimmed = strings.TrimLeft(trimmed[len(word):], " \t")
	}
	if !localTypeKeywords[localLeadingWord(trimmed)] {
		return false
	}
	open := strings.IndexByte(trimmed, '(')
	if open < 0 {
		return false
	}
	if brace := strings.IndexByte(trimmed, '{'); brace >= 0 && brace < open {
		return false
	}
	return true
}

// localTypeKeywords open a declaration of a type rather than of a function, except
// in the one shape a C function returning a pointer to that type is written in.
var localTypeKeywords = map[string]bool{
	"struct": true, "union": true, "enum": true, "class": true,
}

// localForwardDeclaration reports a line that names a type without defining it:
// `struct Foo;` names the type, and `struct Node *head;` names a variable of it.
// Neither is a definition, and the definition elsewhere is what a reader opens.
//
// Only C and C++ write the form. Rust's `struct Wrapper(pub i32);` and C# 12's
// `class Name(int x);` define a type in exactly this shape, so reading them the
// same way dropped the definition.
func localForwardDeclaration(code string, rules localScanRules) bool {
	if !rules.forwardDeclarations {
		return false
	}
	trimmed := strings.TrimRight(code, " \t\r")
	if !strings.HasSuffix(trimmed, ";") || strings.ContainsRune(trimmed, '{') {
		return false
	}
	trimmed = strings.TrimLeft(trimmed, " \t")
	for {
		word := localLeadingWord(trimmed)
		if !localScanModifiers[word] {
			break
		}
		trimmed = strings.TrimLeft(trimmed[len(word):], " \t")
	}
	keyword := localLeadingWord(trimmed)
	if !localTypeKeywords[keyword] {
		return false
	}
	_, declared := rules.keywords[keyword]
	return declared
}

// localControlFlowWords are the words that start a statement rather than a typed
// declaration. Reading one as a return type listed an `if` condition as a
// function.
var localControlFlowWords = map[string]bool{
	"if": true, "else": true, "for": true, "foreach": true, "while": true,
	"switch": true, "case": true, "catch": true, "return": true, "do": true,
	"try": true, "new": true, "delete": true, "throw": true, "sizeof": true,
	"synchronized": true, "using": true, "lock": true, "when": true, "goto": true,
	"assert": true, "typedef": true, "struct": true, "union": true, "enum": true,
	"class": true, "namespace": true, "template": true, "static_assert": true,
}

// localIndexOfField reports the position of a field, or -1 when it is absent.
func localIndexOfField(fields []string, wanted string) int {
	for index, field := range fields {
		if field == wanted {
			return index
		}
	}
	return -1
}

// localNameRune reports whether a character may start an identifier.
func localNameRune(character rune) bool {
	switch {
	case character == '_' || character == '$' || character == '~':
		return true
	case character >= 'a' && character <= 'z':
		return true
	case character >= 'A' && character <= 'Z':
		return true
	}
	return false
}
