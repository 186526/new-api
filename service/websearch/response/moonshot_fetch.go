package response

import (
	"strings"

	"github.com/QuantumNous/new-api/service/websearch/abstract"
)

func init() {
	RegisterRenderer(moonshotFetchRenderer{})
}

// moonshotFetchRenderer answers /moonshot.service/v1/fetch with the page body
// itself, not a JSON document, because the client reads the bytes as markdown.
type moonshotFetchRenderer struct{}

func (moonshotFetchRenderer) Contract() abstract.Contract {
	return abstract.ContractMoonshotFetch
}

func (moonshotFetchRenderer) ContentType() string {
	return "text/markdown; charset=utf-8"
}

func (renderer moonshotFetchRenderer) RenderSearch(abstract.Search) ([]byte, error) {
	return nil, wrongAnswerHalf(renderer.Contract(), "search")
}

func (renderer moonshotFetchRenderer) RenderFetch(answer abstract.Fetch) ([]byte, error) {
	// A native answer is the upstream's own document, which the client asked for
	// as it is; only a bridged page is titled here.
	if body, ok := forwardNativeAnswer(answer.Raw, answer.RawContract, renderer.Contract()); ok {
		return body, nil
	}
	return []byte(titledPageMarkdown(answer.Page)), nil
}

// titledPageMarkdown writes the page as markdown that opens with its title.
//
// A reader of a fetched page needs to know which page it is, and markdown has
// one place for that: a level-1 heading. The title is added only when the body
// does not already carry one of its own, so a page that was extracted with its
// heading keeps the structure it was read with.
func titledPageMarkdown(page abstract.Page) string {
	content := page.Content
	title := strings.TrimSpace(page.Title)
	if title == "" || opensWithLevelOneHeading(content) {
		return content
	}
	if strings.TrimSpace(content) == "" {
		return "# " + title
	}
	return "# " + title + "\n\n" + content
}

// opensWithLevelOneHeading reports whether the body carries a level-1 heading of
// its own: it reads the body up to its first heading and answers whether that
// heading is level 1.
//
// The heading is not always the first line. A page writes a breadcrumb trail, a
// publication date or a cover image above its title, and a heading added above
// those leaves the page's name in the document twice. Front matter is text with
// no heading in it, so the scan passes over it; the first heading is what decides,
// and a deeper one means the page's own structure has started without naming
// itself.
//
// Both markdown spellings count: an ATX "# Title" line, and a setext title
// underlined with "===". What markdown renders as code or as HTML names nothing: a
// line indented by four columns, every line inside a fenced code block, and every
// line of a raw HTML block, where a "#" is the page's own comment or the text an
// element shows as it was written.
func opensWithLevelOneHeading(content string) bool {
	lines := strings.Split(content, "\n")
	var fenceMark byte
	fenceWidth := 0
	var rawHTML htmlBlockKind
	inRawHTML := false
	// inContainer holds through the paragraph a blockquote or a list item opened,
	// until a blank line ends it.
	inContainer := false
	for index, line := range lines {
		run, isFence := fenceRun(line)
		if fenceWidth > 0 {
			// Inside a fence only a run of the same marker, at least as long as
			// the opening one and carrying no info string, ends it; every other
			// line is the code the page shows.
			if isFence && run.mark == fenceMark && run.width >= fenceWidth && run.info == "" {
				fenceWidth = 0
			}
			continue
		}
		if inRawHTML {
			// An HTML block runs to its terminator, and a "#" inside it is the
			// page's own text; the scan resumes below the block.
			if rawHTML.closed(line) {
				inRawHTML = false
			}
			continue
		}
		if isFence && run.opens() {
			fenceMark, fenceWidth = run.mark, run.width
			continue
		}
		if kind, ok := opensHTMLBlock(line); ok {
			// A block can close on the line that opens it, as a one-line
			// "<!-- ... -->" comment does.
			rawHTML, inRawHTML = kind, !kind.closed(line)
			continue
		}
		if markdownIndented(line) || strings.TrimSpace(line) == "" {
			inContainer = false
			continue
		}
		if level, ok := atxHeadingLevel(line); ok {
			return level == 1
		}
		// A blockquote or a list opens a paragraph that its later lines continue,
		// and a setext underline cannot be a lazy continuation of a container:
		// neither the container line nor the lines that continue it take an
		// underline, so no heading is read from them.
		if opensContainer(line) {
			inContainer = true
			continue
		}
		if inContainer {
			continue
		}
		if index+1 < len(lines) {
			if level, ok := setextUnderlineLevel(lines[index+1]); ok {
				return level == 1
			}
		}
	}
	return false
}

