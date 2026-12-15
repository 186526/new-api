package relay

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/pkg/toolcatalog"
	"github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/websearch"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const (
	// ginKeyServerSearchOwner marks the request whose tool loop this middle
	// layer already drives, so a round cannot start a second one.
	ginKeyServerSearchOwner = "server_search_owner"
	// maxClaudeSearchRounds bounds the Messages loop the same way
	// maxSearchRounds bounds the chat one.
	maxClaudeSearchRounds = 3
	// claudeSearchToolName is the function tool a round presents the hosted
	// search as. The name is prefixed because the model must not confuse it
	// with a tool the client declared.
	claudeSearchToolName = "__newapi_web_search"
	// claudeSearchInputSchema offers only the query, because the middle layer
	// reads the arguments with DisallowUnknownFields.
	claudeSearchInputSchema = `{"type":"object","properties":{"query":{"type":"string","description":"The search query."}},"required":["query"],"additionalProperties":false}`
)

// claudeHostedWebSearch reports the hosted search tool a Messages request
// carries, which is the tool the channel cannot run itself.
func claudeHostedWebSearch(request *dto.ClaudeRequest) (*dto.ClaudeWebSearchTool, bool) {
	if request == nil {
		return nil, false
	}
	_, hosted := dto.ProcessTools(request.GetTools())
	for _, tool := range hosted {
		if tool == nil || !isHostedSearch(tool.Type) {
			continue
		}
		return tool, true
	}
	return nil, false
}

// shouldUseClaudeServerSearch decides whether a Messages request is served by
// the middle layer instead of reaching the upstream with a hosted tool the
// channel cannot run.
//
// It declines when a pass-through body is on, because those bytes are the
// client's own, and when the channel runs the hosted tool itself or cannot
// run the tools-search contract. The channel setting server_search admits only
// the empty value, fallback and always: it has no "off" value, so a hosted
// tool on a channel that cannot run it is always intercepted.
func shouldUseClaudeServerSearch(c *gin.Context, info *relaycommon.RelayInfo, request *dto.ClaudeRequest) (*dto.ClaudeWebSearchTool, bool) {
	if info == nil || info.RelayFormat != types.RelayFormatClaude || request == nil || len(request.Messages) == 0 {
		return nil, false
	}
	if c.GetBool(ginKeyServerSearchOwner) {
		return nil, false
	}
	if model_setting.GetGlobalSettings().PassThroughRequestEnabled || info.ChannelSetting.PassThroughBodyEnabled {
		return nil, false
	}
	if toolcatalog.ServesClaudeWebSearch(info.ChannelType) {
		return nil, false
	}
	if !toolcatalog.ForChannel(info.ChannelType).Supports(toolcatalog.ToolsSearch) {
		return nil, false
	}
	if !common.EndpointSupportFor(info.GetChannelType()).Claude {
		return nil, false
	}
	return claudeHostedWebSearch(request)
}

// claudeRound is the Messages relay's one-attempt send, which the single-shot
// path and every round of the search loop share. bridged records that the
// channel's adaptor does not serve the Messages protocol itself, so the body is
// converted into the channel's native format and the answer converted back.
type claudeRound struct {
	adaptor     channel.Adaptor
	bridged     bool
	passThrough bool
}

func (round claudeRound) run(c *gin.Context, info *relaycommon.RelayInfo, request *dto.ClaudeRequest) (*dto.Usage, *types.NewAPIError) {
	return round.send(c, info, func() (io.Reader, io.Closer, *types.NewAPIError) {
		return round.body(c, info, request)
	})
}

