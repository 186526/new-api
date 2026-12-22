package relay

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/pkg/toolcatalog"
	"github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/websearch"
	"github.com/QuantumNous/new-api/service/websearch/abstract"
	websearchrequest "github.com/QuantumNous/new-api/service/websearch/request"
	"github.com/QuantumNous/new-api/setting/websearch_setting"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const (
	ginKeyServerSearchRound = "server_search_round"
	maxSearchRounds         = 3
	maxToolCallsPerRound    = 4
	maxServerToolCalls      = 6
	maxToolResultBytes      = 64 << 10
	maxSearchReplyBytes     = 16 << 20
)

// searchCallBudget is what one search turn may spend on server tool calls. A
// call that reads on in a document the turn already read continues that read
// instead of starting a new one, so it takes no slot: the truncation footer asks
// the model to page a long document, and a slot per range would end the document
// after one or two of them. A call that reads a document for the first time, and
// a call that reads no document at all, still cost a slot, so the number of
// documents one turn can reach is what it was.
type searchCallBudget struct {
	calls     int
	documents map[string]bool
}

func newSearchCallBudget() *searchCallBudget {
	return &searchCallBudget{documents: make(map[string]bool)}
}

// exhausted reports whether the turn has spent every slot it has.
func (budget *searchCallBudget) exhausted() bool {
	return budget.calls >= maxServerToolCalls
}

// spend records one call and reports whether it fits the budget. The first read
// of a document takes a slot and is remembered; reading that same document again
// is a continuation and costs nothing.
func (budget *searchCallBudget) spend(call dto.ToolCallRequest) bool {
	document := fetchDocument(call)
	if document != "" && budget.documents[document] {
		return true
	}
	if budget.calls >= maxServerToolCalls {
		return false
	}
	budget.calls++
	if document != "" {
		budget.documents[document] = true
	}
	return true
}

// fetchCharges is what one search request has paid a fetch for. A later range of
// a document it already paid for is answered from the copy that read stored, so
// charging it again would price one page once per range read.
type fetchCharges struct {
	paid map[string]bool
}

func newFetchCharges() *fetchCharges {
	return &fetchCharges{paid: make(map[string]bool)}
}

// charging reports whether the request still has to pay for this call.
func (charges *fetchCharges) charging(document string) bool {
	return document == "" || !charges.paid[document]
}

func (charges *fetchCharges) markPaid(document string) {
	if document != "" {
		charges.paid[document] = true
	}
}

// fetchDocument is the document a call reads, or "" for a call that reads none:
// a search, a fetch carrying no address, or anything else. The address is the
// normalised one the fetch cache keys on, so two anchors of one page and two
// ranges of one page name the same document.
func fetchDocument(call dto.ToolCallRequest) string {
	if call.Function.Name != websearch.ServerFetchTool {
		return ""
	}
	address := strings.TrimSpace(gjson.Get(call.Function.Arguments, "url").String())
	if address == "" {
		return ""
	}
	return websearchrequest.FetchDocumentAddress(address)
}

func isServerTool(name string) bool {
	return name == websearch.ServerSearchTool || name == websearch.ServerFetchTool
}

// Keep search types in sync with isOpenAIResponsesWebSearchType (line 846) and isKnownClaudeWebSearchType (line 859) in relaykit/relayconvert/internal/toolconv/decode.go.
func isHostedSearch(kind string) bool {
	switch kind {
	case "web_search", "web_search_2025_08_26", "web_search_preview", "web_search_preview_2025_03_11",
		"web_search_20250305", "web_search_20260209", "web_search_20260318", "web_fetch", "web_fetch_20250910":
		return true
	}
	return false
}

func shouldUseServerSearch(c *gin.Context, info *relaycommon.RelayInfo, req *dto.GeneralOpenAIRequest) bool {
	if info.RelayMode != relayconstant.RelayModeChatCompletions || info.RelayFormat != types.RelayFormatOpenAI || len(req.Messages) == 0 {
		return false
	}
	// The other middle layer answers this request already, and a second loop
	// must never drive the same tool calls.
	if c != nil && c.GetBool(ginKeyServerSearchOwner) {
		return false
	}
	// Run only one candidate at a time, and leave client tool execution to the
	// original single-request path when the client owns part of the tool loop.
	if (req.N != nil && *req.N > 1) || len(gjson.ParseBytes(req.Functions).Array()) > 0 {
		return false
	}
	for _, message := range req.Messages {
		if len(gjson.ParseBytes(message.Tools).Array()) > 0 {
			return false
		}
	}
	hosted := req.WebSearchOptions != nil
	for _, tool := range req.Tools {
		if tool.Type == "function" || tool.Type == "custom" {
			return false
		}
		hosted = hosted || isHostedSearch(tool.Type)
	}
	supportsHosted := toolcatalog.ForChannel(info.ChannelType).Supports(toolcatalog.ToolsSearch)
	mode := strings.ToLower(strings.TrimSpace(info.ChannelSetting.ServerSearch))
	return mode == dto.ServerSearchAlways || !supportsHosted && (hosted || mode == dto.ServerSearchFallback)
}

