package request

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/websearch/abstract"
	"github.com/QuantumNous/new-api/setting/websearch_setting"
)

const (
	localFetchTimeout    = 20 * time.Second
	localExtractMaxChars = 400_000
	// localExtractMinChars is the floor a chosen container must hold. It keeps a
	// headline or a teaser from being taken for the page.
	localExtractMinChars = 120
	// localExtractMinStandalone is the size at which a container is answered on
	// its own even under the quarter share test. It still has to hold 24% of the
	// body: one card of an index, a trailing note, a licence block and a comments
	// section all clear it on size alone, and each of them would otherwise stand
	// for the page.
	localExtractMinStandalone = 400
	// localExtractMinStandaloneShare is the share of the body, in percent, that a
	// container at or above localExtractMinStandalone must still hold. A fifth
	// let through the 20%-24% window, where a five-card index or a post beside a
	// comments section answered with that one block; the recorded jxnews page
	// holds its article at 24.7% of the body, so the floor sits just under it and
	// the CJK fixture clears it by 0.36 of a point.
	localExtractMinStandaloneShare = 24
	// localExtractMinPageShare divides the page's text to give the share a
	// container must hold. A container that carries less is a block of the page
	// rather than the page, and the whole body is rendered instead.
	localExtractMinPageShare = 4
	// localHeadingMinChars is the least text a heading must hold to count as one.
	// A page ships empty headings in nav wrappers for its own layout.
	localHeadingMinChars = 2
)

// localBrowserUserAgent is the desktop Chrome string the fetch sends by default.
// A crawler user agent is refused outright by some sites (163.com answers 403 to
// any agent naming a tool and 200 to a browser), while a plain browser string
// asks for the same page a reader would get.
const localBrowserUserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/141.0.0.0 Safari/537.36"

// localRequestHeaders are the headers a browser sends ahead of the body. The
// Accept list prefers HTML because the extractor parses it, and the encoding
// list is what the fetch decodes itself in readLocalBody.
var localRequestHeaders = [][2]string{
	{"Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,text/plain;q=0.8,*/*;q=0.7"},
	{"Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8"},
	{"Accept-Encoding", "gzip, deflate, br"},
	{"Upgrade-Insecure-Requests", "1"},
}

// localFetchStatusError reports a target that answered with a non-2xx status.
// It is a typed value so the relay layer can answer with that status instead of
// folding a bad URL and an unreachable host into the same gateway error.
type localFetchStatusError struct {
	URL        string
	StatusCode int
}

func (e localFetchStatusError) Error() string {
	return fmt.Sprintf("websearch: fetch %s answered %d", e.URL, e.StatusCode)
}

// FetchAnswerStatus reports the status a fetched target answered with, which a
// caller relays to its own client so a missing page is not reported as a gateway
// fault. It reports false for every other failure, including a host that could
// not be reached.
func FetchAnswerStatus(err error) (int, bool) {
	var answered localFetchStatusError
	if errors.As(err, &answered) {
		return answered.StatusCode, true
	}
	return 0, false
}

// localRequester reads a page in-process. It serves fetches only: it has no
// upstream to ask for a search, so Search refuses instead of faking one.
//
// It caches nothing of its own: a locally fetched page goes through the same
// cache and concurrency merge as every other provider's answer, which lives in
// Forward, keyed on the request this requester builds in Fetch.
type localRequester struct {
	// client overrides the SSRF-protected client, which a test needs because the
	// package-level one is built at startup and is nil before InitHttpClient.
	client *http.Client
}

func init() {
	Register(localRequester{})
}

func (localRequester) Name() string { return websearch_setting.ProviderLocal }

// Native reports nothing: a local fetch answers no client document itself, the
// local parser lifts the body out of what this requester extracted.
func (localRequester) Native() []abstract.Contract { return nil }

// Search refuses because the in-process fetcher has no search half.
func (localRequester) Search(context.Context, abstract.ChannelContext, Query) (Upstream, error) {
	return Upstream{}, notSent(abstract.ErrUnsupportedChannel)
}

