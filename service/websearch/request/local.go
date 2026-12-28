package request

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/186526/new-api/service"
	"github.com/186526/new-api/service/websearch/abstract"
	"github.com/186526/new-api/setting/websearch_setting"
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
// list is what the fetch decodes itself in local_body.go.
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
	ttl := CacheTTL(false, channel.Settings.WebSearchFetchCacheTTLSeconds)
	entry, cached, err := r.cachedPage(ctx, query.URL, mode, ttl)
	if err != nil {
		return Upstream{}, err
	}
	// The address the fetch finished at is stored with the body, so a range read
	// back from the cache reports the same address the first read did.
	meta := FetchMeta{
		FinalURL: entry.FinalURL, NoStore: entry.publication != nil && entry.publication.noStore,
		localOutline: localOutlineMode(entry.Outline), language: entry.Language,
	}
	// The Moonshot route reads one range out of the rendered markdown itself, so
	// this requester hands it the whole page: slicing here would cut a range of a
	// range, and the renderer still has to write the title over it.
	slicesHere := query.Offset > 0 || query.MaxChars > 0 || localAnswersWithOutline(entry, query)
	if query.Contract == abstract.ContractMoonshotFetch || query.Summary {
		slicesHere = false
	}
	if !slicesHere {
		// The whole page is the answer, so it is handed over as the cache holds it:
		// converting it to a string and back would copy a page this call does not
		// slice, which is every caller that predates paging.
		meta.Title, meta.TotalChars = entry.Title, utf8.RuneCount(entry.Body)
		return Upstream{
			Family:     websearch_setting.ProviderLocal,
			StatusCode: entry.StatusCode,
			Body:       entry.Body,
			Title:      entry.Title,
			Cached:     cached,
			Meta:       meta,
		}, nil
	}
	offset, maxChars := query.Offset, query.MaxChars
	if offset <= 0 && maxChars <= 0 {
		// A source file is read by declaration: the first answer to a bare URL
		// carries one range and the outline that names every other. The range is the
		// page default, which is one answer's worth.
		maxChars = DefaultPagingMaxChars
	}
	sliced := pagedPage(entry.localPage(), pagingRange{offset: offset, maxChars: maxChars, surface: query.Surface})
	sliced.Meta.NoStore, sliced.Meta.FinalURL = meta.NoStore, meta.FinalURL
	sliced.Meta.localOutline, sliced.Meta.language = meta.localOutline, meta.language
	meta = sliced.Meta
	return Upstream{
		Family:     websearch_setting.ProviderLocal,
		StatusCode: entry.StatusCode,
		Body:       []byte(sliced.Content),
		Title:      sliced.Title,
		Cached:     cached,
		Meta:       meta,
	}, nil
}

// localAnswersWithOutline reports whether a bare URL is answered as a range plus
// the outline that names every declaration. A source file read by the injected
// tool or by MCP is read by declaration: handing it over whole either passes the
// tool result limit, whose cut keeps the head and drops the outline, or spends
// the caller's context on code it did not ask for. The Moonshot contract keeps
// the whole page, because its route slices a range out of the rendered markdown
// itself.
func localAnswersWithOutline(entry forwardEntry, query Query) bool {
	return query.Contract == abstract.ContractToolsFetch && localOutlineMode(entry.Outline) == localOutlineCode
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
	return fmt.Sprintf("file-view-v1\x00%d\x00%s\x00%t\x00%s", mode.limit, mode.userAgent, mode.keepLinks, target)
}

// localFetchTarget is the address a fetch reads and caches. A bare #fragment is
// dropped because it names a place inside the same document: two anchors of one
// page are one page, and reading them separately asked the source for the same
// bytes twice and stored them under two keys.
//
// A GitHub blob address is rewritten to the raw one. A blob page is a viewer whose
// HTML holds the file inside markup, so a fetch of it answers the viewer's chrome
// rather than the file; the raw host serves the file itself.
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
	localRewriteGitHubBlob(parsed)
	return parsed.String()
}

// localRewriteGitHubBlob turns https://github.com/{owner}/{repo}/blob/{ref}/{path}
// into the raw address of the same file.
//
// GitHub writes a branch name and a path into one URL without a separator, so a
// ref holding a slash cannot be told from the path after it by the URL's syntax.
// The rewrite keeps every segment from the fourth on, which names the same file
// for a ref without a slash; for a ref with one, raw.githubusercontent.com reads
// the longest matching branch, and the request still reaches the file when that is
// what the caller pasted. A wrong guess answers the raw host's 404, which is the
// same answer the blob page's viewer would give for a file that is not there.
func localRewriteGitHubBlob(parsed *url.URL) {
	if !strings.EqualFold(parsed.Hostname(), "github.com") {
		return
	}
	if port := parsed.Port(); port != "" && port != "443" {
		return
	}
	segments := strings.Split(strings.TrimPrefix(parsed.Path, "/"), "/")
	// owner, repo and the literal "blob", then a ref and a path. A path ending in
	// a slash names a directory, and a shorter one names no file.
	if len(segments) < 5 || segments[2] != "blob" || segments[len(segments)-1] == "" {
		return
	}
	parsed.Host = "raw.githubusercontent.com"
	parsed.Path = "/" + strings.Join(append(segments[:2], segments[3:]...), "/")
	parsed.RawPath = ""
}