func runServerSearch(c *gin.Context, info *relaycommon.RelayInfo, request *dto.GeneralOpenAIRequest, round textRound) *types.NewAPIError {
	body, err := newSearchBody(c, request)
	if err != nil {
		return newConvertRequestFailedError(c, info, err)
	}
	var quota service.ServerSearchQuota
	c.Set(ginKeyServerSearchRound, true)
	defer c.Set(ginKeyServerSearchRound, false)
	clientStream := info.IsStream
	expose := info.IsPlayground
	trace := &serverTrace{}
	budget := newSearchCallBudget()
	charges := newFetchCharges()
	originalUsage := info.ResponsesUsageInfo
	originalEstimate := info.GetEstimatePromptTokens()
	originalPromptTokens, _ := common.GetContextKey(c, constant.ContextKeyPromptTokens)
	defer func() {
		info.IsStream = clientStream
		info.SetEstimatePromptTokens(originalEstimate)
		info.ResponsesUsageInfo = originalUsage
		common.SetContextKey(c, constant.ContextKeyPromptTokens, originalPromptTokens)
	}()
	for index := 0; index < maxSearchRounds; index++ {
		final := index == maxSearchRounds-1 || budget.exhausted()
		usage, output, apiErr := runSearchRound(c, info, request, round, body, final)
		if apiErr != nil {
			return apiErr
		}
		if err := quota.AddRound(c, info, usage); err != nil {
			return searchPricingError(err)
		}
		calls, message, err := searchResponseCalls(output.Bytes())
		if err != nil {
			return types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusBadGateway)
		}
		if len(calls) == 0 {
			info.IsStream = clientStream
			if apiErr := writeSearchReply(c, info, output, trace.Entries()); apiErr != nil {
				return apiErr
			}
			quota.Post(c, info)
			return nil
		}
		if final {
			return types.NewOpenAIError(errors.New("upstream returned a server tool call after tools were removed"), types.ErrorCodeBadResponseBody, http.StatusBadGateway)
		}
		body.messages = append(body.messages, message)
		for callIndex, call := range calls {
			result := `{"error":"server tool call limit reached"}`
			skipped := callIndex >= maxToolCallsPerRound || !budget.spend(call)
			if !skipped {
				var apiErr *types.NewAPIError
				result, apiErr = executeSearchCall(c, info, &quota, call, charges)
				if apiErr != nil {
					return apiErr
				}
			}
			if expose {
				trace.Add(serverTraceEntry(call, result, skipped))
			}
			entry, _ := marshalJSON(dto.Message{Role: "tool", Content: result, ToolCallId: call.ID})
			body.messages = append(body.messages, entry)
		}
	}
	return nil
}

// marshalJSON writes a value the way every tool-result document is written: with
// "<", ">" and "&" as themselves. encoding/json escapes those three by default,
// which would spend the model's byte budget on escapes and hand it a page whose
// markup differs from the one the fetch rendered.
func marshalJSON(value any) ([]byte, error) {
	var body bytes.Buffer
	encoder := json.NewEncoder(&body)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	// Encode terminates the document with a newline Marshal does not write.
	return bytes.TrimSuffix(body.Bytes(), []byte("\n")), nil
}

// serverTraceEntry names the call the way the playground renders it: what was
// asked, whether it ran, and what it found.
func serverTraceEntry(call dto.ToolCallRequest, result string, skipped bool) serverToolTraceEntry {
	arguments := gjson.ParseBytes([]byte(call.Function.Arguments))
	entry := serverToolTraceEntry{
		Tool:  call.Function.Name,
		Query: arguments.Get("query").String(),
		URL:   arguments.Get("url").String(),
	}
	if skipped {
		entry.Status = "skipped"
		return entry
	}
	results, count, errText := serverTraceOutcome(call.Function.Name, result, entry.URL)
	if errText != "" {
		entry.Status = "failed"
		entry.Error = errText
		return entry
	}
	entry.Status = "ok"
	entry.Results = results
	entry.ResultsCount = count
	return entry
}

