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

// maxPagedTitleChars bounds the document title a paged answer carries. The title
// is a member of the same document as the body and the page writes it, so a page
// that names itself in a paragraph could spend the answer's whole budget before
// the first character of its text: measured, a 17,000-character <title> pushed a
// paged answer past the tool result limit and the footer was cut. The bound sits
// far above a real title — a search result shows about 60 characters, and the
// recorded corpus titles are all under 100 — so paging a normal page carries its
// title whole.
const maxPagedTitleChars = 512

// DefaultPagingMaxChars is how many characters of a page one paged answer asks
// for when the caller names an offset but no max_chars. It is a character count
// rather than a byte count because that is the unit offset is expressed in, so
// the answer's range is the one the caller can continue from.
//
// It is an upper bound, not a promise: maxPagedAnswerBytes trims the range when
// the characters it names would not fit the tool result budget in bytes. A page
// of CJK text spends about three bytes per character, so its default range holds
// fewer characters than an ASCII page's does, and the footer names the range the
// answer really carries.
const DefaultPagingMaxChars = 24_000

// MaxPagingMaxChars bounds one answer, so a caller cannot ask for the whole page
// back in one call and rebuild the problem paging exists to solve. The extracted
// page itself is capped at localExtractMaxChars, so this is never the reason a
// range is refused. A range this large on a page of multibyte text is trimmed to
// maxPagedAnswerBytes and the footer names what was shown, so the advertised
// maximum can never cut the footer off.
const MaxPagingMaxChars = localExtractMaxChars

// maxPagedAnswerBytes is what one paged answer may spend on the text it shows and
// its own truncation footer. Everything is counted as the JSON-encoded bytes it
// takes.
//
// The injected web_fetch result is cut by relay.limitToolResult at 64 KiB of
// serialized bytes, and that cut keeps the head of the content: a longer answer
// loses its truncation footer, its Next line and its heading outline, which is
// the one thing paging exists to keep. This budget leaves the remaining 17 KiB
// for the JSON envelope and the page title. It is counted in encoded bytes rather
// than runes because three bytes per character is ordinary for CJK text, and
// 24,000 characters of it encode as 72,002 bytes.
//
// The title is not subtracted here: maxPagedTitleChars clamps the title the page
// writes, and the widest a clamped title can encode is six bytes per character,
// which keeps it inside that 17 KiB with room to spare.
const maxPagedAnswerBytes = 47 << 10

// FetchDocumentAddress is the address a paged read identifies its document by. A
// bare #fragment is dropped because it names a place inside the same document:
// two anchors of one page are one page, and one page read in ranges is one
// document. The fetch cache keys on the same address, so a later range answers
// from the copy the first range read.
func FetchDocumentAddress(raw string) string {
	return localFetchTarget(raw)
}

// PagedPage is one answer's worth of a page: the range of its text, with the
// truncation footer when there is more to read, and the title, clamped to what
// the answer's byte budget leaves room for.
type PagedPage struct {
	Title   string
	Content string
}

// SlicePage answers offset..offset+max_chars of an extracted page. The title
// travels in the same document as the text and the page writes it, so it is
// clamped to maxPagedTitleChars. A caller that holds no title passes "".
//
// It is the request layer's own slice, exported so a caller that holds a page
// already rendered into its contract cuts it the same way the local fetcher does.
func SlicePage(title, content string, offset, maxChars int) PagedPage {
	return pagedPage(localPage{Title: title, Content: content}, offset, maxChars)
}

