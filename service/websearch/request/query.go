package request

import (
	"context"
	"net/http"

	"github.com/186526/new-api/service/websearch/abstract"
)

// Surface names the interface a caller reached the tool through. The three
// fetches share one contract and one pager, but what a continuation costs
// differs between them: a range read by the injected loop of a chat request
// takes no tool call slot and is not charged again, while an MCP call and an
// HTTP call are each their own request. The footer says what is true for the
// caller reading it, so the pager has to know which one it is writing for.
type Surface string

const (
	// SurfaceInjected is the web_fetch tool the relay loop injects into a chat
	// request.
	SurfaceInjected Surface = "injected"
	// SurfaceMCP is the web_fetch tool of the stateless /mcp endpoint.
	SurfaceMCP Surface = "mcp"
	// SurfaceHTTP is a fetch contract served as its own HTTP route, which is
	// /v1/tools/fetch.
	SurfaceHTTP Surface = "http"
	// SurfaceMoonshot is /moonshot.service/v1/fetch, whose client sends one body
	// member and asks for a range in the URL's fragment, so its footer names the
	// continuation in that form.
	SurfaceMoonshot Surface = "moonshot"
)

// Query is one request on its way to a provider.
type Query struct {
	Contract  abstract.Contract
	RequestID string
	// Surface is the interface the caller reached the tool through. The zero
	// value reads as SurfaceHTTP, which is the wording every caller can satisfy.
	Surface Surface
	// Text and URL are what a provider that does not speak Contract reads. A
	// native provider ignores them and forwards Raw instead.
	Text        string
	URL         string
	Count       int
	NeedContent bool
	// Offset and MaxChars read one part of a fetched page. They are counted in
	// runes over the whole extracted page, and they are applied after the cache
	// lookup, so a caller can read a long page in slices without fetching it
	// again. Both are zero by default, which asks for the whole page.
	Offset   int
	MaxChars int
	// IncludeLinks carries the page's link appendix. It is a pointer so an absent
	// argument is told from an explicit false; both drop the appendix, and only an
	// explicit true keeps it.
	IncludeLinks *bool
	// Summary needs the complete extracted document, including for source files.
	Summary bool
	// Model is the mapped upstream model used only to rebuild a request.
	Model string
	// Raw is the client's own body. A provider whose Native() covers Contract
	// forwards it verbatim; any other provider ignores it.
	Raw []byte
	// Endpoint and Prepare are injected by the relay layer: only a channel's
	// adaptor knows the URL it routes to and the auth it signs with. Without
	// them, only providers with a standalone endpoint can send the request.
	Endpoint         string
	EndpointProvider string
	Prepare          func(*http.Request) error
	CustomOperation  *abstract.CustomToolOperation
}

// WantsLinks reports whether a fetch keeps the page's link appendix. An absent
// argument drops it: an appendix of navigation links is noise for a model that
// already has the page's text, and a caller that wants the links asks for them.
func (query Query) WantsLinks() bool {
	return query.IncludeLinks != nil && *query.IncludeLinks
}

// OutlineEntry is one declaration or heading a paged answer maps: what kind of
// thing it is, its name, the line it starts on when the document has lines worth
// naming, and the character range it occupies in the answer's own coordinates.
//
// It is the structured form of the outline the footer renders, so a caller that
// reads results as data does not parse the footer text.
type OutlineEntry struct {
	Kind   string `json:"kind"`
	Name   string `json:"name"`
	Line   int    `json:"line,omitempty"`
	Offset int    `json:"offset"`
	Length int    `json:"len"`
}

// FetchMeta describes a fetched page and the range one answer holds. A caller
// that shows a result as data reads these members instead of the footer a model
// reads as text.
type FetchMeta struct {
	// URL is the address the caller asked for, FinalURL the one the fetch
	// finished at after any redirect.
	URL        string
	FinalURL   string
	Title      string
	Truncated  bool
	TotalChars int
	NextOffset int
	Outline    []OutlineEntry
	// NoStore also applies to any summary derived from the page.
	NoStore bool `json:"-"`
	// An empty language can be an explicit decision for a local page whose URL
	// looks like source. Only providers without a classification need URL hints.
	localOutline localOutlineMode
	language     string
}

// LocalLanguage reports the extractor's language and whether it classified the document.
func (meta FetchMeta) LocalLanguage() (string, bool) {
	return meta.language, meta.localOutline != ""
}

// Upstream is one raw answer. Family names the parser that reads Body; it is the
// requester's Name(), not the contract, because the wire shape is the provider's
// own.
//
// Title is the document title a requester learned while fetching the page. A
// page fetched in process is rendered to markdown, which no longer holds the
// <title> element the title came from, so the title travels beside the body
// rather than inside it.
//
// Meta carries what the footer states as text: the address the fetch finished
// at, and the range this answer holds when a requester sliced the page itself.
type Upstream struct {
	Family     string
	StatusCode int
	Header     http.Header
	Body       []byte
	Title      string
	Cached     bool
	Meta       FetchMeta
}

// Requester sends one contract to one provider. A requester that has no upstream
// for a contract returns an error whose WasSent is false, so the caller may try
// the next candidate without risking a double charge.
type Requester interface {
	Name() string
	// Native lists the contracts this requester's upstream publishes itself.
	Native() []abstract.Contract
	Search(ctx context.Context, channel abstract.ChannelContext, query Query) (Upstream, error)
	Fetch(ctx context.Context, channel abstract.ChannelContext, query Query) (Upstream, error)
}