func executeSearchCall(c *gin.Context, chat *relaycommon.RelayInfo, quota *service.ServerSearchQuota, call dto.ToolCallRequest, charges *fetchCharges) (string, *types.NewAPIError) {
	record := service.ServerToolCall{Tool: call.Function.Name}
	tool, apiErr := websearch.AuthorizeServerTool(c, call.Function.Name, json.RawMessage(call.Function.Arguments))
	if apiErr != nil {
		if apiErr.StatusCode == http.StatusForbidden || apiErr.StatusCode == http.StatusUnauthorized {
			types.ErrOptionWithSkipRetry()(apiErr)
			return "", apiErr
		}
		logger.LogWarn(c, common.LogText("server tool %s authorization failed: status_code=%d code=%s message=%s",
			call.Function.Name, apiErr.StatusCode, apiErr.GetErrorCode(), apiErr.MaskSensitiveError(common.UpstreamAddresses(c)...)))
		return serverToolErrorPayload(c, apiErr), nil
	}
	record.Contract = tool.Contract()
	if err := prepareServerToolBilling(tool.Context, tool.Info, chat, quota); err != nil {
		return "", err
	}
	var adaptor channel.WebSearchAdaptor
	if tool.Info.ChannelId > 0 {
		adaptor, _ = GetAdaptor(tool.Info.ApiType).(channel.WebSearchAdaptor)
	}
	service.MarkServerSearchExecuted(c)
	answer, apiErr := tool.Execute(adaptor)
	if apiErr != nil {
		logger.LogWarn(c, common.LogText("server tool %s execution failed: status_code=%d code=%s message=%s",
			call.Function.Name, apiErr.StatusCode, apiErr.GetErrorCode(), apiErr.MaskSensitiveError(common.UpstreamAddresses(tool.Context)...)))
		record.Outcome = "upstream_error"
		quota.AddCall(tool.Info, record)
		return serverToolErrorPayload(tool.Context, apiErr), nil
	}
	record.Provider = answer.Provider
	record.CacheHit = answer.Cached
	billable := tool.Billable(answer)
	record.Outcome = "success"
	if !billable {
		record.Outcome = "empty"
	}
	if billable {
		// The request already paid for this document when it read an earlier range
		// or another anchor of it, and the copy that read stored is what answered
		// this one. A read the cache could not answer went to the source again, so
		// it is a second read and is charged like the first.
		document := fetchDocument(call)
		record.Channel = tool.Info.ChannelId
		if answer.Origin == abstract.OriginGlobalCredential || answer.Provider == websearch_setting.ProviderLocal {
			record.Channel = 0
		}
		if charges.charging(document) || !answer.Cached {
			price, err := service.PriceServerTool(tool.Context, tool.Info)
			if err != nil {
				return "", searchPricingError(err)
			}
			quota.AddTool(tool.Info, price, record.Channel)
			record.Quota = price
			charges.markPaid(document)
		}
	}
	quota.AddCall(tool.Info, record)
	return string(limitToolResult(answer.Body)), nil
}

const tooLargeToolResult = `{"error":"server tool result is too large"}`

// limitToolResult keeps a tool result inside maxToolResultBytes instead of
// dropping the whole call. A search keeps the leading hits that fit, a fetched
// page keeps the part of its body that fits, and the model always reads
// well-formed JSON rather than one sentence saying the answer was too large.
func limitToolResult(body []byte) []byte {
	if len(body) <= maxToolResultBytes {
		return body
	}
	var document map[string]json.RawMessage
	if err := json.Unmarshal(body, &document); err != nil {
		return []byte(tooLargeToolResult)
	}
	if raw, ok := document["results"]; ok {
		if limited, ok := limitSearchResults(document, raw); ok {
			return limited
		}
	}
	if raw, ok := document["content"]; ok && gjson.ParseBytes(raw).Type == gjson.String {
		if limited, ok := shortenMember(document, "content"); ok {
			return limited
		}
	}
	return []byte(tooLargeToolResult)
}