// Fetch reads the target itself and returns the extracted text as its body, so
// the local parser can hand it to the caller as a Page.Content.
//
// The page goes through the same cache and concurrency merge as an upstream
// answer, and the cache stores the whole page: the range a caller asks for is
// sliced out of the entry after it is read, so turning to the next part of a
// page never reads the source again. The key is the extraction mode rather than
// the URL alone, because the same document read under another limit, another
// user agent or without its link appendix is another answer.
func (r localRequester) Fetch(ctx context.Context, channel abstract.ChannelContext, query Query) (Upstream, error) {
	mode := localFetchMode{
		limit:     websearch_setting.Get().LocalFetchMaxBytes,
		userAgent: localUserAgent(),
		keepLinks: query.WantsLinks(),
	}
	target := localFetchTarget(query.URL)
	key := CacheKeyFor(websearch_setting.ProviderLocal, mode.cacheKey(target))
	entry, cached, err := forwardCached(ctx, forwardSubject("", target), key, CacheTTL(false, channel.Settings.WebSearchFetchCacheTTLSeconds), func(ctx context.Context) (forwardEntry, error) {
		page, err := r.extractMode(ctx, target, mode)
		if err != nil {
			return forwardEntry{}, err
		}
		// The title, the outline mode and the language are stored beside the body,
		// so a cache hit answers with what the page was read with instead of losing
		// it: the response header that named the document is gone by then.
		return forwardEntry{
			StatusCode:  http.StatusOK,
			ContentType: "text/markdown; charset=utf-8",
			Body:        []byte(page.Content),
			Title:       page.Title,
			Outline:     string(page.Outline),
			Language:    page.Language,
		}, nil
	})
	if err != nil {
		return Upstream{}, err
	}
	if query.Offset <= 0 && query.MaxChars <= 0 && !localAnswersWithOutline(entry, query) {
		// The whole page is the answer, so it is handed over as the cache holds it:
		// converting it to a string and back would copy a page this call does not
		// slice, which is every caller that predates paging.
		return Upstream{
			Family:     websearch_setting.ProviderLocal,
			StatusCode: entry.StatusCode,
			Body:       entry.Body,
			Title:      entry.Title,
			Cached:     cached,
		}, nil
	}
	offset, maxChars := query.Offset, query.MaxChars
	if offset <= 0 && maxChars <= 0 {
		// A source file is read by declaration: the first answer to a bare URL
		// carries one range and the outline that names every other. The range is the
		// page default, which is one answer's worth.
		maxChars = DefaultPagingMaxChars
	}
	sliced := pagedPage(localPage{
		Title:    entry.Title,
		Content:  string(entry.Body),
		Outline:  localOutlineMode(entry.Outline),
		Language: entry.Language,
	}, offset, maxChars)
	return Upstream{
		Family:     websearch_setting.ProviderLocal,
		StatusCode: entry.StatusCode,
		Body:       []byte(sliced.Content),
		Title:      sliced.Title,
		Cached:     cached,
	}, nil
}

// localAnswersWithOutline reports whether a bare URL is answered as a range plus
// the outline that names every declaration. A source file read by the injected
// tool or by MCP is read by declaration: handing it over whole either passes the
// tool result limit, whose cut keeps the head and drops the outline, or spends
// the caller's context on code it did not ask for. The Moonshot contract keeps
// the whole page, because it publishes no range to continue with.
func localAnswersWithOutline(entry forwardEntry, query Query) bool {
	return localOutlineMode(entry.Outline) == localOutlineCode &&
		query.Contract == abstract.ContractToolsFetch
}

// localFetchMode is everything one local fetch's answer depends on beyond the
// address it reads: the read limit, the user agent the request names itself
// with, and whether the page keeps its link appendix.
//
// It is also the cache key. A page read under a different user agent is a
// different document — a site that refuses the browser default answers the
// operator's agent with its own page — and the appendix is joined into the body
// before the cache write, so it cannot be dropped afterwards.
type localFetchMode struct {
	limit     int
	userAgent string
	keepLinks bool
}

func (mode localFetchMode) cacheKey(target string) string {
	return fmt.Sprintf("%d\x00%s\x00%t\x00%s", mode.limit, mode.userAgent, mode.keepLinks, target)
}

// localFetchTarget is the address a fetch reads and caches. A bare #fragment is
// dropped because it names a place inside the same document: two anchors of one
// page are one page, and reading them separately asked the source for the same
// bytes twice and stored them under two keys.
//
// The address is also what the request itself sends, since the extractor writes
// the URL it parsed, so the key names the bytes that were asked for.
func localFetchTarget(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return strings.TrimSpace(raw)
	}
	parsed.Fragment = ""
	parsed.RawFragment = ""
	return parsed.String()
}

// FetchPageText reads one page for a caller that is not a fetch contract, which
// today is the search path filling result snippets. It goes through Fetch rather
// than extract so the page shares the fetch cache: a snippet request and a later
// client fetch of the same page read one entry.
func FetchPageText(ctx context.Context, channel abstract.ChannelContext, target string) (string, error) {
	upstream, err := localRequester{}.Fetch(ctx, channel, Query{
		Contract: abstract.ContractMoonshotFetch,
		URL:      target,
	})
	if err != nil {
		return "", err
	}
	return string(upstream.Body), nil
}

