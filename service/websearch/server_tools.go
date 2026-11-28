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

func ServerToolDefinitions() []dto.ToolCallRequest {
	return []dto.ToolCallRequest{
		{Type: "function", Function: dto.FunctionRequest{
			Name: ServerSearchTool, Description: "Search the web for relevant pages.",
			Parameters: json.RawMessage(`{"type":"object","properties":{"query":{"type":"string"},"count":{"type":"integer","minimum":1,"maximum":20}},"required":["query"],"additionalProperties":false}`),
		}},
		{Type: "function", Function: dto.FunctionRequest{
			Name: ServerFetchTool, Description: "Read the text of a public web page.",
			Parameters: json.RawMessage(`{"type":"object","properties":{"url":{"type":"string"}},"required":["url"],"additionalProperties":false}`),
		}},
	}
}

// ServerToolExecution is one authorized request whose caller owns billing and response delivery.
type ServerToolExecution struct {
	Context *gin.Context
	Info    *relaycommon.RelayInfo
	query   request.Query
	channel abstract.ChannelContext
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
			URL string `json:"url"`
		}
		if err := decoder.Decode(&args); err != nil || !json.Valid(arguments) {
			return query, "", "", errors.New("web_fetch requires a URL")
		}
		parsed, err := url.Parse(args.URL)
		if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Hostname() == "" || parsed.User != nil {
			return query, "", "", errors.New("web_fetch requires an HTTP or HTTPS URL without credentials")
		}
		query = request.Query{Contract: abstract.ContractToolsFetch, URL: args.URL}
		query.Raw, _ = json.Marshal(args)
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
		return Answer{}, types.NewError(err, types.ErrorCodeDoRequestFailed)
	}
	if answer.StatusCode < 200 || answer.StatusCode >= 300 {
		resp := &http.Response{StatusCode: answer.StatusCode, Header: answer.Header, Body: http.NoBody, Request: tool.Context.Request}
		return answer, service.RelayErrorHandler(ctx, resp, false)
	}
	return answer, nil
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
	body, err := response.For(query.Contract).RenderFetch(abstract.Fetch{})
	return Answer{StatusCode: http.StatusOK, Body: body}, err
}

func (tool *ServerToolExecution) Billable(answer Answer) bool {
	if answer.StatusCode < 200 || answer.StatusCode >= 300 {
		return false
	}
	if tool.query.Contract.IsSearch() {
		results := gjson.GetBytes(answer.Body, "results")
		return results.IsArray() && len(results.Array()) != 0
	}
	return gjson.GetBytes(answer.Body, "content").String() != ""
}
