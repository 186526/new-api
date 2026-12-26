package mcp

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relay"
	"github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/safeguard"
	"github.com/QuantumNous/new-api/service/toolsauth"
	"github.com/QuantumNous/new-api/service/websearch"
	"github.com/QuantumNous/new-api/service/websearch/abstract"
	websearchrequest "github.com/QuantumNous/new-api/service/websearch/request"
	"github.com/QuantumNous/new-api/setting/safeguard_setting"
	"github.com/QuantumNous/new-api/setting/websearch_setting"
	"github.com/gin-gonic/gin"
)

func Tools(version string) []Tool {
	definitions := websearch.ServerToolDefinitions()
	schemas := websearch.ServerToolOutputSchemas()
	definitions = append(definitions, safeguard.ServerToolDefinitions()...)
	schemas[safeguard.ServerToolName] = safeguard.ServerToolOutputSchema()
	structured := SupportsStructuredResults(version)
	tools := make([]Tool, 0, len(definitions))
	for _, definition := range definitions {
		function := definition.Function
		tool := Tool{Name: function.Name, Description: function.Description, InputSchema: function.Parameters}
		if structured {
			tool.OutputSchema = schemas[function.Name]
		}
		tools = append(tools, tool)
	}
	return tools
}

func ExecuteTool(c *gin.Context, call ToolCall) (ToolResult, *types.NewAPIError) {
	common.SetContextKey(c, constant.ContextKeyRequestStartTime, time.Now())
	return executeAuthorizedTool(c, call, structuredFor(c))
}

// serverToolContract names the behavior a declared tool selects. Web search and
// fetch share the websearch contract; the safeguard judge has its own contract.
type serverToolContract string

const (
	contractSafeguard serverToolContract = "safeguard/classifier"
	contractWebSearch serverToolContract = "tools/search"
	contractWebFetch  serverToolContract = "tools/fetch"
)

func contractForTool(name string) serverToolContract {
	switch name {
	case safeguard.ServerToolName:
		return contractSafeguard
	case websearch.ServerFetchTool:
		return contractWebFetch
	default:
		return contractWebSearch
	}
}

func executeAuthorizedTool(c *gin.Context, call ToolCall, structured bool) (ToolResult, *types.NewAPIError) {
	contract := contractForTool(call.Name)
	if contract == contractSafeguard {
		return executeSafeguardTool(c, call, structured)
	}
	tool, apiErr := websearch.AuthorizeServerToolOn(c, websearchrequest.SurfaceMCP, call.Name, call.Arguments)
	if apiErr != nil {
		return ToolResult{}, apiErr
	}
	if relayconstant.IsPlaygroundPath(c.Request.URL.Path) {
		tool.Info.IsPlayground = true
	}
	return executeWebSearchTool(tool, contract, structured)
}

