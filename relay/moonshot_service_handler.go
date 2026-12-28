package relay

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/186526/new-api/logger"
	appmetrics "github.com/186526/new-api/pkg/metrics"
	relaycommon "github.com/186526/new-api/relay/common"
	relayconstant "github.com/186526/new-api/relay/constant"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/relaykit/types"
	"github.com/186526/new-api/service"
	"github.com/186526/new-api/service/websearch"
	"github.com/186526/new-api/service/websearch/abstract"
	"github.com/186526/new-api/service/websearch/request"
	"github.com/186526/new-api/service/websearch/response"
	"github.com/186526/new-api/setting/websearch_setting"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

const (
	moonshotServiceOperationSearch = appmetrics.MoonshotServiceOperationSearch
	moonshotServiceOperationFetch  = appmetrics.MoonshotServiceOperationFetch

	moonshotServiceCacheHit  = appmetrics.MoonshotServiceCacheHit
	moonshotServiceCacheMiss = appmetrics.MoonshotServiceCacheMiss

	moonshotServiceOutcomeSuccess     = appmetrics.MoonshotServiceOutcomeSuccess
	moonshotServiceOutcomeEmpty       = appmetrics.MoonshotServiceOutcomeEmpty
	moonshotServiceOutcomeError       = appmetrics.MoonshotServiceOutcomeError
	moonshotServiceOutcomeUnsupported = appmetrics.MoonshotServiceOutcomeUnsupportedChannel
)

// MoonshotServiceHelper answers the Kimi Code search and fetch endpoints through
// the websearch pipeline. Search returns the compatibility empty document for
// an upstream failure; Fetch distinguishes an empty page from a failed fetch.
func MoonshotServiceHelper(c *gin.Context, info *relaycommon.RelayInfo) *types.NewAPIError {
	info.InitChannelMeta(c)

	request_, ok := info.Request.(*dto.MoonshotServiceRequest)
	if !ok {
		return types.NewErrorWithStatusCode(
			fmt.Errorf("invalid request type, expected *dto.MoonshotServiceRequest, got %T", info.Request),
			types.ErrorCodeInvalidRequest,
			http.StatusBadRequest,
			types.ErrOptionWithSkipRetry(),
		)
	}

	channel := websearchChannelContext(c)

	switch info.RelayMode {
	case relayconstant.RelayModeMoonshotSearch:
		return moonshotServiceSearch(c, info, channel, request_)
	case relayconstant.RelayModeMoonshotFetch:
		return moonshotServiceFetch(c, info, channel, request_)
	default:
		return types.NewErrorWithStatusCode(
			fmt.Errorf("unsupported moonshot service relay mode %d", info.RelayMode),
			types.ErrorCodeInvalidRequest,
			http.StatusBadRequest,
			types.ErrOptionWithSkipRetry(),
		)
	}
}

func moonshotServiceSearch(c *gin.Context, info *relaycommon.RelayInfo, channel abstract.ChannelContext, request_ *dto.MoonshotServiceRequest) *types.NewAPIError {
	query := request.Query{
		Contract: abstract.ContractMoonshotSearch,
		// Surrounding spaces are not part of the query: they would key a separate
		// cache entry and reach the upstream as different text. The case is left
		// alone because the upstream answers differently for "nginx" and "NGINX".
		Text: strings.TrimSpace(request_.TextQuery),
		// The upstream decides how many results it returns, so a cap is applied
		// to the rendered answer rather than sent to it.
		Count: request_.ResultCount(),
	}
	if query.Count == 0 && websearch_setting.Get().FallbackEnabled &&
		!gjson.GetBytes(request_.RawBody, "num_results").Exists() &&
		!gjson.GetBytes(request_.RawBody, "max_results").Exists() {
		query.Count = websearch_setting.DefaultSearchResultCount
	}
	if apiErr := prepareWebsearchAttempt(c, info, &query); apiErr != nil {
		return apiErr
	}
	websearch.LogCandidates(c.Request.Context(), channel, query.Contract)

	answer, err := websearch.Search(c.Request.Context(), channel, query)
	recordWebsearchResult(info, query.Contract, answer, err)
	clearNonChannelWebsearchAttribution(c, info, answer, err)
	if err != nil {
		if errors.Is(err, websearch.ErrUnsupportedChannel) {
			appmetrics.ObserveMoonshotServiceRequest(
				moonshotServiceOperationSearch,
				moonshotServiceOutcomeUnsupported,
				moonshotServiceCacheLabel(false),
			)
			return types.NewError(err, types.ErrorCodeInvalidRequest)
		}
		outcome := moonshotServiceOutcomeError
		if errors.Is(err, websearch.ErrEmptyResults) {
			// The provider answered, just with nothing in it. That is not a
			// failure to report, but it is still unbilled.
			outcome = moonshotServiceOutcomeEmpty
		} else {
			logger.LogWarn(c.Request.Context(), "moonshot service search failed")
		}
		moonshotServiceRefund(c, info, moonshotServiceOperationSearch, outcome, false)
		writeMoonshotServiceEmptySearch(c)
		return nil
	}

	if !websearchOK(answer.StatusCode) {
		logger.LogWarn(c.Request.Context(), "moonshot service search upstream returned status %d", answer.StatusCode)
		moonshotServiceRefund(c, info, moonshotServiceOperationSearch, moonshotServiceOutcomeError, answer.Cached)
		writeMoonshotServiceEmptySearch(c)
		return nil
	}

	if !websearchHasResults(answer.Body, "search_results") {
		moonshotServiceRefund(c, info, moonshotServiceOperationSearch, moonshotServiceOutcomeEmpty, answer.Cached)
		writeMoonshotServiceEmptySearch(c)
		return nil
	}

	appmetrics.ObserveMoonshotServiceRequest(
		moonshotServiceOperationSearch,
		moonshotServiceOutcomeSuccess,
		moonshotServiceCacheLabel(answer.Cached),
	)
	writeMoonshotServiceBody(c, answer, "application/json")
	service.PostTextConsumeQuota(c, info, &dto.Usage{}, nil)
	return nil
}