// limitSearchResults keeps as many leading hits as the budget holds. When not
// even the first hit fits, that hit is kept with its text shortened, because a
// single long page body must not cost the model every result.
func limitSearchResults(document map[string]json.RawMessage, raw json.RawMessage) ([]byte, bool) {
	var hits []json.RawMessage
	if err := json.Unmarshal(raw, &hits); err != nil {
		return nil, false
	}
	var kept []json.RawMessage
	var limited []byte
	for _, hit := range hits {
		candidate := append(kept[:len(kept):len(kept)], hit)
		encoded, ok := encodeResults(document, candidate)
		if !ok {
			break
		}
		kept, limited = candidate, encoded
	}
	if limited != nil {
		return limited, true
	}
	return limitSingleHit(document, hits)
}

// limitSingleHit keeps one hit whose own text fills the budget: the content is
// shortened first, then the summary, then the snippet, so the address and the
// leading text survive even when a single page body is longer than the budget.
func limitSingleHit(document map[string]json.RawMessage, hits []json.RawMessage) ([]byte, bool) {
	if len(hits) == 0 {
		return nil, false
	}
	raw, err := marshalJSON(hits[:1])
	if err != nil {
		return nil, false
	}
	document["results"] = raw
	for _, member := range []string{"content", "summary", "snippet"} {
		if limited, ok := shortenMember(document, "results.0."+member); ok {
			return limited, true
		}
	}
	return nil, false
}

// encodeResults writes the kept hits into the document and reports the encoded
// form only when it fits the budget.
func encodeResults(document map[string]json.RawMessage, results []json.RawMessage) ([]byte, bool) {
	// The hits are the tool result the model reads, so the array is written with
	// the same literal characters the rest of the result carries. A raw message
	// is compacted as it is embedded, so escapes written into the array would
	// survive the document around it.
	raw, err := marshalJSON(results)
	if err != nil {
		return nil, false
	}
	document["results"] = raw
	encoded, err := marshalJSON(document)
	if err != nil || len(encoded) > maxToolResultBytes {
		return nil, false
	}
	return encoded, true
}

// shortenMember replaces a string member with the longest prefix of itself that
// still fits the budget. The cut lands on a rune boundary, so the document stays
// valid JSON and valid UTF-8.
func shortenMember(document map[string]json.RawMessage, path string) ([]byte, bool) {
	raw, err := marshalJSON(document)
	if err != nil {
		return nil, false
	}
	value := gjson.GetBytes(raw, path)
	if value.Type != gjson.String {
		return nil, false
	}
	runes := []rune(value.String())
	var best []byte
	low, high := 0, len(runes)
	for low <= high {
		mid := (low + high) / 2
		trial, err := sjson.SetBytes(raw, path, string(runes[:mid]))
		if err != nil {
			return nil, false
		}
		if len(trial) > maxToolResultBytes {
			high = mid - 1
			continue
		}
		best, low = trial, mid+1
	}
	return best, best != nil
}

// serverToolErrorPayload is the tool result a failed call leaves in the
// conversation. The model reads it, so the reason and status travel with it
// instead of a fixed sentence that hides why the call did not run.
func serverToolErrorPayload(c *gin.Context, apiErr *types.NewAPIError) string {
	message := apiErr.MaskSensitiveError(common.UpstreamAddresses(c)...)
	if message == "" {
		message = string(apiErr.GetErrorCode())
	}
	payload := map[string]any{"error": message, "status_code": apiErr.StatusCode}
	if code := apiErr.GetErrorCode(); code != "" {
		payload["code"] = code
	}
	encoded, err := marshalJSON(payload)
	if err != nil {
		return `{"error":"server tool failed"}`
	}
	return string(encoded)
}

type searchBody struct {
	fields   map[string]json.RawMessage
	messages []json.RawMessage
	tools    []json.RawMessage
}

func newSearchBody(c *gin.Context, request *dto.GeneralOpenAIRequest) (*searchBody, error) {
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return nil, err
	}
	raw, err := storage.Bytes()
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		raw, err = json.Marshal(request)
		if err != nil {
			return nil, err
		}
	}
	body := &searchBody{}
	if err := json.Unmarshal(raw, &body.fields); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(body.fields["messages"], &body.messages); err != nil {
		return nil, err
	}
	var tools []json.RawMessage
	if rawTools, ok := body.fields["tools"]; ok {
		if err := json.Unmarshal(rawTools, &tools); err != nil {
			return nil, err
		}
	}
	for _, tool := range tools {
		if !isHostedSearch(gjson.GetBytes(tool, "type").String()) {
			body.tools = append(body.tools, tool)
		}
	}
	delete(body.fields, "web_search_options")
	delete(body.fields, "enable_search")
	delete(body.fields, "search_options")
	if isHostedSearch(gjson.GetBytes(body.fields["tool_choice"], "type").String()) {
		delete(body.fields, "tool_choice")
	}
	return body, nil
}

