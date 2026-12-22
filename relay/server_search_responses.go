package relay

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	relaychannel "github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	kitreasoning "github.com/QuantumNous/new-api/relaykit/relayconvert/reasoning"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/websearch"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const (
	// responsesSearchToolName is the function tool a round presents the hosted
	// search as. The name is prefixed because the model must not confuse it with
	// a tool the client declared.
	responsesSearchToolName = "__newapi_web_search"
	// responsesFetchToolName is the function tool a round presents the hosted
	// fetch as, for the same reason.
	responsesFetchToolName = "__newapi_web_fetch"
	// maxResponsesSearchRounds bounds the Responses loop the same way
	// maxClaudeSearchRounds bounds the Messages one.
	maxResponsesSearchRounds = 3
)

// responsesHostedWebToolDeclared reports the hosted web tools a Responses
// request declares: the hosted search tool and the hosted fetch.
//
// It answers what the client asked for, not what this loop takes over: the
// search may be left to a channel whose own endpoint runs it, and the fetch is
// never left to one (see shouldResponsesUseServerSearch).
//
// A tools member that does not decode declines, because the conversion step
// answers the client's malformed input on its own.
func responsesHostedWebToolDeclared(request *dto.OpenAIResponsesRequest) (search bool, fetch bool) {
	fragments, err := responsesToolFragments(request)
	if err != nil {
		return false, false
	}
	for _, fragment := range fragments {
		kind := gjson.GetBytes(fragment, "type").String()
		if isHostedFetch(kind) {
			fetch = true
			continue
		}
		if isHostedSearch(kind) {
			search = true
		}
	}
	return search, fetch
}

// shouldResponsesUseServerSearch decides whether a Responses request is served
// by the middle layer instead of reaching the upstream with a hosted web tool
// the channel cannot run.
//
// The decision is taken per tool, because the two tools are not served by the
// same set of channels. A channel whose own endpoint runs the hosted search
// keeps it, so the round body carries the client's search tool and the loop
// leaves that tool alone; the hosted fetch has no such endpoint — no
// OpenAI-family document lists {"type":"web_fetch"} as a Responses tools[] entry
// (relay/request_shape.go:504) and no converter writes a vendor fetch tool — so
// a declared fetch is always taken over here, even beside a search the channel
// runs. Taking the whole request over for the search alone would strip a fetch
// the client declared, which is the silent drop this loop exists to prevent, and
// declining it for the search would drop the fetch the ordinary strip removes.
//
// It declines when a pass-through body is on, because those bytes are the
// client's own; when a compaction or a compaction trigger already owns the
// request, which is the other middle layer; and when neither tool would be
// taken over.
//
// It does not ask whether some channel offers the tools-search or tools-fetch
// contract. Each contract is resolved per call, at execution time, by the
// routing the tool routes use, and a call no channel can serve degrades to a
// result the model reads (relay/server_search.go:executeSearchCall). Requiring
// it here would leave a hosted tool the channel ignores on the way to the
// upstream, which is the silent drop this loop exists to prevent.
func shouldResponsesUseServerSearch(c *gin.Context, info *relaycommon.RelayInfo, request *dto.OpenAIResponsesRequest) (responsesSearchRound, bool) {
	if info == nil || request == nil {
		return responsesSearchRound{}, false
	}
	if info.RelayFormat != types.RelayFormatOpenAIResponses {
		return responsesSearchRound{}, false
	}
	// The other middle layer answers the request already, and a second loop must
	// never drive the same tool calls.
	if c == nil || c.GetBool(ginKeyServerSearchOwner) {
		return responsesSearchRound{}, false
	}
	if model_setting.GetGlobalSettings().PassThroughRequestEnabled || info.ChannelSetting.PassThroughBodyEnabled {
		return responsesSearchRound{}, false
	}
	declaredSearch, declaredFetch := responsesHostedWebToolDeclared(request)
	if !declaredSearch && !declaredFetch {
		return responsesSearchRound{}, false
	}
	round := responsesSearchRound{
		// The channel's own endpoint may run the search; it never runs the fetch.
		search: declaredSearch && !responsesHostedSearchExecutableOn(info),
		fetch:  declaredFetch,
	}
	if !round.search && !round.fetch {
		return responsesSearchRound{}, false
	}
	// A channel with no Responses endpoint at all would be refused by the
	// conversion a moment later; the loop keeps that answer, and its error code,
	// instead of turning it into a call that can never be sent.
	if !common.EndpointSupportFor(info.GetChannelType()).Responses {
		return responsesSearchRound{}, false
	}
	// An api type with no adaptor at all would be refused by the conversion a
	// moment later; the loop keeps that answer instead of taking the request
	// over. The instance is not kept either: the one that converts the body is
	// the one that sends it (roundSender).
	if adaptorFor(info.ApiType) == nil {
		return responsesSearchRound{}, false
	}
	round.bridged = bridgeApplies(info, types.RelayFormatOpenAIResponses)
	return round, true
}

// responsesSearchRound is the Responses relay's one-attempt send, which every
// round of the search loop shares, together with the per-tool takeover the gate
// decided: search and fetch record which hosted web tool this loop executes.
// A channel that runs the hosted search itself keeps that tool, so search is
// false for it while fetch may still be true.
//
// bridged records that the channel's adaptor does not serve the Responses
// protocol itself, so the body is converted into the channel's native format and
// the answer converted back.
//
// The round carries no adaptor of its own. PrepareResponsesRequest builds the
// instance that converted the body and each rebuild replaces it; roundSender
// sends each body through the instance of the build that produced it, because a
// converting adaptor keeps its route and its conversion decision on itself. The
// advanced-custom adaptor refuses a converter route the same instance did not
// convert (relay/channel/advancedcustom/adaptor.go:288), so sending a body
// through another instance answers 500 do_request_failed.
type responsesSearchRound struct {
	bridged bool
	search  bool
	fetch   bool
}

