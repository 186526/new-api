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
// The two sources are merged by kind, never by the whole category of tools. A
// buffered stream's answer is rebuilt from the events that carried text and tool
// arguments, so it can hold reasoning, message and function items but never a
// web_search_call, file_search_call or image_generation_call. Treating "the
// answer has a tool item" as "the answer has every tool item" dropped each
// streamed search as soon as the answer held one priced function call.
//
// The rule is therefore: an item of a kind the answer already carries is taken
// from the answer, which is the complete list there; a kind the answer omits is
// read from the stream. A streamed item that carries an id or call_id the answer
// does not is an additional call and is counted too. Only an item with no
// identity at all, of a kind the answer already holds, is treated as the same
// call reported twice — the repository's own Azure fixture repeats three
// anonymous web_search_call items across both sources for exactly one answer.
//
// Images are handed to one counter regardless of source. The counter already
// deduplicates by id, call_id and payload hash, and it rejects an item whose
// payload was stripped, so the streamed copy of a completed image still bills
// when the terminal frame repeats it without its result.
func AccumulateResponsesBilling(info *relaycommon.RelayInfo, answer, streamed []dto.ResponsesOutput, raw []byte) {
	if info == nil {
		return
	}

	answerKinds := make(map[string]int, len(answer))
	seenAnswer := make(map[string]struct{}, len(answer))
	for _, item := range answer {
		countBillableToolItem(info, item)
		if kind := billableToolKind(item); kind != "" {
			answerKinds[kind]++
		}
		rememberIdentity(seenAnswer, item)
	}
	seenStreamed := make(map[string]struct{}, len(streamed))
	for _, item := range streamed {
		if !isBillableToolItem(item) {
			continue
		}
		if identitySeen(seenAnswer, item) || identitySeen(seenStreamed, item) {
			continue
		}
		if len(itemIdentityKeys(item)) == 0 && answerKinds[billableToolKind(item)] > 0 {
			continue
		}
		countBillableToolItem(info, item)
		rememberIdentity(seenStreamed, item)
	}
	info.ApplyVendorToolUsage(raw)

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
	case dto.BuildInCallWebSearchCall:
		info.CountBillableToolCall(dto.BuildInCallWebSearchCall, "")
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
	case dto.BuildInCallWebSearchCall:
		return dto.BuildInCallWebSearchCall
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