func (body *searchBody) encode(final bool) ([]byte, error) {
	fields := make(map[string]json.RawMessage, len(body.fields)+2)
	for key, value := range body.fields {
		fields[key] = value
	}
	fields["stream"] = json.RawMessage(`false`)
	delete(fields, "stream_options")
	tools := append([]json.RawMessage(nil), body.tools...)
	if !final {
		for _, tool := range websearch.ServerToolDefinitions() {
			raw, err := json.Marshal(tool)
			if err != nil {
				return nil, err
			}
			tools = append(tools, raw)
		}
	}
	if len(tools) == 0 {
		delete(fields, "tools")
		delete(fields, "tool_choice")
	} else {
		fields["tools"], _ = json.Marshal(tools)
	}
	// The conversation carries the tool results the model reads, so it is written
	// with the same literal "<", ">" and "&" the results themselves were written
	// with. Marshalling it here with the default escaping would undo that.
	fields["messages"], _ = marshalJSON(body.messages)
	return marshalJSON(fields)
}

func runSearchRound(c *gin.Context, info *relaycommon.RelayInfo, original *dto.GeneralOpenAIRequest, round textRound, body *searchBody, final bool) (*dto.Usage, *searchReply, *types.NewAPIError) {
	raw, err := body.encode(final)
	if err != nil {
		return nil, nil, newConvertRequestFailedError(c, info, err)
	}
	var request dto.GeneralOpenAIRequest
	if err := common.Unmarshal(raw, &request); err != nil {
		return nil, nil, newConvertRequestFailedError(c, info, err)
	}
	request.Model, request.ReasoningEffort = original.Model, original.ReasoningEffort
	restore, err := installRequestBody(c, raw)
	if err != nil {
		return nil, nil, newConvertRequestFailedError(c, info, err)
	}
	defer restore()
	info.IsStream = false
	info.ResponsesUsageInfo = nil
	// Cleared at the start of each round so the fold of a previous round does
	// not leak into the next one. It is deliberately not cleared after the
	// loop: a final round that reached the Chat-to-Responses upgrade and read
	// an event stream leaves the status describing how that upstream ended,
	// and appendStreamStatus publishes it when quota.Post settles the request.
	info.StreamStatus = nil
	info.SendResponseCount = 0
	info.VendorToolUsage = nil
	round.adaptor.Init(info)
	reply := newSearchReply(c.Writer)
	c.Writer = reply
	defer func() { c.Writer = reply.ResponseWriter }()
	usage, apiErr := round.run(c, info, &request)
	return usage, reply, apiErr
}

func estimateServerSearchRound(c *gin.Context, info *relaycommon.RelayInfo, raw []byte, format types.RelayFormat) *types.NewAPIError {
	if !constant.CountToken || !c.GetBool(ginKeyServerSearchRound) {
		return nil
	}
	var request dto.Request
	switch format {
	case types.RelayFormatOpenAI:
		request = &dto.GeneralOpenAIRequest{}
	case types.RelayFormatOpenAIResponses:
		request = &dto.OpenAIResponsesRequest{}
	case types.RelayFormatClaude:
		request = &dto.ClaudeRequest{}
	case types.RelayFormatGemini:
		request = &dto.GeminiChatRequest{}
	}
	meta := &types.TokenCountMeta{TokenType: types.TokenTypeTokenizer}
	if request != nil {
		if err := common.Unmarshal(raw, request); err != nil {
			return types.NewError(err, types.ErrorCodeCountTokenFailed)
		}
		meta = request.GetTokenCountMeta()
	} else {
		meta.CombineText = string(raw)
	}
	countInfo := *info
	countInfo.RelayFormat = format
	tokens, err := service.EstimateRequestToken(c, meta, &countInfo)
	if err != nil {
		return types.NewError(err, types.ErrorCodeCountTokenFailed)
	}
	info.SetEstimatePromptTokens(tokens)
	return nil
}

