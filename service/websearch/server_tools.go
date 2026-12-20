package websearch

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	hostdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/websearch/abstract"
	"github.com/QuantumNous/new-api/service/websearch/request"
	"github.com/QuantumNous/new-api/service/websearch/response"
	"github.com/QuantumNous/new-api/setting/websearch_setting"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

const (
	ServerSearchTool = "web_search"
	ServerFetchTool  = "web_fetch"
	maxServerResults = 20
)

// serverFetchDescription is what a model reads before calling web_fetch. It says
// what the fetch is — one static GET of a public page, with no script run and no
// login — and what to do with a long answer, because a model that does not know
// a page continues reads a truncated body as the whole page.
//
// One paragraph is published to two surfaces: the injected tool of a chat request
// and the MCP tool. They share the schema and this text but not the transport
// that follows the call — the injected result is cut at 64 KiB by
// relay.limitToolResult and the MCP result is not — so the cut is stated as what
// happens to a result in a chat request rather than as a property of the tool,
// which would be false for an MCP client. A model reading it on either surface is
// told to name max_chars, which is the advice that holds on both.
const serverFetchDescription = "Fetch a public HTTP(S) web page and return its text as Markdown. " +
	"This is a static HTTP GET only: no JavaScript is run and no login is used, so a page that builds itself in the browser may return little. " +
	"A call with url alone returns the page as the transport allows: in a chat request a result over the tool result limit is cut, with no footer in what remains, while an MCP client receives the page whole. " +
	"Pass max_chars on a long page to read a range, and offset to start it, both counted in characters. " +
	"offset alone reads on from that character. " +
	"A range on a page whose characters take many bytes may be shorter than max_chars asked for; the footer names the range the answer holds. " +
	"For long pages that are truncated, check the truncation footer for the section outline and the next offset, then call web_fetch again with the desired offset. " +
	"A source file (a URL ending in .go, .ts, .py, .rs and the like) answers with a code outline that names each declaration's own offset and len: read one declaration with that offset and max_chars instead of paging through the file. " +
	"Do not fetch the same page repeatedly: continue with offset instead of refetching."

func ServerToolDefinitions() []dto.ToolCallRequest {
	return []dto.ToolCallRequest{
		{Type: "function", Function: dto.FunctionRequest{
			Name: ServerSearchTool, Description: "Search the web for relevant pages.",
			Parameters: json.RawMessage(`{"type":"object","properties":{"query":{"type":"string"},"count":{"type":"integer","minimum":1,"maximum":20}},"required":["query"],"additionalProperties":false}`),
		}},
		{Type: "function", Function: dto.FunctionRequest{
			Name: ServerFetchTool, Description: serverFetchDescription,
			Parameters: json.RawMessage(fmt.Sprintf(`{"type":"object","properties":{"url":{"type":"string"},"offset":{"type":"integer","minimum":0},"max_chars":{"type":"integer","minimum":1,"maximum":%d},"include_links":{"type":"boolean"}},"required":["url"],"additionalProperties":false}`, request.MaxPagingMaxChars)),
		}},
	}
}

// ServerToolExecution is one authorized request whose caller owns billing and response delivery.
type ServerToolExecution struct {
	Context *gin.Context
	Info    *relaycommon.RelayInfo
	query   request.Query
	channel abstract.ChannelContext
	// blockedPage reports that the fetch answered with the reason it was refused
	// rather than with a page. The body carries that reason so the model can read
	// why the fetch failed, and the call is still not billable: nothing was read.
	blockedPage bool
}

func AuthorizeServerTool(c *gin.Context, name string, arguments json.RawMessage) (*ServerToolExecution, *types.NewAPIError) {
	query, modelName, path, err := parseServerTool(name, arguments)
	if err != nil {
		return nil, types.NewErrorWithStatusCode(err, types.ErrorCodeInvalidRequest, http.StatusBadRequest)
	}
	userID := common.GetContextKeyInt(c, constant.ContextKeyUserId)
	if userID <= 0 {
		return nil, types.NewErrorWithStatusCode(errors.New("authentication required"), types.ErrorCodeInvalidRequest, http.StatusUnauthorized)
	}
	if common.GetContextKeyBool(c, constant.ContextKeyTokenModelLimitEnabled) {
		allowed, _ := common.GetContextKeyType[map[string]bool](c, constant.ContextKeyTokenModelLimit)
		if !middleware.TokenModelLimitAllows(allowed, modelName) {
			return nil, types.NewErrorWithStatusCode(errors.New("token cannot use this tool model"), types.ErrorCodeInvalidRequest, http.StatusForbidden)
		}
	}
	policy := service.WebSearchPolicyForContract(c, query.Contract)
	toolContext := serverToolContext(c, path, query.Raw)
	return selectServerTool(toolContext, policy, query, modelName)
}

