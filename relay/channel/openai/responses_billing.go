package openai

import (
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/relaykit/dto"
)

// AccumulateResponsesBilling counts the billable tool usage of one completed
// Responses answer. The native Responses path and the Chat-to-Responses
// upgrade both settle through it, so a client is billed the same whichever way
// its request reached the upstream:
//
//   - the tool items of the answer (web search, file search, and priced client
//     functions), counted from the answer rather than from tool declarations;
//   - the vendor's own billed counts, when the channel adaptor supplied a
//     reader, which replace the protocol items under the same price key;
//   - the completed image_generation_call outputs, capped at the request limit.
//
// answer is the output of the final answer. streamed holds the items observed
// on their own response.output_item.done events. raw is the wire bytes the
// answer was parsed from: a JSON body, or the terminal frame of an event stream.
//
// A terminal answer can omit streamed tools. Merge file searches and
// functions by kind, web searches by stable identity, and images by identity
// or payload hash (a stripped terminal image must not erase a delivered one).
func AccumulateResponsesBilling(info *relaycommon.RelayInfo, answer, streamed []dto.ResponsesOutput, raw []byte) {
	collector := ResponsesBillingCollector{streamed: streamed, raw: raw}
	collector.settle(info, answer)
}

func (c *ResponsesBillingCollector) settle(info *relaycommon.RelayInfo, answer []dto.ResponsesOutput) {
	if info == nil {
		return
	}
	streamed := c.streamed
	answerKinds := make(map[string]int, len(answer))
	for _, item := range answer {
		if item.Type == dto.BuildInCallWebSearchCall {
			continue
		}
		countBillableToolItem(info, item)
		if kind := billableToolKind(item); kind != "" {
			answerKinds[kind]++
		}
	}
	seenStreamed := make(map[string]struct{}, len(streamed))
	for _, item := range streamed {
		if item.Type == dto.BuildInCallWebSearchCall {
			c.searches.Observe(&item, nil)
			continue
		}
		if !isBillableToolItem(item) {
			continue
		}
		if answerKinds[billableToolKind(item)] > 0 {
			continue
		}
		if identitySeen(seenStreamed, item) {
			continue
		}
		countBillableToolItem(info, item)
		rememberIdentity(seenStreamed, item)
	}
	c.searches.Commit(info, answer)
	info.ApplyVendorToolUsage(c.raw)

	imageCounter := &relaycommon.ImageGenerationCallCounter{}
	for i := range answer {
		imageCounter.Observe(&answer[i], nil)
	}
	for i := range streamed {
		imageCounter.Observe(&streamed[i], nil)
	}
	imageCounter.Commit(info)
}

func countBillableToolItem(info *relaycommon.RelayInfo, item dto.ResponsesOutput) {
	switch item.Type {
	case dto.BuildInCallFileSearchCall:
		info.CountBillableToolCall(dto.BuildInCallFileSearchCall, "")
	case dto.BuildInCallFunctionCall:
		info.CountBillableToolCall(dto.BuildInCallFunctionCall, item.Name)
	}
}

// billableToolKind names the billing bucket an item belongs to, so the merge can
// tell "the answer already holds this kind" from "the answer holds some other
// kind of tool". A function call is keyed by its name: two different functions
// are two kinds, the same function reported twice is one.
func billableToolKind(item dto.ResponsesOutput) string {
	switch item.Type {
	case dto.BuildInCallFileSearchCall:
		return dto.BuildInCallFileSearchCall
	case dto.BuildInCallFunctionCall:
		if item.Name == "" {
			return ""
		}
		return dto.BuildInCallFunctionCall + ":" + item.Name
	}
	return ""
}

// rememberIdentity records the identities an item can be reported under, so the
// same call arriving again from the stream is not billed twice.
func rememberIdentity(seen map[string]struct{}, item dto.ResponsesOutput) {
	for _, key := range itemIdentityKeys(item) {
		seen[key] = struct{}{}
	}
}

// identitySeen reports whether one of the item's identities was already recorded.
// Any shared identity is enough: a rebuilt answer and the event it was built from
// can disagree on which of id and call_id they keep, so requiring every key to
// match would bill the same call twice.
func identitySeen(seen map[string]struct{}, item dto.ResponsesOutput) bool {
	for _, key := range itemIdentityKeys(item) {
		if _, ok := seen[key]; ok {
			return true
		}
	}
	return false
}

// itemIdentityKeys returns the keys an item can be recognised by. An item with
// neither id nor call_id yields no key, which is why the merge falls back to the
// item's kind for such items.
func itemIdentityKeys(item dto.ResponsesOutput) []string {
	keys := make([]string, 0, 2)
	if item.ID != "" {
		keys = append(keys, "id:"+item.ID)
	}
	if item.CallId != "" {
		keys = append(keys, "call:"+item.CallId)
	}
	return keys
}

// ResponsesBillingCollector gathers what one Responses event stream reports
// about billable tool usage: the items delivered on their own
// response.output_item.done event, and the terminal answer with its raw frame.
// It belongs to the upgrade path, whose handlers forward events to the client
// as they arrive and therefore never hold the whole answer.
type ResponsesBillingCollector struct {
	streamed []dto.ResponsesOutput
	searches relaycommon.ResponsesSearchUsage
	answer   *dto.OpenAIResponsesResponse
	raw      []byte
	terminal bool
}

// Observe feeds one decoded event together with its wire bytes. Only the
// terminal frame's bytes are retained: every vendor reader either reads output
// items (merged from the per-item events) or reads usage, which the terminal
// frame carries. A reader that reads neither would need its own event here.
func (c *ResponsesBillingCollector) Observe(event *dto.ResponsesStreamResponse, raw []byte) {
	if c == nil || event == nil || c.terminal {
		return
	}
	if event.IsTerminal() || event.IsFailure() {
		c.terminal = true
		c.answer = event.Response
		c.raw = raw
		return
	}
	if event.Type != dto.ResponsesOutputTypeItemDone || event.Item == nil {
		return
	}
	item := *event.Item
	if item.ID == "" {
		item.ID = event.ItemID
	}
	if item.Type == dto.BuildInCallWebSearchCall {
		c.searches.Observe(&item, event.OutputIndex)
		return
	}
	c.streamed = append(c.streamed, item)
}

// Accumulate settles the counters observed so far into info.
func (c *ResponsesBillingCollector) Accumulate(info *relaycommon.RelayInfo) {
	if c == nil {
		return
	}
	var answer []dto.ResponsesOutput
	if c.answer != nil {
		answer = c.answer.Output
	}
	c.settle(info, answer)
}

func isBillableToolItem(item dto.ResponsesOutput) bool {
	switch item.Type {
	case dto.BuildInCallFileSearchCall, dto.BuildInCallFunctionCall:
		return true
	}
	return false
}
