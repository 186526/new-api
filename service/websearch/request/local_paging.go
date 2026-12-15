package request

import (
	"strconv"
	"strings"
	"unicode/utf8"
)

// maxPagedHeadings bounds the outline. A page long enough to be paged has a
// structure worth naming, and a page with hundreds of headings is a listing
// whose outline would spend the answer's budget on itself.
const maxPagedHeadings = 40

// DefaultPagingMaxChars is how much of a page one paged answer carries when the
// caller names an offset but no max_chars. It is well inside a model's context
// and inside the server tool result budget relay.limitToolResult applies (64 KiB,
// about the same count of ASCII characters), so a page is read as the slice the
// caller asked for rather than as a body cut later by a layer that cannot say
// what it dropped.
const DefaultPagingMaxChars = 24_000

// MaxPagingMaxChars bounds one answer, so a caller cannot ask for the whole page
// back in one call and rebuild the problem paging exists to solve. The extracted
// page itself is capped at localExtractMaxChars, so this is never the reason a
// range is refused.
const MaxPagingMaxChars = localExtractMaxChars

// pageSlice is the part of a page one answer carries: the requested range, with
// the truncation footer appended when the range does not reach the end of the
// page.
type pageSlice struct {
	Content string
}

// SlicePageContent answers offset..offset+max_chars of an extracted page, with
// the truncation footer appended when the range does not reach the end. It is
// the request layer's own slice, exported so a caller that holds a page already
// rendered into its contract cuts it the same way the local fetcher does.
func SlicePageContent(content string, offset, maxChars int) string {
	return pagedPage(localPage{Content: content}, offset, maxChars).Content
}

// pagedPage slices one extracted page for the range a caller asked for. The page
// is what the cache holds in full; the slice is made here, after the cache
// lookup, so turning a page never reads the source again.
//
// A max_chars of zero is no request at all: the whole page is returned exactly
// as the extractor wrote it, which is what every caller that predates paging
// receives. Paging is asked for by naming max_chars, or by naming an offset.
func pagedPage(page localPage, offset, maxChars int) pageSlice {
	runes := []rune(page.Content)
	total := len(runes)
	if maxChars <= 0 {
		if offset <= 0 {
			return pageSlice{Content: page.Content}
		}
		maxChars = total
	}
	if maxChars > MaxPagingMaxChars {
		maxChars = MaxPagingMaxChars
	}
	if offset < 0 {
		offset = 0
	}
	if offset > total {
		// A caller paging past the end has nothing left to read, and an empty answer
		// says so: inventing text or repeating the last range would hide that.
		offset = total
	}
	end := offset + maxChars
	if end > total {
		end = total
	}
	shown := string(runes[offset:end])
	if end >= total {
		return pageSlice{Content: shown}
	}
	return pageSlice{Content: shown + "\n\n" + pageTruncationFooter(runes, offset, end)}
}

// pageTruncationFooter names the range the answer shows, the length of the whole
// page, the offset that continues it, and one offset per heading, so a caller
// that wants another part of the page asks for it by offset instead of fetching
// the URL again.
//
// The offsets are counted in runes from the start of the page, which is the unit
// offset is expressed in, and they are offsets into the whole page rather than
// into the slice: a heading the slice does not reach is still a place the caller
// can go.
func pageTruncationFooter(runes []rune, offset, end int) string {
	percent := 0
	if len(runes) > 0 {
		percent = end * 100 / len(runes)
	}
	var out strings.Builder
	out.WriteString("[TRUNCATED: showing chars ")
	out.WriteString(strconv.Itoa(offset))
	out.WriteString("..")
	out.WriteString(strconv.Itoa(end))
	out.WriteString(" of ")
	out.WriteString(strconv.Itoa(len(runes)))
	out.WriteString(" (")
	out.WriteString(strconv.Itoa(percent))
	out.WriteString("%). Remaining: ")
	out.WriteString(strconv.Itoa(len(runes) - end))
	out.WriteString(" chars.]")
	out.WriteString("\n\nNext: call web_fetch again with the same url and offset=")
	out.WriteString(strconv.Itoa(end))
	out.WriteString(" to read the rest of the page.")
	if outline := pageHeadingOutline(runes); outline != "" {
		out.WriteString("\n\nHeading outline (offset | heading):\n")
		out.WriteString(outline)
	}
	return out.String()
}

