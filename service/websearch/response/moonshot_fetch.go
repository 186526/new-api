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
// underlined with "===". What markdown renders as code names nothing: a line
// indented by four columns, and every line inside a fenced code block, where a
// "#" belongs to the page's own comment.
func opensWithLevelOneHeading(content string) bool {
	lines := strings.Split(content, "\n")
	var fenceMark byte
	fenceWidth := 0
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
		if isFence && run.opens() {
			fenceMark, fenceWidth = run.mark, run.width
			continue
		}
		if markdownIndented(line) || strings.TrimSpace(line) == "" {
			continue
		}
		if level, ok := atxHeadingLevel(line); ok {
			return level == 1
		}
		if index+1 < len(lines) {
			if level, ok := setextUnderlineLevel(lines[index+1]); ok {
				return level == 1
			}
		}
	}
	return false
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
