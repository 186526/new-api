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

// maxPagedOutlineBytes bounds the outline as encoded bytes. The body budget is
// what is left after the footer, and an outline is a map of the page rather than
// the part of it the caller reads, so it stops well before it could starve the
// text: a page of very long headings would otherwise push the body out of the
// answer it is meant to describe.
const maxPagedOutlineBytes = 8 << 10

// maxPagedHeadingChars bounds one outline line's heading text, so one heading
// written as a paragraph cannot fill the outline by itself.
const maxPagedHeadingChars = 100

// pageHeadingOutline writes one line per heading, in the order the headings
// appear, each naming the offset it starts at.
//
// A level-1 heading is left out: on a fetched page it is the document's own
// title, which is already the answer's title, so listing it spends a line naming
// a section that has no start of its own.
func pageHeadingOutline(headings []pagedHeading) string {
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
		line := "- offset=" + strconv.Itoa(heading.offset) + " | " + clipText(heading.text, maxPagedHeadingChars) + "\n"
		if out.Len()+len(line) > maxPagedOutlineBytes {
			out.WriteString("- … ")
			out.WriteString(strconv.Itoa(len(headings) - index))
			out.WriteString(" more headings\n")
			break
		}
		out.WriteString(line)
	}
	return strings.TrimRight(out.String(), "\n")
}

// clipText shortens text to maxChars characters, marking the cut with an ellipsis
// so the answer does not read as the text's whole value.
func clipText(text string, maxChars int) string {
	if utf8.RuneCountInString(text) <= maxChars {
		return text
	}
	return string([]rune(text)[:maxChars-1]) + "…"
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
		if marker, standalone := localFenceMarker(trimmed); marker != "" {
			switch {
			case fence == "":
				fence = marker
			case standalone && marker[0] == fence[0] && len(marker) >= len(fence):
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
// of a code sample apart from a heading. A closing run of markers is dropped only
// when whitespace separates it from the heading's text, because `C#` is a name
// rather than a heading that closes with a marker; a heading left with no text is
// not one.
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
	text := strings.TrimSpace(line[level:])
	if closing := strings.TrimRight(text, "#"); closing != text &&
		(closing == "" || strings.HasSuffix(closing, " ") || strings.HasSuffix(closing, "\t")) {
		text = strings.TrimSpace(closing)
	}
	if text == "" {
		return 0, "", false
	}
	return level, text, true
}

// localFenceMarker reports the fence a line opens or closes, so a heading inside
// a fenced code block is skipped, and whether that line is only the marker run.
//
// A fence is three or more backticks or tildes at the start of a line. The
// marker is returned whole, because a fence closes only on the same character
// with at least the same length.
//
// Only a line that is the run alone closes a fence: CommonMark reads an opening
// fence's trailing text as its info string (` ```python `), and every line of the
// block until a bare run is content. Reporting such a line as a close cut a code
// sample short, so a `## ` line inside it was listed as a section and every real
// heading after it was lost.
func localFenceMarker(line string) (marker string, standalone bool) {
	if len(line) < 3 {
		return "", false
	}
	character := line[0]
	if character != '`' && character != '~' {
		return "", false
	}
	length := 0
	for length < len(line) && line[length] == character {
		length++
	}
	if length < 3 {
		return "", false
	}
	return line[:length], length == len(line)
}
