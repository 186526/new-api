package request

import (
	"strconv"
	"strings"
	"unicode/utf8"
)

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
	// Meta describes the range the content holds, so a caller that reads the
	// result as data does not parse the footer.
	Meta FetchMeta
}

// SlicePage answers offset..offset+max_chars of an extracted page. The title
// travels in the same document as the text and the page writes it, so it is
// clamped to maxPagedTitleChars. A caller that holds no title passes "".
//
// It is the request layer's own slice, exported so a caller that holds a page
// already rendered into its contract cuts it the same way the local fetcher does.
// A page handed in this way carries no outline mode, which is the heading outline
// every page got before source files had one.
func SlicePage(title, content string, offset, maxChars int) PagedPage {
	return SlicePageOn(SurfaceHTTP, title, content, offset, maxChars)
}

// SlicePageOn is SlicePage for a caller that knows which interface it serves: the
// footer says what a continuation costs there. A surface that is not one of the
// three reads as an HTTP caller, whose answer is its own request.
func SlicePageOn(surface Surface, title, content string, offset, maxChars int) PagedPage {
	return pagedPage(localPage{Title: title, Content: content}, pagingRange{
		offset: offset, maxChars: maxChars, surface: surface,
	})
}

// SliceTitledSourcePageOn answers one range of a source page that a renderer wrote
// a markdown title over, as the Moonshot route's renderer does. The outline is read
// over the file the title was written over, and its ranges are moved past the
// title, so the footer names declarations the caller can reach with the offsets it
// holds.
func SliceTitledSourcePageOn(surface Surface, body, title string, offset, maxChars int, language string) PagedPage {
	block := titledSourceOutline(body, title, language)
	return pagedPage(localPage{Content: body, Outline: localOutlineCode, Language: language}, pagingRange{
		offset: offset, maxChars: maxChars, surface: surface, outline: &block,
	})
}

// pagingRange is the range one answer asks for and the interface that asked for
// it. The surface decides what the footer tells the caller a continuation costs.
type pagingRange struct {
	offset   int
	maxChars int
	surface  Surface
	// outline is the block the answer ends with when the caller already built it
	// over the text it holds, as a route does for a page it titled itself. A nil
	// outline is built from the page.
	outline *localOutlineBlock
}