func serverToolContext(c *gin.Context, path string, body []byte) *gin.Context {
	tool := c.Copy()
	req, _ := http.NewRequestWithContext(c.Request.Context(), http.MethodPost, path, bytes.NewReader(body))
	req.Header = c.Request.Header.Clone()
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	tool.Request = req
	for _, key := range []string{
		common.KeyBodyStorage, common.KeyRequestBody, string(constant.ContextKeyAutoGroup), string(constant.ContextKeyAutoGroupIndex),
		string(constant.ContextKeyAutoGroupRetryIndex), string(constant.ContextKeyChannelOrganization), "api_version", "region",
		"builtin_tools_group", "channel_affinity_cache_key", "channel_affinity_log_info", "channel_affinity_meta", "channel_affinity_retry_offset",
		"channel_affinity_skip_retry_on_failure", "request_policy_state", "use_channel", "expected_task_plugin_key",
	} {
		delete(tool.Keys, key)
	}
	constraints := service.GetChannelConstraints(c)
	toolConstraints := &hostdto.ChannelConstraints{Pins: slices.Clone(constraints.Pins)}
	for _, filter := range constraints.Filters {
		if filter.Kind != hostdto.FilterRequestPath {
			toolConstraints.AddFilter(filter)
		}
	}
	toolConstraints.AddFilter(hostdto.ChannelFilter{Kind: hostdto.FilterRequestPath, RequestPath: path})
	common.SetContextKey(tool, constant.ContextKeyChannelConstraints, toolConstraints)
	return tool
}

func selectServerTool(c *gin.Context, policy service.WebSearchGroupPolicy, query request.Query, modelName string) (*ServerToolExecution, *types.NewAPIError) {
	defer common.CleanupBodyStorage(c)
	group := common.GetContextKeyString(c, constant.ContextKeyUsingGroup)
	if policy.Disabled(group) {
		return nil, types.NewErrorWithStatusCode(service.ErrWebSearchGroupDisabled, service.WebSearchGroupDisabledCode, http.StatusForbidden)
	}
	selected, selectedGroup, selectErr := service.SelectChannelForRequest(c, modelName, &service.RetryParam{
		Ctx: c, ModelName: modelName, TokenGroup: group, RequestPath: c.Request.URL.Path,
	})
	if selectErr != nil {
		message := selectErr.Message
		if message == "" {
			message = i18n.T(c, selectErr.MessageID, selectErr.Params)
		}
		return nil, types.NewErrorWithStatusCode(errors.New(message), selectErr.Code, selectErr.StatusCode)
	}
	if selectedGroup != "" {
		group = selectedGroup
	}
	common.SetContextKey(c, constant.ContextKeyUsingGroup, group)
	var channelContext abstract.ChannelContext
	if selected != nil {
		if apiErr := middleware.SetupContextForSelectedChannel(c, selected, modelName); apiErr != nil {
			return nil, apiErr
		}
		channelContext = abstract.ChannelContext{
			ChannelID: selected.Id, ChannelType: selected.Type, BaseURL: selected.GetBaseURL(), CustomTools: selected.CustomTools,
			Key: common.GetContextKeyString(c, constant.ContextKeyChannelKey), Settings: selected.GetSetting(), ModelMapping: selected.GetModelMapping(),
		}
	} else {
		common.SetContextKey(c, constant.ContextKeyOriginalModel, modelName)
	}
	ctx := abstract.WithCacheTenant(c.Request.Context(), common.GetContextKeyInt(c, constant.ContextKeyUserId))
	c.Request = c.Request.WithContext(abstract.WithRoutingPolicy(ctx, policy.Routing(group)))
	toolRequest := &dto.DeepSeekToolsRequest{Model: modelName, RawBody: query.Raw}
	info, err := relaycommon.GenRelayInfo(c, types.RelayFormatDeepSeekTools, toolRequest, nil)
	if err != nil {
		return nil, types.NewError(err, types.ErrorCodeInvalidRequest)
	}
	if selected != nil {
		info.InitChannelMeta(c)
	} else {
		info.ChannelMeta = &relaycommon.ChannelMeta{}
	}
	info.BillingRequestInput = &billingexpr.RequestInput{Body: query.Raw, Headers: info.RequestHeaders}
	return &ServerToolExecution{Context: c, Info: info, query: query, channel: channelContext}, nil
}

