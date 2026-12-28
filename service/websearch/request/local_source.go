package request

import (
	"net/url"
	"path"
	"strings"
)

// File extensions take precedence over interpreter and media-type hints.
var localSourceLanguages = map[string]string{
	".go": "go",
	".ts": "typescript", ".tsx": "typescript", ".mts": "typescript", ".cts": "typescript",
	".js": "javascript", ".jsx": "javascript", ".mjs": "javascript", ".cjs": "javascript",
	".py": "python", ".pyi": "python",
	".rs":   "rust",
	".java": "java", ".kt": "kotlin", ".kts": "kotlin",
	".c": "c", ".h": "c", ".cc": "cpp", ".cpp": "cpp", ".cxx": "cpp", ".hpp": "cpp", ".hh": "cpp",
	".cs": "csharp", ".php": "php",
	".sh": "shell", ".bash": "shell", ".zsh": "shell", ".fish": "shell",
	".swift": "swift", ".scala": "scala", ".dart": "dart",
}

// localMarkdownExtensions name text whose own headings are its sections.
var localMarkdownExtensions = map[string]bool{".md": true, ".markdown": true}

// localOutlineMode is what a fetched document's footer maps: its headings, its
// declarations, or nothing.
type localOutlineMode string

const (
	// localOutlineHeadings is a document whose markdown headings are its sections,
	// which is an extracted page and a markdown file.
	localOutlineHeadings localOutlineMode = "headings"
	// localOutlineCode is a source file, whose declarations a caller reads by the
	// character range the outline names.
	localOutlineCode localOutlineMode = "code"
	// localOutlineNone is text whose lines are neither sections nor declarations: a
	// CSV export, a JSON body, a plain-text paste. A `#` at the start of such a
	// line is the document's own text, and listing it as a section invented a table
	// of contents of comments.
	localOutlineNone localOutlineMode = "none"
)

// localSourceExtension reads the lower-case extension of the last path segment.
// An address with a trailing slash names a directory.
func localSourceExtension(rawPath string) string {
	return strings.ToLower(path.Ext(rawPath))
}

// localSourceLanguageOf reads the language of the document a fetch answered.
func localSourceLanguageOf(target *url.URL) string {
	if target == nil {
		return ""
	}
	return localSourceLanguages[localSourceExtension(target.Path)]
}

// localSourceLanguage reads the language out of a fetch address. The extension of
// the last path segment is the whole rule: a query string or an anchor names no
// file, and a directory-shaped address names no file.
func localSourceLanguage(target string) string {
	finalURL, err := url.Parse(strings.TrimSpace(target))
	if err != nil {
		return ""
	}
	return localSourceLanguageOf(finalURL)
}

// localTextAddress is the address that names the document: the one the redirect
// finished at, unless that address carries no extension and the one asked for
// does. A redirect to an object store's signed link has no file name in it, and
// the extension of the address asked for is then the only statement of what the
// file is.
func localTextAddress(requested, finalURL *url.URL) *url.URL {
	if finalURL != nil && localSourceExtension(finalURL.Path) != "" {
		return finalURL
	}
	if requested != nil && localSourceExtension(requested.Path) != "" {
		return requested
	}
	if finalURL != nil {
		return finalURL
	}
	return requested
}

// File classification is stored alongside the text so a cache hit needs no
// response headers or viewer markup to reconstruct it.
func (view localFileView) filePage(mediaType string) localPage {
	page := localPage{Title: view.name, Content: capLocalText(view.source), Outline: localOutlineNone}
	extension := localSourceExtension(view.name)
	page.Language = localSourceLanguages[extension]
	if page.Language == "" {
		if localMarkdownExtensions[extension] || mediaType == "text/markdown" || mediaType == "text/x-markdown" {
			page.Outline = localOutlineHeadings
			return page
		}
		if extension == "" {
			page.Language = localFileLanguage(view, mediaType)
		}
	}
	if page.Language != "" {
		page.Outline = localOutlineCode
	}
	return page
}

func localFileLanguage(view localFileView, mediaType string) string {
	if language := localSourceMediaTypes[mediaType]; language != "" {
		return language
	}
	if mediaType != "" && mediaType != "text/plain" && !localGenericMediaType(mediaType) {
		return ""
	}
	if language := localInterpreter(view.source); language != "" {
		return language
	}
	label := strings.ToLower(view.language)
	if _, known := localScanRuleTable[label]; known {
		return label
	}
	if label == "golang" {
		return "go"
	}
	return localSourceLanguages["."+label]
}

func localInterpreter(text string) string {
	if !strings.HasPrefix(text, "#!") {
		return ""
	}
	line, _, _ := strings.Cut(text[:min(len(text), localTextSniffBytes)], "\n")
	words := strings.Fields(line[2:])
	if len(words) == 0 {
		return ""
	}
	name := path.Base(words[0])
	if name == "env" {
		words = words[1:]
		if len(words) > 0 && words[0] == "-S" {
			words = words[1:]
		}
		for len(words) > 0 && strings.Contains(words[0], "=") {
			words = words[1:]
		}
		if len(words) == 0 {
			return ""
		}
		name = strings.Trim(path.Base(words[0]), `'"`)
	}
	if version, ok := strings.CutPrefix(name, "python"); ok && strings.Trim(version, "0123456789.") == "" {
		return "python"
	}
	switch name {
	case "sh", "bash", "dash", "zsh", "ksh", "ash", "fish":
		return "shell"
	case "node", "nodejs", "bun":
		return "javascript"
	case "ts-node", "tsx":
		return "typescript"
	case "pypy", "pypy3":
		return "python"
	case "php", "swift", "dart", "scala":
		return name
	}
	return ""
}

// localSourceTitle names a text fetch after its own file. A plain-text answer
// carries no <title> element, so the address is the only statement of what the
// document is: the last path segment, or the host when the address names no file.
// An address ending in a slash names a directory rather than a file, so it answers
// the host instead of the directory's name.
func localSourceTitle(target *url.URL) string {
	if target == nil {
		return ""
	}
	segment := target.Path
	if !strings.HasSuffix(segment, "/") {
		if index := strings.LastIndex(segment, "/"); index >= 0 {
			segment = segment[index+1:]
		}
		if name, err := url.PathUnescape(segment); err == nil && name != "" {
			return name
		}
	}
	return target.Hostname()
}

// localTextSniffBytes is how much of an untyped body decides whether it is text.
const localTextSniffBytes = 512

// localLooksLikeText reports whether an untyped body is a document rather than an
// archive. A server that names its file application/octet-stream still served the
// file, and a code host does that for several extensions; refusing it told the
// reader the URL held nothing readable.
//
// A NUL or a C0 control character is what a compressed or packed body starts
// with, and none of them appears in a document. The check reads bytes rather than
// decoding them, so it says nothing about the charset, which the decoder settles.
func localLooksLikeText(body []byte) bool {
	window := body
	if len(window) > localTextSniffBytes {
		window = window[:localTextSniffBytes]
	}
	for _, value := range window {
		switch {
		case value == 0:
			return false
		case value < 0x20 && value != '\n' && value != '\r' && value != '\t' && value != '\f':
			return false
		}
	}
	return true
}