func (round claudeRound) send(c *gin.Context, info *relaycommon.RelayInfo, buildBody func() (io.Reader, io.Closer, *types.NewAPIError)) (usage *dto.Usage, apiErr *types.NewAPIError) {
	// A direction the channel's adaptor does not serve is converted into the
	// channel's native format by body, and the writer converts the answer back.
	if round.bridged {
		bridge := enterProtocolBridge(c, info, types.RelayFormatClaude)
		if bridge == nil {
			return nil, bridgeUnavailableError()
		}
		// The defer delivers the answer and restores the relay info when send
		// returns, which is before the caller settles the quota: a refused write
		// becomes send's error here.
		defer func() {
			if err := bridge.Restore(); err != nil && apiErr == nil {
				apiErr = err
			}
		}()
	}
	httpResp, apiErr := sendWithLedgerRetry(c, info, round.adaptor, buildBody)
	if apiErr != nil {
		return nil, apiErr
	}
	statusCodeMappingStr := c.GetString("status_code_mapping")
	if httpResp != nil && httpResp.StatusCode != http.StatusOK {
		// A refusal written as the image-ceiling envelope of the Messages API is
		// read here, with the status the upstream answered with; every other
		// failed answer is read the way it always was.
		newAPIError := claudeErrorEnvelopeRefusal(httpResp, info)
		if newAPIError == nil {
			newAPIError = service.RelayErrorHandler(c.Request.Context(), httpResp, false)
		}
		service.ResetStatusCode(newAPIError, statusCodeMappingStr)
		return nil, newAPIError
	}
	reported, responseErr := round.adaptor.DoResponse(c, httpResp, info)
	if responseErr != nil {
		service.ResetStatusCode(responseErr, statusCodeMappingStr)
		return nil, responseErr
	}
	settled, ok := reported.(*dto.Usage)
	if !ok {
		return nil, types.NewError(fmt.Errorf("unexpected usage type %T", reported), types.ErrorCodeBadResponseBody, types.ErrOptionWithSkipRetry())
	}
	return settled, nil
}

