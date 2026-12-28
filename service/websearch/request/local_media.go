package request

import (
	"strings"
)

// Generic download types need a text sniff before they can be served.
func localGenericMediaType(mediaType string) bool {
	switch mediaType {
	case "application/octet-stream", "application/download", "application/unknown", "binary/octet-stream":
		return true
	}
	return false
}

// localMediaKind is how the extractor reads a body: as markup to parse, or as
// the document's own text.
type localMediaKind int

const (
	// localMediaUnknown is a body the extractor cannot read, such as an image or a
	// PDF.
	localMediaUnknown localMediaKind = iota
	localMediaHTML
	localMediaText
)

// localTextMediaTypes are the media types whose body is the document's text. A
// document served as JSON, XML, a feed, a CSV export or a YAML file is the page
// itself, and answering that the type is unsupported told a reader the URL had no
// readable content when the whole document was there.
var localTextMediaTypes = map[string]bool{
	"text/plain": true, "text/markdown": true, "text/x-markdown": true,
	"application/json": true, "text/json": true,
	"application/xml": true, "text/xml": true,
	"application/rss+xml": true, "application/atom+xml": true,
	"application/x-yaml": true, "application/yaml": true,
	"text/yaml": true, "text/x-yaml": true,
	"text/csv": true, "text/tab-separated-values": true,
	"text/css": true, "text/x-ruby": true,
	"text/x-sql": true, "application/sql": true, "text/x-lua": true,
	"text/x-perl": true, "text/x-diff": true, "text/x-patch": true,
	"application/toml": true, "text/toml": true,
	"application/graphql": true, "application/x-tex": true, "application/x-latex": true,
}

var localSourceMediaTypes = map[string]string{
	"text/typescript": "typescript", "application/typescript": "typescript",
	"text/javascript": "javascript", "application/javascript": "javascript",
	"application/x-javascript": "javascript", "text/ecmascript": "javascript", "application/ecmascript": "javascript",
	"text/x-go": "go", "text/x-python": "python", "text/x-rust": "rust", "text/x-java": "java",
	"text/x-c": "c", "text/x-c++": "cpp", "text/x-csharp": "csharp", "text/x-php": "php", "application/x-httpd-php": "php",
	"application/x-sh": "shell", "text/x-sh": "shell", "application/x-shellscript": "shell", "text/x-shellscript": "shell",
	"text/x-swift": "swift", "text/x-kotlin": "kotlin", "text/x-scala": "scala",
}

// localMediaKindOf reports how a body of the media type is read. An empty type is
// HTML: a page that names none is served by a server that left the header to Go's
// sniffing, and every such page is markup.
func localMediaKindOf(mediaType string) localMediaKind {
	switch {
	case mediaType == "text/html" || mediaType == "application/xhtml+xml" || mediaType == "":
		return localMediaHTML
	case localTextMediaTypes[mediaType] || localSourceMediaTypes[mediaType] != "":
		return localMediaText
	// The same documents served under a +json, +xml or +yaml suffix are read the
	// same way; the suffix is the type's own statement that it is a structured
	// document rather than an image or an archive. An API description served as
	// application/openapi+yaml is the document a reader asked for.
	case strings.HasSuffix(mediaType, "+json"), strings.HasSuffix(mediaType, "+xml"),
		strings.HasSuffix(mediaType, "+yaml"), strings.HasSuffix(mediaType, "+yml"):
		return localMediaText
	}
	return localMediaUnknown
}