func executeSafeguardTool(c *gin.Context, call ToolCall, structured bool) (ToolResult, *types.NewAPIError) {
	if !toolsauth.Allowed(c, constant.ToolsSafeguardModel) {
		return ToolResult{}, types.NewErrorWithStatusCode(errors.New("this API key cannot call the safeguard classifier"), types.ErrorCodeInvalidRequest, http.StatusForbidden, types.ErrOptionWithSkipRetry())
	}
	if !safeguard.Ready(safeguard_setting.Get()) {
		return ToolResult{}, types.NewErrorWithStatusCode(errors.New("the safeguard classifier is not enabled"), types.ErrorCodeInvalidRequest, http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry())
	}
	request, err := safeguard.ParseServerTool(call.Arguments)
	if err != nil {
		return ToolResult{}, types.NewErrorWithStatusCode(err, types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	started := time.Now()
	result, err := safeguard.NewClassifier().Classify(c.Request.Context(), safeguard.ClassifyRequest{
		ToolCalls: request.ToolUses, Transcript: request.Transcript,
		PermissionMode: request.PermissionMode, Guidance: request.Guidance,
		GinContext: c,
	})
	if err != nil {
		return ToolResult{}, types.NewErrorWithStatusCode(err, types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	payload := safeguardResult(result, time.Since(started))
	encoded, err := json.Marshal(payload)
	if err != nil {
		return ToolResult{}, types.NewError(err, types.ErrorCodeJsonMarshalFailed, types.ErrOptionWithSkipRetry())
	}
	toolResult := ToolResult{Content: []TextContent{{Type: "text", Text: string(encoded)}}}
	if structured {
		toolResult.StructuredContent = encoded
	}
	return toolResult, nil
}

type safeguardVerdictResult struct {
	Flagged     bool   `json:"flagged"`
	Explanation string `json:"explanation,omitempty"`
}

type safeguardToolResult struct {
	Status   string                            `json:"status"`
	Backend  string                            `json:"backend"`
	Model    string                            `json:"model"`
	Flagged  bool                              `json:"flagged"`
	Verdicts map[string]safeguardVerdictResult `json:"verdicts"`
	Elapsed  int64                             `json:"elapsed_ms"`
}

func safeguardResult(result safeguard.ClassifyResult, elapsed time.Duration) safeguardToolResult {
	verdicts := make(map[string]safeguardVerdictResult, len(result.Verdicts))
	for index, verdict := range result.Verdicts {
		id := verdict.ID
		if id == "" {
			id = "call_" + strconv.Itoa(index)
		}
		verdicts[id] = safeguardVerdictResult{Flagged: verdict.Flagged, Explanation: verdict.Explanation}
	}
	return safeguardToolResult{
		Status: result.Status, Backend: result.Backend, Model: result.Model,
		Flagged: result.Flagged(), Verdicts: verdicts, Elapsed: elapsed.Milliseconds(),
	}
}

// structuredFor reports whether the request this context carries is answered
// under a protocol version that has structured results. The controller sets the
// version on the context before it calls the executor.
func structuredFor(c *gin.Context) bool {
	version, _ := c.Get(ProtocolVersionContextKey)
	negotiated, _ := version.(string)
	return SupportsStructuredResults(negotiated)
}

func executeWebSearchTool(tool *websearch.ServerToolExecution, declared serverToolContract, structured bool) (ToolResult, *types.NewAPIError) {
	ctx, info := tool.Context, tool.Info
	contract := abstract.ContractToolsFetch
	if declared == contractWebSearch {
		contract = abstract.ContractToolsSearch
	}
	if apiErr := relay.PrepareRequestBilling(ctx, info); apiErr != nil {
		// A refused pre-consume leaves nothing to refund, and recording a tool
		// execution here would file a failed search for a call that never ran.
		if info.Billing != nil {
			service.RefundRequestBilling(ctx, info)
		}
		return ToolResult{}, apiErr
	}
	info.ToolExecution = &relaycommon.ToolExecutionMeta{Contract: string(contract), Outcome: "unavailable"}
	var adaptor channel.WebSearchAdaptor
	if info.ChannelId > 0 {
		adaptor, _ = relay.GetAdaptor(info.ApiType).(channel.WebSearchAdaptor)
	}
	answer, apiErr := tool.Execute(adaptor)
	info.ToolExecution.Provider = answer.Provider
	info.ToolExecution.CacheHit = answer.Cached
	if apiErr != nil {
		info.ToolExecution.Outcome = "upstream_error"
		relay.RefundFailedRequestBilling(ctx, info, apiErr)
		return failedToolResult(tool, apiErr, structured), nil
	}
	if answer.Origin == abstract.OriginGlobalCredential || answer.Provider == websearch_setting.ProviderLocal {
		info.ChannelId = 0
		common.SetContextKey(ctx, constant.ContextKeyChannelId, 0)
		common.SetContextKey(ctx, constant.ContextKeyChannelName, "")
	}
	// A page the target refused is a result about that page, not a failure of the
	// call: the body carries the reason the fetch was blocked, and the caller that
	// reads it learns not to repeat the same URL.
	if tool.Blocked() {
		info.ToolExecution.Outcome = "empty"
		service.RefundRequestBilling(ctx, info)
		return FailedToolResultWithReason(string(answer.Body)), nil
	}
	if !tool.Billable(answer) {
		info.ToolExecution.Outcome = "empty"
		service.RefundRequestBilling(ctx, info)
		return FailedToolResult(), nil
	}
	info.ToolExecution.Outcome = "success"
	service.PostTextConsumeQuota(ctx, info, &dto.Usage{}, nil)
	result := ToolResult{Content: []TextContent{{Type: "text", Text: string(answer.Body)}}}
	if structured {
		result.StructuredContent = structuredAnswer(tool, answer)
	}
	return result, nil
}

// failedToolResult is the result of a call that could not read its target. From
// 2025-06-18 on it carries the code and the message, so a client that reads
// results as data can tell a missing page from an unreachable host; a client on an
// older version reads the empty error result it always did.
func failedToolResult(tool *websearch.ServerToolExecution, apiErr *types.NewAPIError, structured bool) ToolResult {
	if !structured {
		return FailedToolResult()
	}
	message := apiErr.MaskSensitiveError(toolMaskedAddresses(tool)...)
	payload := websearch.FailedFetchPayload(apiErr, message)
	if payload == nil {
		return FailedToolResult()
	}
	return FailedToolResultWithReason(string(payload))
}

// toolMaskedAddresses are the upstreams an error from this call names, and the
// global Exa endpoint beside them: the global credential is a candidate for every
// request, so a failure that went out through it reports an address the selected
// channel never names.
func toolMaskedAddresses(tool *websearch.ServerToolExecution) []string {
	return append(common.UpstreamAddresses(tool.Context), websearch_setting.CustomExaEndpoint())
}

// structuredAnswer writes the machine-readable half of a successful fetch. A
// search answers its hits; a fetch answers the page's address, its title, and the
// range this answer holds.
//
// A native answer is the provider's own document, but it is still a document of
// the tool's contract, so it is read the way this server reads any other: a
// search's hits are the members the contract names, and a page the provider wrote
// carries no paging members. A body that is not the contract's document answers
// nothing, and the client reads the text content alone.
func structuredAnswer(tool *websearch.ServerToolExecution, answer websearch.Answer) json.RawMessage {
	if tool.Searches() {
		return structuredSearch(answer.Body)
	}
	meta := answer.Meta
	if meta.Title == "" && meta.TotalChars == 0 {
		// A provider's own page is the document the client asked for, but this
		// server did not read it, so it reports the address it holds and no range.
		return nil
	}
	payload := struct {
		URL        string                          `json:"url,omitempty"`
		FinalURL   *string                         `json:"final_url"`
		Title      *string                         `json:"title"`
		Truncated  bool                            `json:"truncated"`
		TotalChars int                             `json:"total_chars"`
		NextOffset *int                            `json:"next_offset"`
		Outline    []websearchrequest.OutlineEntry `json:"outline,omitempty"`
	}{
		URL:        tool.RequestedURL(),
		FinalURL:   optionalString(meta.FinalURL),
		Title:      optionalString(meta.Title),
		Truncated:  meta.Truncated,
		TotalChars: meta.TotalChars,
		Outline:    meta.Outline,
	}
	if meta.Truncated {
		next := meta.NextOffset
		payload.NextOffset = &next
	}
	return marshalStructured(payload)
}

// structuredSearch writes a search answer's hits as data. A body the parser cannot
// read answers nothing rather than an empty list, which would read as "no hit".
func structuredSearch(body []byte) json.RawMessage {
	var document struct {
		Results []searchHit `json:"results"`
	}
	if err := json.Unmarshal(body, &document); err != nil || document.Results == nil {
		return nil
	}
	return marshalStructured(struct {
		Results []searchHit `json:"results"`
	}{Results: document.Results})
}

// searchHit is one hit as the tool documentation names it.
type searchHit struct {
	Title   string `json:"title"`
	URL     string `json:"url"`
	Snippet string `json:"snippet"`
}

// marshalStructured encodes one structured result. A value that cannot be encoded
// answers nothing, so the caller falls back to the text content alone.
func marshalStructured(value any) json.RawMessage {
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	return encoded
}

// optionalString keeps an absent value out of the document as null rather than as
// an empty string, which a client would read as a name the page wrote.
func optionalString(text string) *string {
	if text == "" {
		return nil
	}
	return &text
}