func (round claudeRound) body(c *gin.Context, info *relaycommon.RelayInfo, request *dto.ClaudeRequest) (io.Reader, io.Closer, *types.NewAPIError) {
	if round.passThrough {
		// A pass-through body is the client's own, so the retry replays the
		// stored bytes; the ledger switch then does nothing.
		storage, err := common.GetBodyStorage(c)
		if err != nil {
			return nil, nil, types.NewErrorWithStatusCode(err, types.ErrorCodeReadRequestBodyFailed, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
		}
		return common.NewReplayableBodyReader(storage), nil, nil
	}
	if !c.GetBool(ginKeyServerSearchRound) {
		if !common.EndpointSupportFor(info.GetChannelType()).Claude {
			return nil, nil, rejectUnsupportedInbound(info, "/v1/messages")
		}
		return claudeLedgerBody(c, info, round.adaptor, request, round.bridged)
	}
	// A search round is read as a whole: the converted body is taken back so the
	// stream flag can be turned off and this round's prompt can be estimated
	// before the request is sent.
	body, closer, apiErr := claudeLedgerBody(c, info, round.adaptor, request, round.bridged)
	if apiErr != nil {
		return nil, nil, apiErr
	}
	raw, err := io.ReadAll(body)
	closer.Close()
	if err != nil {
		return nil, nil, types.NewError(err, types.ErrorCodeReadRequestBodyFailed, types.ErrOptionWithSkipRetry())
	}
	format := types.RelayFormat(types.RelayFormatClaude)
	if round.bridged {
		if native, ok := bridgeTarget(info, types.RelayFormatClaude); ok {
			format = native
		}
	}
	// Gemini picks streaming from the request URL and its native body has no
	// stream field, so the override only applies to the protocols that read it.
	if format != types.RelayFormatGemini {
		raw, err = sjson.SetBytes(raw, "stream", false)
		if err != nil {
			return nil, nil, types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
		}
	}
	if apiErr := estimateServerSearchRound(c, info, raw, format); apiErr != nil {
		return nil, nil, apiErr
	}
	logger.LogDebug(c, "claude server search round body: %s", raw)
	out, outCloser, err := relaycommon.NewOutboundJSONBody(raw)
	if err != nil {
		return nil, nil, types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}
	return out, outCloser, nil
}

// claudeSearchRun is one executed hosted search as the client reads it: the
// block the model asked for and the block carrying what it found.
type claudeSearchRun struct {
	id        string
	query     string
	rows      []map[string]any
	errorCode string
}

func (run claudeSearchRun) toolUseBlock() map[string]any {
	return map[string]any{
		"type": "server_tool_use", "id": run.id, "name": websearch.ServerSearchTool,
		"input": map[string]any{"query": run.query},
	}
}

func (run claudeSearchRun) resultBlock() map[string]any {
	if run.errorCode != "" {
		return map[string]any{
			"type": "web_search_tool_result", "tool_use_id": run.id,
			"content": map[string]any{"type": "web_search_tool_result_error", "error_code": run.errorCode},
		}
	}
	content := make([]map[string]any, 0, len(run.rows))
	content = append(content, run.rows...)
	return map[string]any{"type": "web_search_tool_result", "tool_use_id": run.id, "content": content}
}

// claudeSearchCall is a hosted search the model asked for in a round.
type claudeSearchCall struct {
	id      string
	query   string
	request dto.ToolCallRequest
}

// claudeSearchAnswer is the upstream answer of one round, read as the blocks it
// carries and the hosted searches among them.
type claudeSearchAnswer struct {
	id           string
	model        string
	stopReason   string
	usage        *dto.ClaudeUsage
	content      []json.RawMessage
	calls        []claudeSearchCall
	clientBlocks bool
}

// assistantMessage is the turn the round's own answer becomes inside the loop.
// The model produced tool_use blocks named after the injected tool, and the
// tool_result of the next message answers exactly those ids.
func (answer *claudeSearchAnswer) assistantMessage() dto.ClaudeMessage {
	return dto.ClaudeMessage{Role: "assistant", Content: answer.content}
}

func parseClaudeSearchAnswer(raw []byte, toolName string) (*claudeSearchAnswer, error) {
	var document struct {
		Id         string            `json:"id"`
		Model      string            `json:"model"`
		StopReason string            `json:"stop_reason"`
		Content    []json.RawMessage `json:"content"`
		Usage      *dto.ClaudeUsage  `json:"usage"`
	}
	if err := common.Unmarshal(raw, &document); err != nil {
		return nil, errors.New("upstream did not return a Messages answer")
	}
	if document.Content == nil {
		return nil, errors.New("upstream did not return Messages content blocks")
	}
	answer := &claudeSearchAnswer{
		id:         document.Id,
		model:      document.Model,
		stopReason: document.StopReason,
		usage:      document.Usage,
		content:    document.Content,
	}
	for _, block := range document.Content {
		if gjson.GetBytes(block, "type").String() != "tool_use" {
			continue
		}
		if gjson.GetBytes(block, "name").String() != toolName {
			// The client owns this call, so the answer goes out as it is.
			answer.clientBlocks = true
			continue
		}
		call := claudeSearchCall{
			id:    gjson.GetBytes(block, "id").String(),
			query: gjson.GetBytes(block, "input.query").String(),
		}
		arguments, err := common.Marshal(map[string]string{"query": call.query})
		if err != nil {
			return nil, err
		}
		call.request = dto.ToolCallRequest{
			ID:       call.id,
			Type:     "function",
			Function: dto.FunctionRequest{Name: websearch.ServerSearchTool, Arguments: string(arguments)},
		}
		answer.calls = append(answer.calls, call)
	}
	return answer, nil
}

// claudeSearchSession is the state of one Messages request's search loop: the
// searches already run, how many of them were executed, and the max_uses the
// client set.
type claudeSearchSession struct {
	runs     []claudeSearchRun
	executed int
	maxUses  int
}

// execute runs one hosted search through the same authorized entry the five
// tool routes use, and returns the result the model reads.
func (session *claudeSearchSession) execute(c *gin.Context, info *relaycommon.RelayInfo, quota *service.ServerSearchQuota, call claudeSearchCall) (string, *types.NewAPIError) {
	if session.maxUses > 0 && session.executed >= session.maxUses {
		session.runs = append(session.runs, claudeSearchRun{id: call.id, query: call.query, errorCode: "max_uses_exceeded"})
		return `{"error":"max_uses_exceeded"}`, nil
	}
	result, apiErr := executeSearchCall(c, info, quota, call.request)
	if apiErr != nil {
		return "", apiErr
	}
	session.executed++
	session.runs = append(session.runs, claudeSearchRun{
		id:        call.id,
		query:     call.query,
		rows:      claudeSearchRows(result),
		errorCode: claudeSearchErrorCode(result),
	})
	return result, nil
}

// claudeSearchRows is the search result a client reads, one row per hit. Only
// the address and the title travel: a Messages result row carries no snippet.
func claudeSearchRows(result string) []map[string]any {
	if errorCode := claudeSearchErrorCode(result); errorCode != "" {
		return nil
	}
	hits := gjson.Get(result, "results").Array()
	rows := make([]map[string]any, 0, len(hits))
	for _, hit := range hits {
		url := hit.Get("url").String()
		if url == "" {
			continue
		}
		rows = append(rows, map[string]any{
			"type": "web_search_result", "url": url, "title": hit.Get("title").String(),
		})
	}
	return rows
}

// claudeSearchErrorCode maps a failed call onto the error code a Messages
// client reads. A degraded call carries the upstream status; the codes are the
// ones the hosted tool itself answers with.
func claudeSearchErrorCode(result string) string {
	if gjson.Get(result, "error").String() == "" {
		return ""
	}
	switch int(gjson.Get(result, "status_code").Int()) {
	case http.StatusTooManyRequests:
		return "too_many_requests"
	case http.StatusBadRequest:
		return "invalid_tool_input"
	}
	return "unavailable"
}

// runClaudeServerSearch serves a Messages request whose hosted search tool the
// channel cannot run itself. It rewrites the request into function-tool rounds,
// executes the searches the model asks for, and renders only the final answer as
// the Messages protocol the client reads.
func runClaudeServerSearch(c *gin.Context, info *relaycommon.RelayInfo, request *dto.ClaudeRequest, round claudeRound, hosted *dto.ClaudeWebSearchTool) *types.NewAPIError {
	if err := installClaudeSearchTool(request, hosted); err != nil {
		return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}
	var quota service.ServerSearchQuota
	session := claudeSearchSession{maxUses: hosted.MaxUses}
	c.Set(ginKeyServerSearchOwner, true)
	// The round key estimates each round's prompt and marks the body as one of
	// them.
	c.Set(ginKeyServerSearchRound, true)
	defer func() {
		c.Set(ginKeyServerSearchOwner, false)
		c.Set(ginKeyServerSearchRound, false)
	}()
	clientStream := info.IsStream
	originalEstimate := info.GetEstimatePromptTokens()
	originalPromptTokens, _ := common.GetContextKey(c, constant.ContextKeyPromptTokens)
	defer func() {
		info.IsStream = clientStream
		info.SetEstimatePromptTokens(originalEstimate)
		common.SetContextKey(c, constant.ContextKeyPromptTokens, originalPromptTokens)
	}()
	for index := 0; index < maxClaudeSearchRounds; index++ {
		final := index == maxClaudeSearchRounds-1
		usage, reply, apiErr := runClaudeSearchRound(c, info, round, request)
		if apiErr != nil {
			return apiErr
		}
		if err := quota.AddRound(c, info, usage); err != nil {
			return searchPricingError(err)
		}
		answer, err := parseClaudeSearchAnswer(reply.Bytes(), claudeSearchToolName)
		if err != nil {
			return types.NewErrorWithStatusCode(err, types.ErrorCodeBadResponseBody, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
		}
		if len(answer.calls) == 0 || answer.clientBlocks {
			info.IsStream = clientStream
			if apiErr := writeClaudeSearchReply(c, info, reply, answer, session.runs); apiErr != nil {
				return apiErr
			}
			quota.Post(c, info)
			return nil
		}
		if final {
			return types.NewOpenAIError(errors.New("upstream returned a server search call after the last round"), types.ErrorCodeBadResponseBody, http.StatusBadGateway)
		}
		request.Messages = append(request.Messages, answer.assistantMessage())
		results := make([]dto.ClaudeMediaMessage, 0, len(answer.calls))
		for _, call := range answer.calls {
			result, apiErr := session.execute(c, info, &quota, call)
			if apiErr != nil {
				return apiErr
			}
			results = append(results, dto.ClaudeMediaMessage{Type: "tool_result", ToolUseId: call.id, Content: result})
		}
		request.Messages = append(request.Messages, dto.ClaudeMessage{Role: "user", Content: results})
	}
	return nil
}

// runClaudeSearchRound sends one round and captures its answer instead of
// delivering it. Every round is read as a document, so the answer is not
// streamed to the client, and every state the adaptor folds across attempts is
// reset so one round cannot read the previous one's.
func runClaudeSearchRound(c *gin.Context, info *relaycommon.RelayInfo, round claudeRound, request *dto.ClaudeRequest) (*dto.Usage, *searchReply, *types.NewAPIError) {
	info.IsStream = false
	info.ResponsesUsageInfo = nil
	info.StreamStatus = nil
	info.SendResponseCount = 0
	info.VendorToolUsage = nil
	round.adaptor.Init(info)
	reply := newSearchReply(c.Writer)
	c.Writer = reply
	defer func() { c.Writer = reply.ResponseWriter }()
	usage, apiErr := round.run(c, info, request)
	return usage, reply, apiErr
}

// installClaudeSearchTool rewrites the request into a round body: the client's
// hosted search tools leave, every client function tool stays, and the search
// becomes a function tool whose arguments the middle layer reads.
func installClaudeSearchTool(request *dto.ClaudeRequest, hosted *dto.ClaudeWebSearchTool) error {
	tools, err := claudeToolFragments(request)
	if err != nil {
		return err
	}
	kept := make([]any, 0, len(tools)+1)
	for _, fragment := range tools {
		if isHostedSearch(gjson.GetBytes(fragment, "type").String()) {
			continue
		}
		kept = append(kept, fragment)
	}
	tool, err := claudeSearchToolFragment(hosted)
	if err != nil {
		return err
	}
	kept = append(kept, tool)
	request.Tools = kept
	return stripClaudeHostedToolChoice(request)
}

func claudeToolFragments(request *dto.ClaudeRequest) ([]json.RawMessage, error) {
	switch tools := request.Tools.(type) {
	case nil:
		return nil, nil
	case json.RawMessage:
		var items []json.RawMessage
		if err := common.Unmarshal(tools, &items); err != nil {
			return nil, err
		}
		return items, nil
	case []any:
		fragments := make([]json.RawMessage, 0, len(tools))
		for _, tool := range tools {
			raw, err := common.Marshal(tool)
			if err != nil {
				return nil, err
			}
			fragments = append(fragments, raw)
		}
		return fragments, nil
	default:
		raw, err := common.Marshal(tools)
		if err != nil {
			return nil, err
		}
		var items []json.RawMessage
		if err := common.Unmarshal(raw, &items); err != nil {
			return nil, err
		}
		return items, nil
	}
}

// claudeSearchToolFragment is the function tool a round offers. The schema
// carries only the query, because the result is read with DisallowUnknownFields,
// so the client's domain filters are guidance in the description rather than
// arguments the model could set.
func claudeSearchToolFragment(hosted *dto.ClaudeWebSearchTool) (json.RawMessage, error) {
	description := "Search the web for relevant pages. Pass one query per call."
	if len(hosted.AllowedDomains) > 0 {
		description += " Only these domains may be returned: " + strings.Join(hosted.AllowedDomains, ", ") + "."
	}
	if len(hosted.BlockedDomains) > 0 {
		description += " Never return these domains: " + strings.Join(hosted.BlockedDomains, ", ") + "."
	}
	return common.Marshal(map[string]any{
		"name":         claudeSearchToolName,
		"description":  description,
		"input_schema": json.RawMessage(claudeSearchInputSchema),
	})
}

// stripClaudeHostedToolChoice drops a tool_choice that names a hosted search
// tool: the tool the round offers is a function tool the choice cannot select.
func stripClaudeHostedToolChoice(request *dto.ClaudeRequest) error {
	if request.ToolChoice == nil {
		return nil
	}
	raw, err := common.Marshal(request.ToolChoice)
	if err != nil {
		return err
	}
	if isHostedSearch(gjson.GetBytes(raw, "type").String()) {
		request.ToolChoice = nil
	}
	return nil
}

// writeClaudeSearchReply delivers the final round as the Messages protocol the
// client reads: the searches it executed as server_tool_use and
// web_search_tool_result blocks, followed by the blocks the model answered with.
func writeClaudeSearchReply(c *gin.Context, info *relaycommon.RelayInfo, reply *searchReply, answer *claudeSearchAnswer, runs []claudeSearchRun) *types.NewAPIError {
	if answer.id == "" {
		answer.id = "msg_" + common.NewRequestId()
	}
	document, err := common.Marshal(claudeSearchDocument(answer, runs))
	if err != nil {
		return types.NewError(err, types.ErrorCodeJsonMarshalFailed, types.ErrOptionWithSkipRetry())
	}
	if !info.IsStream {
		header := make(http.Header, len(reply.header)+1)
		for key, value := range reply.header {
			header[key] = value
		}
		header.Set("Content-Type", "application/json")
		header.Del("Content-Encoding")
		service.IOCopyBytesGracefully(c, &http.Response{Header: header, StatusCode: http.StatusOK}, document)
		return nil
	}
	return writeClaudeSearchStream(c, info, answer, runs)
}

// claudeSearchDocument is the non-streaming answer: the searches of this request
// and the model's own blocks in one message.
func claudeSearchDocument(answer *claudeSearchAnswer, runs []claudeSearchRun) map[string]any {
	content := make([]any, 0, len(runs)*2+len(answer.content))
	for _, run := range runs {
		content = append(content, run.toolUseBlock(), run.resultBlock())
	}
	for _, block := range answer.content {
		content = append(content, block)
	}
	return map[string]any{
		"id": answer.id, "type": "message", "role": "assistant", "model": answer.model,
		"content": content, "stop_reason": answer.stopReason, "stop_sequence": nil,
		"usage": claudeSearchUsage(answer.usage, len(runs)),
	}
}

// claudeSearchUsage is the usage a client reads. The search count is what the
// hosted tool reports as web_search_requests, so a client that prices searches
// by it sees the ones that ran.
func claudeSearchUsage(usage *dto.ClaudeUsage, searches int) map[string]any {
	document := map[string]any{"input_tokens": 0, "output_tokens": 0}
	if usage != nil {
		document["input_tokens"] = usage.InputTokens
		document["output_tokens"] = usage.OutputTokens
		document["cache_creation_input_tokens"] = usage.CacheCreationInputTokens
		document["cache_read_input_tokens"] = usage.CacheReadInputTokens
	}
	if searches > 0 {
		document["server_tool_use"] = map[string]any{"web_search_requests": searches}
	}
	return document
}

// writeClaudeSearchStream writes the same answer as Messages events. Block
// indices increase across the whole message, which is the one invariant a
// streaming client relies on: each search is a server_tool_use block followed by
// its result block, and the model's own blocks follow them.
func writeClaudeSearchStream(c *gin.Context, info *relaycommon.RelayInfo, answer *claudeSearchAnswer, runs []claudeSearchRun) *types.NewAPIError {
	helper.SetEventStreamHeaders(c)
	info.SetFirstResponseTime()
	write := func(event string, payload any) *types.NewAPIError {
		raw, err := common.Marshal(payload)
		if err != nil {
			return types.NewError(err, types.ErrorCodeJsonMarshalFailed, types.ErrOptionWithSkipRetry())
		}
		return claudeSearchFrame(c, event, raw)
	}
	start := claudeSearchUsage(answer.usage, 0)
	if err := write("message_start", map[string]any{
		"type": "message_start",
		"message": map[string]any{
			"id": answer.id, "type": "message", "role": "assistant", "model": answer.model,
			"content": []any{}, "stop_reason": nil, "stop_sequence": nil, "usage": start,
		},
	}); err != nil {
		return err
	}
	index := 0
	for _, run := range runs {
		block := index
		if err := write("content_block_start", map[string]any{
			"type": "content_block_start", "index": block, "content_block": run.toolUseBlock(),
		}); err != nil {
			return err
		}
		arguments, err := common.Marshal(map[string]string{"query": run.query})
		if err != nil {
			return types.NewError(err, types.ErrorCodeJsonMarshalFailed, types.ErrOptionWithSkipRetry())
		}
		if err := write("content_block_delta", map[string]any{
			"type": "content_block_delta", "index": block,
			"delta": map[string]any{"type": "input_json_delta", "partial_json": string(arguments)},
		}); err != nil {
			return err
		}
		if err := write("content_block_stop", map[string]any{"type": "content_block_stop", "index": block}); err != nil {
			return err
		}
		index++
		result := index
		if err := write("content_block_start", map[string]any{
			"type": "content_block_start", "index": result, "content_block": run.resultBlock(),
		}); err != nil {
			return err
		}
		if err := write("content_block_stop", map[string]any{"type": "content_block_stop", "index": result}); err != nil {
			return err
		}
		index++
	}
	for _, block := range answer.content {
		if err := writeClaudeSearchBlock(c, write, index, block); err != nil {
			return err
		}
		index++
	}
	if err := write("message_delta", map[string]any{
		"type": "message_delta",
		"delta": map[string]any{
			"stop_reason": answer.stopReason, "stop_sequence": nil,
		},
		"usage": claudeSearchUsage(answer.usage, len(runs)),
	}); err != nil {
		return err
	}
	return write("message_stop", map[string]any{"type": "message_stop"})
}

// writeClaudeSearchBlock writes one of the model's own blocks. A text block is
// sent as one text_delta so the client accumulates it the way it accumulates any
// other answer, and a tool_use block sends its input as one partial JSON.
func writeClaudeSearchBlock(c *gin.Context, write func(string, any) *types.NewAPIError, index int, block json.RawMessage) *types.NewAPIError {
	blockType := gjson.GetBytes(block, "type").String()
	switch blockType {
	case "text":
		if err := write("content_block_start", map[string]any{
			"type": "content_block_start", "index": index,
			"content_block": map[string]any{"type": "text", "text": ""},
		}); err != nil {
			return err
		}
		if err := write("content_block_delta", map[string]any{
			"type": "content_block_delta", "index": index,
			"delta": map[string]any{"type": "text_delta", "text": gjson.GetBytes(block, "text").String()},
		}); err != nil {
			return err
		}
	case "tool_use":
		if err := write("content_block_start", map[string]any{
			"type": "content_block_start", "index": index,
			"content_block": map[string]any{
				"type": "tool_use", "id": gjson.GetBytes(block, "id").String(),
				"name": gjson.GetBytes(block, "name").String(), "input": map[string]any{},
			},
		}); err != nil {
			return err
		}
		input := gjson.GetBytes(block, "input")
		partial := "{}"
		if input.Exists() {
			partial = input.Raw
		}
		if err := write("content_block_delta", map[string]any{
			"type": "content_block_delta", "index": index,
			"delta": map[string]any{"type": "input_json_delta", "partial_json": partial},
		}); err != nil {
			return err
		}
	default:
		if err := write("content_block_start", map[string]any{
			"type": "content_block_start", "index": index, "content_block": block,
		}); err != nil {
			return err
		}
	}
	return write("content_block_stop", map[string]any{"type": "content_block_stop", "index": index})
}

// claudeSearchFrame writes one event and reports a refused connection as the
// answer's delivery failure.
func claudeSearchFrame(c *gin.Context, event string, payload []byte) *types.NewAPIError {
	if err := helper.ClaudeChunkData(c, dto.ClaudeResponse{Type: event}, string(payload)); err != nil {
		return searchReplyDeliveryError(c, err)
	}
	return nil
}