// opensContainer reports whether a line opens a blockquote or a list item, whose
// paragraph the lines below it continue. A blockquote marker is ">"; a list marker
// is "-", "*", "+" or digits with "." or ")", and it is followed by a space or a
// tab, so "*emphasis*" stays text.
func opensContainer(line string) bool {
	text := strings.TrimLeft(line, " ")
	if text == "" {
		return false
	}
	if text[0] == '>' {
		return true
	}
	if text[0] == '-' || text[0] == '*' || text[0] == '+' {
		return len(text) == 1 || text[1] == ' ' || text[1] == '\t'
	}
	digits := 0
	for digits < len(text) && isASCIIDigit(text[digits]) {
		digits++
	}
	if digits == 0 || digits > 9 || digits == len(text) {
		return false
	}
	if text[digits] != '.' && text[digits] != ')' {
		return false
	}
	return digits+1 == len(text) || text[digits+1] == ' ' || text[digits+1] == '\t'
}

// codeFenceRun is the fenced code block one line writes. Markdown closes a fence
// only with the same marker in a run at least as long as the one that opened it,
// so the length is kept beside the marker: a four-backtick block holds a
// three-backtick line as code instead of ending on it.
type codeFenceRun struct {
	mark  byte
	width int
	info  string
}

// opens reports whether the run opens a fence rather than naming something else.
// A backtick fence may carry an info string, but not one holding a backtick; such
// a line is text and starts no block.
func (run codeFenceRun) opens() bool {
	return run.mark != '`' || !strings.ContainsRune(run.info, '`')
}

// fenceRun returns the fence a line writes, and false when the line writes none.
// A fence is a run of at least three backticks or tildes, indented by fewer than
// four columns, followed by an optional info string.
func fenceRun(line string) (codeFenceRun, bool) {
	if markdownIndented(line) {
		return codeFenceRun{}, false
	}
	text := strings.TrimLeft(line, " ")
	var mark byte
	switch {
	case strings.HasPrefix(text, "```"):
		mark = '`'
	case strings.HasPrefix(text, "~~~"):
		mark = '~'
	default:
		return codeFenceRun{}, false
	}
	width := 0
	for width < len(text) && text[width] == mark {
		width++
	}
	return codeFenceRun{mark: mark, width: width, info: strings.TrimSpace(text[width:])}, true
}

// markdownIndented reports whether a line is indented by four or more columns,
// which markdown reads as a code block rather than as the text it holds. A tab
// reaches the next four-column stop, so a line that begins with one is indented.
func markdownIndented(line string) bool {
	indent := 0
	for _, r := range line {
		switch r {
		case ' ':
			indent++
			if indent >= 4 {
				return true
			}
		case '\t':
			return true
		default:
			return false
		}
	}
	return false
}

// htmlBlockKind is one of the seven CommonMark raw HTML block types, grouped by
// what ends the block: a blank line, or a fixed marker.
type htmlBlockKind int

