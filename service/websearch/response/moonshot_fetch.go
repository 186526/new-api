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
// does not already open with one, so a page that carries its own heading keeps
// the structure it was extracted with.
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

// opensWithLevelOneHeading reports whether the body's first non-blank line is a
// level-1 heading. Both markdown spellings count: an ATX "# Title" line, and a
// setext title underlined with "===". A deeper heading does not, because the
// page's own structure would otherwise stand in for its name.
func opensWithLevelOneHeading(content string) bool {
	lines := strings.Split(content, "\n")
	for index, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, "# ") || trimmed == "#" {
			return true
		}
		if strings.HasPrefix(trimmed, "##") {
			return false
		}
		next := index + 1
		for next < len(lines) && strings.TrimSpace(lines[next]) == "" {
			next++
		}
		return next < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[next]), "===")
	}
	return false
}