func parseServerTool(name string, arguments json.RawMessage) (request.Query, string, string, error) {
	var query request.Query
	if len(bytes.TrimSpace(arguments)) == 0 || bytes.TrimSpace(arguments)[0] != '{' {
		return query, "", "", errors.New("tool arguments must be a JSON object")
	}
	decoder := json.NewDecoder(bytes.NewReader(arguments))
	decoder.DisallowUnknownFields()
	switch name {
	case ServerSearchTool:
		var args struct {
			Query string `json:"query"`
			Count *int   `json:"count,omitempty"`
		}
		if err := decoder.Decode(&args); err != nil || !json.Valid(arguments) || strings.TrimSpace(args.Query) == "" ||
			(args.Count != nil && (*args.Count < 1 || *args.Count > maxServerResults)) {
			return query, "", "", fmt.Errorf("web_search requires a query and an optional count between 1 and %d", maxServerResults)
		}
		query = request.Query{Contract: abstract.ContractToolsSearch, Text: args.Query}
		if args.Count != nil {
			query.Count = *args.Count
		}
		query.Raw, _ = json.Marshal(args)
		return query, constant.ToolsSearchModel, "/v1/tools/search", nil
	case ServerFetchTool:
		var args struct {
			URL          string `json:"url"`
			Offset       *int   `json:"offset,omitempty"`
			MaxChars     *int   `json:"max_chars,omitempty"`
			IncludeLinks *bool  `json:"include_links,omitempty"`
		}
		if err := decoder.Decode(&args); err != nil || !json.Valid(arguments) {
			return query, "", "", errors.New("web_fetch requires a URL")
		}
		if args.Offset != nil && *args.Offset < 0 {
			return query, "", "", errors.New("web_fetch offset must not be negative")
		}
		if args.MaxChars != nil && (*args.MaxChars < 1 || *args.MaxChars > request.MaxPagingMaxChars) {
			return query, "", "", fmt.Errorf("web_fetch max_chars must be between 1 and %d", request.MaxPagingMaxChars)
		}
		parsed, err := url.Parse(args.URL)
		if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Hostname() == "" || parsed.User != nil {
			return query, "", "", errors.New("web_fetch requires an HTTP or HTTPS URL without credentials")
		}
		query = request.Query{Contract: abstract.ContractToolsFetch, URL: args.URL, IncludeLinks: args.IncludeLinks}
		if args.Offset != nil {
			query.Offset = *args.Offset
		}
		if args.MaxChars != nil {
			query.MaxChars = *args.MaxChars
		} else if query.Offset > 0 {
			// An offset with no length is a caller reading on from a page it has
			// started, so it gets one page-sized answer rather than an unbounded one.
			query.MaxChars = request.DefaultPagingMaxChars
		}
		// Raw is what a native upstream reads, so it carries only the member that
		// upstream publishes. offset and max_chars describe how much of the answer
		// to show, so they are applied to whichever provider answered rather than
		// forwarded: an upstream that does not page would refuse the body.
		query.Raw, _ = json.Marshal(struct {
			URL string `json:"url"`
		}{URL: args.URL})
		return query, constant.ToolsFetchModel, "/v1/tools/fetch", nil
	default:
		return query, "", "", errors.New("unknown server tool")
	}
}

func (tool *ServerToolExecution) Execute(adaptor channel.WebSearchAdaptor) (Answer, *types.NewAPIError) {
	query := tool.query
	if adaptor != nil {
		upstream, err := adaptor.PrepareWebSearch(tool.Context, tool.Info, query.Contract)
		if err != nil && !errors.Is(err, ErrUnsupportedChannel) {
			return Answer{}, types.NewError(err, types.ErrorCodeConvertRequestFailed)
		}
		query.Endpoint, query.EndpointProvider, query.Model, query.Prepare = upstream.Endpoint, upstream.Provider, upstream.Model, upstream.Prepare
	}
	ctx := tool.Context.Request.Context()
	if query.Contract.IsSearch() && query.Count == 0 {
		if policy, ok := abstract.RequestRoutingPolicy(ctx); ok && policy.Settings.FallbackEnabled {
			query.Count = websearch_setting.DefaultSearchResultCount
			query.Raw, _ = json.Marshal(struct {
				Query string `json:"query"`
				Count int    `json:"count"`
			}{Query: query.Text, Count: query.Count})
		}
	}
	LogCandidates(ctx, tool.channel, query.Contract)
	answer, err := tool.run(query)
	if err != nil {
		return Answer{}, serverToolError(err)
	}
	if answer.StatusCode < 200 || answer.StatusCode >= 300 {
		resp := &http.Response{StatusCode: answer.StatusCode, Header: answer.Header, Body: http.NoBody, Request: tool.Context.Request}
		return answer, service.RelayErrorHandler(ctx, resp, false)
	}
	answer.Body = pageServerToolAnswer(answer.Body, answer.Provider, query)
	return answer, nil
}

