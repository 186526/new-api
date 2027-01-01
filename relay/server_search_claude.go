package relay

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/logger"
	"github.com/186526/new-api/pkg/toolcatalog"
	"github.com/186526/new-api/relay/channel"
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/relay/helper"
	"github.com/186526/new-api/relaykit/dto"
	kitreasoning "github.com/186526/new-api/relaykit/relayconvert/reasoning"
	"github.com/186526/new-api/relaykit/types"
	"github.com/186526/new-api/service"
	"github.com/186526/new-api/service/websearch"
	"github.com/186526/new-api/setting/model_setting"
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

// claudeHostedWebSearch reports the hosted tool a Messages request declares and
// the channel cannot run itself: the search tool this loop serves, or a hosted
// fetch, which it refuses.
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
	// relaykit/dto collects only the web_search* prefix into the hosted list, so
	// a fetch arrives as an ordinary tool and is read from the raw member. A
	// request that declares one is taken over and refused by
	// installClaudeSearchTool: leaving it to the plain relay drops the tool
	// silently, which is the answer this loop exists to stop giving.
	return nil, claudeHostedFetchDeclared(request)
}

// claudeHostedFetchDeclared reports whether the tools member names a hosted
// fetch tool. A member that does not decode declines here, because the
// conversion step answers the client's malformed input on its own.
func claudeHostedFetchDeclared(request *dto.ClaudeRequest) bool {
	fragments, err := claudeToolFragments(request)
	if err != nil {
		return false
	}
	for _, fragment := range fragments {
		if isHostedFetch(gjson.GetBytes(fragment, "type").String()) {
			return true
		}
	}
	return false
}