const (
	// htmlBlockToBlankLine is a type 6 or 7 block, which ends at a blank line.
	htmlBlockToBlankLine htmlBlockKind = iota
	// htmlBlockToRawText is a type 1 block: an opening <pre>, <script>, <style>
	// or <textarea>, which ends on any closing tag of the four.
	htmlBlockToRawText
	// htmlBlockToComment is a type 2 block, which ends on "-->".
	htmlBlockToComment
	// htmlBlockToInstruction is a type 3 block, which ends on "?>".
	htmlBlockToInstruction
	// htmlBlockToDeclaration is a type 4 block, "<!" and a letter, which ends on
	// ">".
	htmlBlockToDeclaration
	// htmlBlockToCDATA is a type 5 block, which ends on "]]>".
	htmlBlockToCDATA
)

// rawTextEndTags close a type 1 block. CommonMark matches them to the line without
// regard to case, and any of them closes a block opened by any of the four
// elements: the end tag need not match the start tag.
var rawTextEndTags = []string{"</pre>", "</script>", "</style>", "</textarea>"}

// closed reports whether a line is the block's last one. A type 6 or 7 block ends
// on a blank line; the others end on their marker, wherever on the line it is.
func (kind htmlBlockKind) closed(line string) bool {
	switch kind {
	case htmlBlockToBlankLine:
		return strings.TrimSpace(line) == ""
	case htmlBlockToRawText:
		lowered := strings.ToLower(line)
		for _, end := range rawTextEndTags {
			if strings.Contains(lowered, end) {
				return true
			}
		}
		return false
	case htmlBlockToComment:
		return strings.Contains(line, "-->")
	case htmlBlockToInstruction:
		return strings.Contains(line, "?>")
	case htmlBlockToDeclaration:
		return strings.Contains(line, ">")
	case htmlBlockToCDATA:
		return strings.Contains(line, "]]>")
	}
	return false
}

// opensHTMLBlock returns the raw HTML block a line opens, and false when the line
// opens none. The start conditions are CommonMark's types 1 to 7. A tag indented
// by four columns is code, and a line carrying text before the tag starts no
// block, so both are refused here.
func opensHTMLBlock(line string) (htmlBlockKind, bool) {
	if markdownIndented(line) {
		return 0, false
	}
	text := strings.TrimLeft(line, " ")
	switch {
	case opensRawTextTag(text):
		return htmlBlockToRawText, true
	case strings.HasPrefix(text, "<!--"):
		return htmlBlockToComment, true
	case strings.HasPrefix(text, "<?"):
		return htmlBlockToInstruction, true
	case strings.HasPrefix(text, "<![CDATA["):
		return htmlBlockToCDATA, true
	case len(text) > 2 && strings.HasPrefix(text, "<!") && isASCIILetter(text[2]):
		return htmlBlockToDeclaration, true
	}
	if htmlBlockTags[tagName(text)] || completeTagAlone(text) {
		return htmlBlockToBlankLine, true
	}
	return 0, false
}

// opensRawTextTag reports whether the text opens one of the four elements whose
// content markdown never parses: <pre>, <script>, <style> or <textarea>. Only an
// opening tag starts the block; a closing tag standing alone is type 7.
func opensRawTextTag(text string) bool {
	if len(text) < 2 || text[1] == '/' {
		return false
	}
	switch tagName(text) {
	case "pre", "script", "style", "textarea":
		return true
	}
	return false
}

// tagName returns the element name of a tag the text starts with, in lowercase,
// or "" when the text starts with no tag name.
func tagName(text string) string {
	if len(text) < 2 || text[0] != '<' || !isASCIILetter(text[1]) {
		return ""
	}
	end := 2
	for end < len(text) && (isASCIILetter(text[end]) || isASCIIDigit(text[end])) {
		end++
	}
	return strings.ToLower(text[1:end])
}