// pageServerToolAnswer cuts one fetched answer down to the range the caller
// asked for and appends the truncation footer that names the rest of the page.
//
// The local fetcher has already sliced its own answer, because the whole page it
// slices is the one it caches; cutting that answer again would take a range of a
// range. Every other provider returns one body of the whole page, so its answer
// is cut here: one definition of what a paged answer is, applied to every
// provider that does not page itself. A query with no offset and no length is
// returned untouched, so a caller that predates paging reads exactly what it read
// before.
func pageServerToolAnswer(body []byte, provider string, query request.Query) []byte {
	if query.Contract != abstract.ContractToolsFetch || provider == websearch_setting.ProviderLocal ||
		(query.Offset <= 0 && query.MaxChars <= 0) {
		return body
	}
	var page struct {
		Title   string `json:"title"`
		Content string `json:"content"`
	}
	if err := json.Unmarshal(body, &page); err != nil {
		return body
	}
	sliced := request.SlicePage(page.Title, page.Content, query.Offset, query.MaxChars)
	if sliced.Content == page.Content && sliced.Title == page.Title {
		return body
	}
	// The title is written into the same document as the text and the page chooses
	// it, so it is clamped here too: a long one would otherwise push the footer past
	// the tool result limit.
	page.Title = sliced.Title
	page.Content = sliced.Content
	paged, err := marshalLiteralFetchPage(page)
	if err != nil {
		return body
	}
	return paged
}

// marshalLiteralFetchPage writes a paged answer the way the renderer writes an
// unpaged one: "<", ">" and "&" stay themselves. encoding/json escapes all three
// by default, which would make a paged answer of a technical page differ from the
// same page read whole.
func marshalLiteralFetchPage(page struct {
	Title   string `json:"title"`
	Content string `json:"content"`
}) ([]byte, error) {
	var body bytes.Buffer
	encoder := json.NewEncoder(&body)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(page); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(body.Bytes(), []byte("\n")), nil
}

// serverToolError is the error one failed server tool call becomes. A target
// that answered keeps its own status, so a page that does not exist or refuses
// this fetch reaches the model as that refusal instead of as a gateway fault;
// every other failure stays the gateway error the call reported before.
func serverToolError(err error) *types.NewAPIError {
	if status, answered := request.FetchAnswerStatus(err); answered {
		return types.NewErrorWithStatusCode(err, types.ErrorCodeBadResponseStatusCode, status, types.ErrOptionWithSkipRetry())
	}
	return types.NewError(err, types.ErrorCodeDoRequestFailed)
}

func (tool *ServerToolExecution) run(query request.Query) (Answer, error) {
	ctx := tool.Context.Request.Context()
	if query.Contract.IsSearch() {
		answer, err := Search(ctx, tool.channel, query)
		if !errors.Is(err, ErrEmptyResults) {
			return answer, err
		}
		body, err := response.For(query.Contract).RenderSearch(abstract.Search{})
		return Answer{StatusCode: http.StatusOK, Body: body}, err
	}
	answer, err := Fetch(ctx, tool.channel, query)
	if !errors.Is(err, ErrEmptyContent) {
		return answer, err
	}
	refused := abstract.Fetch{}
	if reason, blocked := request.FetchBlocked(err); blocked {
		logger.LogWarn(ctx, "websearch: fetch %s was refused as blocked content: %s", query.URL, reason)
		// The model reads this answer, so the reason travels with it. An empty
		// page reads the same whether the target refused the fetch or the page
		// was blank, and a model that cannot tell them apart fetches the same URL
		// again. The reason is the detector's own sentence, so it names the kind
		// of block without adding anything the detector did not find.
		refused.Page.Content = blockedFetchNote(reason)
		tool.blockedPage = true
	}
	body, err := response.For(query.Contract).RenderFetch(refused)
	return Answer{StatusCode: http.StatusOK, Body: body}, err
}

// blockedFetchNote is the content a refused fetch answers with. It carries the
// reason the detector reported and what to do instead, because a model that
// reads only an empty page repeats the same call.
func blockedFetchNote(reason string) string {
	return "web_fetch did not receive the page. The target served a block instead, because " + reason + ". " +
		"Fetching the same URL again returns the same answer, so read this page through a search result summary instead, or fetch a different source."
}

func (tool *ServerToolExecution) Billable(answer Answer) bool {
	if answer.StatusCode < 200 || answer.StatusCode >= 300 {
		return false
	}
	// A refused fetch carries its reason instead of a page, so the content it
	// answers with is not something a caller pays for.
	if tool.query.Contract == abstract.ContractToolsFetch && tool.blockedPage {
		return false
	}
	if tool.query.Contract.IsSearch() {
		results := gjson.GetBytes(answer.Body, "results")
		return results.IsArray() && len(results.Array()) != 0
	}
	return gjson.GetBytes(answer.Body, "content").String() != ""
}
