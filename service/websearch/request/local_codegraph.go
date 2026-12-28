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
	return buildLocalOutlineBlock(outline, offsets, 0).Text
}

// localOutlineBlock is one source file's outline in the two forms an answer carries
// it: the block of text a footer appends, and the same declarations as data. Both
// are cut by the same limits in the same pass, so the footer and a caller reading
// the answer as data name the same declarations.
type localOutlineBlock struct {
	Text    string
	Entries []OutlineEntry
}

// buildLocalOutlineBlock renders one declaration per line and collects the same
// declarations as entries.
//
// offsetShift moves every character range past text a renderer wrote over the file,
// which is how a route that titles a page keeps an offset usable against the answer
// it hands back. The line numbers stay the file's own, since the text written over
// it is no line of the file.
func buildLocalOutlineBlock(outline localOutline, offsets localLineOffsets, offsetShift int) localOutlineBlock {
	if len(outline.Symbols) == 0 {
		return localOutlineBlock{}
	}
	var out strings.Builder
	out.WriteString("Code outline (")
	out.WriteString(outline.Language)
	out.WriteString(", ")
	out.WriteString(strconv.Itoa(outline.Lines))
	out.WriteString(" lines, ")
	out.WriteString(strconv.Itoa(outline.Chars))
	out.WriteString(" chars). line is a landmark only: read one with offset and max_chars.\n")
	block := localOutlineBlock{}
	for index, symbol := range outline.Symbols {
		if index == maxCodeOutlineSymbols {
			out.WriteString(moreDeclarations(len(outline.Symbols) - index))
			break
		}
		offset, length := offsets.span(symbol.StartLine, symbol.EndLine)
		name := clipText(symbol.Name, maxCodeOutlineNameChars)
		line := strings.Repeat("  ", symbol.Depth) + "- " + symbol.Kind
		if name != "" {
			line += " " + name
		}
		line += " | line=" + strconv.Itoa(symbol.StartLine) +
			" offset=" + strconv.Itoa(offset+offsetShift) + " len=" + strconv.Itoa(length) + "\n"
		size := out.Len() + len(line)
		if remaining := len(outline.Symbols) - index - 1; remaining > 0 {
			size += len(moreDeclarations(remaining))
		}
		if size > maxCodeOutlineBytes {
			out.WriteString(moreDeclarations(len(outline.Symbols) - index))
			break
		}
		out.WriteString(line)
		block.Entries = append(block.Entries, OutlineEntry{
			Kind: symbol.Kind, Name: name, Line: symbol.StartLine,
			Offset: offset + offsetShift, Length: length,
		})
	}
	block.Text = strings.TrimRight(out.String(), "\n")
	return block
}

// moreDeclarations writes the line that stands for the declarations an outline
// left out, so a caller knows the map is incomplete.
func moreDeclarations(count int) string {
	return "- … " + strconv.Itoa(count) + " more declarations\n"
}