// FetchPageText reads one page for a caller that is not a fetch contract, which
// today is the search path filling result snippets. It goes through Fetch rather
// than extract so the page shares the fetch cache: a snippet request and a later
// client fetch of the same page read one entry. The link appendix is left out,
// which is what the search path wants: a snippet is one sentence of the page, and
// a page's footer of navigation links is never it.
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
	return r.extractMode(ctx, target, target, localFetchMode{
		limit: int(limit), userAgent: localUserAgent(), keepLinks: true,
	})
}

// extractMode reads one page under an explicit fetch mode. The mode is what the
// cache key names, so the page stored is the page that mode asked for.
//
// requested is the address the client named, before localFetchTarget rewrote it,
// so a target's own refusal is reported against the address that was asked for
// rather than against the host the fetch was sent to.
func (r localRequester) extractMode(ctx context.Context, target, requested string, mode localFetchMode) (localPage, error) {
	download := localDownload{target: target, requested: requested, mode: mode}
	entry, err := download.read(ctx, r.httpClient(), forwardEntry{})
	if err != nil {
		return localPage{}, err
	}
	return entry.localPage(), nil
}

func (entry forwardEntry) localPage() localPage {
	return localPage{
		Title: entry.Title, Content: string(entry.Body), FinalURL: entry.FinalURL,
		Outline: localOutlineMode(entry.Outline), Language: entry.Language,
	}
}

func (download localDownload) read(ctx context.Context, client *http.Client, previous forwardEntry) (forwardEntry, error) {
	target, mode := download.target, download.mode
	parsed, err := url.Parse(strings.TrimSpace(target))
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return forwardEntry{}, notSent(fmt.Errorf("websearch: invalid fetch url: %q", target))
	}

	callCtx, cancel := context.WithTimeoutCause(ctx, localFetchTimeout, errLocalFetchTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(callCtx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return forwardEntry{}, notSent(err)
	}
	mode.setHeaders(req)

	if download.revalidate && previous.FinalURL == target {
		setLocalValidators(req, previous.Header)
		client = conditionalFetchClient(client)
	}
	resp, err := client.Do(req)
	if err != nil {
		return forwardEntry{}, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotModified && validLocalConfirmation(req, resp, previous) {
		return download.validated(previous, resp, true), nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return forwardEntry{}, localFetchStatusError{URL: download.requested, StatusCode: resp.StatusCode}
	}
	return download.extract(callCtx, client, resp, parsed)
}

func (mode localFetchMode) setHeaders(req *http.Request) {
	for _, header := range localRequestHeaders {
		req.Header.Set(header[0], header[1])
	}
	req.Header.Set("User-Agent", mode.userAgent)
}

func (download localDownload) extract(ctx context.Context, client *http.Client, resp *http.Response, parsed *url.URL) (forwardEntry, error) {
	budget := newLocalBodyBudget(int64(download.mode.limit))
	body, err := budget.read(resp)
	if err != nil {
		return forwardEntry{}, err
	}

	// A redirect moves the document somewhere else, and its own relative links,
	// images and title suffix are relative to where it ended up rather than to
	// what was asked for. The client follows redirects and records the address it
	// finished at, which is the page's own. The address asked for still names the
	// file when the redirect lands on a link that carries no extension, which an
	// object store's signed URL does.
	finalURL := parsed
	if resp.Request != nil && resp.Request.URL != nil {
		finalURL = resp.Request.URL
	}
	page, err := localReadResponse(body, resp.Header.Get("Content-Type"), parsed, finalURL, download.mode)
	if err != nil {
		return forwardEntry{}, err
	}
	entry := download.validated(page.entry(), resp, false)
	if page.rawTarget == nil {
		return entry, nil
	}
	raw := localRawRead{origin: finalURL, target: page.rawTarget, budget: budget}
	return download.completeView(ctx, client, raw, entry)
}

func (page localPage) entry() forwardEntry {
	return forwardEntry{
		StatusCode: http.StatusOK, ContentType: "text/markdown; charset=utf-8",
		Body: []byte(page.Content), Title: page.Title, Outline: string(page.Outline),
		Language: page.Language, FinalURL: page.FinalURL,
	}
}

// localPage holds either a rendered article or a decoded file with its title.
//
// Outline and Language are what a footer needs to describe the document, and they
// are stored with the body rather than read from the response: a later range is
// sliced out of the cached body, and the response that carried the type is gone.
//
// FinalURL is where a redirect finished, which is the address the page's own
// links and title are relative to. It travels with the cached body for the same
// reason the outline does: an answer read back from the cache never sees the
// response that named it.
type localPage struct {
	Title    string
	Content  string
	Outline  localOutlineMode
	Language string
	FinalURL string
	// Only resolved during the initial download, never stored in the cache.
	rawTarget *url.URL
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
