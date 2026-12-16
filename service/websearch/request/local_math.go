package request

import (
	"encoding/json"
	"strings"

	"golang.org/x/net/html"
)

// localMathContainerClasses are the class tokens the renderers publish on the
// element that wraps a formula: KaTeX wraps the sample in katex, around it for a
// block in katex-display, and MediaWiki wraps the MathML and its image fallback
// in mwe-math-element.
//
// The token is matched whole rather than as a fragment. Only the outer element
// of a sample carries a source: KaTeX's html half is named katex-html and is the
// glyph-by-glyph copy a browser paints, and a page that names a demo grid
// katex-examples holds no formula at all, so a class merely containing a
// renderer's name is not a formula.
//
// MathJax is not named here. A MathJax 2 frame holds painted glyphs and no
// source, and its source is the math/tex script beside it, which
// localFormulaSource reads on its own; MathJax 3's container is matched by tag.
var localMathContainerClasses = []string{"katex", "katex-display", "mwe-math-element"}

// localMathContainer reports whether an element wraps a formula a page math
// renderer produced, so its annotation is read instead of its per-glyph markup.
func localMathContainer(node *html.Node) bool {
	if node.Type != html.ElementNode {
		return false
	}
	switch node.Data {
	case "math", "mjx-container":
		return true
	}
	for _, field := range strings.Fields(strings.ToLower(localAttrValue(node, "class"))) {
		for _, name := range localMathContainerClasses {
			if field == name {
				return true
			}
		}
	}
	return false
}

// localFormulaSource reads the TeX a rendered formula was built from and whether
// the page marked it as display math. The second answer is false when the element
// holds no formula at all.
//
// The TeX is the only readable half of a rendered formula: the MathML beside it
// spells the sample out element by element, and the annotation repeats the
// source, so reading the subtree as text wrote the formula twice, in pieces.
func localFormulaSource(node *html.Node) (source string, display bool, ok bool) {
	if node.Type != html.ElementNode {
		return "", false, false
	}
	// A hidden formula contributes nothing, the same as any other hidden subtree.
	// The check sits here because both callers ask for a formula before they ask
	// whether the node is hidden, and a renderer hides its own machinery: KaTeX
	// hides the html half from assistive tech, and MathJax 2 keeps its
	// [MathJax] placeholder in a hidden preview span beside the real source.
	if localNodeHidden(node) {
		return "", false, false
	}
	if node.Data == "script" {
		// MathJax 2 keeps the source of a formula in a script the browser never
		// runs: type="math/tex", with "; mode=display" for a block. The script
		// element rule deletes every other script.
		kind := strings.ToLower(strings.TrimSpace(localAttrValue(node, "type")))
		if !strings.HasPrefix(kind, "math/tex") {
			return "", false, false
		}
		return normalizeLocalTex(localTextContent(node)), strings.Contains(kind, "mode=display"), true
	}
	if !localMathContainer(node) {
		return "", false, false
	}
	display = localMathDisplay(node)
	if annotation := localTexAnnotation(node); annotation != "" {
		return normalizeLocalTex(annotation), display, true
	}
	// MediaWiki's own parser keeps the source beside the rendered formula rather
	// than inside it: the math element carries the original wikitext in a
	// data-mw JSON attribute as body.extsrc, and no annotation or alttext at all.
	if source := localDataMWTex(node); source != "" {
		return normalizeLocalTex(source), display, true
	}
	if math := findFirstLocalNode(node, "math"); math != nil {
		if alt := strings.TrimSpace(localAttrValue(math, "alttext")); alt != "" {
			return normalizeLocalTex(alt), display, true
		}
	}
	// A formula built only of presentation markup carries no TeX source, so the
	// text its markup spells out is all there is. The annotations are skipped:
	// they are the same formula again in another notation.
	//
	// A container that spells out no text holds no formula this reader can use.
	// MediaWiki writes an image fallback in place of the MathML when a page's math
	// rendering is set to images, when a proxy strips the MathML, or on an old
	// revision, and the image's alt carries the source. Answering here would
	// consume the wrapper and lose both, so the wrapper is left to the ordinary
	// walk, whose image rule writes the fallback with its alt.
	fallback := localMathFallbackText(node)
	if collapseLocalSpace(fallback) == "" {
		return "", false, false
	}
	return fallback, display, true
}

// localMathDisplay reports whether a formula is display math rather than part of
// a sentence. KaTeX puts a display sample inside a katex-display wrapper, MathML
// says display="block" on the math element, and MathJax 3 says display="true" on
// its container or writes the wrapper's class as display.
func localMathDisplay(node *html.Node) bool {
	switch strings.ToLower(strings.TrimSpace(localAttrValue(node, "display"))) {
	case "block", "true":
		return true
	}
	// KaTeX marks a display sample with a wrapper of its own rather than an
	// attribute, and the wrapper is an ancestor of the mathml half.
	for current := node; current != nil; current = current.Parent {
		if current.Type != html.ElementNode {
			break
		}
		if strings.Contains(strings.ToLower(localAttrValue(current, "class")), "katex-display") {
			return true
		}
	}
	return false
}