func (r localRequester) httpClient() *http.Client {
	if r.client != nil {
		return r.client
	}
	// The target is arbitrary, client-supplied input, so the dialer must refuse
	// loopback and private addresses; without this a fetch would reach whatever
	// this server can.
	if client := service.GetSSRFProtectedHTTPClient(); client != nil {
		return client
	}
	return &http.Client{Timeout: localFetchTimeout}
}

// extract reads one page under the caller's read limit and keeps the page's link
// appendix, which is what every caller that predates paging receives. It is the
// entry the eval corpus and the transport tests replay, and it resolves the user
// agent from the settings for the moment it runs.
func (r localRequester) extract(ctx context.Context, target string, limit int64) (localPage, error) {
	return r.extractMode(ctx, target, localFetchMode{
		limit: int(limit), userAgent: localUserAgent(), keepLinks: true,
	})
}

// extractMode reads one page under an explicit fetch mode. The mode is what the
// cache key names, so the page stored is the page that mode asked for.
func (r localRequester) extractMode(ctx context.Context, target string, mode localFetchMode) (localPage, error) {
	parsed, err := url.Parse(strings.TrimSpace(target))
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return localPage{}, notSent(fmt.Errorf("websearch: invalid fetch url: %q", target))
	}

	callCtx, cancel := context.WithTimeout(ctx, localFetchTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(callCtx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return localPage{}, notSent(err)
	}
	for _, header := range localRequestHeaders {
		req.Header.Set(header[0], header[1])
	}
	// The agent is mode.userAgent rather than a fresh read of the settings, so the
	// page that is stored is the page this mode's key names.
	req.Header.Set("User-Agent", mode.userAgent)

	resp, err := r.httpClient().Do(req)
	if err != nil {
		return localPage{}, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		// The status is carried as a typed value rather than folded into the
		// message: a caller tells "this page does not exist" from "this host
		// cannot be reached" only by the status, and both used to read as one
		// gateway error.
		return localPage{}, localFetchStatusError{URL: parsed.String(), StatusCode: resp.StatusCode}
	}

	body, err := readLocalBody(resp, int64(mode.limit))
	if err != nil {
		return localPage{}, err
	}

	// A redirect moves the document somewhere else, and its own relative links,
	// images and title suffix are relative to where it ended up rather than to
	// what was asked for. The client follows redirects and records the address it
	// finished at, which is the page's own.
	finalURL := parsed
	if resp.Request != nil && resp.Request.URL != nil {
		finalURL = resp.Request.URL
	}
	contentType := resp.Header.Get("Content-Type")
	mediaType := common.MediaTypeOf(contentType)
	kind := localMediaKindOf(mediaType)
	if kind == localMediaUnknown && localUntypedBodyIsText(mediaType, body) {
		// A server that names its file application/octet-stream still served the
		// file, and a code host does that for several extensions. The bytes decide,
		// and they decide only where the header says nothing.
		kind = localMediaText
	}
	switch kind {
	case localMediaHTML:
		return extractLocalDocument(localTrimCappedBody(decodeLocalHTML(body, contentType), len(body), int64(mode.limit)), finalURL, mode.keepLinks)
	case localMediaText:
		text := capLocalText(string(localTrimCappedBody(decodeLocalText(body, contentType), len(body), int64(mode.limit))))
		if strings.TrimSpace(text) == "" {
			return localPage{}, abstract.ErrEmptyContent
		}
		// A plain-text answer carries no <title>, so the address names the document
		// and the address's extension names its language. Both travel on the page
		// into the cache, because a later range is sliced out of the cached body and
		// no header is read again.
		return localPage{
			Title:    localSourceTitle(finalURL),
			Content:  text,
			Outline:  localTextOutlineMode(finalURL, mediaType),
			Language: localSourceLanguageOf(finalURL),
		}, nil
	default:
		return localPage{}, fmt.Errorf("%w: %s", abstract.ErrUnsupportedContentType, mediaType)
	}
}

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

// localPage is one page the in-process fetcher read: its body rendered as
// markdown, and the document title the body no longer carries.
//
// Outline and Language are what a footer needs to describe the document, and they
// are stored with the body rather than read from the response: a later range is
// sliced out of the cached body, and the response that carried the type is gone.
type localPage struct {
	Title    string
	Content  string
	Outline  localOutlineMode
	Language string
}

// localUserAgent is the agent the fetch names itself with. An operator value
// replaces the browser default, which is the only way to reach a site that
// refuses this one.
func localUserAgent() string {
	if agent := strings.TrimSpace(websearch_setting.Get().LocalFetchUserAgent); agent != "" {
		return agent
	}
	return localBrowserUserAgent
}
