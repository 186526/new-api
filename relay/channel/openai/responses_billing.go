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
// on their own response.output_item.done events; a category the final answer
// omits is read from there instead, so a terminal frame that repeats no items
// still bills what the client received. raw is the wire bytes the answer was
// parsed from: a JSON body, or the terminal frame of an event stream.
func AccumulateResponsesBilling(info *relaycommon.RelayInfo, answer, streamed []dto.ResponsesOutput, raw []byte) {
	if info == nil {
		return
	}

	toolItems := answer
	if !hasAnyItem(toolItems, isBillableToolItem) {
		toolItems = streamed
	}
	for _, item := range toolItems {
		switch item.Type {
		case dto.BuildInCallWebSearchCall:
			info.CountBillableToolCall(dto.BuildInCallWebSearchCall, "")
		case dto.BuildInCallFileSearchCall:
			info.CountBillableToolCall(dto.BuildInCallFileSearchCall, "")
		case dto.BuildInCallFunctionCall:
			info.CountBillableToolCall(dto.BuildInCallFunctionCall, item.Name)
		}
	}
	info.ApplyVendorToolUsage(raw)

	imageItems := answer
	if !hasAnyItem(imageItems, isImageGenerationCall) {
		imageItems = streamed
	}
	imageCounter := &relaycommon.ImageGenerationCallCounter{}
	for i := range imageItems {
		imageCounter.Observe(&imageItems[i], &i)
	}
	imageCounter.Commit(info)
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

// Observe feeds one decoded event together with its wire bytes.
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

func hasAnyItem(output []dto.ResponsesOutput, match func(dto.ResponsesOutput) bool) bool {
	for _, item := range output {
		if match(item) {
			return true
		}
	}
	return false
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
