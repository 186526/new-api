package request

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
