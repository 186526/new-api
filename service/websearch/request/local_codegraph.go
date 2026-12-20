package request

import (
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// The code outline turns a fetched source file into a map of its declarations,
// each with the character range it occupies in the answer's own text. A caller
// reads one declaration by asking for that range, which is the same `offset` and
// `max_chars` any page is read with: the outline and the range are counted in the
// one coordinate system a fetch answers in. The entry also states the line the
// declaration starts on, as a reader's landmark; the line never decides a read.
//
// It exists because a source file is read by declaration rather than by page. A
// 150,000-character file is six ranges read in order, and the function a reader
// wants is rarely the first one; an outline in the footer costs part of one
// answer's budget and saves every range before the wanted declaration.

// localSymbol is one declaration of a source file: what kind of thing it is, its
// name, the line range it occupies, and how deeply it nests (a method inside a
// class or an impl block). The line range is what the character range is computed
// from; StartLine is also printed as a landmark.
type localSymbol struct {
	Kind      string
	Name      string
	Depth     int
	StartLine int
	EndLine   int
}

// localOutline is a source file read as declarations.
type localOutline struct {
	Language string
	Lines    int
	Chars    int
	Symbols  []localSymbol
}

const (
	// maxCodeOutlineSymbols bounds the outline. A file with more declarations than
	// this is read as a page: the outline of a large generated file would spend the
	// answer's whole budget naming a list rather than showing the code.
	maxCodeOutlineSymbols = 80
	// maxCodeOutlineBytes bounds the outline as encoded bytes, for the same reason
	// the heading outline is bounded: it is a map of the document, not the part of
	// it the caller reads.
	maxCodeOutlineBytes = 8 << 10
	// maxCodeOutlineNameChars bounds one symbol's name, so a declaration written as
	// one long line cannot fill the outline by itself.
	maxCodeOutlineNameChars = 100
)

// buildLocalOutline reads a source file's declarations. A file the scanner finds
// nothing in answers no outline, and the caller writes no outline at all rather
// than an empty one.
func buildLocalOutline(content, language string) (localOutline, bool) {
	if strings.TrimSpace(content) == "" || language == "" {
		return localOutline{}, false
	}
	symbols := localScannedSymbols(content, language)
	if len(symbols) == 0 {
		return localOutline{}, false
	}
	lineCount := strings.Count(content, "\n") + 1
	for index := range symbols {
		symbols[index] = localClampSymbol(symbols[index], lineCount)
	}
	sort.SliceStable(symbols, func(first, second int) bool {
		return symbols[first].StartLine < symbols[second].StartLine
	})
	return localOutline{
		Language: language,
		Lines:    lineCount,
		Chars:    utf8.RuneCountInString(content),
		Symbols:  symbols,
	}, true
}

// localClampSymbol keeps a symbol's line range inside the document, which a
// declaration running past a body cut at the read limit would otherwise leave
// outside it.
func localClampSymbol(symbol localSymbol, lines int) localSymbol {
	if symbol.StartLine < 1 {
		symbol.StartLine = 1
	}
	if symbol.StartLine > lines {
		symbol.StartLine = lines
	}
	if symbol.EndLine < symbol.StartLine {
		symbol.EndLine = symbol.StartLine
	}
	if symbol.EndLine > lines {
		symbol.EndLine = lines
	}
	return symbol
}

// localLineOffsets maps a line number to the character offset the line begins
// at. The outline states a range in characters because that is what offset and
// max_chars are counted in, and the scanner reasons in lines because that is how
// a source file is laid out; this is the one place the two meet.
type localLineOffsets struct {
	// starts[0] is 0, starts[k] is the character offset line k+1 begins at, and the
	// last entry is the offset one past the document.
	starts []int
}

func newLocalLineOffsets(content string) localLineOffsets {
	starts := []int{0}
	offset := 0
	for _, character := range content {
		offset++
		if character == '\n' {
			starts = append(starts, offset)
		}
	}
	return localLineOffsets{starts: append(starts, offset)}
}

// start reports the character offset a line begins at, counting from one.
func (offsets localLineOffsets) start(line int) int {
	if line <= 1 {
		return 0
	}
	if line-1 < len(offsets.starts) {
		return offsets.starts[line-1]
	}
	return offsets.starts[len(offsets.starts)-1]
}

// span reports the characters between two lines, the end line included.
func (offsets localLineOffsets) span(startLine, endLine int) (offset, length int) {
	begin := offsets.start(startLine)
	end := offsets.start(endLine + 1)
	if end < begin {
		end = begin
	}
	return begin, end - begin
}

// renderLocalCodeOutline writes the outline as the footer block a paged source
// answer carries. Every symbol names its own character range, so the caller reads
// one declaration by passing that offset and length instead of paging through the
// file. The starting line is printed beside it as a landmark for a human reader;
// a read is always made by offset, never by line.
func renderLocalCodeOutline(outline localOutline, offsets localLineOffsets) string {
	if len(outline.Symbols) == 0 {
		return ""
	}
	var out strings.Builder
	out.WriteString("Code outline (")
	out.WriteString(outline.Language)
	out.WriteString(", ")
	out.WriteString(strconv.Itoa(outline.Lines))
	out.WriteString(" lines, ")
	out.WriteString(strconv.Itoa(outline.Chars))
	out.WriteString(" chars). line is a landmark only: read one with offset and max_chars.\n")
	for index, symbol := range outline.Symbols {
		if index == maxCodeOutlineSymbols {
			out.WriteString("- … ")
			out.WriteString(strconv.Itoa(len(outline.Symbols) - index))
			out.WriteString(" more declarations\n")
			break
		}
		offset, length := offsets.span(symbol.StartLine, symbol.EndLine)
		line := strings.Repeat("  ", symbol.Depth) + "- " + symbol.Kind
		if name := clipText(symbol.Name, maxCodeOutlineNameChars); name != "" {
			line += " " + name
		}
		line += " | line=" + strconv.Itoa(symbol.StartLine) +
			" offset=" + strconv.Itoa(offset) + " len=" + strconv.Itoa(length) + "\n"
		if out.Len()+len(line) > maxCodeOutlineBytes {
			out.WriteString("- … ")
			out.WriteString(strconv.Itoa(len(outline.Symbols) - index))
			out.WriteString(" more declarations\n")
			break
		}
		out.WriteString(line)
	}
	return strings.TrimRight(out.String(), "\n")
}
