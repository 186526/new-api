package request

import (
	"strings"
)

// localUntypedBodyIsText reports whether a body whose header names a type the
// fetcher cannot read is still a document. It answers only for a type that makes
// no claim about the body's shape; a PDF, an image or an archive keeps its own
// answer.
func localUntypedBodyIsText(mediaType string, body []byte) bool {
	switch mediaType {
	case "application/octet-stream", "application/download", "application/unknown", "binary/octet-stream":
		return localLooksLikeText(body)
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
//
// A source file is served under its language's own type by several hosts and
// CDNs: unpkg answers text/typescript, jsDelivr answers application/javascript.
// Those are text, and refusing them told a reader a .d.ts had nothing in it.
var localTextMediaTypes = map[string]bool{
	"text/plain": true, "text/markdown": true, "text/x-markdown": true,
	"application/json": true, "text/json": true,
	"application/xml": true, "text/xml": true,
	"application/rss+xml": true, "application/atom+xml": true,
	"application/x-yaml": true, "application/yaml": true,
	"text/yaml": true, "text/x-yaml": true,
	"text/csv": true, "text/tab-separated-values": true,
	"text/typescript": true, "application/typescript": true,
	"text/javascript": true, "application/javascript": true,
	"application/x-javascript": true, "text/ecmascript": true,
	"application/ecmascript": true, "text/css": true,
	"text/x-go": true, "text/x-python": true, "text/x-rust": true,
	"text/x-java": true, "text/x-c": true, "text/x-c++": true,
	"text/x-csharp": true, "text/x-ruby": true, "text/x-php": true,
	"application/x-sh": true, "application/x-httpd-php": true,
	"text/x-sql": true, "application/sql": true, "text/x-swift": true,
	"text/x-kotlin": true, "text/x-scala": true, "text/x-lua": true,
	"text/x-perl": true, "text/x-diff": true, "text/x-patch": true,
	"application/toml": true, "text/toml": true,
	"application/graphql": true, "application/x-tex": true, "application/x-latex": true,
}

// localMediaKindOf reports how a body of the media type is read. An empty type is
// HTML: a page that names none is served by a server that left the header to Go's
// sniffing, and every such page is markup.
func localMediaKindOf(mediaType string) localMediaKind {
	switch {
	case mediaType == "text/html" || mediaType == "application/xhtml+xml" || mediaType == "":
		return localMediaHTML
	case localTextMediaTypes[mediaType]:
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