// pageHeadingOutline writes one line per heading, in the order the headings
// appear, each naming the offset it starts at.
//
// A level-1 heading is left out: on a fetched page it is the document's own
// title, which is already the answer's title, so listing it spends a line naming
// a section that has no start of its own.
func pageHeadingOutline(runes []rune) string {
	headings := pageHeadings(runes)
	if len(headings) == 0 {
		return ""
	}
	var out strings.Builder
	for index, heading := range headings {
		if index == maxPagedHeadings {
			out.WriteString("- … ")
			out.WriteString(strconv.Itoa(len(headings) - maxPagedHeadings))
			out.WriteString(" more headings\n")
			break
		}
		out.WriteString("- offset=")
		out.WriteString(strconv.Itoa(heading.offset))
		out.WriteString(" | ")
		out.WriteString(heading.text)
		out.WriteString("\n")
	}
	return strings.TrimRight(out.String(), "\n")
}

// pagedHeading is one outline entry: the rune offset the heading starts at and
// the text it shows.
type pagedHeading struct {
	offset int
	text   string
}

// pageHeadings reads the ATX headings out of the markdown the extractor wrote.
//
// The extractor writes one heading per line as `## text`, so the scan is over
// lines rather than over a markdown parser. A `#` inside a fenced code block is
// a comment in the page's own code rather than a section of the page, so it is
// skipped. The setext form is not read because the extractor never writes it.
func pageHeadings(runes []rune) []pagedHeading {
	headings := make([]pagedHeading, 0, 8)
	fence := ""
	offset := 0
	lineStart := 0
	for lineStart <= len(runes) {
		lineEnd := lineStart
		for lineEnd < len(runes) && runes[lineEnd] != '\n' {
			lineEnd++
		}
		line := string(runes[lineStart:lineEnd])
		trimmed := strings.TrimSpace(line)
		if marker := localFenceMarker(trimmed); marker != "" {
			switch {
			case fence == "":
				fence = marker
			case marker == fence:
				fence = ""
			}
		} else if fence == "" {
			if level, text, ok := localATXHeading(trimmed); ok && level > 1 {
				headings = append(headings, pagedHeading{
					offset: offset + localHeadingIndent(line), text: text,
				})
			}
		}
		offset += utf8.RuneCountInString(line) + 1
		lineStart = lineEnd + 1
	}
	return headings
}

// localHeadingIndent counts the spaces a heading line carries before its first
// marker, so the offset names the marker rather than the line's start. The
// extractor writes headings at column zero, where the two are the same offset.
func localHeadingIndent(line string) int {
	return len(line) - len(strings.TrimLeft(line, " \t"))
}

// localATXHeading reads one line as an ATX heading, returning its level and text.
// A heading needs the space after its marker, which is what tells the `#include`
// of a code sample apart from a heading. A closing run of markers is dropped, and
// a heading left with no text is not one.
func localATXHeading(line string) (int, string, bool) {
	level := 0
	for level < len(line) && line[level] == '#' {
		level++
	}
	if level == 0 || level > 6 {
		return 0, "", false
	}
	if level == len(line) || (line[level] != ' ' && line[level] != '\t') {
		return 0, "", false
	}
	text := strings.TrimSpace(strings.TrimRight(strings.TrimSpace(line[level:]), "#"))
	if text == "" {
		return 0, "", false
	}
	return level, text, true
}

// localFenceMarker reports the fence a line opens or closes, so a heading inside
// a fenced code block is skipped. A fence is three or more backticks or tildes;
// the marker is returned whole, because a fence closes only on the same character
// with at least the same length.
func localFenceMarker(line string) string {
	if len(line) < 3 {
		return ""
	}
	character := line[0]
	if character != '`' && character != '~' {
		return ""
	}
	length := 0
	for length < len(line) && line[length] == character {
		length++
	}
	if length < 3 {
		return ""
	}
	return line[:length]
}
