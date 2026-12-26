package request

import (
	"sort"
	"unicode/utf8"
)

// Section offsets use the same rune coordinates as /v1/tools/fetch paging.
type SummarySection struct {
	Offset int
	Length int
	Text   string
}

// SummarySections packs adjacent sections into bounded calls. A declaration
// longer than the model input budget is continued on a rune boundary.
func SummarySections(content, language string) []SummarySection {
	const maximum = 40_000
	if utf8.RuneCountInString(content) > MaxPagingMaxChars {
		return nil
	}
	runes := []rune(content)
	var starts []int
	if language != "" {
		if outline, ok := buildLocalOutline(content, language); ok {
			lines := newLocalLineOffsets(content)
			for _, symbol := range outline.Symbols {
				if symbol.Depth == 0 {
					starts = append(starts, lines.start(symbol.StartLine))
				}
			}
		}
	} else {
		for _, heading := range pageHeadings(runes) {
			starts = append(starts, heading.offset)
		}
	}
	var sections []SummarySection
	for offset := 0; offset < len(runes); {
		end := min(len(runes), offset+maximum)
		if end < len(runes) {
			next := sort.SearchInts(starts, end+1)
			if next > 0 && starts[next-1] >= offset+maximum/2 {
				end = starts[next-1]
			}
		}
		sections = append(sections, SummarySection{Offset: offset, Length: end - offset, Text: string(runes[offset:end])})
		offset = end
	}
	return sections
}

// SummaryFallback preserves the original code outline on a failed summary.
func SummaryFallback(title, content, language string) PagedPage {
	page := localPage{Title: title, Content: content, Language: language}
	if language != "" {
		page.Outline = localOutlineCode
	}
	return pagedPage(page, pagingRange{maxChars: DefaultPagingMaxChars, surface: SurfaceHTTP})
}