// pagedPage slices one extracted page for the range a caller asked for. The page
// is what the cache holds in full; the slice is made here, after the cache
// lookup, so turning a page never reads the source again.
//
// A max_chars of zero is no request at all: the whole page is returned exactly
// as the extractor wrote it, which is what every caller that predates paging
// receives. Paging is asked for by naming max_chars, or by naming an offset.
func pagedPage(page localPage, offset, maxChars int) PagedPage {
	if offset <= 0 && maxChars <= 0 {
		return PagedPage{Title: page.Title, Content: page.Content}
	}
	title := clipText(page.Title, maxPagedTitleChars)
	runes := []rune(page.Content)
	total := len(runes)
	if maxChars <= 0 {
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
	headings := pageHeadings(runes)
	end = pagedAnswerEnd(runes, headings, offset, end)
	if end >= total {
		// The range reaches the end of the page: there is no rest to name and no
		// outline to read, so the answer is the page's own text.
		return PagedPage{Title: title, Content: string(runes[offset:end])}
	}
	shown := string(runes[offset:end])
	return PagedPage{Title: title, Content: shown + "\n\n" + pageTruncationFooter(runes, headings, offset, end)}
}

// pagedAnswerEnd trims a range so the text it shows and its own footer fit
// maxPagedAnswerBytes. The range is what the caller asked for until its characters
// take more bytes than one answer has, which is the normal case on a page of CJK
// text: 24,000 characters of it encode as 72,002 bytes against a 64 KiB
// tool result budget.
//
// Trimming here rather than leaving it to the tool result limit is what keeps the
// footer: that limit keeps the head of the content, so a range too long for it
// loses the very part that says where the rest of the page is. The trimmed range
// ends before the page does, so the answer carries a footer naming what it showed
// and the offset that continues it.
//
// The title is not subtracted here because it is already clamped to
// maxPagedTitleChars, which keeps its encoded bytes well inside the 17 KiB this
// budget leaves over; TestPagingTitleCostFitsTheEnvelopeRemainder holds the two
// bounds together.
func pagedAnswerEnd(runes []rune, headings []pagedHeading, offset, end int) int {
	total := len(runes)
	// Each pass shrinks the range and re-measures the footer for the range it chose,
	// so the digits the footer names are the ones it will carry. Two passes are
	// ordinary; the bound is here because each pass is a scan of the range and a
	// page is at most localExtractMaxChars long.
	for pass := 0; end > offset && pass < 4; pass++ {
		footer := ""
		if end < total {
			footer = "\n\n" + pageTruncationFooter(runes, headings, offset, end)
		}
		budget := maxPagedAnswerBytes - jsonEncodedLen(footer)
		if budget < 0 {
			budget = 0
		}
		fit := offset + runesWithinEncodedBytes(runes[offset:end], budget)
		if fit >= end {
			return end
		}
		if fit <= offset {
			// A range that cannot hold even one character would leave the answer with
			// nothing to show, so it keeps that one character: the footer names the
			// range after it and the caller still moves forward.
			return offset + 1
		}
		end = fit
	}
	return end
}

// runesWithinEncodedBytes counts how many of the leading runes take no more than
// budget bytes once written into a JSON string, which is how the answer is
// measured downstream.
func runesWithinEncodedBytes(runes []rune, budget int) int {
	size := 0
	for index, character := range runes {
		size += jsonRuneLen(character)
		if size > budget {
			return index
		}
	}
	return len(runes)
}

// jsonEncodedLen is the length of text once encoding/json has written it as a
// string member, quotes and all. The answer's budget is measured this way because
// the layer that cuts an overlong answer measures it this way.
func jsonEncodedLen(text string) int {
	size := 2
	for _, character := range text {
		size += jsonRuneLen(character)
	}
	return size
}

// jsonRuneLen is how many bytes one character takes inside a JSON string: two for
// the characters that need escaping, six for a control character written as an
// escape, and the character's own encoding otherwise.
func jsonRuneLen(character rune) int {
	switch character {
	case '"', '\\', '\n', '\r', '\t':
		return 2
	}
	if character < 0x20 || character == '\u2028' || character == '\u2029' {
		return 6
	}
	if size := utf8.RuneLen(character); size > 0 {
		return size
	}
	// An invalid rune is written as the replacement character.
	return len("\uFFFD")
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
func pageTruncationFooter(runes []rune, headings []pagedHeading, offset, end int) string {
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
	out.WriteString(" to read the rest of the page. Reading on in the same document this way is a continuation, not a new call: it takes no server tool call slot and is not charged again.")
	if outline := pageHeadingOutline(headings); outline != "" {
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