func moonshotServiceFetch(c *gin.Context, info *relaycommon.RelayInfo, channel abstract.ChannelContext, request_ *dto.MoonshotServiceRequest) *types.NewAPIError {
	// The request body carries one member, the URL, so a range travels in the URL's
	// fragment: `#offset=24000&max_chars=24000`. The control fragment is removed
	// before anything else reads the address, so it never reaches an upstream and
	// never splits the fetch cache into one entry per range.
	target, range_, err := request.ReadFragment(request_.URL)
	if err != nil {
		return types.NewErrorWithStatusCode(err, types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	query := request.Query{
		Contract: abstract.ContractMoonshotFetch,
		URL:      target,
		Surface:  request.SurfaceMoonshot,
		Offset:   range_.Offset,
		MaxChars: range_.MaxChars,
	}
	if apiErr := prepareWebsearchAttempt(c, info, &query); apiErr != nil {
		return apiErr
	}
	websearch.LogCandidates(c.Request.Context(), channel, query.Contract)

	answer, err := websearch.Fetch(c.Request.Context(), channel, query)
	recordWebsearchResult(info, query.Contract, answer, err)
	clearNonChannelWebsearchAttribution(c, info, answer, err)
	if err != nil {
		if errors.Is(err, websearch.ErrUnsupportedChannel) {
			appmetrics.ObserveMoonshotServiceRequest(
				moonshotServiceOperationFetch,
				moonshotServiceOutcomeUnsupported,
				moonshotServiceCacheLabel(false),
			)
			return types.NewError(err, types.ErrorCodeInvalidRequest)
		}
		if errors.Is(err, websearch.ErrEmptyContent) {
			moonshotServiceRefund(c, info, moonshotServiceOperationFetch, moonshotServiceOutcomeEmpty, false)
			// The page answered but held no extractable text, which is a real
			// answer about a page that is empty rather than a failure to reach it.
			writeMoonshotServicePage(c, "")
			return nil
		}
		appmetrics.ObserveMoonshotServiceRequest(moonshotServiceOperationFetch, moonshotServiceOutcomeError, moonshotServiceCacheLabel(false))
		status, answered := request.FetchAnswerStatus(err)
		logger.LogWarn(c.Request.Context(), "moonshot service fetch failed")
		if !answered {
			status = http.StatusBadGateway
		}
		apiErr := types.NewErrorWithStatusCode(err, types.ErrorCodeBadResponseStatusCode, status, types.ErrOptionWithSkipRetry())
		if answered {
			service.ResetStatusCode(apiErr, c.GetString("status_code_mapping"))
		}
		return apiErr
	}

	if !websearchOK(answer.StatusCode) {
		appmetrics.ObserveMoonshotServiceRequest(moonshotServiceOperationFetch, moonshotServiceOutcomeError, moonshotServiceCacheLabel(answer.Cached))
		return websearchStatusError(c, answer)
	}

	if strings.TrimSpace(string(answer.Body)) == "" {
		moonshotServiceRefund(c, info, moonshotServiceOperationFetch, moonshotServiceOutcomeEmpty, answer.Cached)
		writeMoonshotServicePage(c, "")
		return nil
	}

	appmetrics.ObserveMoonshotServiceRequest(
		moonshotServiceOperationFetch,
		moonshotServiceOutcomeSuccess,
		moonshotServiceCacheLabel(answer.Cached),
	)
	answer.Body = []byte(moonshotServicePagedBody(range_, answer, query.URL))
	writeMoonshotServiceBody(c, answer, "text/markdown; charset=utf-8")
	service.PostTextConsumeQuota(c, info, &dto.Usage{}, nil)
	return nil
}

// moonshotServicePagedBody reads the range the URL's fragment asked for out of
// the page the renderer wrote.
//
// The slice is taken here rather than in the fetcher because this route's answer
// is the rendered markdown: the title is written over the page by the renderer, so
// a range cut before it would start below the title and the outline's offsets
// would name places the caller cannot reach with the address it holds. The page is
// the renderer's whole output, and one range of it is answered with the same
// footer every other fetch route writes.
//
// target is the address the fetch asked for, which names the language of a source
// file: a provider that bridged the page into this contract reports no final
// address of its own.
func moonshotServicePagedBody(range_ request.FragmentQuery, answer websearch.Answer, target string) string {
	body := string(answer.Body)
	language, classified := answer.Meta.LocalLanguage()
	if !classified {
		language = request.LanguageOf(answer.Meta.FinalURL)
		if language == "" {
			language = request.LanguageOf(target)
		}
	}
	if !range_.Named || range_.MaxChars <= 0 {
		// A bare URL is answered whole. A source file is not: it is read by
		// declaration, so the answer carries the outline that names every one.
		if outline := moonshotServiceSourceOutline(body, answer, language); outline != "" {
			return body + "\n\n" + outline +
				"\n\nRead one declaration with #offset=N&max_chars=M in the same URL."
		}
		return body
	}
	if language != "" {
		// A source file's range is cut with its declarations in the footer, so the
		// caller reads one function from a range answer rather than paging to it.
		return request.SliceTitledSourcePageOn(
			request.SurfaceMoonshot, body, answer.Meta.Title, range_.Offset, range_.MaxChars, language,
		).Content
	}
	return request.SlicePageOn(request.SurfaceMoonshot, "", body, range_.Offset, range_.MaxChars).Content
}

// moonshotServiceSourceOutline is the outline a source file's first answer carries,
// or "" for a page whose lines are not declarations. The footer this route writes
// names a continuation in the address its client holds, which is the fragment.
//
// The outline is scanned over the file the renderer titled, and its offsets are
// moved past the title, which is part of the text the caller holds.
func moonshotServiceSourceOutline(body string, answer websearch.Answer, language string) string {
	if language == "" {
		return ""
	}
	return request.RenderTitledSourceOutline(body, answer.Meta.Title, language)
}

// moonshotServiceRefund releases the reservation of a call that produced
// nothing. The upstream bills only a successful answer, so neither does this
// server.
func moonshotServiceRefund(c *gin.Context, info *relaycommon.RelayInfo, operation, outcome string, cached bool) {
	appmetrics.ObserveMoonshotServiceRequest(operation, outcome, moonshotServiceCacheLabel(cached))
	if outcome == moonshotServiceOutcomeEmpty {
		info.ToolExecution.Outcome = "empty"
	}
	requestWebsearchRefund(c, info)
}

// moonshotServiceCacheLabel names where the answer came from, which is how a
// cache hit is told apart from an upstream call in the metric.
func moonshotServiceCacheLabel(cached bool) string {
	if cached {
		return moonshotServiceCacheHit
	}
	return moonshotServiceCacheMiss
}

func writeMoonshotServiceBody(c *gin.Context, answer websearch.Answer, fallbackContentType string) {
	contentType := answer.ContentType
	if contentType == "" {
		contentType = fallbackContentType
	}
	c.Header("Content-Type", contentType)
	c.Writer.WriteHeader(http.StatusOK)
	if _, err := c.Writer.Write(answer.Body); err != nil {
		logger.LogWarn(c.Request.Context(), "moonshot service: writing the answer failed: %v", err)
	}
}

// writeMoonshotServiceEmptySearch answers a search that produced no hit. The
// client reads the empty array as "nothing found" rather than as a failure, and
// the body is the renderer's own empty document so an empty answer carries the
// same Content-Type as a full one.
func writeMoonshotServiceEmptySearch(c *gin.Context) {
	renderer := response.For(abstract.ContractMoonshotSearch)
	if renderer != nil {
		if body, err := renderer.RenderSearch(abstract.Search{}); err == nil {
			c.Header("Content-Type", renderer.ContentType())
			c.Writer.WriteHeader(http.StatusOK)
			if _, writeErr := c.Writer.Write(body); writeErr != nil {
				logger.LogWarn(c.Request.Context(), "moonshot service: writing the empty answer failed: %v", writeErr)
			}
			return
		}
	}
	c.Header("Content-Type", "application/json")
	c.Writer.WriteHeader(http.StatusOK)
	if _, err := c.Writer.Write([]byte(emptyMoonshotSearchBody)); err != nil {
		logger.LogWarn(c.Request.Context(), "moonshot service: writing the empty answer failed: %v", err)
	}
}

// emptyMoonshotSearchBody is the last resort when the renderer cannot build the
// empty document, which only happens if the renderer registry lost this
// contract.
const emptyMoonshotSearchBody = `{"search_results":[]}`

func writeMoonshotServicePage(c *gin.Context, content string) {
	c.Header("Content-Type", "text/markdown; charset=utf-8")
	// The body is a page, not a format string: a percent sign inside it must
	// reach the client unchanged.
	c.String(http.StatusOK, "%s", content)
}