// pagedPage slices one extracted page for the range a caller asked for. The page
// is what the cache holds in full; the slice is made here, after the cache
// lookup, so turning a page never reads the source again.
//
// A max_chars of zero is no request at all: the whole page is returned exactly
// as the extractor wrote it, which is what every caller that predates paging
// receives. Paging is asked for by naming max_chars, or by naming an offset.
func pagedPage(page localPage, bounds pagingRange) PagedPage {
	offset, maxChars := bounds.offset, bounds.maxChars
	if offset <= 0 && maxChars <= 0 {
		return PagedPage{
			Title:   page.Title,
			Content: page.Content,
			Meta:    FetchMeta{Title: page.Title, TotalChars: len([]rune(page.Content))},
		}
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
	// The outline is built once and measured as the text it will be written as.
	// It is the same block whichever range this answer holds, so a caller reading
	// on by offset keeps the map it used to choose that offset.
	var outline string
	var entries []OutlineEntry
	if bounds.outline != nil {
		outline, entries = bounds.outline.Text, bounds.outline.Entries
	} else {
		outline, entries = buildPageOutline(page, runes)
	}
	// An outline keeps its place on the answer that starts the document, because
	// reading declarations and sections by offset is what it is for. A later range
	// is a caller that already holds the map, so the answer is that range alone.
	tail := ""
	if outline != "" && offset == 0 {
		tail = outline
	}
	// The truncation footer carries the outline only on the range that starts the
	// document: a later range is a caller that already holds the map, and repeating
	// it there spent up to 8 KiB of every page on a block the caller read.
	end = pagedAnswerEnd(runes, tail, offset, end, bounds.surface)
	meta := FetchMeta{Title: title, TotalChars: total, Truncated: end < total}
	if offset == 0 {
		meta.Outline = entries
	}
	if meta.Truncated {
		meta.NextOffset = end
	}
	if end >= total {
		// The range reaches the end of the page: there is no rest to name, so the
		// answer is the page's own text and, on the range that starts it, its outline.
		content := string(runes[offset:end])
		if tail != "" {
			content += "\n\n" + tail
		}
		return PagedPage{Title: title, Content: content, Meta: meta}
	}
	shown := string(runes[offset:end])
	return PagedPage{
		Title:   title,
		Content: shown + "\n\n" + pageTruncationFooter(runes, tail, offset, end, bounds.surface),
		Meta:    meta,
	}
}

// localCodeOutlineEntries writes a source file's outline as data and as text. It
// is the one place a code outline is cut to the byte budget, so a footer and a
// caller reading the answer as data name the same declarations.
func localCodeOutline(page localPage, content string) localOutlineBlock {
	outline, ok := buildLocalOutline(content, page.Language)
	if !ok {
		return localOutlineBlock{}
	}
	return buildLocalOutlineBlock(outline, newLocalLineOffsets(content), 0)
}

// localHeadingEntries writes the heading outline as data, leaving out the
// level-1 heading the footer leaves out.
func localHeadingEntries(headings []pagedHeading) []OutlineEntry {
	if len(headings) == 0 {
		return nil
	}
	entries := make([]OutlineEntry, 0, min(len(headings), maxPagedHeadings))
	for index, heading := range headings {
		if index == maxPagedHeadings {
			break
		}
		entries = append(entries, OutlineEntry{
			Kind: "heading", Name: clipText(heading.text, maxPagedHeadingChars), Offset: heading.offset,
		})
	}
	return entries
}

// buildPageOutline writes the block a footer carries after its range: a source
// file's declarations, a page's headings, or nothing, and returns the same block
// as data.
//
// A source file's outline names the character range of every declaration, so a
// caller reads one function by passing the range rather than paging to it. A page
// that is neither markup nor markdown gets no outline at all: its `#` lines are
// the document's text, and listing them invented a table of contents of comments.
func buildPageOutline(page localPage, runes []rune) (string, []OutlineEntry) {
	switch page.outlineMode() {
	case localOutlineCode:
		block := localCodeOutline(page, string(runes))
		return block.Text, block.Entries
	case localOutlineHeadings:
		headings := pageHeadings(runes)
		if len(headings) == 0 {
			return "", nil
		}
		return "Heading outline (offset | heading):\n" + pageHeadingOutline(headings), localHeadingEntries(headings)
	}
	return "", nil
}

// outlineMode is what this page's footer maps. A page with no mode recorded is
// one every caller gets from SlicePage, which has always written headings.
func (page localPage) outlineMode() localOutlineMode {
	if page.Outline == "" {
		return localOutlineHeadings
	}
	return page.Outline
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
//
// outline is the block the answer ends with, which is the outline on the range
// that starts the document and nothing on a later one; the measure is the same
// whether the range reaches the end of the page or not.
func pagedAnswerEnd(runes []rune, outline string, offset, end int, surface Surface) int {
	total := len(runes)
	// Each pass shrinks the range and re-measures the footer for the range it chose,
	// so the digits the footer names are the ones it will carry. Two passes are
	// ordinary; the bound is here because each pass is a scan of the range and a
	// page is at most localExtractMaxChars long.
	for pass := 0; end > offset && pass < 4; pass++ {
		footer := ""
		if end < total {
			footer = "\n\n" + pageTruncationFooter(runes, outline, offset, end, surface)
		} else if outline != "" {
			footer = "\n\n" + outline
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
// page, the offset that continues it, and the outline block, so a caller that
// wants another part of the page asks for it by offset instead of fetching the
// URL again.
//
// The outline is handed in already written: it is the same block for every range
// of one document, and building it per range would rescan the page each time a
// caller read on. Its offsets are counted in runes from the start of the page,
// which is the unit offset is expressed in, and they name places in the whole page
// rather than in the slice, so a section the slice does not reach is still a place
// the caller can go.
//
// The Next line names what a continuation costs on the surface the caller reached
// the tool through. The injected loop of a chat request answers a range of a
// document it already read without taking a tool call slot and without charging
// it again; an MCP call and an HTTP call are each their own request, so telling
// them otherwise would be false.
func pageTruncationFooter(runes []rune, outline string, offset, end int, surface Surface) string {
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
	out.WriteString("\n\nNext: ")
	out.WriteString(continuationAdvice(surface, end))
	if outline != "" {
		out.WriteString("\n\n")
		out.WriteString(outline)
	}
	return out.String()
}

// continuationAdvice is how one surface's footer tells the caller to read on.
func continuationAdvice(surface Surface, next int) string {
	offset := strconv.Itoa(next)
	switch surface {
	case SurfaceInjected:
		return "call web_fetch again with the same url and offset=" + offset +
			" to read the rest of the page. Reading on in the same document this way is a continuation, not a new call: it takes no server tool call slot and is not charged again."
	case SurfaceMCP:
		return "call web_fetch again with the same url and offset=" + offset + " to read the rest of the page."
	case SurfaceMoonshot:
		// This client writes no offset member: its body carries the URL, and the
		// range travels in the fragment.
		return "call the fetch again with the same url plus #offset=" + offset + "&max_chars=N to read the rest of the page."
	}
	return "call the fetch again with the same url and offset=" + offset + " to read the rest of the page."
}