// installRequestBody replaces the request body with raw for one round, so a
// handler that rewrites the body can let the adaptor read the rewritten version.
// Only the newly allocated storage belongs to this round. Restoring the original
// body also lets retry select a different channel before any tool executes.
func installRequestBody(c *gin.Context, raw []byte) (func(), error) {
	storage, err := common.CreateBodyStorage(raw)
	if err != nil {
		return nil, err
	}
	original := c.Request
	originalStorage, _ := c.Get(common.KeyBodyStorage)
	legacy, _ := c.Get(common.KeyRequestBody)
	patched := original.Clone(original.Context())
	patched.Body, patched.ContentLength, patched.GetBody = io.NopCloser(storage), storage.Size(), storage.NewReader
	patched.Header.Set("Content-Length", strconv.FormatInt(storage.Size(), 10))
	patched.Header.Set("Accept", "application/json")
	c.Set(common.KeyBodyStorage, storage)
	c.Set(common.KeyRequestBody, nil)
	c.Request = patched
	return func() {
		c.Request = original
		c.Set(common.KeyBodyStorage, originalStorage)
		c.Set(common.KeyRequestBody, legacy)
		_ = storage.Close()
	}, nil
}

func searchResponseCalls(raw []byte) ([]dto.ToolCallRequest, json.RawMessage, error) {
	var completion struct {
		Choices []struct {
			Message json.RawMessage `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(raw, &completion); err != nil || len(completion.Choices) == 0 {
		return nil, nil, errors.New("upstream did not return a chat completion")
	}
	var selected []dto.ToolCallRequest
	var assistant json.RawMessage
	for _, choice := range completion.Choices {
		var message dto.Message
		if err := json.Unmarshal(choice.Message, &message); err != nil {
			return nil, nil, errors.New("invalid upstream assistant message")
		}
		calls := message.ParseToolCalls()
		serverCalls := 0
		for _, call := range calls {
			if call.Type == "function" && isServerTool(call.Function.Name) {
				serverCalls++
			}
		}
		if serverCalls == 0 {
			continue
		}
		if serverCalls != len(calls) || len(completion.Choices) != 1 {
			return nil, nil, errors.New("upstream returned an unsupported batch of server tool calls")
		}
		ids := make(map[string]bool, len(calls))
		for _, call := range calls {
			if call.ID == "" || ids[call.ID] {
				return nil, nil, errors.New("upstream returned missing or duplicate tool call IDs")
			}
			ids[call.ID] = true
		}
		selected, assistant = calls, choice.Message
	}
	return selected, assistant, nil
}

// searchReply buffers one server-search round's answer, bounded by
// maxSearchReplyBytes so a runaway upstream cannot exhaust memory before the
// round is rejected.
type searchReply struct {
	bufferedResponseWriter
}

func newSearchReply(underlying gin.ResponseWriter) *searchReply {
	return &searchReply{bufferedResponseWriter: *newBufferedResponseWriter(underlying, maxSearchReplyBytes)}
}

func writeSearchReply(c *gin.Context, info *relaycommon.RelayInfo, reply *searchReply, trace []serverToolTraceEntry) *types.NewAPIError {
	if !info.IsStream {
		body := reply.Bytes()
		if encoded, err := traceBody(body, trace); err == nil {
			body = encoded
		}
		service.IOCopyBytesGracefully(c, &http.Response{Header: reply.header, StatusCode: reply.status}, body)
		return nil
	}
	stream, err := searchReplySSE(reply.Bytes(), info.ShouldIncludeUsage)
	if err != nil {
		return types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusBadGateway)
	}
	reply.header.Set("Content-Type", "text/event-stream")
	reply.header.Del("Content-Encoding")
	header := c.Writer.Header()
	for key, value := range reply.header {
		if service.ShouldCopyUpstreamHeader(c, key, value) {
			header[key] = value
		}
	}
	c.Writer.WriteHeader(reply.status)
	info.SetFirstResponseTime()
	if len(trace) > 0 {
		// The trace frame goes out after the headers are committed and before the
		// answer, so a client that only reads choices still sees the same stream.
		// A trace the client refused is only a lost diagnostic: the answer is
		// still attempted, as traceBody does for a reply it cannot read, because
		// the rounds of this search were already charged.
		if err := helper.ObjectData(c, gin.H{"newapi_server_tools": trace}); err != nil {
			logger.LogError(c, common.LogText("server search trace write failed: %s", err.Error()))
		}
	}
	// A write or flush the connection refused means the client read no answer at
	// all, so the round reports it instead of settling as delivered, unless the
	// client itself has left.
	if _, err := c.Writer.Write(stream); err != nil {
		return searchReplyDeliveryError(c, err)
	}
	if err := helper.FlushWriter(c); err != nil {
		return searchReplyDeliveryError(c, err)
	}
	return nil
}

// searchReplyDeliveryError is the error an answer this writer could not deliver
// is raised as. A client that already left is not a failed request: the answer
// was attempted on a request that will be settled anyway, so nothing is
// refunded for it.
func searchReplyDeliveryError(c *gin.Context, err error) *types.NewAPIError {
	logger.LogError(c, common.LogText("server search reply delivery failed: %s", err.Error()))
	if c.Request != nil && c.Request.Context().Err() != nil {
		return nil
	}
	return types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusBadGateway)
}

// traceBody adds the tool trace as a top-level member of a non-streaming reply.
// A reply that cannot be read as JSON is returned unchanged: the client's answer
// matters more than the trace.
func traceBody(body []byte, trace []serverToolTraceEntry) ([]byte, error) {
	if len(trace) == 0 {
		return body, nil
	}
	raw, err := json.Marshal(trace)
	if err != nil {
		return body, err
	}
	return sjson.SetRawBytes(body, "newapi_server_tools", raw)
}

func searchReplySSE(raw []byte, includeUsage bool) ([]byte, error) {
	var result map[string]json.RawMessage
	if err := json.Unmarshal(raw, &result); err != nil {
		return nil, err
	}
	var choices []map[string]json.RawMessage
	if err := json.Unmarshal(result["choices"], &choices); err != nil {
		return nil, err
	}
	var role, content, finish []searchChunkChoice
	for _, choice := range choices {
		frames, err := searchChoiceFrames(choice)
		if err != nil {
			return nil, err
		}
		role, content, finish = append(role, frames[0]), append(content, frames[1]), append(finish, frames[2])
	}
	usage := result["usage"]
	delete(result, "usage")
	result["object"] = json.RawMessage(`"chat.completion.chunk"`)
	var stream bytes.Buffer
	writeFrame := func() error {
		chunk, err := json.Marshal(result)
		if err != nil {
			return err
		}
		stream.WriteString("data: ")
		stream.Write(chunk)
		stream.WriteString("\n\n")
		return nil
	}
	for _, frame := range [][]searchChunkChoice{role, content, finish} {
		var err error
		result["choices"], err = json.Marshal(frame)
		if err != nil {
			return nil, err
		}
		if err := writeFrame(); err != nil {
			return nil, err
		}
	}
	if includeUsage && len(usage) != 0 {
		result["usage"], result["choices"] = usage, json.RawMessage(`[]`)
		if err := writeFrame(); err != nil {
			return nil, err
		}
	}
	stream.WriteString("data: [DONE]\n\n")
	return stream.Bytes(), nil
}

type searchChunkChoice struct {
	Index        json.RawMessage `json:"index"`
	Delta        json.RawMessage `json:"delta"`
	FinishReason json.RawMessage `json:"finish_reason"`
	Logprobs     json.RawMessage `json:"logprobs,omitempty"`
}

func searchChoiceFrames(choice map[string]json.RawMessage) ([3]searchChunkChoice, error) {
	var frames [3]searchChunkChoice
	message := choice["message"]
	roleName := gjson.GetBytes(message, "role").String()
	if roleName == "" {
		roleName = "assistant"
	}
	role, err := sjson.SetBytes([]byte(`{}`), "role", roleName)
	if err != nil {
		return frames, err
	}
	content, err := sjson.DeleteBytes(message, "role")
	if err != nil {
		return frames, err
	}
	for index := range gjson.GetBytes(content, "tool_calls").Array() {
		content, err = sjson.SetBytes(content, "tool_calls."+strconv.Itoa(index)+".index", index)
		if err != nil {
			return frames, err
		}
	}
	index := choice["index"]
	return [3]searchChunkChoice{
		{Index: index, Delta: role},
		{Index: index, Delta: content, Logprobs: choice["logprobs"]},
		{Index: index, Delta: json.RawMessage(`{}`), FinishReason: choice["finish_reason"]},
	}, nil
}

func searchPricingError(err error) *types.NewAPIError {
	return types.NewErrorWithStatusCode(err, types.ErrorCodeModelPriceError, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
}
