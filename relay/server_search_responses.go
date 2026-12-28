package relay

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/relaykit/types"
	"github.com/186526/new-api/service"
	"github.com/186526/new-api/service/websearch"

	"github.com/gin-gonic/gin"
)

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
