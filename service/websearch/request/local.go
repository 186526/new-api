package request

import (
	"bufio"
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/websearch/abstract"
	"github.com/QuantumNous/new-api/setting/websearch_setting"

	"github.com/andybalholm/brotli"
	"golang.org/x/net/html"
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
		// The title is stored beside the body, so a cache hit answers with the
		// title the page was read with instead of losing it.
		return forwardEntry{
			StatusCode:  http.StatusOK,
			ContentType: "text/markdown; charset=utf-8",
			Body:        []byte(page.Content),
			Title:       page.Title,
		}, nil
	})
	if err != nil {
		return Upstream{}, err
	}
	if query.Offset <= 0 && query.MaxChars <= 0 {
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
	sliced := pagedPage(localPage{Title: entry.Title, Content: string(entry.Body)}, query.Offset, query.MaxChars)
	return Upstream{
		Family:     websearch_setting.ProviderLocal,
		StatusCode: entry.StatusCode,
		Body:       []byte(sliced.Content),
		Title:      sliced.Title,
		Cached:     cached,
	}, nil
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
	switch localMediaKindOf(common.MediaTypeOf(contentType)) {
	case localMediaHTML:
		return extractLocalDocument(localTrimCappedBody(decodeLocalHTML(body, contentType), len(body), int64(mode.limit)), finalURL, mode.keepLinks)
	case localMediaText:
		text := capLocalText(string(localTrimCappedBody(decodeLocalText(body, contentType), len(body), int64(mode.limit))))
		if strings.TrimSpace(text) == "" {
			return localPage{}, abstract.ErrEmptyContent
		}
		return localPage{Content: text}, nil
	default:
		return localPage{}, fmt.Errorf("%w: %s", abstract.ErrUnsupportedContentType, common.MediaTypeOf(contentType))
	}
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
type localPage struct {
	Title   string
	Content string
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

// readLocalBody reads the response body up to limit bytes after undoing the
// Content-Encoding the fetch asked for. Go's transport only decompresses a
// response it negotiated itself, so a request that sets Accept-Encoding gets the
// compressed bytes. The limit is applied after decompression: capping the
// compressed size would stop a large page far short of its text.
//
// Decompression is bounded at both ends. The decoded limit is the page ceiling the
// caller asked for, and the wire ceiling stops a compressed body from being pulled
// in without end: a deflate stream of empty blocks expands to nothing while it
// consumes bytes, so the decoded limit alone does not bound what the decoder
// reads. The decoders are closed on every path, since a flate window is live
// memory until then.
func readLocalBody(resp *http.Response, limit int64) ([]byte, error) {
	body, closers, err := localContentBody(resp, limit)
	if err != nil {
		return nil, err
	}
	defer localCloseDecoders(closers)
	// The limit is a byte count, so a body cut there can hold the first half of a
	// multi-byte character. The cut is repaired by the caller once the charset is
	// known: trimming here ran before the decode and shortened a body in another
	// encoding, where the same bytes are a whole character.
	return io.ReadAll(io.LimitReader(body, limit))
}

// localMaxEncodingLayers is the most Content-Encoding layers one response may
// name. A browser sends the body folded at most twice, and every layer is another
// full decode pass over the page: a response naming the same encoding a hundred
// times would otherwise make the fetch do that work a hundred times over.
const localMaxEncodingLayers = 4

// localMaxWireBytes is the ceiling on the compressed bytes read from the network
// for a page of limit decoded bytes. A page of text compresses well, so the ceiling
// only stops a body whose decoder consumes input without producing output.
func localMaxWireBytes(limit int64) int64 {
	if limit <= 0 {
		return 1 << 20
	}
	return 4*limit + 1<<20
}

// localContentEncodings splits a Content-Encoding value into its layers, in the
// order the server applied them. An absent or empty value names no encoding.
func localContentEncodings(header string) []string {
	var encodings []string
	for _, field := range strings.Split(header, ",") {
		if field = strings.TrimSpace(field); field != "" {
			encodings = append(encodings, field)
		}
	}
	return encodings
}

// localOpenDecoder opens one Content-Encoding layer. It is a variable so a test
// can watch the chain release the layers it opened, which a real decoder does not
// report.
var localOpenDecoder = localDecompress

// localContentBody wraps the response body with one decoder per Content-Encoding
// layer. The body's own reader is capped at the wire ceiling first, so the cap
// applies to what any decoder pulls through it. On failure the layers opened so
// far are released before the error is returned.
func localContentBody(resp *http.Response, limit int64) (io.Reader, []io.ReadCloser, error) {
	encodings := localContentEncodings(resp.Header.Get("Content-Encoding"))
	if len(encodings) > localMaxEncodingLayers {
		return nil, nil, fmt.Errorf("websearch: decode body: %d content encodings, at most %d are read",
			len(encodings), localMaxEncodingLayers)
	}
	body := io.Reader(io.LimitReader(resp.Body, localMaxWireBytes(limit)))
	closers := make([]io.ReadCloser, 0, len(encodings))
	// A response may name several encodings, each applied in turn; they are
	// undone from the last one backwards.
	for index := len(encodings) - 1; index >= 0; index-- {
		decoded, err := localOpenDecoder(encodings[index], body)
		if err != nil {
			localCloseDecoders(closers)
			return nil, nil, fmt.Errorf("websearch: decode %s body: %w", encodings[index], err)
		}
		closers = append(closers, decoded)
		body = decoded
	}
	return body, closers, nil
}

// localCloseDecoders releases the decoders of a body, outermost first, which is
// the reverse of the order they were wrapped in: the last layer opened reads
// through the layers opened before it, so it is the first to go. A closed flate
// reader drops its window and dictionary instead of keeping them until the next
// collection.
func localCloseDecoders(closers []io.ReadCloser) {
	for index := len(closers) - 1; index >= 0; index-- {
		_ = closers[index].Close()
	}
}

// localTrimCappedBody repairs the cut on a decoded body. Only a body the limit
// actually stopped is cut: a shorter one was read whole and is left alone, which
// is why the trim runs after the decode rather than before it — the last bytes of
// a GBK body are a whole character, and trimming the raw bytes shortened a body
// that was not cut at all.
//
// Two cuts are repaired, because the caller reaches here after the body was
// decoded. A UTF-8 body still holds the bytes the limit stopped on, so the partial
// rune is dropped. A body in another encoding holds a replacement character where
// its last, incomplete unit was: the decoder substitutes rather than reports, so
// an odd-length UTF-16 body and a GBK body cut between "测"'s two bytes both
// decoded to "a" plus U+FFFD before this ran. That character is the decoder's
// answer to the cut rather than the page's text, so it is dropped too.
func localTrimCappedBody(decoded []byte, read int, limit int64) []byte {
	if int64(read) < limit {
		return decoded
	}
	return localTrimDecodedTail(localTrimPartialRune(decoded))
}

// localTrimPartialRune drops a byte sequence the byte limit cut in half. It runs
// on a body already decoded to UTF-8, so the incomplete tail is a character the
// limit split rather than one the page wrote.
func localTrimPartialRune(body []byte) []byte {
	for cut := 1; cut <= utf8.UTFMax && cut <= len(body); cut++ {
		tail := body[len(body)-cut:]
		if utf8.RuneStart(tail[0]) {
			if utf8.FullRune(tail) {
				return body
			}
			return body[:len(body)-cut]
		}
	}
	return body
}

// localReplacementRune is U+FFFD in UTF-8, which is what a charset decoder writes
// for a unit it cannot decode.
var localReplacementRune = []byte("\uFFFD")

// localTrimDecodedTail drops a trailing replacement character, the decoder's
// answer to a unit the limit cut. Only the tail is removed: one inside the text is
// the page's own.
func localTrimDecodedTail(decoded []byte) []byte {
	return bytes.TrimSuffix(decoded, localReplacementRune)
}

// localUnsupportedEncodingError reports a Content-Encoding the fetch has no
// decoder for. The bytes are left undecoded rather than handed on: a compressed
// body parsed as markup is binary in the answer, and the page's own text is not
// in it. It is classed as a body the fetcher cannot read, which is what a caller
// already answers for an image or an archive.
type localUnsupportedEncodingError struct {
	Encoding string
}

func (e localUnsupportedEncodingError) Error() string {
	return fmt.Sprintf("websearch: unsupported content type: the body is %q encoded and cannot be read", e.Encoding)
}

func (e localUnsupportedEncodingError) Unwrap() error { return abstract.ErrUnsupportedContentType }

// localDecompress wraps a reader with the decoder of one Content-Encoding. The
// caller closes what it gets back. An encoding the fetch asked for is decoded; one
// it did not ask for is reported, since nothing else can read those bytes.
func localDecompress(encoding string, body io.Reader) (io.ReadCloser, error) {
	switch name := strings.ToLower(strings.TrimSpace(encoding)); name {
	case "", "identity":
		return io.NopCloser(body), nil
	case "gzip", "x-gzip":
		return gzip.NewReader(body)
	case "deflate":
		// The header calls the encoding deflate, which the standard says is zlib
		// and which many servers still send as a raw stream. The two-byte zlib
		// header has to check out for the first reading; otherwise the bytes are
		// taken as raw deflate.
		buffered := bufio.NewReader(body)
		head, _ := buffered.Peek(2)
		if len(head) == 2 && head[0]&0x0f == 8 && (int(head[0])<<8|int(head[1]))%31 == 0 {
			return zlib.NewReader(buffered)
		}
		return flate.NewReader(buffered), nil
	case "br":
		// A brotli reader holds no resource to release, so its close is a no-op.
		return localBrotliReader{brotli.NewReader(body)}, nil
	default:
		return nil, localUnsupportedEncodingError{Encoding: name}
	}
}

// localBrotliReader gives the brotli reader the close every decoder in the chain
// offers, so the chain is closed the same way whichever encodings it holds.
type localBrotliReader struct {
	*brotli.Reader
}

func (localBrotliReader) Close() error { return nil }

// extractLocalHTML turns a page into markdown, keeping the page's link
// appendix, which is what every caller of the in-process fetcher received before
// the appendix became optional.
func extractLocalHTML(body []byte, pageURL *url.URL) (localPage, error) {
	return extractLocalDocument(body, pageURL, true)
}

// extractLocalDocument turns a page into markdown. The extractor is deliberately
// small: it drops the elements that never hold an article body, picks the
// densest container the page marks as one, removes the named chrome blocks
// inside it, and renders the text of what remains.
//
// keepLinks decides whether the page's link appendix is written. A caller that
// asked for the body alone skips collecting the links as well as writing them,
// because a scan of every anchor is work whose result is then discarded.
func extractLocalDocument(body []byte, pageURL *url.URL, keepLinks bool) (localPage, error) {
	doc, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return localPage{}, fmt.Errorf("websearch: parse html: %w", err)
	}

	// The title is read from the document, before any subtree is chosen or
	// pruned: <title> sits in <head>, which is never part of the body.
	title := localDocumentTitle(doc, pageURL)

	roots := findLocalContentRoots(doc)
	if len(roots) == 0 {
		return localPage{}, abstract.ErrEmptyContent
	}
	// The page's links are collected before any chrome is pruned: the archive,
	// category and tag links a blog keeps in its sidebar are exactly the blocks
	// pruning removes, and they are the only way to reach those pages. A caller
	// that asked for the body alone skips the scan as well as the appendix.
	var pageLinks localLinkGroups
	if keepLinks {
		pageLinks = collectLocalLinks(doc, pageURL, localMaxScannedLinks)
	}
	// A page may keep its data in a table beside its article rather than inside
	// it, and choosing the article leaves the table out of the answer.
	extraTables := collectLocalTablesBesideTheBody(doc, roots, pageURL)
	// The page's own shape is read from the parsed tree before any chrome is
	// pruned, which is what the shape describes: a `<form>` is chrome the extractor
	// drops, and the credential field it holds exists only in the markup. The score
	// is handed the rendering before the link appendix is written, because the
	// appendix writes `## Links` and `## Site navigation` of its own and a rule that
	// counts headings over the finished page counts the appendix.
	shape := readLocalDocumentShape(doc)

	var out strings.Builder
	for _, root := range roots {
		// Chrome is pruned only inside a container the page marked as its article.
		// The fallback is the whole body, where a listing page's own entries look
		// like navigation and pruning them would drop the answer.
		if root.Data != "body" && root.Data != "html" {
			pruneLocalChrome(root)
		}
		renderLocalNode(&out, root, pageURL)
	}
	appendLocalTables(&out, extraTables, pageURL)
	rendered := renderLocalMarkdown(out.String())
	// A challenge or a login wall answers 200 and puts the real page behind a
	// script this extractor never runs, so what it renders is the gate's own
	// caption. The guard sits in this function because it is the one step both
	// the fetch and a replay of the stages meet, so the two cannot disagree
	// about the same bytes.
	if reason, blocked := localSoftBlock(localPageFacts{
		page:      localPage{Title: title, Content: rendered},
		markup:    body,
		structure: shape,
	}); blocked {
		return localPage{}, localSoftBlockError{URL: localBaseURL(pageURL), Reason: reason}
	}
	// The appendix is decided against the whole rendered body and joined before
	// the cap. Capping first let the appendix push the answer past the bound, and
	// a page over the bound then arrived with neither a truncation marker nor its
	// links kept inside the budget. It is kept whole: it is the only list of links
	// the page offers, so the cap spends its budget on the body and leaves room
	// for the appendix instead of cutting the appendix off an over-long page.
	appendix := ""
	if keepLinks {
		appendix = renderLocalLinkAppendix(pageLinks, rendered)
	}
	content := capLocalTextKeepingTail(rendered, appendix)
	if content == "" {
		return localPage{}, abstract.ErrEmptyContent
	}
	return localPage{Title: title, Content: content}, nil
}

// localTitleSeparators are what a page puts between its own name and the site's
// in <title>. They are the separators a sitemap plugin writes by default.
var localTitleSeparators = []string{" | ", " - ", " — ", " – ", " · ", " :: "}

// localDocumentTitle reads the page's <title> as the name of the document.
//
// A page writes "<page name> <separator> <site name>", so the site suffix is
// dropped: a document titled "AS47778 - sunoaki.net" is about AS47778 rather
// than about the site it lives on. The suffix is removed only when it names the
// page's own host, which keeps a title that merely holds a dash whole: "Export -
// Import policy" survives because "Import policy" is not a host name.
func localDocumentTitle(doc *html.Node, pageURL *url.URL) string {
	// Only the head names the page. An inline SVG carries a <title> of its own,
	// which labels the icon rather than the document: a page with no head, or a
	// fragment, would otherwise be called "Close icon" after its first button.
	var title string
	if head := findFirstLocalNode(doc, "head"); head != nil {
		title = collapseLocalSpace(localNodeText(findFirstLocalNode(head, "title")))
	}
	if title == "" {
		return ""
	}
	if pageURL == nil {
		return title
	}
	// The split is at the rightmost separator, so a page name that holds one
	// itself ("Export - Import - Example Blog") keeps it.
	host := strings.TrimPrefix(strings.ToLower(pageURL.Hostname()), "www.")
	splitAt, separator := -1, ""
	for _, candidate := range localTitleSeparators {
		if index := strings.LastIndex(title, candidate); index > splitAt {
			splitAt, separator = index, candidate
		}
	}
	if splitAt < 0 {
		return title
	}
	if !localHostMatchesSiteName(host, title[splitAt+len(separator):]) {
		return title
	}
	if name := strings.TrimSpace(title[:splitAt]); name != "" {
		return name
	}
	return title
}

// localHostMatchesSiteName reports whether a title suffix names the page's host.
// A site names itself in a title by its bare domain ("sunoaki.net"), by the
// domain followed by what it does ("sunoaki.net blog"), by the first label of a
// subdomain ("blog" for blog.example.com), or by the host as written.
//
// A suffix that merely begins with one of those words is not the site's name:
// "news roundup" on news.ycombinator.com, and "example roundup" on example.com,
// say what the page is about. Only an exact match, or the bare domain followed
// by more words, drops the suffix, because truncating a real title is worse than
// keeping a site name.
func localHostMatchesSiteName(host, site string) bool {
	normalized := strings.ToLower(strings.TrimSpace(site))
	if normalized == "" {
		return false
	}
	if host == normalized {
		return true
	}
	labels := strings.Split(host, ".")
	if len(labels) > 1 {
		bare := strings.Join(labels[len(labels)-2:], ".")
		if normalized == bare || strings.HasPrefix(normalized, bare+" ") {
			return true
		}
	}
	return normalized == labels[0]
}

// capLocalText bounds one page so a huge document cannot fill the caller's
// context.
//
// The bound is in runes rather than bytes: a page of Chinese is three bytes a
// character, so a byte cut kept only a third of the characters and, worse, cut
// inside a character, which the caller's JSON encoding then wrote as a
// replacement character. The marker names the page's whole length, so a reader
// knows the answer is a prefix rather than the document.
func capLocalText(text string) string {
	if utf8.RuneCountInString(text) <= localExtractMaxChars {
		return text
	}
	cut := 0
	count := 0
	for index := range text {
		if count == localExtractMaxChars {
			cut = index
			break
		}
		count++
	}
	if cut == 0 {
		return text
	}
	return strings.TrimRight(text[:cut], "\n") + "\n\n" + localTruncationMarker(utf8.RuneCountInString(text))
}

// capLocalTextKeepingTail bounds one page and keeps the appendix whole. The
// appendix is the only list of links the page offers, and it is written after the
// body: capping the joined text then cut it off the end of every page over the
// bound, so a long page answered with no links at all.
//
// The room for the appendix is reserved before the body is cut, and the marker
// still names the document's own length, as the plain cap does. The appendix is
// the extractor's own addition rather than the page's text, so it is not counted.
func capLocalTextKeepingTail(text, tail string) string {
	if tail == "" {
		return capLocalText(text)
	}
	joined := strings.TrimSpace(text) + "\n\n" + tail
	if utf8.RuneCountInString(joined) <= localExtractMaxChars {
		return joined
	}
	budget := localExtractMaxChars - utf8.RuneCountInString(tail)
	if budget < localExtractMaxChars/2 {
		// An appendix half the cap long is not an appendix. The body is capped
		// on its own and the appendix joins it, which is what the plain cap did:
		// the alternative is an answer that is a link list with no page above it.
		return capLocalText(joined)
	}
	cut := 0
	count := 0
	for index := range text {
		if count == budget {
			cut = index
			break
		}
		count++
	}
	if cut == 0 {
		return joined
	}
	body := strings.TrimRight(text[:cut], "\n")
	return body + "\n\n" + localTruncationMarker(utf8.RuneCountInString(text)) + "\n\n" + tail
}

// localTruncationMarker is the line a capped page ends with. It names the
// document's own length, which the cap cannot spend a whole line on without
// making the wrapper's number disagree with what it read.
func localTruncationMarker(total int) string {
	return "… (truncated: the page holds " + strconv.Itoa(total) + " characters)"
}
