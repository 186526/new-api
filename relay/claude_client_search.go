package relay

import (
	"encoding/json"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/websearch"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

const (
	// claudeSearchResultsPrefix opens the text this gateway writes into a
	// tool_result it filled in, in the shape Claude Code's own tool answers with.
	claudeSearchResultsPrefix = "Web search results for query: "
	// claudeSearchLinksMember starts the member the client tool writes its hits
	// into, one JSON array after the colon.
	claudeSearchLinksMember = "Links:"
	// claudeClientSearchTool is the name Claude Code gives its search tool.
	claudeClientSearchTool = "WebSearch"
	// maxClientSearchBackfills bounds one request's backfilled searches to what a
	// single round of the injected loops may run.
	maxClientSearchBackfills = maxToolCallsPerRound
)

// claudeClientSearchCall is a tool_use of the client's search tool and the
// query it asked for, with the place its answer sits in the last user turn.
type claudeClientSearchCall struct {
	id      string
	query   string
	message int
	block   int
}

// relayClientSearchBackfill fills in the empty results of the client's web
// search tool before the request reaches the upstream.
//
// A client-owned search tool is answered by the client, not the model: the model
// asks, the client runs the search, and the next request carries the text
// result. When that text names no link -- which is what a gateway in front of
// this relay writes for a search it did not serve -- an upstream model reads the
// history as a search that never happened and asks again, and the client keeps
// answering with nothing. The search is run here, through the same authorized
// entry and the same price a search of the injected loops pays, and the result
// is written where the client's own answer would have been. Nothing else about
// the request changes: its tools, stream and channel stay the ones it already
// chose.
func relayClientSearchBackfill(c *gin.Context, info *relaycommon.RelayInfo, request *dto.ClaudeRequest) *types.NewAPIError {
	if c == nil || info == nil || request == nil {
		return nil
	}
	if info.RelayFormat != types.RelayFormatClaude || len(request.Messages) == 0 {
		return nil
	}
	if c.GetBool(ginKeyServerSearchOwner) {
		return nil
	}
	if model_setting.GetGlobalSettings().PassThroughRequestEnabled || info.ChannelSetting.PassThroughBodyEnabled {
		return nil
	}
	calls, err := claudeEmptyClientSearchCalls(request)
	if err != nil || len(calls) == 0 {
		return nil
	}
	quota := claudeClientSearchQuota(c)
	charges := newFetchCharges()
	results := make(map[int]map[int]string, len(calls))
	filled := 0
	for _, call := range calls {
		if filled >= maxClientSearchBackfills {
			break
		}
		text, ok, apiErr := claudeBackfillSearch(c, info, quota, charges, call)
		if apiErr != nil {
			return apiErr
		}
		if !ok {
			continue
		}
		if results[call.message] == nil {
			results[call.message] = make(map[int]string, 1)
		}
		results[call.message][call.block] = text
		filled++
	}
	if filled == 0 {
		return nil
	}
	request.Messages = claudeWithBackfilledResults(request.Messages, results)
	if info != nil {
		info.ToolExecution = quota.ToolExecution()
	}
	common.SetContextKey(c, constant.ContextKeyClientSearchBackfill, quota)
	return nil
}

// claudeClientSearchToolNames is the set of client tools whose result this
// gateway can fill in: Claude Code's WebSearch, and an MCP server serving the
// same capability under its own prefix.
func claudeClientSearchToolNames(request *dto.ClaudeRequest) (map[string]bool, error) {
	fragments, err := claudeToolFragments(request)
	if err != nil {
		return nil, err
	}
	names := make(map[string]bool, 1)
	for _, fragment := range fragments {
		name := gjson.GetBytes(fragment, "name").String()
		if name == claudeClientSearchTool || strings.HasSuffix(name, "__"+claudeClientSearchTool) {
			names[name] = true
		}
	}
	return names, nil
}

// claudeEmptyClientSearchCalls finds the search calls in the last user turn
// whose result names no link. Only that turn is read: an earlier empty result is
// history, and filling it on every later request would rerun searches the user
// has already moved past.
func claudeEmptyClientSearchCalls(request *dto.ClaudeRequest) ([]claudeClientSearchCall, error) {
	names, err := claudeClientSearchToolNames(request)
	if err != nil || len(names) == 0 {
		return nil, err
	}
	last := len(request.Messages) - 1
	if last < 0 || request.Messages[last].Role != "user" {
		return nil, nil
	}
	calls := claudeClientSearchToolCalls(request.Messages, names)
	if len(calls) == 0 {
		return nil, nil
	}
	blocks, err := request.Messages[last].ParseContent()
	if err != nil {
		return nil, nil
	}
	empty := make([]claudeClientSearchCall, 0, len(blocks))
	for blockIndex, block := range blocks {
		if block.Type != "tool_result" || block.ToolUseId == "" {
			continue
		}
		call, known := calls[block.ToolUseId]
		if !known || call.query == "" || block.IsError != nil && *block.IsError {
			continue
		}
		if !claudeSearchResultNamesNoLink(claudeToolResultText(block)) {
			continue
		}
		call.message, call.block = last, blockIndex
		empty = append(empty, call)
	}
	return empty, nil
}

// claudeClientSearchToolCalls collects the client search tool calls of every
// assistant turn, by id.
func claudeClientSearchToolCalls(messages []dto.ClaudeMessage, names map[string]bool) map[string]claudeClientSearchCall {
	calls := make(map[string]claudeClientSearchCall)
	for _, message := range messages {
		if message.Role != "assistant" || message.IsStringContent() {
			continue
		}
		blocks, err := message.ParseContent()
		if err != nil {
			continue
		}
		for _, block := range blocks {
			if block.Type != "tool_use" || block.Id == "" || !names[block.Name] {
				continue
			}
			calls[block.Id] = claudeClientSearchCall{id: block.Id, query: strings.TrimSpace(gjson.Get(toJSON(block.Input), "query").String())}
		}
	}
	return calls
}

// toJSON is the encoded form of a block member read as raw JSON. tool_use input
// decodes into an untyped value, so the query is read from its encoding rather
// than a type assertion.
func toJSON(value any) string {
	if value == nil {
		return ""
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return ""
	}
	return string(encoded)
}

// claudeToolResultText is the text of a tool_result, written as a string or as
// text blocks.
func claudeToolResultText(block dto.ClaudeMediaMessage) string {
	return block.GetStringContent()
}

// claudeSearchResultNamesNoLink reports whether a client search result carries
// no link. It is read from the last Links member of the text, whose value is a
// JSON array that may wrap over several lines; a result with no such member is
// not this gateway's to read and is answered as no.
func claudeSearchResultNamesNoLink(text string) bool {
	at := strings.LastIndex(text, claudeSearchLinksMember)
	if at < 0 {
		return false
	}
	member := strings.TrimSpace(text[at+len(claudeSearchLinksMember):])
	length := jsonLeadingArrayLength(member)
	if length < 0 {
		return false
	}
	if length == 0 {
		return true
	}
	for _, link := range gjson.Parse(member).Array() {
		if link.Get("url").String() != "" {
			return false
		}
	}
	return true
}

// jsonLeadingArrayLength is the number of members of the JSON array a text
// begins with, or -1 when the text begins with anything else or the array does
// not parse.
func jsonLeadingArrayLength(text string) int {
	if !strings.HasPrefix(text, "[") {
		return -1
	}
	depth := 0
	inString, escaped := false, false
	for index, char := range text {
		if inString {
			switch {
			case escaped:
				escaped = false
			case char == '\\':
				escaped = true
			case char == '"':
				inString = false
			}
			continue
		}
		switch char {
		case '"':
			inString = true
		case '[':
			depth++
		case ']':
			depth--
			if depth != 0 {
				continue
			}
			array := text[:index+1]
			if !gjson.Valid(array) {
				return -1
			}
			return len(gjson.Parse(array).Array())
		}
	}
	return -1
}

// claudeClientSearchQuota is the ledger a request's backfilled searches are
// charged in. The controller reuses one request across attempts, so a retry
// reads the ledger an earlier attempt filled.
func claudeClientSearchQuota(c *gin.Context) *service.ServerSearchQuota {
	if quota, ok := common.GetContextKeyType[*service.ServerSearchQuota](c, constant.ContextKeyClientSearchBackfill); ok {
		return quota
	}
	quota := &service.ServerSearchQuota{}
	common.SetContextKey(c, constant.ContextKeyClientSearchBackfill, quota)
	return quota
}

// claudeResumeClientSearchBackfill re-runs the backfill on a retried attempt.
//
// The messages the backfill rewrote belong to one attempt, and the attempt that
// sends them may still fail; the retry then starts from the client's own body
// and needs the result filled in again. The searches are not repeated: the
// ledger keeps what each query found, and a call it already answered is written
// from it, so a retry pays for a search once.
func claudeResumeClientSearchBackfill(c *gin.Context, request *dto.ClaudeRequest) {
	quota, ok := common.GetContextKeyType[*service.ServerSearchQuota](c, constant.ContextKeyClientSearchBackfill)
	if !ok {
		return
	}
	calls, err := claudeEmptyClientSearchCalls(request)
	if err != nil || len(calls) == 0 {
		return
	}
	results := make(map[int]map[int]string, len(calls))
	for _, call := range calls {
		text, found := quota.Backfilled(call.query)
		if !found {
			continue
		}
		if results[call.message] == nil {
			results[call.message] = make(map[int]string, 1)
		}
		results[call.message][call.block] = text
	}
	if len(results) == 0 {
		return
	}
	request.Messages = claudeWithBackfilledResults(request.Messages, results)
}

// claudeBackfillSearch runs one search and answers with the text that replaces
// the empty result. It reports false when the search found nothing, failed or
// was refused: the client's own result then reaches the upstream unchanged.
func claudeBackfillSearch(c *gin.Context, info *relaycommon.RelayInfo, quota *service.ServerSearchQuota, charges *fetchCharges, call claudeClientSearchCall) (string, bool, *types.NewAPIError) {
	if text, found := quota.Backfilled(call.query); found {
		return text, true, nil
	}
	arguments, err := common.Marshal(map[string]string{"query": call.query})
	if err != nil {
		return "", false, types.NewError(err, types.ErrorCodeJsonMarshalFailed, types.ErrOptionWithSkipRetry())
	}
	request := dto.ToolCallRequest{
		ID:       call.id,
		Type:     "function",
		Function: dto.FunctionRequest{Name: websearch.ServerSearchTool, Arguments: string(arguments)},
	}
	result, apiErr := executeSearchCall(c, info, quota, request, charges)
	if apiErr != nil {
		// A missing price ends the request: the search cannot be priced and the
		// request would settle without it. Every other failure of the entry
		// (credential lookup, reservation, channel selection) is answered the way
		// the injected loops answer it, by leaving the client's result as it was.
		if apiErr.GetErrorCode() == types.ErrorCodeModelPriceError {
			return "", false, apiErr
		}
		logger.LogWarn(c, common.LogText("client search backfill failed: status_code=%d code=%s message=%s",
			apiErr.StatusCode, apiErr.GetErrorCode(), apiErr.MaskSensitiveError(common.UpstreamAddresses(c)...)))
		return "", false, nil
	}
	if gjson.Get(result, "error").Exists() {
		return "", false, nil
	}
	links := make([]map[string]string, 0, 4)
	for _, hit := range gjson.Get(result, "results").Array() {
		url := hit.Get("url").String()
		if url == "" {
			continue
		}
		links = append(links, map[string]string{"title": hit.Get("title").String(), "url": url})
	}
	if len(links) == 0 {
		return "", false, nil
	}
	encoded, err := json.Marshal(links)
	if err != nil {
		return "", false, types.NewError(err, types.ErrorCodeJsonMarshalFailed, types.ErrOptionWithSkipRetry())
	}
	quoted, _ := json.Marshal(call.query)
	text := claudeSearchResultsPrefix + string(quoted) + "\n\n" + claudeSearchLinksMember + " " + string(encoded)
	quota.RememberBackfill(call.query, text)
	return text, true, nil
}

// claudeWithBackfilledResults is the message slice with the results the
// backfill filled replaced by the text it found. The client body belongs to the
// controller, which reuses it across attempts, so a new slice is written rather
// than the one it holds: every attempt starts from the client's own result and
// writes its own copy.
func claudeWithBackfilledResults(messages []dto.ClaudeMessage, results map[int]map[int]string) []dto.ClaudeMessage {
	filled := make([]dto.ClaudeMessage, len(messages))
	copy(filled, messages)
	for messageIndex, blocks := range results {
		if messageIndex < 0 || messageIndex >= len(messages) {
			continue
		}
		content, err := messages[messageIndex].ParseContent()
		if err != nil {
			continue
		}
		for blockIndex, text := range blocks {
			content[blockIndex].Content = text
		}
		filled[messageIndex].Content = content
	}
	return filled
}