// roundSender is what sendUpstream and sendWithLedgerRetry call for this round.
// builder is the body build the sender is currently working on, so a ledger
// retry, which rebuilds the body, sends and reads through the instance of the
// rebuild rather than the one the previous attempt used.
type roundSender struct {
	builder func() (relaychannel.Adaptor, io.Reader, io.Closer, *types.NewAPIError)
	doer    relaychannel.Adaptor
}

func (sender *roundSender) build() (io.Reader, io.Closer, *types.NewAPIError) {
	adaptor, body, closer, apiErr := sender.builder()
	sender.doer = adaptor
	return body, closer, apiErr
}

func (sender *roundSender) DoRequest(c *gin.Context, info *relaycommon.RelayInfo, requestBody io.Reader) (any, error) {
	return sender.doer.DoRequest(c, info, requestBody)
}

func (sender *roundSender) DoResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (any, *types.NewAPIError) {
	return sender.doer.DoResponse(c, resp, info)
}

func (round responsesSearchRound) run(c *gin.Context, info *relaycommon.RelayInfo, request *dto.OpenAIResponsesRequest) (*dto.Usage, *types.NewAPIError) {
	return round.send(c, info, request)
}

func (round responsesSearchRound) send(c *gin.Context, info *relaycommon.RelayInfo, request *dto.OpenAIResponsesRequest) (usage *dto.Usage, apiErr *types.NewAPIError) {
	// A direction the channel's adaptor does not serve is converted into the
	// channel's native format by body, and the writer converts the answer back.
	if round.bridged {
		bridge := enterProtocolBridge(c, info, types.RelayFormatOpenAIResponses)
		if bridge == nil {
			return nil, bridgeUnavailableError()
		}
		// The defer delivers the answer and restores the relay info when send
		// returns, which is before the loop reads the captured answer: a refused
		// write becomes send's error here.
		defer func() {
			if err := bridge.Restore(); err != nil && apiErr == nil {
				apiErr = err
			}
		}()
	}
	// The sender holds the build, so each body is sent and read through the
	// adaptor instance that produced it; a ledger retry rebuilds the body and
	// with it the instance.
	sender := &roundSender{builder: func() (relaychannel.Adaptor, io.Reader, io.Closer, *types.NewAPIError) {
		return round.body(c, info, request)
	}}
	httpResp, apiErr := sendWithLedgerRetry(c, info, sender, sender.build)
	if apiErr != nil {
		return nil, apiErr
	}
	statusCodeMappingStr := c.GetString("status_code_mapping")
	if httpResp != nil && httpResp.StatusCode != http.StatusOK {
		newAPIError := channelErrorEnvelopeRefusal(httpResp, info, constant.APITypeAnthropic)
		if newAPIError == nil {
			newAPIError = service.RelayErrorHandler(c.Request.Context(), httpResp, false)
		}
		service.ResetStatusCode(newAPIError, statusCodeMappingStr)
		return nil, newAPIError
	}
	reported, responseErr := sender.DoResponse(c, httpResp, info)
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

// body builds this round's upstream body. A pass-through body never reaches
// here, because the gate declines pass-through requests; the body is the one the
// ordinary path would send, read back so the stream flag can be turned off and
// the round's prompt estimated before it is sent.
func (round responsesSearchRound) body(c *gin.Context, info *relaycommon.RelayInfo, request *dto.OpenAIResponsesRequest) (relaychannel.Adaptor, io.Reader, io.Closer, *types.NewAPIError) {
	// The adaptor PrepareResponsesRequest builds is the one that converted this
	// body, and a converting adaptor carries its route and its conversion
	// decision on itself; it is therefore returned with the bytes so the sender
	// uses it.
	adaptor, body, closer, apiErr := PrepareResponsesRequest(c, info, request)
	if apiErr != nil {
		return nil, nil, nil, apiErr
	}
	raw, err := io.ReadAll(body)
	closer.Close()
	if err != nil {
		return nil, nil, nil, types.NewError(err, types.ErrorCodeReadRequestBodyFailed, types.ErrOptionWithSkipRetry())
	}
	// The format is the one the same predicate the gate used answers, so the
	// stream override and the prompt estimate read the bytes the converter
	// wrote rather than the lane the round believed it was on.
	format := responsesHostedSearchEmittedFormat(info)
	// Every round is read as one document, so the upstream must not answer with
	// an event stream. The Responses protocol and the chat body it is bridged to
	// both read the member; Gemini picks streaming from the request URL and its
	// native body has no stream field, so the override stops short of it.
	if format != types.RelayFormatGemini {
		raw, err = sjson.SetBytes(raw, "stream", false)
		if err != nil {
			return nil, nil, nil, types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
		}
	}
	if apiErr := estimateServerSearchRound(c, info, raw, format); apiErr != nil {
		return nil, nil, nil, apiErr
	}
	logger.LogDebug(c, "responses server search round body: %s", raw)
	out, outCloser, err := relaycommon.NewOutboundJSONBody(raw)
	if err != nil {
		return nil, nil, nil, types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}
	return adaptor, out, outCloser, nil
}

// installResponsesSearchTool rewrites the request into a round body: the hosted
// web tools this loop took over leave and become function tools whose arguments
// the middle layer reads, every other tool stays as the client wrote it, and
// every tool the client declared for a hosted tool the channel runs itself
// (round.search on a search-capable channel) is left in place.
func installResponsesSearchTool(c *gin.Context, info *relaycommon.RelayInfo, request *dto.OpenAIResponsesRequest, round responsesSearchRound) *types.NewAPIError {
	tools, err := responsesToolFragments(request)
	if err != nil {
		// The tools member is the client's own, so a rejection it causes is
		// answered by the classification every other handler step uses.
		return newConvertRequestFailedError(c, info, err)
	}
	kept := make([]json.RawMessage, 0, len(tools)+len(websearch.ServerToolDefinitions()))
	for _, fragment := range tools {
		kind := gjson.GetBytes(fragment, "type").String()
		// Only the tools this round took over leave: a hosted search the channel
		// runs stays in the body, because the vendor executes it and publishes its
		// own web_search_call item. isHostedSearch covers the fetch kinds as well,
		// so the fetch is named first and decided by its own flag.
		switch {
		case isHostedFetch(kind):
			if round.fetch {
				continue
			}
		case isHostedSearch(kind):
			if round.search {
				continue
			}
		}
		name := gjson.GetBytes(fragment, "name").String()
		if (round.search && name == responsesSearchToolName) || (round.fetch && name == responsesFetchToolName) {
			return types.NewErrorWithStatusCode(
				fmt.Errorf("this request declares a function tool named %q, which the middle layer needs for the hosted web tools; rename it or send the request through a channel that runs the tool", name),
				types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
		}
		kept = append(kept, fragment)
	}
	// Only a tool this round took over is offered: the loop executes what the model
	// asks for, and a fetch nobody declared would let the model read pages the
	// client never asked about.
	injected, err := responsesSearchToolFragments(round.search, round.fetch)
	if err != nil {
		return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}
	kept = append(kept, injected...)
	request.Tools, err = common.Marshal(kept)
	if err != nil {
		return newConvertRequestFailedError(c, info, err)
	}
	if err := stripResponsesHostedToolChoice(request, round); err != nil {
		return newConvertRequestFailedError(c, info, err)
	}
	return nil
}

// responsesToolFragments reads the tools member the client wrote, one fragment
// per entry, without decoding and re-encoding the entries themselves: a tool the
// loop keeps has to reach the upstream byte for byte
// (relaykit/dto/openai_request_tool.go:34-35).
func responsesToolFragments(request *dto.OpenAIResponsesRequest) ([]json.RawMessage, error) {
	if request == nil || len(request.Tools) == 0 {
		return nil, nil
	}
	var items []json.RawMessage
	if err := common.Unmarshal(request.Tools, &items); err != nil {
		return nil, kitreasoning.AsClientError(fmt.Errorf("invalid Responses tools: %w", err))
	}
	return items, nil
}

// responsesToolFragment is one injected tool in the flat shape a Responses
// tools[] entry uses.
type responsesToolFragment struct {
	Type        string          `json:"type"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}

// responsesSearchToolFragments is the function tools a round offers. Both are
// written from the definitions the chat middle layer publishes
// (service/websearch/server_tools.go), so the two lanes offer the model one
// description and one schema per tool; only the name is prefixed here.
func responsesSearchToolFragments(search bool, fetch bool) ([]json.RawMessage, error) {
	var fragments []json.RawMessage
	for _, definition := range websearch.ServerToolDefinitions() {
		switch {
		case search && definition.Function.Name == websearch.ServerSearchTool:
		case fetch && definition.Function.Name == websearch.ServerFetchTool:
		default:
			continue
		}
		name := responsesSearchToolName
		if definition.Function.Name == websearch.ServerFetchTool {
			name = responsesFetchToolName
		}
		raw, err := common.Marshal(responsesToolFragment{
			Type:        "function",
			Name:        name,
			Description: definition.Function.Description,
			Parameters:  definition.Function.Parameters,
		})
		if err != nil {
			return nil, err
		}
		fragments = append(fragments, raw)
	}
	return fragments, nil
}

// injects reports whether this round offered the function tool of that name, so
// a call under the other name is the client's own. A channel that runs the
// hosted search keeps the client's tools unchanged, which lets a client declare
// a function named __newapi_web_search beside the fetch this loop takes over;
// only the names this round actually injected belong to the loop.
func (round responsesSearchRound) injects(name string) bool {
	return (round.search && name == responsesSearchToolName) || (round.fetch && name == responsesFetchToolName)
}

// stripResponsesHostedToolChoice drops a tool_choice that selects a hosted web
// tool this round took over: the tools the round offers are function tools the
// choice cannot select, so a forced choice under one of those names would tell
// the upstream to force a tool it was not given. A hosted search the channel
// runs itself is not taken over, so a choice naming it still selects a tool the
// upstream was given and stays.
//
// Responses states the forced tool as {"type":"web_search"} or as a function
// entry naming one, so both members are read and either one can name a hosted
// tool: {"type":"function","name":"web_search"} is the same request as
// {"type":"web_search"}, and isHostedSearch already covers the fetch kinds.
// Matching only one member would leave the function shape forcing a tool the
// round withheld.
func stripResponsesHostedToolChoice(request *dto.OpenAIResponsesRequest, round responsesSearchRound) error {
	if len(request.ToolChoice) == 0 {
		return nil
	}
	raw := request.ToolChoice
	named := func(member string) bool {
		kind := gjson.GetBytes(raw, member).String()
		return (round.fetch && isHostedFetch(kind)) || (round.search && isHostedSearch(kind))
	}
	if named("type") || named("name") {
		request.ToolChoice = nil
	}
	return nil
}

// responsesSearchCall is a hosted web tool call the model asked for in a round:
// a search, or a fetch of one document.
type responsesSearchCall struct {
	id        string
	tool      string
	query     string
	url       string
	arguments string
	request   dto.ToolCallRequest
}

// responsesSearchRun is one executed hosted web call as the client reads it: the
// web_search_call item and, on failure, the code its result carried.
type responsesSearchRun struct {
	id        string
	itemID    string
	tool      string
	query     string
	url       string
	errorCode string
}

// callItem is the web_search_call item this run publishes. A search carries its
// query as the action; a fetch carries the address it read, which is the
// open_page action the protocol states for reading one page and the action the
// vendor billing readers price as a fetch
// (relay/channel/deepseek/web_search.go:20-35).
//
// Its status is the protocol's own reading of the run: a call whose result
// carried an error is `failed`, the way relaykit publishes the same item from a
// hosted result (relaykit/relayconvert/internal/toolconv/response_artifacts.go:773).
// A run the model asked for without an argument has no action to describe and
// publishes no item; today only the injected schemas can produce one, and they
// require it.
func (run responsesSearchRun) callItem() (json.RawMessage, bool, error) {
	action := map[string]string{}
	if run.tool == websearch.ServerFetchTool {
		if strings.TrimSpace(run.url) == "" {
			return nil, false, nil
		}
		action["type"], action["url"] = "open_page", run.url
	} else {
		if strings.TrimSpace(run.query) == "" {
			return nil, false, nil
		}
		action["type"], action["query"] = "search", run.query
	}
	rawAction, err := common.Marshal(action)
	if err != nil {
		return nil, false, err
	}
	actionJSON, err := dto.NormalizeResponsesWebSearchAction(json.RawMessage(rawAction))
	if err != nil {
		return nil, false, err
	}
	status := "completed"
	if run.errorCode != "" {
		status = "failed"
	}
	item, err := common.Marshal(dto.ResponsesOutput{
		Type:   dto.BuildInCallWebSearchCall,
		ID:     run.itemID,
		Status: status,
		Action: actionJSON,
	})
	if err != nil {
		return nil, false, err
	}
	return item, true, nil
}

// responsesSearchAnswer is the upstream answer of one round, read as the output
// items it carries and the hosted web calls among them.
type responsesSearchAnswer struct {
	id         string
	model      string
	createdAt  dto.IntValue
	output     []json.RawMessage
	usage      *dto.Usage
	calls      []responsesSearchCall
	entries    []responsesSearchAnswerItem
	clientCall bool
}

// responsesSearchAnswerItem is one item of a round's answer as the loop reads it:
// either a call this loop runs, or a run the vendor did itself and the client
// still has to read. entries keeps the answer's own order, because both the next
// round's input and the terminal answer state the items in the order the upstream
// wrote them.
//
// Only web_search_call items are carried as published entries: those are the
// items the vendor pricing readers count (relay/channel/deepseek/web_search.go:16),
// so a round that ran one is billed for it and its item has to reach the client.
// The model's intermediate text is deliberately not carried — the next upstream
// body then holds one tool-call turn per round, which is the shape every chat
// upstream accepts.
type responsesSearchAnswerItem struct {
	call      responsesSearchCall
	published json.RawMessage
}

// isCall reports whether this entry is a call this loop runs rather than an item
// the vendor published for a tool it ran itself.
func (item responsesSearchAnswerItem) isCall() bool { return item.published == nil }

func parseResponsesSearchAnswer(raw []byte, round responsesSearchRound) (*responsesSearchAnswer, error) {
	var document struct {
		ID        string            `json:"id"`
		Model     string            `json:"model"`
		CreatedAt dto.IntValue      `json:"created_at"`
		Output    []json.RawMessage `json:"output"`
		Usage     *dto.Usage        `json:"usage"`
	}
	if err := common.Unmarshal(raw, &document); err != nil {
		return nil, errors.New("upstream did not return a Responses answer")
	}
	if document.Output == nil {
		return nil, errors.New("upstream did not return Responses output items")
	}
	answer := &responsesSearchAnswer{
		id:        document.ID,
		model:     document.Model,
		createdAt: document.CreatedAt,
		output:    document.Output,
		usage:     document.Usage,
	}
	for _, item := range document.Output {
		kind := gjson.GetBytes(item, "type").String()
		name := gjson.GetBytes(item, "name").String()
		switch {
		case kind == "function_call" && round.injects(name):
			call := responsesSearchCallFrom(item, name)
			answer.calls = append(answer.calls, call)
			answer.entries = append(answer.entries, responsesSearchAnswerItem{call: call})
		case kind == "function_call" || kind == "custom_tool_call":
			// The client owns this call, so the answer goes out as it is, and the
			// loop ends because the client has to run the tool it was handed.
			answer.clientCall = true
		case kind == "web_search_call":
			// A tool the vendor ran itself. The round's own billing already charged
			// it (quota.AddRound reads the same items), so its item has to reach the
			// client and the next round's input even when a later round ends the
			// loop.
			answer.entries = append(answer.entries, responsesSearchAnswerItem{published: item})
		}
	}
	return answer, nil
}

// responsesSearchCallFrom reads one injected function call as the tool request
// the authorized entry runs. The arguments are reduced to the members the
// injected schema publishes for that tool, so a model that invents another
// member reaches the tool contract as the members it names rather than as an
// argument document the contract refuses.
func responsesSearchCallFrom(item json.RawMessage, name string) responsesSearchCall {
	call := responsesSearchCall{
		id:   gjson.GetBytes(item, "call_id").String(),
		tool: websearch.ServerSearchTool,
	}
	arguments := responsesSearchArguments(item)
	if name == responsesFetchToolName {
		call.tool = websearch.ServerFetchTool
		call.arguments = responsesToolArguments(arguments, "url", "offset", "max_chars", "include_links")
		call.url = strings.TrimSpace(arguments.Get("url").String())
	} else {
		call.query = strings.TrimSpace(arguments.Get("query").String())
		call.arguments = responsesToolArguments(arguments, "query", "count")
	}
	call.request = dto.ToolCallRequest{
		ID:       call.id,
		Type:     "function",
		Function: dto.FunctionRequest{Name: call.tool, Arguments: call.arguments},
	}
	return call
}

// responsesToolArguments writes the members of one arguments document that the
// injected schema publishes for its tool.
func responsesToolArguments(arguments gjson.Result, members ...string) string {
	kept := make(map[string]json.RawMessage, len(members))
	for _, member := range members {
		if value := arguments.Get(member); value.Exists() {
			kept[member] = json.RawMessage(value.Raw)
		}
	}
	encoded, err := common.Marshal(kept)
	if err != nil {
		return "{}"
	}
	return string(encoded)
}

// responsesSearchArguments reads a function_call item's arguments as an object.
// The protocol states the member as a JSON string, and an upstream that wrote it
// as an object is read the same way.
func responsesSearchArguments(item json.RawMessage) gjson.Result {
	arguments := gjson.GetBytes(item, "arguments")
	if !arguments.Exists() {
		return gjson.Result{}
	}
	if arguments.Type == gjson.String {
		return gjson.Parse(arguments.String())
	}
	return arguments
}

// responsesSearchSession is the state of one Responses request's web tool loop:
// the items its rounds have already contributed to the answer, and the two
// ledgers every round shares.
//
// items is what the terminal answer states before the final round's own output:
// every call this loop ran and every item the vendor published for a hosted tool
// it ran itself, in the order the rounds wrote them. It lives here rather than in
// the round loop because a vendor item of an intermediate round is billed by that
// round (quota.AddRound) and has to reach the client even though a later round
// ends the loop.
//
// budget and charges live here, not in the round loop, because both are what one
// request may spend rather than what one round may spend. charges is the rule of
// M97 (relay/server_search.go): a request pays a fetch once per document, so a
// model paging a long page with a second fetch of the same address spends no
// second slot and is charged once.
type responsesSearchSession struct {
	items   []json.RawMessage
	budget  *searchCallBudget
	charges *fetchCharges
}

func newResponsesSearchSession() responsesSearchSession {
	return responsesSearchSession{budget: newSearchCallBudget(), charges: newFetchCharges()}
}

// execute runs one hosted web call through the same authorized entry the five
// tool routes use, and returns the run as the client reads it and the result the
// model reads. A call the bounds refuse is answered as the hosted tool answers
// it, and is not counted as a call.
//
// budget and charges are the request's, so a fetch of a document this request
// already read spends no second slot and is not charged a second time
// (relay/server_search.go:newFetchCharges), which is the rule a model paging a
// long page depends on.
func (session *responsesSearchSession) execute(c *gin.Context, info *relaycommon.RelayInfo, quota *service.ServerSearchQuota, call responsesSearchCall, callIndex int) (responsesSearchRun, string, *types.NewAPIError) {
	refused := ""
	if callIndex >= maxToolCallsPerRound || !session.budget.spend(call.request) {
		refused = "unavailable"
	}
	if refused != "" {
		return responsesSearchRun{
			id: call.id, itemID: newResponsesSearchCallID(), tool: call.tool,
			query: call.query, url: call.url, errorCode: refused,
		}, `{"error":"` + refused + `"}`, nil
	}
	result, apiErr := executeSearchCall(c, info, quota, call.request, session.charges)
	if apiErr != nil {
		return responsesSearchRun{}, "", apiErr
	}
	return responsesSearchRun{
		id:        call.id,
		itemID:    newResponsesSearchCallID(),
		tool:      call.tool,
		query:     call.query,
		url:       call.url,
		errorCode: claudeSearchErrorCode(result),
	}, result, nil
}

// newResponsesSearchCallID is the id of one web_search_call item. The prefix is
// the one relaykit publishes for the same item type
// (relaykit/relayconvert/internal/toolconv/response_artifacts.go:268).
func newResponsesSearchCallID() string {
	return "ws_" + common.GetRandomString(24)
}

// runResponsesServerSearch serves a Responses request whose hosted web tools the
// channel cannot all run itself. It rewrites the request into function-tool
// rounds, executes the calls the model asks for, and renders the final answer as
// the Responses protocol the client reads, leaving any hosted tool the channel
// runs itself in the body it sends.
func runResponsesServerSearch(c *gin.Context, info *relaycommon.RelayInfo, request *dto.OpenAIResponsesRequest, round responsesSearchRound) *types.NewAPIError {
	// The whole loop runs on a copy. info.Request is parsed once by the
	// controller (controller/relay.go:100) and reused by every attempt of the
	// same request, so writing the rewritten tools and input onto it would hand
	// a retry a request whose hosted tool has already been replaced by the
	// injected function tool: the second attempt's gate would then find no
	// hosted search to take over and no vendor tool left to forward, which is
	// the silent drop this loop exists to prevent. The ordinary path copies for
	// the same reason (relay/responses_request.go:39).
	request, err := common.DeepCopy(request)
	if err != nil {
		return types.NewError(fmt.Errorf("failed to copy responses request: %w", err), types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
	}
	if apiErr := installResponsesSearchTool(c, info, request, round); apiErr != nil {
		return apiErr
	}
	var quota service.ServerSearchQuota
	session := newResponsesSearchSession()
	c.Set(ginKeyServerSearchOwner, true)
	// The round key estimates each round's prompt, which the settlement of the
	// request reads.
	c.Set(ginKeyServerSearchRound, true)
	defer func() {
		c.Set(ginKeyServerSearchOwner, false)
		c.Set(ginKeyServerSearchRound, false)
	}()
	clientStream := info.IsStream
	// ResponsesUsageInfo carries the client's own tools, seeded once when the
	// relay info was built (relay/common/relay_info_constructors.go:70-81), and
	// the controller reuses one RelayInfo across attempts. A round clears it so
	// one round cannot read the previous round's counts, so it has to be put
	// back: otherwise a failed attempt would leave the retry without the
	// client's key and the vendor's search would settle under the fallback
	// price key (relay/common/tool_usage.go:115-123). The chat lane restores it
	// the same way (relay/server_search.go:175-181).
	originalUsage := info.ResponsesUsageInfo
	originalEstimate := info.GetEstimatePromptTokens()
	originalPromptTokens, _ := common.GetContextKey(c, constant.ContextKeyPromptTokens)
	defer func() {
		info.IsStream = clientStream
		info.SetEstimatePromptTokens(originalEstimate)
		info.ResponsesUsageInfo = originalUsage
		common.SetContextKey(c, constant.ContextKeyPromptTokens, originalPromptTokens)
	}()
	for index := 0; index < maxResponsesSearchRounds; index++ {
		final := index == maxResponsesSearchRounds-1
		usage, reply, apiErr := runResponsesSearchRound(c, info, round, request)
		if apiErr != nil {
			return apiErr
		}
		// The ledger retry inside one round can send twice; the round's usage is
		// what the last of them reported, so the round is added once.
		if err := quota.AddRound(c, info, usage); err != nil {
			return searchPricingError(err)
		}
		answer, err := parseResponsesSearchAnswer(reply.Bytes(), round)
		if err != nil {
			return types.NewErrorWithStatusCode(err, types.ErrorCodeBadResponseBody, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
		}
		if len(answer.calls) == 0 || answer.clientCall {
			if len(answer.calls) > 0 {
				// The round asked for a client tool and a search at once. The client
				// owns its call and must still receive it, but the injected item names
				// a tool it never declared, so the search is executed here and only
				// the client's own items travel; the loop ends because the client has
				// to run the tool it was handed. The executed searches still publish
				// their items, and what earlier rounds published stays in them.
				for callIndex, call := range answer.calls {
					run, _, apiErr := session.execute(c, info, &quota, call, callIndex)
					if apiErr != nil {
						return apiErr
					}
					if err := session.record(run); err != nil {
						return types.NewError(err, types.ErrorCodeJsonMarshalFailed, types.ErrOptionWithSkipRetry())
					}
				}
			}
			info.IsStream = clientStream
			info.ToolExecution = quota.ToolExecution()
			if apiErr := writeResponsesSearchReply(c, info, reply, answer, session, round); apiErr != nil {
				return apiErr
			}
			// Only Post settles the enclosing request and writes its consume log,
			// so it runs once here; the handler returns this answer directly and
			// never reaches its own settlement.
			quota.Post(c, info)
			return nil
		}
		if final {
			return types.NewOpenAIError(errors.New("upstream returned a server search call after the last round"), types.ErrorCodeBadResponseBody, http.StatusBadGateway)
		}
		// The round ran calls, so it is not the answer. Every item it published
		// beside them and every call it made become history the next round reads
		// back, and stay for the terminal answer.
		carried, apiErr := session.carry(c, info, &quota, answer)
		if apiErr != nil {
			return apiErr
		}
		items := responsesSearchInputItems(request)
		request.Input, _ = common.Marshal(append(items, carried...))
	}
	return nil
}

// runResponsesSearchRound sends one round and captures its answer instead of
// delivering it. Every round is read as a document, so the answer is not
// streamed to the client, and every state the adaptor folds across attempts is
// reset so one round cannot read the previous one's.
func runResponsesSearchRound(c *gin.Context, info *relaycommon.RelayInfo, round responsesSearchRound, request *dto.OpenAIResponsesRequest) (*dto.Usage, *searchReply, *types.NewAPIError) {
	info.IsStream = false
	info.ResponsesUsageInfo = nil
	info.StreamStatus = nil
	info.SendResponseCount = 0
	info.VendorToolUsage = nil
	reply := newSearchReply(c.Writer)
	c.Writer = reply
	defer func() { c.Writer = reply.ResponseWriter }()
	usage, apiErr := round.run(c, info, request)
	return usage, reply, apiErr
}

// carry runs the calls one non-final round asked for, and returns the input items
// that round adds for the next one, in the round's own order: the call the model
// made, every item the vendor published for a tool it ran itself, and the result
// of each call. It also keeps what the client will read in the session.
//
// A vendor item always reaches session.items, because the round is billed for it
// the moment it is read (quota.AddRound counts the answer's completed
// web_search_call items, relay/channel/deepseek/web_search.go:16), whether or not
// a later round ends the loop. Leaving it out of the answer would take money for
// an item the client never reads.
//
// It is replayed into the next round's input only on a lane that sends that round
// as a native Responses document. A converted lane (Claude, Gemini, chat) reads
// the history through a converter that cannot represent a Responses
// web_search_call, and reports that loss at error severity
// (relaykit/relayconvert/internal/toolconv/encode_shared.go:139-155), which a
// channel's tool_loss_policy of safe or strict turns into the request's answer:
// the fetch it already paid for would be answered with a 400. The replay buys
// nothing there either, because those converters drop the item under the default
// policy too.
//
// The model's intermediate text is not carried: the next upstream body then holds
// one tool-call turn per round, which is the shape every chat upstream accepts.
func (session *responsesSearchSession) carry(c *gin.Context, info *relaycommon.RelayInfo, quota *service.ServerSearchQuota, answer *responsesSearchAnswer) ([]any, *types.NewAPIError) {
	items := make([]any, 0, len(answer.entries)+len(answer.calls))
	results := make([]any, 0, len(answer.calls))
	replayVendorItems := responsesHostedSearchEmittedFormat(info) == types.RelayFormatOpenAIResponses
	callIndex := 0
	for _, entry := range answer.entries {
		if !entry.isCall() {
			session.items = append(session.items, entry.published)
			if replayVendorItems {
				items = append(items, entry.published)
			}
			continue
		}
		call := entry.call
		items = append(items, map[string]any{
			"type": "function_call", "call_id": call.id,
			"name": call.injectedName(), "arguments": call.arguments,
		})
		run, result, apiErr := session.execute(c, info, quota, call, callIndex)
		callIndex++
		if apiErr != nil {
			return nil, apiErr
		}
		if err := session.record(run); err != nil {
			return nil, types.NewError(err, types.ErrorCodeJsonMarshalFailed, types.ErrOptionWithSkipRetry())
		}
		results = append(results, map[string]any{
			"type": "function_call_output", "call_id": call.id, "output": result,
		})
	}
	return append(items, results...), nil
}

// record keeps the item of one run for the terminal answer.
func (session *responsesSearchSession) record(run responsesSearchRun) error {
	item, ok, err := run.callItem()
	if err != nil {
		return err
	}
	if ok {
		session.items = append(session.items, item)
	}
	return nil
}

// injectedName is the name the injected tool is offered under, which is the name
// the next round has to read the call back under.
func (call responsesSearchCall) injectedName() string {
	if call.tool == websearch.ServerFetchTool {
		return responsesFetchToolName
	}
	return responsesSearchToolName
}

// appendResponsesSearchOutput records what one search found, as the input item
// the next round reads it from.
func appendResponsesSearchOutput(request *dto.OpenAIResponsesRequest, callID string, result string) {
	items := responsesSearchInputItems(request)
	items = append(items, map[string]any{
		"type": "function_call_output", "call_id": callID, "output": result,
	})
	request.Input, _ = common.Marshal(items)
}

// responsesSearchInputItems reads the input member as the item array the protocol
// states. A client may send one message as a string or as a single object
// instead, and both are wrapped into the item array the loop appends to.
func responsesSearchInputItems(request *dto.OpenAIResponsesRequest) []any {
	raw := strings.TrimSpace(string(request.Input))
	switch {
	case raw == "" || raw == "null":
		return []any{}
	case strings.HasPrefix(raw, "["):
		var items []any
		if err := common.Unmarshal(request.Input, &items); err != nil {
			return []any{}
		}
		return items
	case strings.HasPrefix(raw, "{"):
		var item any
		if err := common.Unmarshal(request.Input, &item); err != nil {
			return []any{}
		}
		return []any{item}
	default:
		var text string
		if err := common.Unmarshal(request.Input, &text); err != nil {
			return []any{}
		}
		return []any{map[string]any{"type": "message", "role": "user", "content": text}}
	}
}

// writeResponsesSearchReply delivers the final round as the Responses protocol
// the client reads: the searches this request executed as web_search_call items,
// followed by the items the model answered with.
func writeResponsesSearchReply(c *gin.Context, info *relaycommon.RelayInfo, reply *searchReply, answer *responsesSearchAnswer, session responsesSearchSession, round responsesSearchRound) *types.NewAPIError {
	items, err := responsesSearchOutputItems(answer, session, round)
	if err != nil {
		return types.NewError(err, types.ErrorCodeJsonMarshalFailed, types.ErrOptionWithSkipRetry())
	}
	if !info.IsStream {
		rawItems, err := common.Marshal(items)
		if err != nil {
			return types.NewError(err, types.ErrorCodeJsonMarshalFailed, types.ErrOptionWithSkipRetry())
		}
		document, err := sjson.SetRawBytes(reply.Bytes(), "output", rawItems)
		if err != nil {
			return types.NewErrorWithStatusCode(err, types.ErrorCodeBadResponseBody, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
		}
		header := make(http.Header, len(reply.header)+1)
		for key, value := range reply.header {
			header[key] = value
		}
		header.Set("Content-Type", "application/json")
		header.Del("Content-Encoding")
		service.IOCopyBytesGracefully(c, &http.Response{Header: header, StatusCode: http.StatusOK}, document)
		return nil
	}
	return writeResponsesSearchStream(c, info, answer, items)
}

// responsesSearchOutputItems is the terminal output of the request: every item the
// earlier rounds produced — the web calls this loop ran and the items the vendor
// published for the tools it ran — in the order those rounds wrote them, then the
// final round's own items with the calls of the tools it injected removed, because
// the client never declared them.
func responsesSearchOutputItems(answer *responsesSearchAnswer, session responsesSearchSession, round responsesSearchRound) ([]json.RawMessage, error) {
	items := make([]json.RawMessage, 0, len(session.items)+len(answer.output))
	items = append(items, session.items...)
	for _, item := range answer.output {
		if gjson.GetBytes(item, "type").String() == "function_call" &&
			round.injects(gjson.GetBytes(item, "name").String()) {
			continue
		}
		items = append(items, item)
	}
	return items, nil
}

// responsesSearchResponse is the response object the created and completed
// frames carry, and the shell the non-streaming answer is read from.
type responsesSearchResponse struct {
	ID        string     `json:"id"`
	Object    string     `json:"object"`
	CreatedAt int64      `json:"created_at"`
	Status    string     `json:"status"`
	Model     string     `json:"model"`
	Output    []any      `json:"output"`
	Usage     *dto.Usage `json:"usage,omitempty"`
}

// responsesSearchStreamFrame is one frame of a search answer. The item events
// carry item and output_index, the text events also carry the item and content
// index they belong to, and every frame is numbered the way the response streams
// this relay converts are.
type responsesSearchStreamFrame struct {
	Type           string                   `json:"type"`
	Response       *responsesSearchResponse `json:"response,omitempty"`
	Item           json.RawMessage          `json:"item,omitempty"`
	Part           json.RawMessage          `json:"part,omitempty"`
	OutputIndex    *int                     `json:"output_index,omitempty"`
	ContentIndex   *int                     `json:"content_index,omitempty"`
	ItemID         string                   `json:"item_id,omitempty"`
	Delta          string                   `json:"delta,omitempty"`
	Text           *string                  `json:"text,omitempty"`
	SequenceNumber *int                     `json:"sequence_number,omitempty"`
}

// responsesSearchStreamWriter numbers the frames of one answer and writes them.
type responsesSearchStreamWriter struct {
	c          *gin.Context
	nextNumber int
}

func (w *responsesSearchStreamWriter) write(frame responsesSearchStreamFrame) *types.NewAPIError {
	number := w.nextNumber
	w.nextNumber++
	frame.SequenceNumber = &number
	data, err := common.Marshal(frame)
	if err != nil {
		return types.NewError(err, types.ErrorCodeJsonMarshalFailed)
	}
	if err := helper.ResponseChunkData(w.c, dto.ResponsesStreamResponse{Type: frame.Type}, string(data)); err != nil {
		if w.c.Request.Context().Err() != nil {
			return nil
		}
		return helper.WriteError(err)
	}
	return nil
}

// writeResponsesSearchStream publishes the answer as the protocol's event
// sequence: the response is created, each output item is added and then done,
// and the response completes with every terminal item.
func writeResponsesSearchStream(c *gin.Context, info *relaycommon.RelayInfo, answer *responsesSearchAnswer, items []json.RawMessage) *types.NewAPIError {
	status := relaycommon.NewStreamStatus()
	status.RequireProtocolTerminal()
	info.StreamStatus = status
	common.SetContextKey(c, constant.ContextKeyResponseStreamStatus, status)

	helper.SetEventStreamHeaders(c)
	info.SetFirstResponseTime()

	stream := &responsesSearchStreamWriter{c: c}
	responseID := answer.id
	if responseID == "" {
		responseID = "resp_" + common.GetRandomString(24)
	}
	createdAt := int64(answer.createdAt)
	if createdAt == 0 {
		createdAt = time.Now().Unix()
	}
	created := responsesSearchResponse{
		ID: responseID, Object: "response", CreatedAt: createdAt,
		Status: "in_progress", Model: answer.model, Output: []any{},
	}
	if apiErr := stream.write(responsesSearchStreamFrame{Type: "response.created", Response: &created}); apiErr != nil {
		return apiErr
	}
	for index, item := range items {
		outputIndex := index
		if apiErr := writeResponsesSearchStreamItem(stream, item, outputIndex); apiErr != nil {
			return apiErr
		}
	}
	completed := responsesSearchResponse{
		ID: responseID, Object: "response", CreatedAt: createdAt,
		Status: "completed", Model: answer.model, Output: rawItemsAsAny(items), Usage: answer.usage,
	}
	// MarkCompleted is recorded before its frame is written, the way every
	// adaptor of this relay records a protocol terminal.
	status.MarkCompleted()
	if apiErr := stream.write(responsesSearchStreamFrame{Type: "response.completed", Response: &completed}); apiErr != nil {
		return apiErr
	}
	status.SetEndReason(relaycommon.StreamEndReasonDone, nil)
	return nil
}

// writeResponsesSearchStreamItem writes one terminal item as its added and done
// events. A message also carries its text as one delta per content part, so a
// client that accumulates text events reads the same answer.
func writeResponsesSearchStreamItem(stream *responsesSearchStreamWriter, item json.RawMessage, outputIndex int) *types.NewAPIError {
	kind := gjson.GetBytes(item, "type").String()
	added, err := responsesSearchItemWithStatus(item, "in_progress")
	if err != nil {
		return types.NewError(err, types.ErrorCodeJsonMarshalFailed)
	}
	if kind == "message" {
		// A message announces itself without content and then fills it through its
		// content parts, which is the order an OpenAI stream writes.
		added, err = sjson.SetBytes(added, "content", []any{})
		if err != nil {
			return types.NewError(err, types.ErrorCodeJsonMarshalFailed)
		}
	}
	if apiErr := stream.write(responsesSearchStreamFrame{
		Type: dto.ResponsesOutputTypeItemAdded, Item: added, OutputIndex: &outputIndex,
	}); apiErr != nil {
		return apiErr
	}
	if kind == "message" {
		if apiErr := writeResponsesSearchStreamContent(stream, item, outputIndex); apiErr != nil {
			return apiErr
		}
	}
	done, err := responsesSearchItemDone(item)
	if err != nil {
		return types.NewError(err, types.ErrorCodeJsonMarshalFailed)
	}
	return stream.write(responsesSearchStreamFrame{
		Type: dto.ResponsesOutputTypeItemDone, Item: done, OutputIndex: &outputIndex,
	})
}

// responsesSearchItemDone is one item as its done frame states it. The done frame
// reports the status the item itself carries, so a search the upstream refused is
// published as failed rather than as a completed one; the only status the frame
// changes is in_progress, which the frame it ends completes.
func responsesSearchItemDone(item json.RawMessage) (json.RawMessage, error) {
	status := gjson.GetBytes(item, "status")
	if !status.Exists() || status.String() != "in_progress" {
		return item, nil
	}
	return sjson.SetBytes(item, "status", "completed")
}

// writeResponsesSearchStreamContent writes the content parts of one message item.
func writeResponsesSearchStreamContent(stream *responsesSearchStreamWriter, item json.RawMessage, outputIndex int) *types.NewAPIError {
	itemID := gjson.GetBytes(item, "id").String()
	parts := gjson.GetBytes(item, "content").Array()
	for index, part := range parts {
		contentIndex := index
		text := part.Get("text").String()
		if apiErr := stream.write(responsesSearchStreamFrame{
			Type: "response.content_part.added", ItemID: itemID, OutputIndex: &outputIndex,
			ContentIndex: &contentIndex, Part: []byte(part.Raw),
		}); apiErr != nil {
			return apiErr
		}
		if apiErr := stream.write(responsesSearchStreamFrame{
			Type: "response.output_text.delta", ItemID: itemID, OutputIndex: &outputIndex,
			ContentIndex: &contentIndex, Delta: text,
		}); apiErr != nil {
			return apiErr
		}
		if apiErr := stream.write(responsesSearchStreamFrame{
			Type: "response.output_text.done", ItemID: itemID, OutputIndex: &outputIndex,
			ContentIndex: &contentIndex, Text: &text,
		}); apiErr != nil {
			return apiErr
		}
		if apiErr := stream.write(responsesSearchStreamFrame{
			Type: "response.content_part.done", ItemID: itemID, OutputIndex: &outputIndex,
			ContentIndex: &contentIndex, Part: []byte(part.Raw),
		}); apiErr != nil {
			return apiErr
		}
	}
	return nil
}

// responsesSearchItemWithStatus is one item with the status the frame states. An
// item that carries no status member keeps the bytes the upstream wrote.
func responsesSearchItemWithStatus(item json.RawMessage, status string) (json.RawMessage, error) {
	if !gjson.GetBytes(item, "status").Exists() {
		return item, nil
	}
	return sjson.SetBytes(item, "status", status)
}

func rawItemsAsAny(items []json.RawMessage) []any {
	values := make([]any, 0, len(items))
	for _, item := range items {
		values = append(values, item)
	}
	return values
}
