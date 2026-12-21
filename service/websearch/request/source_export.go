package request

import "strings"

// The relay layer answers two fetch routes of its own, and both need the same two
// facts the in-process fetcher uses: the language a source file is written in, and
// the outline that names its declarations. They are exported here, beside the
// scanner, so a route does not have to reach into the package's own names.

// LanguageOf names the source language of a fetch address, or "" when the address
// names no file the outline scanner reads.
func LanguageOf(target string) string {
	return localSourceLanguage(target)
}

// RenderSourceOutline writes the outline of a source file, or "" when the text is
// not one. Its offsets and line numbers are counted over content, which must be
// the text the caller holds, not the file as the server stored it.
func RenderSourceOutline(content, language string) string {
	outline, ok := buildLocalOutline(content, language)
	if !ok {
		return ""
	}
	return renderLocalCodeOutline(outline, newLocalLineOffsets(content))
}

// RenderTitledSourceOutline writes the outline of a source file that a renderer
// wrote a markdown title over, as the Moonshot route's renderer does. The scan and
// the offsets are titledSourceOutline's; this is the text form of it.
func RenderTitledSourceOutline(body, title, language string) string {
	return titledSourceOutline(body, title, language).Text
}

// titledSourceOutline reads the declarations of a page a renderer titled.
//
// The title is the renderer's, not the file's: `# server.go` is a heading in the
// answer and no line of Go, so scanning the annotated page as source counts lines
// that do not exist and, when the name holds a brace or a quote, leaves a block
// open that swallows the file. The scan is made over the file alone, and every
// character range is moved past the title so an offset names the same declaration
// whether it is read from the outline or from the answer. A body the title was not
// written over — the page already opened with a heading of its own — is scanned as
// it is.
func titledSourceOutline(body, title, language string) localOutlineBlock {
	file := strings.TrimPrefix(body, titledPagePrefix(title))
	outline, ok := buildLocalOutline(file, language)
	if !ok {
		return localOutlineBlock{}
	}
	return buildLocalOutlineBlock(outline, newLocalLineOffsets(file), len([]rune(body))-len([]rune(file)))
}

// titledPagePrefix is the title a renderer writes over a page: the level-1 heading
// and the blank line after it. It is "" when the page already opens with a heading,
// which is the case the renderer leaves alone.
func titledPagePrefix(title string) string {
	title = strings.TrimSpace(title)
	if title == "" {
		return ""
	}
	return "# " + title + "\n\n"
}