// localDataMWTex reads the TeX MediaWiki keeps beside a rendered formula. Its
// parser writes the source into the data-mw JSON attribute of the math element as
// body.extsrc, and writes neither an annotation nor an alttext, so a Wikipedia
// page would otherwise answer with its presentation markup.
//
// The value is read from the JSON rather than searched as text: the attribute also
// carries templates and parameters whose strings are not the formula.
func localDataMWTex(node *html.Node) string {
	raw := localAttrValue(node, "data-mw")
	if raw == "" {
		// The parser writes the attribute on the math element, and a wrapper may
		// hold it instead. A container without a math child carries neither, and
		// asking the absent child for its attribute is what panicked the fetch.
		if math := findFirstLocalNode(node, "math"); math != nil {
			raw = localAttrValue(math, "data-mw")
		}
	}
	if raw == "" {
		return ""
	}
	var payload struct {
		Body struct {
			ExtSrc string `json:"extsrc"`
		} `json:"body"`
	}
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return ""
	}
	return strings.TrimSpace(payload.Body.ExtSrc)
}

// localTexAnnotation returns the TeX source a MathML formula carries. The
// convention is an annotation whose encoding names TeX; Wikipedia, KaTeX and
// MathJax all write application/x-tex.
func localTexAnnotation(node *html.Node) string {
	var found string
	var walk func(*html.Node)
	walk = func(current *html.Node) {
		if found != "" || current.Type != html.ElementNode {
			return
		}
		if current.Data == "annotation" &&
			strings.Contains(strings.ToLower(localAttrValue(current, "encoding")), "tex") {
			found = strings.TrimSpace(localTextContent(current))
			return
		}
		for child := current.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(node)
	return found
}

// localMathFallbackText reads a formula that carries no TeX source as the text
// its presentation markup spells out, skipping the annotations that repeat the
// formula in another notation.
func localMathFallbackText(node *html.Node) string {
	var out strings.Builder
	var walk func(*html.Node)
	walk = func(current *html.Node) {
		if current.Type == html.ElementNode {
			switch current.Data {
			case "annotation", "annotation-xml":
				return
			}
		}
		if localNodeHidden(current) {
			return
		}
		if current.Type == html.TextNode {
			out.WriteString(current.Data)
		}
		for child := current.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(node)
	return out.String()
}

// normalizeLocalTex drops the wrapper a page adds around its TeX source. A page
// that renders through MediaWiki writes {\displaystyle ...} around every sample,
// which is display layout rather than part of the formula.
func normalizeLocalTex(tex string) string {
	tex = strings.TrimSpace(tex)
	for {
		if !strings.HasPrefix(tex, "{\\displaystyle ") || !strings.HasSuffix(tex, "}") {
			return tex
		}
		inner := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(tex, "{\\displaystyle "), "}"))
		if !localBracesBalanced(inner) {
			return tex
		}
		tex = inner
	}
}

// localBracesBalanced reports whether a TeX source opens and closes the same
// number of groups, which is what makes removing its outer group safe.
func localBracesBalanced(tex string) bool {
	depth := 0
	for _, r := range tex {
		switch r {
		case '{':
			depth++
		case '}':
			depth--
			if depth < 0 {
				return false
			}
		}
	}
	return depth == 0
}

// writeLocalFormula writes a formula as the TeX it was rendered from. Inline math
// stays in the sentence and display math becomes a block of its own. The markdown
// is always one line, so a formula inside a heading, a link label or a table cell
// writes the same shape as one in a paragraph.
func writeLocalFormula(out *strings.Builder, source string, display bool) {
	if display {
		ensureLocalBlankLine(out)
		out.WriteString(localFormulaMarkdown(source, display))
		ensureLocalBlankLine(out)
		return
	}
	out.WriteString(localFormulaMarkdown(source, display))
}

// localFormulaMarkdown is the single-line form of a formula. A source holding a
// dollar sign or a line break cannot sit inside a math delimiter — it would end
// the span early or break the line — so it is written as inline code, which keeps
// every character and stays on one line.
func localFormulaMarkdown(source string, display bool) string {
	source = collapseLocalSpace(source)
	if source == "" {
		return ""
	}
	if strings.ContainsAny(source, "$`") {
		return localCodeSpan(source)
	}
	if display {
		return "$$" + source + "$$"
	}
	return "$" + source + "$"
}
