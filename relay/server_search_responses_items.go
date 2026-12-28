package relay

import (
	"encoding/json"
	"errors"
	"strings"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/service/websearch"

	"github.com/tidwall/gjson"
)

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
