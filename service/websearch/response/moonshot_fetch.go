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
// underlined with "===". A "#" line inside a fenced code block is a comment the
// page shows as code, not a heading.
func opensWithLevelOneHeading(content string) bool {
	lines := strings.Split(content, "\n")
	inFence := false
	for index, line := range lines {
		trimmed := strings.TrimSpace(line)
		if opensCodeFence(trimmed) {
			inFence = !inFence
			continue
		}
		if inFence || trimmed == "" {
			continue
		}
		if level, ok := atxHeadingLevel(trimmed); ok {
			return level == 1
		}
		if index+1 < len(lines) {
			if level, ok := setextUnderlineLevel(strings.TrimSpace(lines[index+1])); ok {
				return level == 1
			}
		}
	}
	return false
}

// opensCodeFence reports whether a line opens or closes a fenced code block.
func opensCodeFence(line string) bool {
	return strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~")
}

// atxHeadingLevel returns the level of an ATX heading line ("## Title"), or false
// when the line is not one. The space after the hashes is required, so a "#tag"
// stays text.
func atxHeadingLevel(line string) (int, bool) {
	hashes := 0
	for hashes < len(line) && line[hashes] == '#' {
		hashes++
	}
	if hashes == 0 || hashes > 6 {
		return 0, false
	}
	if hashes == len(line) {
		return hashes, true
	}
	if line[hashes] != ' ' && line[hashes] != '\t' {
		return 0, false
	}
	return hashes, true
}

// setextUnderlineLevel returns the level a setext underline gives the line above
// it: "===" names a level-1 heading and "---" a level-2 one. A run of any other
// character is not an underline.
func setextUnderlineLevel(line string) (int, bool) {
	switch {
	case markdownUnderline(line, '='):
		return 1, true
	case markdownUnderline(line, '-') && len(line) >= 2:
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