// shouldUseClaudeServerSearch decides whether a Messages request is served by
// the middle layer instead of reaching the upstream with a hosted tool the
// channel cannot run.
//
// It declines when a pass-through body is on, because those bytes are the
// client's own, and when the channel runs the hosted tool itself. It does not
// ask whether some channel offers the tools-search contract: that contract is
// resolved per search, at execution time, by the same routing the tool routes
// use, and a search no channel can serve degrades to a tool result the model
// reads (relay/server_search.go:executeSearchCall). Requiring it here instead
// would leave a hosted tool the channel ignores to reach the upstream, which is
// the silent drop this loop exists to prevent.
//
// The channel setting server_search admits only the empty value, fallback and
// always: it has no "off" value, so a hosted tool on a channel that cannot run
// it is always intercepted.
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
	localReview bool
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
	if info.IsStream {
		// The gateway judgment precedes the answer whichever lane writes it;
		// the native Claude writer runs this before message_start.
		InstallClaudeStreamPrelude(c)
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
		if round.localReview {
			raw, err := storage.Bytes()
			if err != nil {
				return nil, nil, types.NewError(err, types.ErrorCodeReadRequestBodyFailed, types.ErrOptionWithSkipRetry())
			}
			filtered, err := sjson.DeleteBytes(raw, "safeguards")
			if err != nil {
				return nil, nil, newConvertRequestFailedError(c, info, err)
			}
			return bytes.NewReader(filtered), nil, nil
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
	stopSequence *string
	usage        *dto.ClaudeUsage
	content      []json.RawMessage
	calls        []claudeSearchCall
	clientBlocks bool
	// injectedBlock marks content indices carrying a tool_use named after the
	// injected tool. Those blocks name a tool the client never declared, so they
	// are never delivered to it.
	injectedBlock map[int]bool
}

// assistantMessage is the turn the round's own answer becomes inside the loop.
// The model produced tool_use blocks named after the injected tool, and the
// tool_result of the next message answers exactly those ids.
func (answer *claudeSearchAnswer) assistantMessage() dto.ClaudeMessage {
	return dto.ClaudeMessage{Role: "assistant", Content: answer.content}
}

// clientContent is the blocks the client reads: every block of the final round
// except the ones naming the injected tool. A round that mixed a client call
// with an injected one therefore hands back only the client's own blocks, since
// the search blocks are rebuilt from what ran.
func (answer *claudeSearchAnswer) clientContent() []json.RawMessage {
	content := make([]json.RawMessage, 0, len(answer.content))
	for index, block := range answer.content {
		if answer.injectedBlock[index] {
			continue
		}
		content = append(content, block)
	}
	return content
}

func parseClaudeSearchAnswer(raw []byte, toolName string) (*claudeSearchAnswer, error) {
	var document struct {
		Id           string            `json:"id"`
		Model        string            `json:"model"`
		StopReason   string            `json:"stop_reason"`
		StopSequence *string           `json:"stop_sequence"`
		Content      []json.RawMessage `json:"content"`
		Usage        *dto.ClaudeUsage  `json:"usage"`
	}
	if err := common.Unmarshal(raw, &document); err != nil {
		return nil, errors.New("upstream did not return a Messages answer")
	}
	if document.Content == nil {
		return nil, errors.New("upstream did not return Messages content blocks")
	}
	answer := &claudeSearchAnswer{
		id:            document.Id,
		model:         document.Model,
		stopReason:    document.StopReason,
		stopSequence:  document.StopSequence,
		usage:         document.Usage,
		content:       document.Content,
		injectedBlock: make(map[int]bool, len(document.Content)),
	}
	for index, block := range document.Content {
		if gjson.GetBytes(block, "type").String() != "tool_use" {
			continue
		}
		if gjson.GetBytes(block, "name").String() != toolName {
			// The client owns this call, so the answer goes out as it is.
			answer.clientBlocks = true
			continue
		}
		answer.injectedBlock[index] = true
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
// searches already run, how many of them were executed, the max_uses the client
// set, and the two ledgers every round shares.
//
// budget and charges live here, not in the round loop, because both are what one
// request may spend rather than what one round may spend. charges is the rule
// of M97 (relay/server_search.go): a request pays a fetch once per document, so
// the second range of a page it already paid for is answered from the stored
// copy instead of being charged again. Handing each call a fresh fetchCharges
// would compile and would recharge every range, which is the behaviour M97
// removed.
//
// Today the difference is invisible: this loop injects only a search tool and
// refuses a hosted fetch with 400 in installClaudeSearchTool, so fetchDocument
// is always "" and charging("") is always true. The sharing is still the right
// default, and it is the constraint a hosted fetch must keep: when this loop
// serves one, every round must charge through the same fetchCharges, or paging a
// long document will be billed once per range.
type claudeSearchSession struct {
	runs     []claudeSearchRun
	executed int
	maxUses  int
	budget   *searchCallBudget
	charges  *fetchCharges
}

// newClaudeSearchSession starts one Messages request's search loop with the
// ledgers the whole request shares.
func newClaudeSearchSession(maxUses int) claudeSearchSession {
	return claudeSearchSession{
		maxUses: maxUses,
		budget:  newSearchCallBudget(),
		charges: newFetchCharges(),
	}
}

// execute runs one hosted search through the same authorized entry the five
// tool routes use, and returns the result the model reads. A call the bounds
// refuse is answered as the hosted tool answers it, and is not counted as a
// search.
//
// The bounds are the ones the chat loop applies. The max_uses the client set is
// checked first, so a call refused for it runs nothing and spends no budget; the
// round's call limit and the request's call budget are checked next. The budget,
// not a plain counter, is what makes a document continuation free: today no call
// reads a document, so the budget counts every call and equals a plain counter,
// and when a hosted fetch is served here, paging a long document will not spend a
// slot per range, as M97 intends.
func (session *claudeSearchSession) execute(c *gin.Context, info *relaycommon.RelayInfo, quota *service.ServerSearchQuota, call claudeSearchCall, callIndex int) (string, *types.NewAPIError) {
	refused := ""
	if session.maxUses > 0 && session.executed >= session.maxUses {
		refused = "max_uses_exceeded"
	} else if callIndex >= maxToolCallsPerRound || !session.budget.spend(call.request) {
		refused = "unavailable"
	}
	if refused != "" {
		session.runs = append(session.runs, claudeSearchRun{id: call.id, query: call.query, errorCode: refused})
		return `{"error":"` + refused + `"}`, nil
	}
	result, apiErr := executeSearchCall(c, info, quota, call.request, session.charges)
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
	if apiErr := installClaudeSearchTool(c, info, request, hosted); apiErr != nil {
		return apiErr
	}
	var quota service.ServerSearchQuota
	session := newClaudeSearchSession(hosted.MaxUses)
	c.Set(ginKeyServerSearchOwner, true)
	// The round key estimates each round's prompt and marks the body as one of
	// them.
	c.Set(ginKeyServerSearchRound, true)
	defer func() {
		c.Set(ginKeyServerSearchOwner, false)
		c.Set(ginKeyServerSearchRound, false)
	}()
	clientStream := info.IsStream
	originalUsage := info.ResponsesUsageInfo
	originalEstimate := info.GetEstimatePromptTokens()
	originalPromptTokens, _ := common.GetContextKey(c, constant.ContextKeyPromptTokens)
	defer func() {
		info.IsStream = clientStream
		// Each round is priced as it is added, so a count the last round folded
		// is already spent. The loop therefore leaves the field as it found it,
		// as runServerSearch does: the controller reuses one RelayInfo across
		// attempts and InitChannelMeta keeps billing accumulators request-scoped,
		// so a count left here would be priced again by whoever settles next.
		info.ResponsesUsageInfo = originalUsage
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
			if len(answer.calls) > 0 {
				// The round asked for a client tool and a search at once. The client
				// owns its call and must still receive it, but the injected block
				// names a tool it never declared, so the search is executed here and
				// only the client's own blocks travel; the loop ends because the
				// client has to run the tool it was handed.
				for callIndex, call := range answer.calls {
					if _, apiErr := session.execute(c, info, &quota, call, callIndex); apiErr != nil {
						return apiErr
					}
				}
			}
			info.IsStream = clientStream
			// A search this loop ran reads the same consume log fields an injected
			// search does, so a caller can tell from the log line that the request
			// searched, not only which model answered. The log is written after the
			// answer, so an observation is published only once the answer went out:
			// a failed write would otherwise record a search the client never read.
			searchObservation := quota.ToolExecution()
			if apiErr := writeClaudeSearchReply(c, info, reply, answer, session, searchObservation); apiErr != nil {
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
		for callIndex, call := range answer.calls {
			result, apiErr := session.execute(c, info, &quota, call, callIndex)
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
// hosted search tools leave, the search becomes a function tool whose arguments
// the middle layer reads, and every other tool stays. A hosted fetch tool cannot
// be served here, so it is refused instead of being dropped silently: the round
// offers only a search, and an upstream told to run a fetch it was not given
// would answer a call the client never asked for.
func installClaudeSearchTool(c *gin.Context, info *relaycommon.RelayInfo, request *dto.ClaudeRequest, hosted *dto.ClaudeWebSearchTool) *types.NewAPIError {
	tools, err := claudeToolFragments(request)
	if err != nil {
		// The tools member is the client's own, so a rejection it causes is
		// answered by the classification every other handler step uses: a marked
		// client input reads 400 invalid_request_error, and a failure of this
		// step's own construction keeps the internal 500.
		return newConvertRequestFailedError(c, info, err)
	}
	kept := make([]any, 0, len(tools)+1)
	for _, fragment := range tools {
		kind := gjson.GetBytes(fragment, "type").String()
		// isHostedSearch covers the fetch kinds as well, so the fetch is named
		// first or it would be dropped as if it were a search.
		if isHostedFetch(kind) {
			return types.NewErrorWithStatusCode(
				fmt.Errorf("hosted tool %q cannot be served through the middle layer; this request is served for its hosted web search", kind),
				types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
		}
		if isHostedSearch(kind) {
			continue
		}
		if gjson.GetBytes(fragment, "name").String() == claudeSearchToolName {
			return types.NewErrorWithStatusCode(
				fmt.Errorf("this request declares a function tool named %q, which the middle layer needs for the hosted web search; rename it or send the request through a channel that runs the tool", claudeSearchToolName),
				types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
		}
		kept = append(kept, fragment)
	}
	tool, err := claudeSearchToolFragment(hosted)
	if err != nil {
		return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}
	kept = append(kept, tool)
	request.Tools = kept
	if err := stripClaudeHostedToolChoice(request); err != nil {
		// The choice is the client's member too, so it takes the same
		// classification. Today the only failure here is marshalling a value this
		// step was handed rather than one a JSON body decoded, which stays the
		// internal 500 it already was.
		return newConvertRequestFailedError(c, info, err)
	}
	return nil
}

// isHostedFetch names the hosted fetch tools, which no channel serves through
// the middle layer.
func isHostedFetch(kind string) bool {
	switch kind {
	case "web_fetch", "web_fetch_20250910":
		return true
	}
	return false
}

func claudeToolFragments(request *dto.ClaudeRequest) ([]json.RawMessage, error) {
	switch tools := request.Tools.(type) {
	case nil:
		return nil, nil
	case json.RawMessage:
		// These are the client's own bytes: a decode failure here is the
		// client's malformed tools member, so it is marked as client input and
		// the caller answers it 400. The branches below marshal a value a host
		// built instead, and stay unmarked.
		var items []json.RawMessage
		if err := common.Unmarshal(tools, &items); err != nil {
			return nil, kitreasoning.AsClientError(fmt.Errorf("invalid Claude tools: %w", err))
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
		// A value of another Go type reached this member from host code rather
		// than from a JSON body, so its failures are not the client's.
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

// stripClaudeHostedToolChoice drops a tool_choice that selects a hosted search
// tool: the tool the round offers is a function tool the choice cannot select.
// A client forces the hosted tool as {"type":"tool","name":"web_search"}, whose
// type alone looks like any other forced tool, so the name is matched too.
func stripClaudeHostedToolChoice(request *dto.ClaudeRequest) error {
	if request.ToolChoice == nil {
		return nil
	}
	raw, err := common.Marshal(request.ToolChoice)
	if err != nil {
		return err
	}
	choiceType := gjson.GetBytes(raw, "type").String()
	hosted := isHostedSearch(choiceType) || isHostedSearch(gjson.GetBytes(raw, "name").String())
	if hosted {
		request.ToolChoice = nil
	}
	return nil
}

// writeClaudeSearchReply delivers the final round as the Messages protocol the
// client reads: the searches it executed as server_tool_use and
// web_search_tool_result blocks, followed by the blocks the model answered with.
func writeClaudeSearchReply(c *gin.Context, info *relaycommon.RelayInfo, reply *searchReply, answer *claudeSearchAnswer, session claudeSearchSession, observation *relaycommon.ToolExecutionMeta) *types.NewAPIError {
	if answer.id == "" {
		answer.id = "msg_" + common.NewRequestId()
	}
	content := answer.clientContent()
	document, err := common.Marshal(claudeSearchDocument(answer, content, session))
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
		info.ToolExecution = observation
		return nil
	}
	if apiErr := writeClaudeSearchStream(c, info, answer, content, session); apiErr != nil {
		return apiErr
	}
	info.ToolExecution = observation
	return nil
}

// claudeSearchDocument is the non-streaming answer: the searches of this request
// and the model's own blocks in one message.
func claudeSearchDocument(answer *claudeSearchAnswer, content []json.RawMessage, session claudeSearchSession) map[string]any {
	blocks := make([]any, 0, len(session.runs)*2+len(content))
	for _, run := range session.runs {
		blocks = append(blocks, run.toolUseBlock(), run.resultBlock())
	}
	for _, block := range content {
		blocks = append(blocks, block)
	}
	return map[string]any{
		"id": answer.id, "type": "message", "role": "assistant", "model": answer.model,
		"content": blocks, "stop_reason": answer.stopReason, "stop_sequence": answer.stopSequence,
		"usage": claudeSearchUsage(answer.usage, session.executed),
	}
}

// claudeSearchUsage is the usage a client reads. The search count is what the
// hosted tool reports as web_search_requests, so a client that prices searches
// by it sees the ones that ran, not the ones a bound refused.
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

// claudeSearchStartUsage is the usage of the start frame: the prompt the last
// round sent, and no completion, because nothing has been generated when the
// message opens. Message_delta carries the finished counts.
func claudeSearchStartUsage(usage *dto.ClaudeUsage) map[string]any {
	document := map[string]any{"input_tokens": 0, "output_tokens": 0}
	if usage != nil {
		document["input_tokens"] = usage.InputTokens
		document["cache_creation_input_tokens"] = usage.CacheCreationInputTokens
		document["cache_read_input_tokens"] = usage.CacheReadInputTokens
	}
	return document
}

// writeClaudeSearchStream writes the same answer as Messages events. Block
// indices increase across the whole message, which is the one invariant a
// streaming client relies on: each search is a server_tool_use block followed by
// its result block, and the model's own blocks follow them.
func writeClaudeSearchStream(c *gin.Context, info *relaycommon.RelayInfo, answer *claudeSearchAnswer, content []json.RawMessage, session claudeSearchSession) *types.NewAPIError {
	helper.SetEventStreamHeaders(c)
	info.SetFirstResponseTime()
	write := func(event string, payload any) *types.NewAPIError {
		raw, err := common.Marshal(payload)
		if err != nil {
			return types.NewError(err, types.ErrorCodeJsonMarshalFailed, types.ErrOptionWithSkipRetry())
		}
		return claudeSearchFrame(c, event, raw)
	}
	// message_start carries the start frame's usage, which is the input side of
	// the last round and no output: a Messages client reads those values before
	// the final usage in message_delta replaces them.
	if err := write("message_start", map[string]any{
		"type": "message_start",
		"message": map[string]any{
			"id": answer.id, "type": "message", "role": "assistant", "model": answer.model,
			"content": []any{}, "stop_reason": nil, "stop_sequence": nil,
			"usage": claudeSearchStartUsage(answer.usage),
		},
	}); err != nil {
		return err
	}
	index := 0
	for _, run := range session.runs {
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
	for _, block := range content {
		if err := writeClaudeSearchBlock(c, write, index, block); err != nil {
			return err
		}
		index++
	}
	if err := write("message_delta", map[string]any{
		"type": "message_delta",
		"delta": map[string]any{
			"stop_reason": answer.stopReason, "stop_sequence": answer.stopSequence,
		},
		"usage": claudeSearchUsage(answer.usage, session.executed),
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