// completeTagAlone reports whether the line is one complete open, close or self
// closing tag and nothing else, which is CommonMark's type 7. The line must start
// with the tag and end with its ">", and hold no second "<", so a line carrying
// text beside the tag starts no block.
func completeTagAlone(text string) bool {
	text = strings.TrimSpace(text)
	if len(text) < 3 || text[0] != '<' || text[len(text)-1] != '>' {
		return false
	}
	inner := strings.TrimSuffix(strings.TrimPrefix(text[1:len(text)-1], "/"), "/")
	name := tagName("<" + inner)
	if name == "" || !strings.HasPrefix(strings.ToLower(inner), name) {
		return false
	}
	rest := inner[len(name):]
	if rest == "" {
		return true
	}
	// What follows the name is an attribute list, which begins with whitespace.
	if rest[0] != ' ' && rest[0] != '\t' {
		return false
	}
	return !strings.ContainsRune(rest, '<')
}

// htmlBlockTags are the block-level elements whose bare tag opens a raw HTML
// block, which is CommonMark's type 6. An inline element such as <span> opens one
// only through completeTagAlone, when it stands alone on its line.
var htmlBlockTags = map[string]bool{
	"address": true, "article": true, "aside": true, "base": true,
	"basefont": true, "blockquote": true, "body": true, "caption": true,
	"center": true, "col": true, "colgroup": true, "dd": true, "details": true,
	"dialog": true, "dir": true, "div": true, "dl": true, "dt": true,
	"fieldset": true, "figcaption": true, "figure": true, "footer": true,
	"form": true, "frame": true, "frameset": true, "h1": true, "h2": true,
	"h3": true, "h4": true, "h5": true, "h6": true, "head": true, "header": true,
	"hr": true, "html": true, "iframe": true, "legend": true, "li": true,
	"link": true, "main": true, "menu": true, "menuitem": true, "nav": true,
	"noframes": true, "ol": true, "optgroup": true, "option": true, "p": true,
	"param": true, "search": true, "section": true, "summary": true,
	"table": true, "tbody": true, "td": true, "tfoot": true, "th": true,
	"thead": true, "title": true, "tr": true, "track": true, "ul": true,
}

// isASCIILetter reports whether the byte is an ASCII letter.
func isASCIILetter(character byte) bool {
	return character >= 'a' && character <= 'z' || character >= 'A' && character <= 'Z'
}

// isASCIIDigit reports whether the byte is an ASCII digit.
func isASCIIDigit(character byte) bool {
	return character >= '0' && character <= '9'
}

// atxHeadingLevel returns the level of an ATX heading line ("## Title"), or false
// when the line is not one. A heading is indented by fewer than four columns,
// since markdown renders a hash line further in as code. The space after the
// hashes is required, so a "#tag" stays text.
func atxHeadingLevel(line string) (int, bool) {
	if markdownIndented(line) {
		return 0, false
	}
	text := strings.TrimLeft(line, " ")
	hashes := 0
	for hashes < len(text) && text[hashes] == '#' {
		hashes++
	}
	if hashes == 0 || hashes > 6 {
		return 0, false
	}
	if hashes == len(text) {
		return hashes, true
	}
	if text[hashes] != ' ' && text[hashes] != '\t' {
		return 0, false
	}
	return hashes, true
}

// setextUnderlineLevel returns the level a setext underline gives the line above
// it: "===" names a level-1 heading and "---" a level-2 one. A run of any other
// character is not an underline, and a run indented by four columns is code.
func setextUnderlineLevel(line string) (int, bool) {
	if markdownIndented(line) {
		return 0, false
	}
	text := strings.TrimSpace(line)
	switch {
	case markdownUnderline(text, '='):
		return 1, true
	case markdownUnderline(text, '-') && len(text) >= 2:
		// A single "-" is a list marker or a dash, not an underline.
		return 2, true
	}
	return 0, false
}

// markdownUnderline reports whether a line is a run of the given character.
func markdownUnderline(line string, mark byte) bool {
	if line == "" {
		return false
	}
	for index := 0; index < len(line); index++ {
		if line[index] != mark {
			return false
		}
	}
	return true
}
