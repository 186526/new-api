package openai

import (
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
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
// The two sources are merged per item, never per category. A buffered stream's
// answer is rebuilt from the events that carried text and tool arguments, so it
// can only hold reasoning, message and function items; web_search_call,
// file_search_call and image_generation_call arrive only on their own events.
// Choosing one source for a whole category would therefore drop every streamed
// search the moment the answer held one priced function call. An item the answer
// already carries is identified by its id or call_id and counted once.
func AccumulateResponsesBilling(info *relaycommon.RelayInfo, answer, streamed []dto.ResponsesOutput, raw []byte) {
	if info == nil {
		return
	}

	seenTool := make(map[string]struct{}, len(answer))
	for _, item := range answer {
		countBillableToolItem(info, item)
		rememberItem(seenTool, item)
	}
	for _, item := range streamed {
		if isBillableToolItem(item) && itemSeen(seenTool, item) {
			continue
		}
		countBillableToolItem(info, item)
	}
	info.ApplyVendorToolUsage(raw)

	imageCounter := &relaycommon.ImageGenerationCallCounter{}
	seenImage := make(map[string]struct{}, len(answer))
	for i := range answer {
		imageCounter.Observe(&answer[i], &i)
		rememberItem(seenImage, answer[i])
	}
	for i := range streamed {
		if isImageGenerationCall(streamed[i]) && itemSeen(seenImage, streamed[i]) {
			continue
		}
		imageCounter.Observe(&streamed[i], nil)
	}
	imageCounter.Commit(info)
}

func countBillableToolItem(info *relaycommon.RelayInfo, item dto.ResponsesOutput) {
	switch item.Type {
	case dto.BuildInCallWebSearchCall:
		info.CountBillableToolCall(dto.BuildInCallWebSearchCall, "")
	case dto.BuildInCallFileSearchCall:
		info.CountBillableToolCall(dto.BuildInCallFileSearchCall, "")
	case dto.BuildInCallFunctionCall:
		info.CountBillableToolCall(dto.BuildInCallFunctionCall, item.Name)
	}
}

// rememberItem records the identities an item can be reported under, so the
// same call arriving again from the stream is not billed twice.
func rememberItem(seen map[string]struct{}, item dto.ResponsesOutput) {
	for _, key := range itemIdentityKeys(item) {
		seen[key] = struct{}{}
	}
}

// itemSeen reports whether the answer already carried this item. Any shared
// identity is enough: a rebuilt answer and the event it was built from can
// disagree on which of id and call_id they keep, so requiring every key to
// match would bill the same call twice.
func itemSeen(seen map[string]struct{}, item dto.ResponsesOutput) bool {
	for _, key := range itemIdentityKeys(item) {
		if _, ok := seen[key]; ok {
			return true
		}
	}
	return false
}

// itemIdentityKeys returns the keys an item can be recognised by. An item with
// neither id nor call_id cannot be matched and is always counted.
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
	answer   *dto.OpenAIResponsesResponse
	raw      []byte
}

// Observe feeds one decoded event together with its wire bytes. Only the
// terminal frame's bytes are retained: every vendor reader either reads output
// items (merged from the per-item events) or reads usage, which the terminal
// frame carries. A reader that reads neither would need its own event here.
func (c *ResponsesBillingCollector) Observe(event *dto.ResponsesStreamResponse, raw []byte) {
	if c == nil || event == nil {
		return
	}
	switch event.Type {
	case dto.ResponsesOutputTypeItemDone:
		if event.Item != nil {
			c.streamed = append(c.streamed, *event.Item)
		}
	case "response.completed", "response.done", "response.incomplete":
		if c.answer != nil {
			return
		}
		c.answer = event.Response
		c.raw = raw
	}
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
	AccumulateResponsesBilling(info, answer, c.streamed, c.raw)
}

func isBillableToolItem(item dto.ResponsesOutput) bool {
	switch item.Type {
	case dto.BuildInCallWebSearchCall, dto.BuildInCallFileSearchCall, dto.BuildInCallFunctionCall:
		return true
	}
	return false
}

func isImageGenerationCall(item dto.ResponsesOutput) bool {
	return item.Type == dto.ResponsesOutputTypeImageGenerationCall
}
