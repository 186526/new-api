package relay

import (
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/186526/new-api/common"
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/relaykit/dto"
	kitreasoning "github.com/186526/new-api/relaykit/relayconvert/reasoning"
	"github.com/186526/new-api/relaykit/types"
	"github.com/186526/new-api/service/websearch"
	"github.com/186526/new-api/setting/model_setting"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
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
// (responsesOpenAIHostedTools) and no converter writes a vendor fetch tool — so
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
