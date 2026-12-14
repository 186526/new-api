package relay

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaychannel "github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/claude"
	"github.com/QuantumNous/new-api/relay/channel/codex"
	openaichannel "github.com/QuantumNous/new-api/relay/channel/openai"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	hosttypes "github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// The bridge only covers a direction LegacyEndpointSupportFor leaves false. The
// fixtures below use channels on which that holds:
//
//   - SiliconFlow serves only chat through its own converter, so a Responses
//     request is bridged to a chat body and the answer back to Responses.
//   - Moonshot serves chat, Responses and Messages itself, so the bridge takes
//     only the Gemini direction.
//   - xAI serves chat and Responses, so Claude and Gemini are bridged.
//
// Anthropic, Gemini and OpenAI serve all four directions on their own, which is
// why the handler tests in handler_endpoint_reject_test.go assert that the
// bridge leaves them alone.

const bridgeModel = "Qwen/Qwen3-8B"

// nativeChatResponse is one complete chat completions answer.
const nativeChatResponse = `{"id":"chatcmpl_1","object":"chat.completion","model":"Qwen/Qwen3-8B","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}`

// nativeChatStream is a chat completions event stream with its [DONE] marker.
const nativeChatStream = `data: {"id":"chatcmpl_1","object":"chat.completion.chunk","model":"Qwen/Qwen3-8B","choices":[{"index":0,"delta":{"role":"assistant"}}]}` + "\n\n" +
	`data: {"id":"chatcmpl_1","object":"chat.completion.chunk","model":"Qwen/Qwen3-8B","choices":[{"index":0,"delta":{"content":"ok"}}]}` + "\n\n" +
	`data: {"id":"chatcmpl_1","object":"chat.completion.chunk","model":"Qwen/Qwen3-8B","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}` + "\n\n" +
	"data: [DONE]\n\n"

// nativeChatStreamCutMidFrame is a chat completions stream the connection cut
// inside its second frame: the first frame is whole and converted on the way in,
// while the second one carries no blank-line terminator, so it is still in the
// bridge's buffer when finish runs.
const nativeChatStreamCutMidFrame = `data: {"id":"chatcmpl_1","object":"chat.completion.chunk","model":"Qwen/Qwen3-8B","choices":[{"index":0,"delta":{"role":"assistant"}}]}` + "\n\n" +
	`data: {"id":"chatcmpl_1","object":"chat.completion.chunk","model":"Qwen/Qwen3-8B","choices":[{"index":0,"delta":{"content":"o`

// nativeChatStreamTruncated is a chat completions stream the upstream cut
// short: two delta frames and then EOF, with no chunk carrying finish_reason and
// no [DONE] marker.
const nativeChatStreamTruncated = `data: {"id":"chatcmpl_1","object":"chat.completion.chunk","model":"Qwen/Qwen3-8B","choices":[{"index":0,"delta":{"role":"assistant"}}]}` + "\n\n" +
	`data: {"id":"chatcmpl_1","object":"chat.completion.chunk","model":"Qwen/Qwen3-8B","choices":[{"index":0,"delta":{"content":"ok"}}]}` + "\n\n"

// TestProtocolBridgeDoesNotCompleteAStreamTheUpstreamCutShort pins the stream
// the upstream never finished: two delta frames and then EOF, with no chunk
// carrying finish_reason and no [DONE]. Every frame was converted and written
// before the restore, so the buffer is empty when finish runs. finish must write
// nothing more there: synthesizing the converter's terminal events would tell
// the client the answer completed when the upstream never said so, which the
// relay rules forbid ("A frame that does not parse after the delivered terminal
// records no error entry").
//
// The frames are written straight through the bridged writer, as the adaptor
// writes them, rather than through the real adaptor: the OpenAI chat lane repairs
// a truncated stream with its own finish_reason chunk and [DONE] before it
// returns, so an adaptor-driven fixture cannot isolate finish.
func TestProtocolBridgeDoesNotCompleteAStreamTheUpstreamCutShort(t *testing.T) {
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })

	c, info, recorder := bridgeTestContext(t, constant.ChannelTypeSiliconFlow, types.RelayFormatOpenAIResponses, bridgeModel)

	relayBridge := enterProtocolBridge(c, info, types.RelayFormatOpenAIResponses)
	require.NotNil(t, relayBridge)

	c.Writer.Header().Set("Content-Type", "text/event-stream")
	_, err := c.Writer.Write([]byte(nativeChatStreamTruncated))
	require.NoError(t, err, "the bridge buffers the stream, so the adaptor's write succeeds")
	bridge, ok := c.Writer.(*bridgeResponseWriter)
	require.True(t, ok)
	require.Zero(t, bridge.buffer.Len(), "every frame was converted and sent before the restore")

	relayBridge.Restore()

	body := recorder.Body.String()
	for _, fabricated := range []string{
		"response.completed",
		"response.output_text.done",
		"response.output_item.done",
	} {
		assert.NotContains(t, body, fabricated,
			"the upstream stopped short, so the bridge must not invent %s", fabricated)
	}
	assert.Contains(t, body, "event: response.output_text.delta",
		"the delta the upstream did send must still reach the client")
}

// TestProtocolBridgeCompletesAStreamOnceWhenTheUpstreamFinished is the positive
// control for the test above: the same path with a stream that does end
// (finish_reason chunk and [DONE]) emits the inbound terminal exactly once, and
// a second restore does not write a second one.
func TestProtocolBridgeCompletesAStreamOnceWhenTheUpstreamFinished(t *testing.T) {
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })

	c, info, recorder := bridgeTestContext(t, constant.ChannelTypeSiliconFlow, types.RelayFormatOpenAIResponses, bridgeModel)

	relayBridge := enterProtocolBridge(c, info, types.RelayFormatOpenAIResponses)
	require.NotNil(t, relayBridge)

	c.Writer.Header().Set("Content-Type", "text/event-stream")
	_, err := c.Writer.Write([]byte(nativeChatStream))
	require.NoError(t, err, "the bridge buffers the stream, so the adaptor's write succeeds")

	relayBridge.Restore()
	relayBridge.Restore()

	body := recorder.Body.String()
	assert.Equal(t, 1, strings.Count(body, "event: response.completed"),
		"a stream the upstream finished must emit its terminal exactly once")
	assert.NotContains(t, body, "data: [DONE]",
		"the Responses protocol ends on its own event, not [DONE]")
}

// TestProtocolBridgeRestoreKeepsTheInboundFormatUntilSettlement pins the two
// phases of the restore: Deliver puts the original writer back but leaves the
// relay info in the attempt's native shape, so settlement reads the same
// RelayMode and RequestURLPath it read before the bridge reported delivery.
// Restore then puts the inbound protocol back for the caller.
// nativeClaudeStream is a Messages event stream that announces its end the way
// Anthropic does: a message_delta carrying stop_reason and a message_stop. It
// has no [DONE] marker, because that marker is a chat-completions thing.
const nativeClaudeStream = `event: message_start` + "\n" +
	`data: {"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":"claude-3-5-sonnet","usage":{"input_tokens":3,"output_tokens":1}}}` + "\n\n" +
	`event: content_block_start` + "\n" +
	`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}` + "\n\n" +
	`event: content_block_delta` + "\n" +
	`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ok"}}` + "\n\n" +
	`event: content_block_stop` + "\n" +
	`data: {"type":"content_block_stop","index":0}` + "\n\n" +
	`event: message_delta` + "\n" +
	`data: {"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":2}}` + "\n\n" +
	`event: message_stop` + "\n" +
	`data: {"type":"message_stop"}` + "\n\n"

// nativeGeminiStream is a generateContent stream that ends on the candidate's
// finishReason.
const nativeGeminiStream = `data: {"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]},"index":0}]}` + "\n\n" +
	`data: {"candidates":[{"content":{"role":"model","parts":[{"text":""}]},"finishReason":"STOP","index":0}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":2,"totalTokenCount":5}}` + "\n\n"

// TestProtocolBridgeFailsAChatStreamTheUpstreamCutShort drives the real OpenAI
// adaptor with a stream it cut short. The adaptor repairs the stream with its
// own finish_reason chunk and [DONE], which used to make the bridge read those
// frames as the upstream's conclusion and write response.completed for an
// answer that never finished. RepairFrameDelivered is the signal that tells the
// two apart, so the client must read the failure terminal instead. The repair
// chunk also must not reach the client as a finished answer: its
// finish_reason is the relay's, and converted as written it closed the text and
// the item before the failure frame.
func TestProtocolBridgeFailsAChatStreamTheUpstreamCutShort(t *testing.T) {
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })

	c, info, recorder := bridgeTestContext(t, constant.ChannelTypeSiliconFlow, types.RelayFormatOpenAIResponses, bridgeModel)

	relayBridge := enterProtocolBridge(c, info, types.RelayFormatOpenAIResponses)
	require.NotNil(t, relayBridge)

	writeNativeChatAnswer(t, c, info, nativeChatStreamTruncated, true)
	require.True(t, info.StreamStatus.RepairFrameDelivered(),
		"the adaptor must have repaired the stream it was handed")

	require.Nil(t, relayBridge.Restore())

	body := recorder.Body.String()
	assert.NotContains(t, body, "event: response.completed",
		"the upstream never announced the end, so the answer must not read as completed")
	for _, fabricated := range []string{
		"response.output_text.done",
		"response.output_item.done",
	} {
		assert.NotContains(t, body, fabricated,
			"the repair chunk ends nothing, so the bridge must not write %s", fabricated)
	}
	assert.Contains(t, body, "event: response.output_text.delta",
		"the delta the upstream did send must still reach the client")
	assert.Equal(t, 1, strings.Count(body, "event: response.failed"),
		"the answer stops on exactly one protocol event:\n%s", body)
	assert.NotContains(t, body, "event: error",
		"error is not a Responses protocol event")
	require.NotNil(t, info.StreamStatus)
	assert.True(t, info.StreamStatus.ResponseFailed(),
		"the stream must settle as failed instead of as a delivered answer")
}

// TestProtocolBridgeDropsTheRepairChunksOtherConclusion covers the same repair
// chunk on a Gemini inbound, whose conclusion is the candidate's finishReason
// rather than a Responses event: the repair chunk must not turn the relay's
// finish_reason into one. The Responses lane is covered above, and the Claude
// lane never wrote a conclusion here even before the fix, because its
// stop_reason is taken from a choice the converter read at finalize instead of
// from the repair chunk.
func TestProtocolBridgeDropsTheRepairChunksOtherConclusion(t *testing.T) {
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })

	c, info, recorder := bridgeTestContext(t, constant.ChannelTypeXai, types.RelayFormatGemini, bridgeModel)
	info.StreamStatus = relaycommon.NewStreamStatus()

	relayBridge := enterProtocolBridge(c, info, types.RelayFormatGemini)
	require.NotNil(t, relayBridge, "xAI serves chat natively, so a Gemini inbound is bridged")

	writeNativeChatAnswer(t, c, info, nativeChatStreamTruncated, true)
	require.True(t, info.StreamStatus.RepairFrameDelivered(),
		"the adaptor must have repaired the stream it was handed")

	require.Nil(t, relayBridge.Restore())

	body := recorder.Body.String()
	assert.NotContains(t, body, `"finishReason":"STOP"`,
		"the repair chunk ends nothing, so its finish_reason must not reach the Gemini client")
	assert.Contains(t, body, `"text":"ok"`,
		"the delta the upstream did send must still reach the client")
	assert.True(t, info.StreamStatus.ResponseFailed(),
		"the stream must settle as failed instead of as a delivered answer")
}

// TestProtocolBridgeFailsAStreamWhoseOtherChoiceFinished pins the per-choice
// conclusion: a multi-choice request finishes each choice on its own schedule,
// and a finish_reason on a choice that carried no answer says nothing about the
// choice the client read. The order the two arrive in must not matter: a
// finish_reason on the other choice is read when the stream is over, so it
// cannot announce an answer that is still to come or that never came.
func TestProtocolBridgeFailsAStreamWhoseOtherChoiceFinished(t *testing.T) {
	for _, tc := range []struct {
		name   string
		stream string
	}{
		{
			name: "the answer came first",
			stream: `data: {"id":"chatcmpl_1","object":"chat.completion.chunk","model":"Qwen/Qwen3-8B","choices":[{"index":0,"delta":{"role":"assistant"}}]}` + "\n\n" +
				`data: {"id":"chatcmpl_1","object":"chat.completion.chunk","model":"Qwen/Qwen3-8B","choices":[{"index":0,"delta":{"content":"ok"}}]}` + "\n\n" +
				`data: {"id":"chatcmpl_1","object":"chat.completion.chunk","model":"Qwen/Qwen3-8B","choices":[{"index":1,"delta":{},"finish_reason":"stop"}]}` + "\n\n",
		},
		{
			name: "the other choice finished first",
			stream: `data: {"id":"chatcmpl_1","object":"chat.completion.chunk","model":"Qwen/Qwen3-8B","choices":[{"index":1,"delta":{},"finish_reason":"stop"}]}` + "\n\n" +
				`data: {"id":"chatcmpl_1","object":"chat.completion.chunk","model":"Qwen/Qwen3-8B","choices":[{"index":0,"delta":{"role":"assistant"}}]}` + "\n\n" +
				`data: {"id":"chatcmpl_1","object":"chat.completion.chunk","model":"Qwen/Qwen3-8B","choices":[{"index":0,"delta":{"content":"ok"}}]}` + "\n\n",
		},
		{
			name: "the other choice finished and no answer followed",
			stream: `data: {"id":"chatcmpl_1","object":"chat.completion.chunk","model":"Qwen/Qwen3-8B","choices":[{"index":1,"delta":{},"finish_reason":"stop"}]}` + "\n\n" +
				`data: {"id":"chatcmpl_1","object":"chat.completion.chunk","model":"Qwen/Qwen3-8B","choices":[{"index":0,"delta":{"role":"assistant"}}]}` + "\n\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, info, recorder := bridgeTestContext(t, constant.ChannelTypeSiliconFlow, types.RelayFormatOpenAIResponses, bridgeModel)
			info.StreamStatus = relaycommon.NewStreamStatus()

			relayBridge := enterProtocolBridge(c, info, types.RelayFormatOpenAIResponses)
			require.NotNil(t, relayBridge)

			c.Writer.Header().Set("Content-Type", "text/event-stream")
			_, err := c.Writer.Write([]byte(tc.stream))
			require.NoError(t, err, "the bridge buffers the stream, so the adaptor's write succeeds")

			require.Nil(t, relayBridge.Restore())

			body := recorder.Body.String()
			assert.NotContains(t, body, "event: response.completed",
				"the choice carrying the answer never finished, so the answer must not read as completed")
			assert.Equal(t, 1, strings.Count(body, "event: response.failed"),
				"the client must be told the answer stopped short:\n%s", body)
			assert.True(t, info.StreamStatus.ResponseFailed(),
				"the stream must settle as failed instead of as a delivered answer")
		})
	}
}

// TestProtocolBridgeSuppressesTheTerminalWhenFinalizeFails covers the converter
// refusing to close the stream: a Gemini answer that left a function call open
// cannot be finalized, and the bridge must not fall back to a terminal event
// for it.
func TestProtocolBridgeSuppressesTheTerminalWhenFinalizeFails(t *testing.T) {
	c, info, recorder := bridgeTestContext(t, constant.ChannelTypeVertexAi, types.RelayFormatOpenAIResponses, "gemini-2.5-flash")
	info.StreamStatus = relaycommon.NewStreamStatus()

	relayBridge := enterProtocolBridge(c, info, types.RelayFormatOpenAIResponses)
	require.NotNil(t, relayBridge)

	c.Writer.Header().Set("Content-Type", "text/event-stream")
	stream := `data: {"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"lookup","args":{},"willContinue":true,"partialArgs":[{"jsonPath":"$.city","stringValue":"Taipei"}]}}]},"index":0}]}` + "\n\n" +
		`data: {"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP","index":0}]}` + "\n\n"
	_, err := c.Writer.Write([]byte(stream))
	require.NoError(t, err, "the bridge buffers the stream, so the adaptor's write succeeds")

	require.Nil(t, relayBridge.Restore())

	body := recorder.Body.String()
	assert.NotContains(t, body, "event: response.completed",
		"the converter refused to close the stream, so no terminal may be written")
	assert.NotContains(t, body, "data: [DONE]",
		"a stream that could not be finalized must not end on the chat marker either")
}

// TestProtocolBridgeKeepsTheTerminalForAConcludedStream is the positive control
// for the two failure tests above: each native format that states the end of
// the answer still reaches the client with exactly one terminal event. The
// Claude and Gemini lanes are the ones finish() used to drop: their last frame
// leaves nothing buffered, so the early return skipped the converter's
// finalization entirely.
func TestProtocolBridgeKeepsTheTerminalForAConcludedStream(t *testing.T) {
	for _, tc := range []struct {
		name        string
		channelType int
		model       string
		stream      string
	}{
		{name: "chat finish_reason", channelType: constant.ChannelTypeSiliconFlow, model: bridgeModel, stream: nativeChatStream},
		{name: "claude message_stop", channelType: constant.ChannelTypeAws, model: bridgeModel, stream: nativeClaudeStream},
		{name: "gemini finishReason", channelType: constant.ChannelTypeVertexAi, model: "gemini-2.5-flash", stream: nativeGeminiStream},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, info, recorder := bridgeTestContext(t, tc.channelType, types.RelayFormatOpenAIResponses, tc.model)
			info.StreamStatus = relaycommon.NewStreamStatus()

			relayBridge := enterProtocolBridge(c, info, types.RelayFormatOpenAIResponses)
			require.NotNil(t, relayBridge)

			c.Writer.Header().Set("Content-Type", "text/event-stream")
			_, err := c.Writer.Write([]byte(tc.stream))
			require.NoError(t, err, "the bridge buffers the stream, so the adaptor's write succeeds")

			require.Nil(t, relayBridge.Restore())

			body := recorder.Body.String()
			assert.Equal(t, 1, strings.Count(body, "event: response.completed"),
				"a stream whose upstream announced its end must emit the terminal exactly once")
			assert.NotContains(t, body, "event: response.failed")
			assert.Contains(t, body, "event: response.output_text.done",
				"a concluded answer still closes its text")
		})
	}
}

// TestProtocolBridgeCompletesAnAnswerThatCarriedNoContent pins the shapes a
// chat upstream concludes without ever sending text: an empty answer, a turn
// the upstream's content filter fully replaced, and one that only ever carried a
// role before its finish_reason. Each ends on a delta that carries nothing, so
// reading the conclusion off the choice's content declared a healthy stream
// truncated and replaced the client's terminal with a failure.
func TestProtocolBridgeCompletesAnAnswerThatCarriedNoContent(t *testing.T) {
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })

	for _, tc := range []struct {
		name     string
		stream   string
		terminal string
		outcome  string
	}{
		{
			name: "empty answer",
			stream: `data: {"id":"chatcmpl_1","object":"chat.completion.chunk","model":"Qwen/Qwen3-8B","choices":[{"index":0,"delta":{"role":"assistant"}}]}` + "\n\n" +
				`data: {"id":"chatcmpl_1","object":"chat.completion.chunk","model":"Qwen/Qwen3-8B","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}` + "\n\n" +
				"data: [DONE]\n\n",
			terminal: "event: response.completed",
			outcome:  string(relaycommon.ResponseOutcomeCompleted),
		},
		{
			name: "filtered answer",
			stream: `data: {"id":"chatcmpl_1","object":"chat.completion.chunk","model":"Qwen/Qwen3-8B","choices":[{"index":0,"delta":{"role":"assistant"}}]}` + "\n\n" +
				`data: {"id":"chatcmpl_1","object":"chat.completion.chunk","model":"Qwen/Qwen3-8B","choices":[{"index":0,"delta":{},"finish_reason":"content_filter"}]}` + "\n\n" +
				"data: [DONE]\n\n",
			terminal: "event: response.incomplete",
			outcome:  string(relaycommon.ResponseOutcomeIncomplete),
		},
		{
			name: "role only then finish",
			stream: `data: {"id":"chatcmpl_1","object":"chat.completion.chunk","model":"Qwen/Qwen3-8B","choices":[{"index":0,"delta":{"role":"assistant"},"logprobs":{"content":[]}}]}` + "\n\n" +
				`data: {"id":"chatcmpl_1","object":"chat.completion.chunk","model":"Qwen/Qwen3-8B","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}` + "\n\n",
			terminal: "event: response.completed",
			outcome:  string(relaycommon.ResponseOutcomeCompleted),
		},
		{
			name: "refusal only then finish",
			stream: `data: {"id":"chatcmpl_1","object":"chat.completion.chunk","model":"Qwen/Qwen3-8B","choices":[{"index":0,"delta":{"refusal":"I cannot help with that."}}]}` + "\n\n" +
				`data: {"id":"chatcmpl_1","object":"chat.completion.chunk","model":"Qwen/Qwen3-8B","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}` + "\n\n" +
				"data: [DONE]\n\n",
			terminal: "event: response.completed",
			outcome:  string(relaycommon.ResponseOutcomeCompleted),
		},
		{
			name: "function call only then finish",
			stream: `data: {"id":"chatcmpl_1","object":"chat.completion.chunk","model":"Qwen/Qwen3-8B","choices":[{"index":0,"delta":{"function_call":{"name":"lookup","arguments":"{}"}}}]}` + "\n\n" +
				`data: {"id":"chatcmpl_1","object":"chat.completion.chunk","model":"Qwen/Qwen3-8B","choices":[{"index":0,"delta":{},"finish_reason":"function_call"}]}` + "\n\n" +
				"data: [DONE]\n\n",
			terminal: "event: response.completed",
			outcome:  string(relaycommon.ResponseOutcomeCompleted),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, info, recorder := bridgeTestContext(t, constant.ChannelTypeSiliconFlow, types.RelayFormatOpenAIResponses, bridgeModel)
			info.StreamStatus = relaycommon.NewStreamStatus()

			relayBridge := enterProtocolBridge(c, info, types.RelayFormatOpenAIResponses)
			require.NotNil(t, relayBridge)

			c.Writer.Header().Set("Content-Type", "text/event-stream")
			_, err := c.Writer.Write([]byte(tc.stream))
			require.NoError(t, err, "the bridge buffers the stream, so the adaptor's write succeeds")

			require.Nil(t, relayBridge.Restore())

			body := recorder.Body.String()
			assert.Equal(t, 1, strings.Count(body, tc.terminal),
				"a choice that finished says the answer is over even when it carried nothing")
			assert.NotContains(t, body, "event: response.failed")
			assert.Equal(t, tc.outcome, info.StreamStatus.ResponseOutcome())
		})
	}
}

// TestProtocolBridgeKeepsAnEmptyAnswersTerminalThroughTheAdaptor covers the
// same empty answer on the lane the review measured: the real OpenAI adaptor
// hands the bridge the chunk carrying only finish_reason, and the adaptor's
// terminal-chunk guard must see the answer as concluded, so it neither repairs
// the stream nor closes it short.
func TestProtocolBridgeKeepsAnEmptyAnswersTerminalThroughTheAdaptor(t *testing.T) {
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })

	c, info, recorder := bridgeTestContext(t, constant.ChannelTypeSiliconFlow, types.RelayFormatOpenAIResponses, bridgeModel)

	relayBridge := enterProtocolBridge(c, info, types.RelayFormatOpenAIResponses)
	require.NotNil(t, relayBridge)

	writeNativeChatAnswer(t, c, info, `data: {"id":"chatcmpl_1","object":"chat.completion.chunk","model":"Qwen/Qwen3-8B","choices":[{"index":0,"delta":{"role":"assistant"}}]}`+"\n\n"+
		`data: {"id":"chatcmpl_1","object":"chat.completion.chunk","model":"Qwen/Qwen3-8B","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`+"\n\n"+
		"data: [DONE]\n\n", true)

	assert.False(t, info.StreamStatus.RepairFrameDelivered(),
		"the upstream finished its answer, so the adaptor owes the client no repair chunk")

	require.Nil(t, relayBridge.Restore())

	body := recorder.Body.String()
	assert.Equal(t, 1, strings.Count(body, "event: response.completed"))
	assert.NotContains(t, body, "event: response.failed")
	assert.Equal(t, string(relaycommon.ResponseOutcomeCompleted), info.StreamStatus.ResponseOutcome())
}

// TestProtocolBridgeKeepsTheIncompleteReason pins the reason the upstream gave
// for an answer it stopped short of finishing, so the client and the settlement
// read the same cause.
func TestProtocolBridgeKeepsTheIncompleteReason(t *testing.T) {
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })

	c, info, recorder := bridgeTestContext(t, constant.ChannelTypeSiliconFlow, types.RelayFormatOpenAIResponses, bridgeModel)
	info.StreamStatus = relaycommon.NewStreamStatus()

	relayBridge := enterProtocolBridge(c, info, types.RelayFormatOpenAIResponses)
	require.NotNil(t, relayBridge)

	c.Writer.Header().Set("Content-Type", "text/event-stream")
	stream := `data: {"id":"chatcmpl_1","object":"chat.completion.chunk","model":"Qwen/Qwen3-8B","choices":[{"index":0,"delta":{"content":"ok"}}]}` + "\n\n" +
		`data: {"id":"chatcmpl_1","object":"chat.completion.chunk","model":"Qwen/Qwen3-8B","choices":[{"index":0,"delta":{},"finish_reason":"length"}]}` + "\n\n" +
		"data: [DONE]\n\n"
	_, err := c.Writer.Write([]byte(stream))
	require.NoError(t, err)

	require.Nil(t, relayBridge.Restore())

	body := recorder.Body.String()
	assert.Contains(t, body, `"incomplete_details":{"reason":"max_output_tokens"}`,
		"the client must read the cause the upstream gave")
	assert.Equal(t, "max_output_tokens", info.StreamStatus.OutcomeSnapshot().IncompleteReason)
}

// TestProtocolBridgeWritesNoFailureForAClientThatLeft pins the suppressed lane
// of the failure path: a client that cancelled its request reads nothing more,
// so the bridge must not spend a write on a frame no one will receive.
func TestProtocolBridgeWritesNoFailureForAClientThatLeft(t *testing.T) {
	c, info, recorder := bridgeTestContext(t, constant.ChannelTypeSiliconFlow, types.RelayFormatOpenAIResponses, bridgeModel)
	info.StreamStatus = relaycommon.NewStreamStatus()
	requestContext, cancel := context.WithCancel(context.Background())
	cancel()
	c.Request = c.Request.WithContext(requestContext)

	relayBridge := enterProtocolBridge(c, info, types.RelayFormatOpenAIResponses)
	require.NotNil(t, relayBridge)

	c.Writer.Header().Set("Content-Type", "text/event-stream")
	before := recorder.Body.Len()
	_, err := c.Writer.Write([]byte(nativeChatStreamTruncated))
	require.NoError(t, err, "the bridge buffers the stream, so the adaptor's write succeeds")

	require.Nil(t, relayBridge.Restore())

	tail := recorder.Body.String()[before:]
	assert.NotContains(t, tail, "response.failed",
		"a client that left must not receive a failure frame")
	assert.NotContains(t, tail, "response.completed",
		"a stream the upstream cut short must not read as completed either")
}

func TestProtocolBridgeRestoreKeepsTheInboundFormatUntilSettlement(t *testing.T) {
	c, info, _ := bridgeTestContext(t, constant.ChannelTypeSiliconFlow, types.RelayFormatOpenAIResponses, bridgeModel)
	originalWriter := c.Writer
	inboundMode, inboundPath := info.RelayMode, info.RequestURLPath

	relayBridge := enterProtocolBridge(c, info, types.RelayFormatOpenAIResponses)
	require.NotNil(t, relayBridge)
	require.Equal(t, types.RelayFormatOpenAI, info.RelayFormat)
	require.NotEqual(t, inboundMode, info.RelayMode,
		"the bridge switches the attempt to the channel's native relay mode")
	nativeMode, nativePath := info.RelayMode, info.RequestURLPath

	c.Writer.Header().Set("Content-Type", "application/json")
	_, _ = c.Writer.Write([]byte(nativeChatResponse))

	require.Nil(t, relayBridge.Deliver())

	assert.Same(t, originalWriter, c.Writer, "the delivery phase puts the original writer back")
	assert.Equal(t, types.RelayFormatOpenAI, info.RelayFormat,
		"settlement must still see the attempt's native format")
	assert.Equal(t, nativeMode, info.RelayMode,
		"settlement must still see the attempt's native relay mode")
	assert.Equal(t, nativePath, info.RequestURLPath,
		"settlement must still see the attempt's native request path")

	require.Nil(t, relayBridge.Restore())

	assert.Equal(t, string(types.RelayFormatOpenAIResponses), string(info.RelayFormat),
		"the info phase puts the inbound format back for the caller")
	assert.Equal(t, inboundMode, info.RelayMode)
	assert.Equal(t, inboundPath, info.RequestURLPath)
}

// bridgeTestContext builds the context and relay info the bridge reads, and the
// recorder the client's answer lands in.
func bridgeTestContext(t *testing.T, channelType int, inbound types.RelayFormat, model string) (*gin.Context, *relaycommon.RelayInfo, *httptest.ResponseRecorder) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/", nil)
	c.Request.Header.Set("Content-Type", "application/json")

	info := &relaycommon.RelayInfo{
		OriginModelName: model,
		RequestURLPath:  "/v1/chat/completions",
		RelayFormat:     inbound,
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:       channelType,
			ChannelBaseUrl:    "https://upstream.invalid",
			ApiKey:            "fixture-key",
			UpstreamModelName: model,
		},
	}
	return c, info, recorder
}

// writeNativeChatAnswer writes a chat completions answer through the OpenAI
// adaptor's own response handler, which is the handler the SiliconFlow adaptor
// delegates to.
func writeNativeChatAnswer(t *testing.T, c *gin.Context, info *relaycommon.RelayInfo, body string, stream bool) {
	t.Helper()
	contentType := "application/json"
	if stream {
		contentType = "text/event-stream"
	}
	info.IsStream = stream
	httpResponse := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{contentType}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
	adaptor := &openaichannel.Adaptor{}
	_, apiErr := adaptor.DoResponse(c, httpResponse, info)
	require.Nil(t, apiErr)
}

// TestProtocolBridgeConvertsTheNativeAnswerIntoTheInboundProtocol covers the
// response half: the SiliconFlow adaptor answers with chat completions, and a
// client that asked for Responses reads a Responses document.
func TestProtocolBridgeConvertsTheNativeAnswerIntoTheInboundProtocol(t *testing.T) {
	c, info, recorder := bridgeTestContext(t, constant.ChannelTypeSiliconFlow, types.RelayFormatOpenAIResponses, bridgeModel)

	relayBridge := enterProtocolBridge(c, info, types.RelayFormatOpenAIResponses)
	require.NotNil(t, relayBridge, "SiliconFlow has no Responses converter, so the bridge must take over")

	writeNativeChatAnswer(t, c, info, nativeChatResponse, false)
	// The bridge buffers a whole document and converts it when the caller
	// delivers the answer, which is what a handler does before it settles.
	relayBridge.Restore()

	require.Equal(t, http.StatusOK, recorder.Code)
	body := recorder.Body.String()
	assert.Contains(t, body, `"object":"response"`)
	assert.Contains(t, body, "ok")
	assert.NotContains(t, body, `"object":"chat.completion"`,
		"the chat envelope must not reach a client that asked for Responses")
	assert.Equal(t, string(types.RelayFormatOpenAIResponses), string(info.RelayFormat),
		"the bridge must restore the inbound format for the caller")
}

// TestProtocolBridgeConvertsTheNativeStreamIntoTheInboundProtocol covers the
// streaming half, frame by frame.
func TestProtocolBridgeConvertsTheNativeStreamIntoTheInboundProtocol(t *testing.T) {
	c, info, recorder := bridgeTestContext(t, constant.ChannelTypeSiliconFlow, types.RelayFormatOpenAIResponses, bridgeModel)

	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })

	relayBridge := enterProtocolBridge(c, info, types.RelayFormatOpenAIResponses)
	require.NotNil(t, relayBridge)

	writeNativeChatAnswer(t, c, info, nativeChatStream, true)
	relayBridge.Restore()

	require.Equal(t, http.StatusOK, recorder.Code)
	body := recorder.Body.String()
	assert.Contains(t, body, "event: response.output_text.delta")
	assert.Contains(t, body, `"delta":"ok"`)
	assert.NotContains(t, body, "chat.completion.chunk",
		"a chat chunk must not reach a client that asked for Responses")
	assert.NotContains(t, body, "data: [DONE]",
		"the Responses protocol ends with its own event, not [DONE]")
}

// TestProtocolBridgePassesAFailedAnswerThrough keeps a refusal readable by the
// caller: the bridge must not rewrite the body or the status, because the error
// envelope belongs to the protocol the client speaks and the caller forwards it.
func TestProtocolBridgePassesAFailedAnswerThrough(t *testing.T) {
	c, info, _ := bridgeTestContext(t, constant.ChannelTypeSiliconFlow, types.RelayFormatOpenAIResponses, bridgeModel)

	relayBridge := enterProtocolBridge(c, info, types.RelayFormatOpenAIResponses)
	require.NotNil(t, relayBridge)
	bridge, ok := c.Writer.(*bridgeResponseWriter)
	require.True(t, ok)

	const refusal = `{"error":{"message":"slow down","type":"rate_limit_error"}}`
	c.Writer.Header().Set("Content-Type", "application/json")
	c.Writer.WriteHeader(http.StatusTooManyRequests)
	_, _ = c.Writer.Write([]byte(refusal))

	assert.Equal(t, http.StatusTooManyRequests, bridge.status)
	assert.Equal(t, refusal, bridge.buffer.String(),
		"a failed answer is buffered verbatim, for the caller to forward")
	relayBridge.Restore()
}

// TestProtocolBridgeDeclinesTheDirectionsItMustNotTake covers every reason the
// bridge steps aside.
func TestProtocolBridgeDeclinesTheDirectionsItMustNotTake(t *testing.T) {
	t.Run("switch off", func(t *testing.T) {
		settings := model_setting.GetGlobalSettings()
		previous := settings.ProtocolBridgeEnabled
		settings.ProtocolBridgeEnabled = false
		t.Cleanup(func() { settings.ProtocolBridgeEnabled = previous })

		c, info, _ := bridgeTestContext(t, constant.ChannelTypeSiliconFlow, types.RelayFormatOpenAIResponses, bridgeModel)
		assert.Nil(t, enterProtocolBridge(c, info, types.RelayFormatOpenAIResponses))
		assert.Equal(t, string(types.RelayFormatOpenAIResponses), string(info.RelayFormat), "a declined bridge changes nothing")
	})
	t.Run("global pass-through", func(t *testing.T) {
		settings := model_setting.GetGlobalSettings()
		previous := settings.PassThroughRequestEnabled
		settings.PassThroughRequestEnabled = true
		t.Cleanup(func() { settings.PassThroughRequestEnabled = previous })

		c, info, _ := bridgeTestContext(t, constant.ChannelTypeSiliconFlow, types.RelayFormatOpenAIResponses, bridgeModel)
		assert.Nil(t, enterProtocolBridge(c, info, types.RelayFormatOpenAIResponses))
	})
	t.Run("channel pass-through", func(t *testing.T) {
		c, info, _ := bridgeTestContext(t, constant.ChannelTypeSiliconFlow, types.RelayFormatOpenAIResponses, bridgeModel)
		info.ChannelSetting.PassThroughBodyEnabled = true
		assert.Nil(t, enterProtocolBridge(c, info, types.RelayFormatOpenAIResponses))
	})
	t.Run("responses compaction", func(t *testing.T) {
		_, info, _ := bridgeTestContext(t, constant.ChannelTypeSiliconFlow, types.RelayFormatOpenAIResponses, bridgeModel)
		info.RelayMode = relayconstant.RelayModeResponsesCompact
		_, ok := bridgeTarget(info, types.RelayFormatOpenAIResponses)
		assert.False(t, ok, "compaction is its own endpoint and must not be bridged to chat")
	})
	t.Run("direction the adaptor serves itself", func(t *testing.T) {
		c, info, _ := bridgeTestContext(t, constant.ChannelTypeMoonshot, types.RelayFormatClaude, "kimi-k2")
		assert.Nil(t, enterProtocolBridge(c, info, types.RelayFormatClaude),
			"Moonshot delegates Messages to the Claude adaptor")
		c, info, _ = bridgeTestContext(t, constant.ChannelTypeMoonshot, types.RelayFormatOpenAI, "kimi-k2")
		assert.Nil(t, enterProtocolBridge(c, info, types.RelayFormatOpenAI),
			"Chat is the format the Moonshot adaptor writes itself")
	})
	t.Run("channel without a native format", func(t *testing.T) {
		c, info, _ := bridgeTestContext(t, constant.ChannelTypeMokaAI, types.RelayFormatOpenAI, "m3e-base")
		assert.Nil(t, enterProtocolBridge(c, info, types.RelayFormatOpenAI))
	})
	t.Run("inbound already is the native format", func(t *testing.T) {
		c, info, _ := bridgeTestContext(t, constant.ChannelTypeGemini, types.RelayFormatGemini, "gemini-2.5-flash")
		assert.Nil(t, enterProtocolBridge(c, info, types.RelayFormatGemini))
	})
}

// TestBridgeTargetNamesTheNativeFormat proves the target the bridge converts to
// is the format the channel's adaptor writes, and that each listed direction is
// one the adaptor does not serve itself.
func TestBridgeTargetNamesTheNativeFormat(t *testing.T) {
	for _, tc := range []struct {
		name        string
		channelType int
		inbound     types.RelayFormat
		want        types.RelayFormat
	}{
		{name: "siliconflow responses", channelType: constant.ChannelTypeSiliconFlow, inbound: types.RelayFormatOpenAIResponses, want: types.RelayFormatOpenAI},
		{name: "moonshot gemini", channelType: constant.ChannelTypeMoonshot, inbound: types.RelayFormatGemini, want: types.RelayFormatOpenAI},
		{name: "xai claude", channelType: constant.ChannelTypeXai, inbound: types.RelayFormatClaude, want: types.RelayFormatOpenAI},
		{name: "aws responses", channelType: constant.ChannelTypeAws, inbound: types.RelayFormatOpenAIResponses, want: types.RelayFormatClaude},
		{name: "vertex responses", channelType: constant.ChannelTypeVertexAi, inbound: types.RelayFormatOpenAIResponses, want: types.RelayFormatGemini},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, info, _ := bridgeTestContext(t, tc.channelType, tc.inbound, "model")
			native, ok := bridgeTarget(info, tc.inbound)
			assert.True(t, ok, "channel %d must bridge %s", tc.channelType, tc.inbound)
			assert.Equal(t, tc.want, native)
		})
	}
}

// TestBridgeRequestConvertsIntoTheAdaptorsOwnBody covers the request half: a chat
// request on an AWS channel leaves the bridge as a Messages body, which is what
// that channel's adaptor sends upstream. The Claude adaptor's own converter is
// the one that builds it.
func TestBridgeRequestConvertsIntoTheAdaptorsOwnBody(t *testing.T) {
	c, info, _ := bridgeTestContext(t, constant.ChannelTypeAws, types.RelayFormatOpenAIResponses, bridgeModel)
	request := &dto.OpenAIResponsesRequest{Model: bridgeModel, Input: []byte(`"ping"`)}

	converted, apiErr := bridgeRequest(c, info, &claude.Adaptor{}, types.RelayFormatOpenAIResponses, request)

	require.Nil(t, apiErr)
	claudeRequest, ok := converted.(*dto.ClaudeRequest)
	require.Truef(t, ok, "the adaptor's Messages converter must build the body, got %T", converted)
	require.Len(t, claudeRequest.Messages, 1)
	prompt, ok := claudeRequest.Messages[0].Content.([]dto.ClaudeMediaMessage)
	require.Truef(t, ok, "the user turn must be a text block, got %T", claudeRequest.Messages[0].Content)
	require.Len(t, prompt, 1)
	require.NotNil(t, prompt[0].Text)
	assert.Equal(t, "ping", *prompt[0].Text)
}

// TestBridgeRequestDeclinesForAServedDirection proves the caller keeps its own
// conversion: a nil result means the bridge did not touch the request.
func TestBridgeRequestDeclinesForAServedDirection(t *testing.T) {
	c, info, _ := bridgeTestContext(t, constant.ChannelTypeOpenAI, types.RelayFormatOpenAI, "gpt-4o")
	request := &dto.GeneralOpenAIRequest{Model: "gpt-4o", Messages: []dto.Message{{Role: "user", Content: "ping"}}}

	converted, apiErr := bridgeRequest(c, info, &openaichannel.Adaptor{}, types.RelayFormatOpenAI, request)

	assert.Nil(t, apiErr)
	assert.Nil(t, converted, "the adaptor's own Chat converter must stay on its existing path")
}

// TestBridgeSplitsAnEventStreamIntoWholeFrames proves the frame cutter only
// hands over a frame once its blank-line terminator arrived, so a payload split
// across two writes is never converted half-read.
func TestBridgeSplitsAnEventStreamIntoWholeFrames(t *testing.T) {
	frame, rest, ok := cutSSEFrame([]byte("data: one\n\ndata: two"))
	require.True(t, ok)
	assert.Equal(t, "data: one", string(frame))
	assert.Equal(t, "data: two", string(rest))

	_, _, ok = cutSSEFrame([]byte("data: one\n"))
	assert.False(t, ok, "a frame without its blank line is still incomplete")
}

// TestBridgeReadsEveryDataLineOfAFrame proves a multi-line frame keeps all of
// its payloads.
func TestBridgeReadsEveryDataLineOfAFrame(t *testing.T) {
	payloads := sseDataPayloads([]byte("event: x\ndata: {\"a\":1}\ndata: {\"b\":2}\n: keepalive"))
	assert.Equal(t, []string{`{"a":1}`, `{"b":2}`}, payloads)
}

// TestBridgedGeminiRequestReachesTheChannelsChatEndpoint runs the Gemini
// handler against a real chat-only adaptor and records the path the adaptor
// asked the upstream for. The bridge rewrites RelayMode and RequestURLPath
// before DoRequest, and this is the invariant the earlier round got wrong:
// installed afterwards, the adaptor receives the Gemini relay mode, which
// VolcEngine's GetRequestURL answers with "unsupported relay mode", and
// Moonshot's with a path that only looks right by accident.
func TestBridgedGeminiRequestReachesTheChannelsChatEndpoint(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previousBatch, previousLog := common.BatchUpdateEnabled, common.LogConsumeEnabled
	common.BatchUpdateEnabled, common.LogConsumeEnabled = true, false
	t.Cleanup(func() { common.BatchUpdateEnabled, common.LogConsumeEnabled = previousBatch, previousLog })

	for _, tc := range []struct {
		name        string
		channelType int
		wantPath    string
	}{
		{name: "moonshot", channelType: constant.ChannelTypeMoonshot, wantPath: "/v1/chat/completions"},
		{name: "volcengine", channelType: constant.ChannelTypeVolcEngine, wantPath: "/api/v3/chat/completions"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			type upstreamCall struct{ path, body string }
			calls := make(chan upstreamCall, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				require.NoError(t, err)
				calls <- upstreamCall{path: r.URL.Path, body: string(body)}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, nativeChatResponse)
			}))
			defer server.Close()

			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/"+bridgeModel+":generateContent", nil)
			c.Request.Header.Set("Content-Type", "application/json")
			common.SetContextKey(c, constant.ContextKeyChannelType, tc.channelType)
			common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, server.URL)
			common.SetContextKey(c, constant.ContextKeyOriginalModel, bridgeModel)
			common.SetContextKey(c, constant.ContextKeyChannelKey, "fixture-key")

			request := &dto.GeminiChatRequest{
				Contents: []dto.GeminiChatContent{{Role: "user", Parts: []dto.GeminiPart{{Text: "ping"}}}},
			}
			info := relaycommon.GenRelayInfoGemini(c, request)
			info.InitChannelMeta(c)
			info.RequestURLPath = c.Request.URL.Path

			require.Nil(t, GeminiHelper(c, info), "the bridged request must finish")

			call := <-calls
			assert.Equal(t, tc.wantPath, call.path,
				"the bridge must rewrite the URL before DoRequest, so the adaptor asks for its own chat endpoint")
			assert.Contains(t, call.body, `"messages"`, "the upstream must receive the channel's own chat body")
			assert.NotContains(t, call.body, `"contents"`)

			assert.Equal(t, http.StatusOK, recorder.Code)
			assert.Contains(t, recorder.Body.String(), `"candidates"`,
				"the client asked for Gemini and must read Gemini frames")
		})
	}
}

// bridgingAdaptor is the Claude adaptor with DoRequest replaced by a recorder:
// AWS InvokeModel sends through the AWS SDK, so a real request cannot reach an
// httptest server, but the path the handler handed it is exactly what the
// ordering bug corrupted. DoResponse stays the Claude adaptor's own, so the
// bridged answer converts as it does in production.
type bridgingAdaptor struct {
	claude.Adaptor
	path  string
	relay int
}

func (a *bridgingAdaptor) GetRequestURL(info *relaycommon.RelayInfo) (string, error) {
	return "https://upstream.invalid" + info.RequestURLPath, nil
}

func (a *bridgingAdaptor) DoRequest(_ *gin.Context, info *relaycommon.RelayInfo, _ io.Reader) (any, error) {
	a.path = info.RequestURLPath
	a.relay = info.RelayMode
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body: io.NopCloser(strings.NewReader(
			`{"id":"msg_1","type":"message","role":"assistant","model":"claude-3-5-sonnet","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":3,"output_tokens":2}}`)),
	}, nil
}

// TestBridgedResponsesRequestReachesTheChannelsMessagesEndpoint runs the
// Responses handler on an AWS channel, whose adaptor serves Messages but not
// Responses, and asserts the relay info the adaptor sees at DoRequest is the
// Messages one. PrepareResponsesRequest converts the body and records the
// decision on ProtocolBridgeApplied; the handler has to install the bridge from
// that value before DoRequest.
func TestBridgedResponsesRequestReachesTheChannelsMessagesEndpoint(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previousBatch, previousLog := common.BatchUpdateEnabled, common.LogConsumeEnabled
	common.BatchUpdateEnabled, common.LogConsumeEnabled = true, false
	t.Cleanup(func() { common.BatchUpdateEnabled, common.LogConsumeEnabled = previousBatch, previousLog })

	adaptor := &bridgingAdaptor{}
	previous := adaptorFor
	adaptorFor = func(int) relaychannel.Adaptor { return adaptor }
	t.Cleanup(func() { adaptorFor = previous })

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	c.Request.Header.Set("Content-Type", "application/json")
	common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeAws)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, "https://upstream.invalid")
	common.SetContextKey(c, constant.ContextKeyOriginalModel, "claude-3-5-sonnet")
	common.SetContextKey(c, constant.ContextKeyChannelKey, "fixture-key|us-east-1")

	request := &dto.OpenAIResponsesRequest{Model: "claude-3-5-sonnet", Input: []byte(`"ping"`)}
	info := relaycommon.GenRelayInfoResponses(c, request)
	info.RequestURLPath = c.Request.URL.Path

	require.Nil(t, ResponsesHelper(c, info), "the bridged request must finish")

	assert.Equal(t, "/v1/messages", adaptor.path,
		"the bridge must rewrite the URL before DoRequest, so the adaptor asks for its own messages endpoint")
	assert.Equal(t, relayconstant.RelayModeChatCompletions, adaptor.relay)

	require.Equal(t, http.StatusOK, recorder.Code)
	body := recorder.Body.String()
	assert.Contains(t, body, `"object":"response"`, "the client asked for Responses and must read a Responses document")
	assert.Contains(t, body, `"type":"output_text"`, "the Claude text block must arrive as a Responses output text")
	assert.NotContains(t, body, `"stop_reason"`, "the Claude envelope must not reach a Responses client")
}

// TestProtocolBridgeLeavesTheWriterUncommittedWhenNothingWasWritten covers every
// failure after the bridge is installed but before the adaptor writes: an
// unreachable upstream, an upstream 4xx/5xx the handler answers itself, a
// conversion failure. Committing the seeded 200 here made the client read a
// failure as success and discarded the handler's own status.
func TestProtocolBridgeLeavesTheWriterUncommittedWhenNothingWasWritten(t *testing.T) {
	c, info, recorder := bridgeTestContext(t, constant.ChannelTypeSiliconFlow, types.RelayFormatOpenAIResponses, bridgeModel)

	relayBridge := enterProtocolBridge(c, info, types.RelayFormatOpenAIResponses)
	require.NotNil(t, relayBridge)
	relayBridge.Restore()

	assert.False(t, c.Writer.Written(),
		"an attempt that wrote nothing must leave the header uncommitted")
	assert.False(t, recorder.Flushed, "no status may reach the client")
	assert.Empty(t, recorder.Body.String())
}

// TestProtocolBridgeLeavesAFailedAttemptUncommitted covers each bridged
// direction the handlers can reach: an unreachable upstream or an upstream
// 429 returns an error before the adaptor writes anything, so the handler's own
// status has to survive the restore.
func TestProtocolBridgeLeavesAFailedAttemptUncommitted(t *testing.T) {
	for _, tc := range []struct {
		name        string
		channelType int
		inbound     types.RelayFormat
		model       string
	}{
		// Responses bridged onto a chat-only adaptor.
		{name: "responses on siliconflow", channelType: constant.ChannelTypeSiliconFlow, inbound: types.RelayFormatOpenAIResponses, model: bridgeModel},
		// Gemini bridged onto a chat-only adaptor.
		{name: "gemini on moonshot", channelType: constant.ChannelTypeMoonshot, inbound: types.RelayFormatGemini, model: bridgeModel},
		// Responses bridged onto a Claude-only adaptor.
		{name: "responses on aws", channelType: constant.ChannelTypeAws, inbound: types.RelayFormatOpenAIResponses, model: "claude-3-5-sonnet"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, info, recorder := bridgeTestContext(t, tc.channelType, tc.inbound, tc.model)

			relayBridge := enterProtocolBridge(c, info, tc.inbound)
			require.NotNil(t, relayBridge)
			// The adaptor wrote nothing: DoRequest failed, or the handler saw a
			// non-200 and returned before DoResponse.
			relayBridge.Restore()

			// The handler's error path runs after the deferred restore.
			c.Writer.WriteHeader(http.StatusTooManyRequests)
			_, err := c.Writer.Write([]byte(`{"error":"slow down"}`))
			require.NoError(t, err)

			assert.Equal(t, http.StatusTooManyRequests, recorder.Code,
				"the handler's status must reach the client")
			assert.Equal(t, `{"error":"slow down"}`, recorder.Body.String())
		})
	}
}

// TestProtocolBridgeHeartbeatDoesNotCommitTheStatus covers the keepalive
// heartbeat between DoRequest and the first data frame. helper.PingData writes
// ": PING\n\n" through the bridge and flushes; that is a comment-only frame with
// nothing to convert, so it must not commit the seeded 200 and must not stop the
// handler from reporting a failure.
func TestProtocolBridgeHeartbeatDoesNotCommitTheStatus(t *testing.T) {
	c, info, recorder := bridgeTestContext(t, constant.ChannelTypeSiliconFlow, types.RelayFormatOpenAIResponses, bridgeModel)
	c.Writer.Header().Set("Content-Type", "text/event-stream")

	relayBridge := enterProtocolBridge(c, info, types.RelayFormatOpenAIResponses)
	require.NotNil(t, relayBridge)

	require.NoError(t, helper.PingData(c), "the heartbeat must be accepted")
	assert.False(t, c.Writer.Written(), "a comment-only frame must not commit the status")

	relayBridge.Restore()
	c.Writer.WriteHeader(http.StatusBadGateway)
	_, err := c.Writer.Write([]byte(`{"error":"upstream down"}`))
	require.NoError(t, err)

	assert.Equal(t, http.StatusBadGateway, recorder.Code,
		"the handler's failure must not be lost to the heartbeat")
	assert.Contains(t, recorder.Body.String(), "upstream down")
}

// TestBridgedHandlersKeepTheUpstreamFailureStatus drives GeminiHelper and
// ResponsesHelper — the two handlers that install the bridge before DoRequest —
// against an upstream that refuses the request, and asserts the client reads
// the upstream's status. Installing the bridge used to make the writer commit a
// seeded 200 first, so the handler could no longer report the failure.
func TestBridgedHandlersKeepTheUpstreamFailureStatus(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previousBatch, previousLog := common.BatchUpdateEnabled, common.LogConsumeEnabled
	common.BatchUpdateEnabled, common.LogConsumeEnabled = true, false
	t.Cleanup(func() { common.BatchUpdateEnabled, common.LogConsumeEnabled = previousBatch, previousLog })

	entries := []struct {
		name        string
		channelType int
		path        string
		model       string
		request     dto.Request
		relay       func(*gin.Context, *relaycommon.RelayInfo) *types.NewAPIError
	}{
		{
			name:        "gemini on moonshot",
			channelType: constant.ChannelTypeMoonshot,
			path:        "/v1beta/models/" + bridgeModel + ":generateContent",
			model:       bridgeModel,
			request: &dto.GeminiChatRequest{
				Contents: []dto.GeminiChatContent{{Role: "user", Parts: []dto.GeminiPart{{Text: "ping"}}}},
			},
			relay: GeminiHelper,
		},
		{
			name:        "responses on siliconflow",
			channelType: constant.ChannelTypeSiliconFlow,
			path:        "/v1/responses",
			model:       bridgeModel,
			request:     &dto.OpenAIResponsesRequest{Model: bridgeModel, Input: []byte(`"ping"`)},
			relay:       ResponsesHelper,
		},
	}

	for _, entry := range entries {
		for _, status := range []int{http.StatusTooManyRequests, http.StatusBadGateway} {
			t.Run(fmt.Sprintf("%s/upstream %d", entry.name, status), func(t *testing.T) {
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(status)
					_, _ = io.WriteString(w, `{"error":{"message":"upstream refused"}}`)
				}))
				defer server.Close()

				recorder, c, info := bridgedHandlerContext(t, entry.channelType, entry.path, entry.model, server.URL, entry.request)

				apiErr := entry.relay(c, info)

				require.NotNil(t, apiErr, "an upstream failure must not be reported as success")
				assert.Equal(t, status, apiErr.StatusCode,
					"the client must read the upstream's own status")
				assert.False(t, c.Writer.Written(),
					"the bridge must leave the header uncommitted for the handler's error path")
				assert.False(t, recorder.Flushed,
					"no status may reach the client before the handler reports the failure")
			})
		}
	}
}

// TestBridgedHandlerKeepsItsStatusWhenTheUpstreamIsUnreachable covers the other
// failure shape: DoRequest itself fails, so nothing was written at all. The
// handler answers 500, and the bridge must not have committed a 200 first.
func TestBridgedHandlerKeepsItsStatusWhenTheUpstreamIsUnreachable(t *testing.T) {
	gin.SetMode(gin.TestMode)

	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	unreachable := server.URL
	server.Close()

	recorder, c, info := bridgedHandlerContext(t, constant.ChannelTypeMoonshot,
		"/v1beta/models/"+bridgeModel+":generateContent", bridgeModel, unreachable,
		&dto.GeminiChatRequest{Contents: []dto.GeminiChatContent{{Role: "user", Parts: []dto.GeminiPart{{Text: "ping"}}}}})

	apiErr := GeminiHelper(c, info)

	require.NotNil(t, apiErr, "an unreachable upstream must be an error")
	assert.Equal(t, http.StatusInternalServerError, apiErr.StatusCode)
	assert.False(t, c.Writer.Written(),
		"nothing written through the bridge must leave the header uncommitted")
	assert.Empty(t, recorder.Body.String())
}

// TestBridgedStreamSendsAHeartbeatBeforeTheFirstToken drives a bridged Gemini
// stream through a real gin engine and a real upstream that holds its answer
// back for 1.5 s after sending the response headers. The native path pings
// immediately once the upstream accepted the attempt, so the client sees a
// comment frame long before the first token; the bridge used to park every
// heartbeat in pending until a data frame committed the answer, which left the
// connection silent for the whole prefill.
func TestBridgedStreamSendsAHeartbeatBeforeTheFirstToken(t *testing.T) {
	gin.SetMode(gin.TestMode)
	settings := operation_setting.GetGeneralSetting()
	previousEnabled, previousSeconds := settings.PingIntervalEnabled, settings.PingIntervalSeconds
	settings.PingIntervalEnabled, settings.PingIntervalSeconds = true, 1
	t.Cleanup(func() {
		settings.PingIntervalEnabled, settings.PingIntervalSeconds = previousEnabled, previousSeconds
	})
	previousBatch, previousLog := common.BatchUpdateEnabled, common.LogConsumeEnabled
	common.BatchUpdateEnabled, common.LogConsumeEnabled = true, false
	t.Cleanup(func() { common.BatchUpdateEnabled, common.LogConsumeEnabled = previousBatch, previousLog })

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		// The upstream accepted the request but its first token takes longer
		// than the client's idle read timeout would allow without a heartbeat.
		time.Sleep(1500 * time.Millisecond)
		_, _ = io.WriteString(w, nativeChatStream)
	}))
	defer upstream.Close()
	restoreStreamingTimeout := setStreamingTimeoutForBridge(t)
	defer restoreStreamingTimeout()

	engine := gin.New()
	engine.POST("/v1beta/models/*rest", func(c *gin.Context) {
		common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeMoonshot)
		common.SetContextKey(c, constant.ContextKeyChannelId, 1)
		common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, upstream.URL)
		common.SetContextKey(c, constant.ContextKeyChannelKey, "fixture-key")
		common.SetContextKey(c, constant.ContextKeyOriginalModel, bridgeModel)
		request := &dto.GeminiChatRequest{
			Contents: []dto.GeminiChatContent{{Role: "user", Parts: []dto.GeminiPart{{Text: "ping"}}}},
		}
		info := relaycommon.GenRelayInfoGemini(c, request)
		if apiErr := GeminiHelper(c, info); apiErr != nil {
			c.JSON(apiErr.StatusCode, apiErr)
		}
	})
	gateway := httptest.NewServer(engine)
	defer gateway.Close()

	started := time.Now()
	response, err := http.Post(gateway.URL+"/v1beta/models/"+bridgeModel+":streamGenerateContent",
		"application/json", strings.NewReader("{}"))
	require.NoError(t, err)
	defer response.Body.Close()

	firstLine, err := bufio.NewReader(response.Body).ReadString('\n')
	require.NoError(t, err)
	elapsed := time.Since(started)

	assert.Equal(t, ": PING\n", firstLine,
		"the client must read a heartbeat before the answer")
	assert.Less(t, elapsed, 1200*time.Millisecond,
		"the first byte must not wait for the upstream's prefill; it arrived after %s", elapsed)
}

// TestBridgedAbandonedStreamStopsTheKeepalive covers the attempt that is
// accepted by the upstream and then abandoned: a bridged Gemini stream whose
// upstream answers 202, so the keepalive starts but the handler returns before
// the answer is read. The heartbeat has to reach the client once, and the ping
// goroutine must stop at restore instead of writing through the bridge until the
// request times out.
func TestBridgedAbandonedStreamStopsTheKeepalive(t *testing.T) {
	gin.SetMode(gin.TestMode)
	settings := operation_setting.GetGeneralSetting()
	previousEnabled, previousSeconds := settings.PingIntervalEnabled, settings.PingIntervalSeconds
	settings.PingIntervalEnabled, settings.PingIntervalSeconds = true, 1
	t.Cleanup(func() {
		settings.PingIntervalEnabled, settings.PingIntervalSeconds = previousEnabled, previousSeconds
	})
	previousBatch, previousLog := common.BatchUpdateEnabled, common.LogConsumeEnabled
	common.BatchUpdateEnabled, common.LogConsumeEnabled = true, false
	t.Cleanup(func() { common.BatchUpdateEnabled, common.LogConsumeEnabled = previousBatch, previousLog })

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		_, _ = io.WriteString(w, `{"status":"processing"}`)
	}))
	defer server.Close()

	recorder, c, info := bridgedHandlerContext(t, constant.ChannelTypeMoonshot,
		"/v1beta/models/"+bridgeModel+":streamGenerateContent", bridgeModel, server.URL,
		&dto.GeminiChatRequest{Contents: []dto.GeminiChatContent{{Role: "user", Parts: []dto.GeminiPart{{Text: "ping"}}}}})

	apiErr := GeminiHelper(c, info)
	require.NotNil(t, apiErr, "a 202 is not an answer")
	assert.Equal(t, http.StatusAccepted, apiErr.StatusCode)

	assert.Contains(t, recorder.Body.String(), ": PING",
		"the accepted attempt's heartbeat must reach the client instead of being held")
	settled := recorder.Body.Len()
	time.Sleep(2500 * time.Millisecond)
	assert.Equal(t, settled, recorder.Body.Len(),
		"an abandoned attempt must stop its keepalive instead of writing through the bridge")
}

// setStreamingTimeoutForBridge gives the stream scanner a positive ticker
// interval. It is read from the environment during startup, which these tests
// do not run.
func setStreamingTimeoutForBridge(t *testing.T) func() {
	t.Helper()
	previous := constant.StreamingTimeout
	constant.StreamingTimeout = 300
	return func() { constant.StreamingTimeout = previous }
}

// bridgedHandlerContext builds what a handler reads for a bridged attempt: its
// gin context, the recorder the client's answer lands in, and the relay info.
func bridgedHandlerContext(t *testing.T, channelType int, path, model, baseURL string, request dto.Request) (*httptest.ResponseRecorder, *gin.Context, *relaycommon.RelayInfo) {
	t.Helper()
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, path, nil)
	c.Request.Header.Set("Content-Type", "application/json")
	common.SetContextKey(c, constant.ContextKeyChannelType, channelType)
	common.SetContextKey(c, constant.ContextKeyChannelId, 1)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, baseURL)
	common.SetContextKey(c, constant.ContextKeyChannelKey, "fixture-key")
	common.SetContextKey(c, constant.ContextKeyOriginalModel, model)

	var info *relaycommon.RelayInfo
	switch typed := request.(type) {
	case *dto.GeminiChatRequest:
		info = relaycommon.GenRelayInfoGemini(c, typed)
	case *dto.OpenAIResponsesRequest:
		info = relaycommon.GenRelayInfoResponses(c, typed)
	case *dto.ClaudeRequest:
		info = relaycommon.GenRelayInfoClaude(c, typed)
	default:
		t.Fatalf("unsupported request type %T", request)
	}
	return recorder, c, info
}

// The three shapes a broken connection takes, seen from the writer the bridge
// hands the adaptor: the body is refused, the body is accepted and the flush is
// refused, or the whole connection is gone.
//
// A bridge buffers what the adaptor writes and sends it from finish(), so these
// failures reach no adaptor: the handle's Deliver, called by the handler before
// it settles (and by the deferred Restore otherwise), is the only place that
// sees them, and it used to discard them.

// bridgeDeadConnectionWriter refuses every body write, the way a closed
// connection answers a write.
type bridgeDeadConnectionWriter struct {
	gin.ResponseWriter
}

func (w *bridgeDeadConnectionWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

// bridgeFlushRefusingWriter accepts every write and records the failure on the
// flush, the way a connection that broke after the transport accepted the bytes
// does. Gin's bare Flush discards that error.
type bridgeFlushRefusingWriter struct {
	gin.ResponseWriter
}

func (w *bridgeFlushRefusingWriter) Flush() {}

func (w *bridgeFlushRefusingWriter) FlushError() error { return io.ErrClosedPipe }

// TestProtocolBridgeReportsTheAnswerTheClientNeverRead pins the reported
// failure: an answer the bridge could not write used to leave all four handlers
// returning nil, so the request settled as delivered and was billed as one.
func TestProtocolBridgeReportsTheAnswerTheClientNeverRead(t *testing.T) {
	for _, tc := range []struct {
		name   string
		writer func(gin.ResponseWriter) gin.ResponseWriter
		status int
		body   string
	}{
		{
			name:   "the refused body write of an upstream refusal",
			writer: func(w gin.ResponseWriter) gin.ResponseWriter { return &bridgeDeadConnectionWriter{ResponseWriter: w} },
			status: http.StatusTooManyRequests,
			body:   `{"error":{"message":"slow down"}}`,
		},
		{
			name:   "the refused body write of a converted answer",
			writer: func(w gin.ResponseWriter) gin.ResponseWriter { return &bridgeDeadConnectionWriter{ResponseWriter: w} },
			status: http.StatusOK,
			body:   nativeChatResponse,
		},
		{
			name:   "the refused flush of a converted answer",
			writer: func(w gin.ResponseWriter) gin.ResponseWriter { return &bridgeFlushRefusingWriter{ResponseWriter: w} },
			status: http.StatusOK,
			body:   nativeChatResponse,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, info, _ := bridgeTestContext(t, constant.ChannelTypeSiliconFlow, types.RelayFormatOpenAIResponses, bridgeModel)
			c.Writer = tc.writer(c.Writer)

			relayBridge := enterProtocolBridge(c, info, types.RelayFormatOpenAIResponses)
			require.NotNil(t, relayBridge)

			c.Writer.Header().Set("Content-Type", "application/json")
			c.Writer.WriteHeader(tc.status)
			_, err := c.Writer.Write([]byte(tc.body))
			require.NoError(t, err, "the bridge buffers the body, so the adaptor's write succeeds")

			apiErr := relayBridge.Restore()

			require.NotNil(t, apiErr, "the client never received the answer, so the request failed")
			assert.Equal(t, types.ErrorCodeBadResponse, apiErr.GetErrorCode())
			assert.True(t, types.IsSkipRetryError(apiErr), "bytes the client never read must not be re-sent")
			assert.ErrorIs(t, apiErr, io.ErrClosedPipe)
		})
	}
}

// TestProtocolBridgeReportsNoFailureForAnAnswerAlreadyDelivered covers the two
// reasons a failed write is not a failed request, plus the no-op finish.
func TestProtocolBridgeReportsNoFailureForAnAnswerAlreadyDelivered(t *testing.T) {
	t.Run("the client left before the answer was written", func(t *testing.T) {
		c, info, _ := bridgeTestContext(t, constant.ChannelTypeSiliconFlow, types.RelayFormatOpenAIResponses, bridgeModel)
		c.Writer = &bridgeDeadConnectionWriter{ResponseWriter: c.Writer}
		// The handler's own cancellation, the predicate every lane in this tree
		// reads: relay/server_search.go:618 and relay/channel/xunfei/relay-xunfei.go:198.
		requestContext, cancel := context.WithCancel(context.Background())
		cancel()
		c.Request = c.Request.WithContext(requestContext)

		relayBridge := enterProtocolBridge(c, info, types.RelayFormatOpenAIResponses)
		require.NotNil(t, relayBridge)
		c.Writer.Header().Set("Content-Type", "application/json")
		_, _ = c.Writer.Write([]byte(nativeChatResponse))

		assert.Nil(t, relayBridge.Restore(),
			"an answer attempted for a client that already left is not a failed request")
	})

	t.Run("the frame ending the answer already reached the client", func(t *testing.T) {
		c, info, _ := bridgeTestContext(t, constant.ChannelTypeSiliconFlow, types.RelayFormatOpenAIResponses, bridgeModel)
		c.Writer = &bridgeFlushRefusingWriter{ResponseWriter: c.Writer}
		// This subtest is redundant against an adaptor: the hand-set status only
		// proves deliveryError reads DeliveredTerminal, and the case that matters
		// is covered by TestProtocolBridgeKeepsAnAnswerAlreadyDelivered, which
		// drives the real OpenAI adaptor. Kept because it pins the predicate in
		// isolation: a refused flush after a delivered terminal answers no error,
		// whatever the adaptor's own write did.
		info.StreamStatus = relaycommon.NewStreamStatus()
		info.StreamStatus.MarkCompleted()
		info.StreamStatus.MarkDownstreamTerminalFlushed()

		relayBridge := enterProtocolBridge(c, info, types.RelayFormatOpenAIResponses)
		require.NotNil(t, relayBridge)
		c.Writer.Header().Set("Content-Type", "application/json")
		_, _ = c.Writer.Write([]byte(nativeChatResponse))

		apiErr := relayBridge.Restore()

		require.NotNil(t, info.StreamStatus, "the delivered terminal must have been observed")
		assert.True(t, info.StreamStatus.DeliveredTerminal())
		assert.Nil(t, apiErr,
			"an answer the client already read is settled as delivered, not refunded")
	})

	t.Run("an answer already committed with nothing left to write", func(t *testing.T) {
		c, info, recorder := bridgeTestContext(t, constant.ChannelTypeSiliconFlow, types.RelayFormatOpenAIResponses, bridgeModel)

		relayBridge := enterProtocolBridge(c, info, types.RelayFormatOpenAIResponses)
		require.NotNil(t, relayBridge)
		bridge, ok := c.Writer.(*bridgeResponseWriter)
		require.True(t, ok)

		c.Writer.Header().Set("Content-Type", "application/json")
		_, err := c.Writer.Write([]byte(nativeChatResponse))
		require.NoError(t, err)
		require.Nil(t, relayBridge.Restore())
		require.Equal(t, http.StatusOK, recorder.Code)

		assert.Nil(t, bridge.finish(),
			"a finish with nothing left to write is not a failure")
	})
}

// TestProtocolBridgeFinishWithNothingBufferedReportsARefusedFlush pins the
// empty-buffer path of finish: the stream was fully converted inside Write, so
// the early return for a committed writer with nothing left to convert is the
// one that runs, and the flush it attempts there can be refused after every
// write was accepted. That flush used to be skipped, so an SSE answer the client
// never received settled as delivered.
//
// The streaming conversion branch of finish, which only runs with a frame still
// buffered, is pinned separately by
// TestProtocolBridgeStreamingConversionReportsARefusedFlush.
func TestProtocolBridgeFinishWithNothingBufferedReportsARefusedFlush(t *testing.T) {
	c, info, _ := bridgeTestContext(t, constant.ChannelTypeSiliconFlow, types.RelayFormatOpenAIResponses, bridgeModel)
	c.Writer = &bridgeFlushRefusingWriter{ResponseWriter: c.Writer}

	relayBridge := enterProtocolBridge(c, info, types.RelayFormatOpenAIResponses)
	require.NotNil(t, relayBridge)

	c.Writer.Header().Set("Content-Type", "text/event-stream")
	_, err := c.Writer.Write([]byte(nativeChatStream))
	require.NoError(t, err, "the bridge buffers the stream, so the adaptor's write succeeds")
	bridge, ok := c.Writer.(*bridgeResponseWriter)
	require.True(t, ok)
	require.Zero(t, bridge.buffer.Len(), "every frame was converted inside Write, so finish takes its empty-buffer return")

	apiErr := relayBridge.Restore()

	require.NotNil(t, apiErr, "the frames were accepted but the connection refused the flush that would have delivered them")
	assert.Equal(t, types.ErrorCodeBadResponse, apiErr.GetErrorCode())
	assert.ErrorIs(t, apiErr, io.ErrClosedPipe)
}

// TestProtocolBridgeStreamingConversionReportsARefusedFlush pins the streaming
// conversion branch of finish (protocol_bridge.go:600-613), the one that runs
// when a frame is still buffered because the connection cut the stream
// mid-frame. finish converts that trailing partial frame, and the flush pushing
// it out can be refused after every write was accepted; the refusal must reach
// the handler instead of settling the answer as delivered.
//
// The trailing partial frame is what reaches this branch: a fully framed stream
// is converted inside Write, so finish returns before the streaming conversion
// there, which is what TestProtocolBridgeFinishWithNothingBufferedReportsARefusedFlush
// covers.
func TestProtocolBridgeStreamingConversionReportsARefusedFlush(t *testing.T) {
	c, info, _ := bridgeTestContext(t, constant.ChannelTypeSiliconFlow, types.RelayFormatOpenAIResponses, bridgeModel)
	c.Writer = &bridgeFlushRefusingWriter{ResponseWriter: c.Writer}

	relayBridge := enterProtocolBridge(c, info, types.RelayFormatOpenAIResponses)
	require.NotNil(t, relayBridge)

	c.Writer.Header().Set("Content-Type", "text/event-stream")
	_, err := c.Writer.Write([]byte(nativeChatStreamCutMidFrame))
	require.NoError(t, err, "the bridge buffers the stream, so the adaptor's write succeeds")
	bridge, ok := c.Writer.(*bridgeResponseWriter)
	require.True(t, ok, "the bridge installs its own writer")
	assert.True(t, bridge.committed, "the whole first frame was converted and sent, so the answer is committed")
	require.NotZero(t, bridge.buffer.Len(), "the frame the connection cut is still buffered, so finish converts it itself")

	apiErr := relayBridge.Restore()

	require.NotNil(t, apiErr, "the trailing frame was accepted but the connection refused the flush that would have delivered it")
	assert.Equal(t, types.ErrorCodeBadResponse, apiErr.GetErrorCode())
	assert.ErrorIs(t, apiErr, io.ErrClosedPipe)
}

// TestProtocolBridgeFlushReportsAFrameItCannotWrite pins the failure a caller
// meets inside an explicit c.Writer.Flush, the one gin's Flush has no error to
// return. The adaptor keeps control after a flush it cannot inspect, so the
// refusal is only ever seen by finish; the frame the client lost must reach it.
func TestProtocolBridgeFlushReportsAFrameItCannotWrite(t *testing.T) {
	c, info, _ := bridgeTestContext(t, constant.ChannelTypeSiliconFlow, types.RelayFormatOpenAIResponses, bridgeModel)
	c.Writer = &bridgeDeadConnectionWriter{ResponseWriter: c.Writer}

	relayBridge := enterProtocolBridge(c, info, types.RelayFormatOpenAIResponses)
	require.NotNil(t, relayBridge)
	bridge, ok := c.Writer.(*bridgeResponseWriter)
	require.True(t, ok)

	// The adaptor writes the stream, then names it and flushes; the frames are
	// still buffered at the Flush, which is where their write is refused. The
	// stream carries no terminal of the inbound protocol, so nothing arrived.
	_, _ = c.Writer.Write([]byte(nativeChatStream))
	c.Writer.Header().Set("Content-Type", "text/event-stream")
	c.Writer.WriteHeader(http.StatusOK)
	c.Writer.Flush()
	require.Error(t, bridge.deliveryErr, "the refused frame must be held for finish")

	apiErr := relayBridge.Restore()

	require.NotNil(t, apiErr, "a frame the client never received must not settle as delivered")
	assert.Equal(t, types.ErrorCodeBadResponse, apiErr.GetErrorCode())
	assert.ErrorIs(t, apiErr, io.ErrClosedPipe)
}

// TestProtocolBridgeRestoreIsIdempotent pins the contract the three handlers
// that settle their own quota depend on: the restore can run before the
// settlement and again from its defer, and the second call answers the same
// error without flushing the answer twice.
func TestProtocolBridgeRestoreIsIdempotent(t *testing.T) {
	c, info, _ := bridgeTestContext(t, constant.ChannelTypeSiliconFlow, types.RelayFormatOpenAIResponses, bridgeModel)
	c.Writer = &bridgeDeadConnectionWriter{ResponseWriter: c.Writer}

	relayBridge := enterProtocolBridge(c, info, types.RelayFormatOpenAIResponses)
	require.NotNil(t, relayBridge)
	c.Writer.Header().Set("Content-Type", "application/json")
	_, _ = c.Writer.Write([]byte(nativeChatResponse))

	first := relayBridge.Restore()
	second := relayBridge.Restore()

	require.NotNil(t, first)
	assert.Same(t, first, second, "a second restore must answer the first call's error")
}

// TestProtocolBridgeRestoreKeepsTheBilledFormat pins that an early restore does
// not move the format the request is billed as: GetFinalRequestRelayFormat reads
// the conversion chain, which the bridged body appended the native format to
// before the handler settles.
func TestProtocolBridgeRestoreKeepsTheBilledFormat(t *testing.T) {
	c, info, _ := bridgeTestContext(t, constant.ChannelTypeSiliconFlow, types.RelayFormatOpenAIResponses, bridgeModel)
	c.Writer = &bridgeDeadConnectionWriter{ResponseWriter: c.Writer}

	relayBridge := enterProtocolBridge(c, info, types.RelayFormatOpenAIResponses)
	require.NotNil(t, relayBridge)
	// What claudeLedgerBody, responses_request.go, textRound.body and
	// GeminiHelper record while they build the bridged body.
	relaycommon.AppendRequestConversionFromRequest(info, &dto.GeneralOpenAIRequest{Model: bridgeModel})
	require.Equal(t, types.RelayFormatOpenAI, info.GetFinalRequestRelayFormat())

	c.Writer.Header().Set("Content-Type", "application/json")
	_, _ = c.Writer.Write([]byte(nativeChatResponse))

	require.NotNil(t, relayBridge.Restore())
	assert.Equal(t, types.RelayFormatOpenAI, info.GetFinalRequestRelayFormat(),
		"the restore must not change the format the request is billed as")
	assert.Equal(t, string(types.RelayFormatOpenAIResponses), string(info.RelayFormat),
		"the restore puts the inbound format back for the caller")
}

// bridgeRefusingAfterTheConclusion accepts the converted frames up to the one
// that completes the answer, then refuses every write and every flush, the way
// a connection that broke right after the answer reached it answers the tail
// the bridge still holds.
type bridgeRefusingAfterTheConclusion struct {
	gin.ResponseWriter
	armed bool
}

func (w *bridgeRefusingAfterTheConclusion) Write(p []byte) (int, error) {
	if w.armed {
		return 0, io.ErrClosedPipe
	}
	if bytes.Contains(p, []byte(`"type":"response.completed"`)) {
		w.armed = true
	}
	return w.ResponseWriter.Write(p)
}

func (w *bridgeRefusingAfterTheConclusion) Flush() {}

func (w *bridgeRefusingAfterTheConclusion) FlushError() error {
	if w.armed {
		return io.ErrClosedPipe
	}
	return nil
}

// TestProtocolBridgeKeepsAnAnswerAlreadyDelivered drives the real OpenAI
// adaptor through the bridge and leaves one native frame half written, the way
// a connection that broke mid-frame does. The adaptor already recorded the
// converted frame ending the answer as delivered, so the tail that fails at
// finish must not turn a delivered answer into a refunded one.
func TestProtocolBridgeKeepsAnAnswerAlreadyDelivered(t *testing.T) {
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })

	c, info, _ := bridgeTestContext(t, constant.ChannelTypeSiliconFlow, types.RelayFormatOpenAIResponses, bridgeModel)
	refusing := &bridgeRefusingAfterTheConclusion{ResponseWriter: c.Writer}
	c.Writer = refusing

	relayBridge := enterProtocolBridge(c, info, types.RelayFormatOpenAIResponses)
	require.NotNil(t, relayBridge)

	writeNativeChatAnswer(t, c, info, nativeChatStream, true)
	require.True(t, info.StreamStatus.DeliveredTerminal(),
		"the adaptor must have recorded the frame that ended the answer")

	// A frame the adaptor never finished: no blank-line terminator, so it stays
	// in the buffer until finish.
	_, err := c.Writer.Write([]byte(`data: {"id":"chatcmpl_1","object":"chat.completion.chunk","model":"Qwen/Qwen3-8B","choices":[{"index":0,"delta":{"content":"lost"}}]}`))
	require.NoError(t, err)

	apiErr := relayBridge.Restore()

	require.True(t, refusing.armed, "the tail must have been refused by the client's connection")
	assert.Nil(t, apiErr,
		"an answer the client already read is settled as delivered, not refunded")
}

// setupBridgeBillingDB gives the package a migrated in-memory database for the
// lanes that settle a real billing session, and restores the global state the
// test changed on the way out.
func setupBridgeBillingDB(t *testing.T) *gorm.DB {
	t.Helper()
	previousDB, previousLogDB := model.DB, model.LOG_DB
	previousMainType, previousLogType := common.MainDatabaseType(), common.LogDatabaseType()
	previousBatch, previousLogging := common.BatchUpdateEnabled, common.LogConsumeEnabled
	database, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := database.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	require.NoError(t, database.AutoMigrate(&model.User{}, &model.Token{}, &model.Log{}, &model.Channel{}))
	model.DB, model.LOG_DB = database, database
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	common.BatchUpdateEnabled, common.LogConsumeEnabled = false, false
	t.Cleanup(func() {
		model.DB, model.LOG_DB = previousDB, previousLogDB
		common.SetDatabaseTypes(previousMainType, previousLogType)
		common.BatchUpdateEnabled, common.LogConsumeEnabled = previousBatch, previousLogging
		require.NoError(t, sqlDB.Close())
	})
	return database
}

// TestBridgedHandlersReportTheAnswerTheClientNeverRead drives the three handlers
// whose bridged attempt writes a buffered answer: Gemini bridged onto a chat
// adaptor, Responses bridged onto a chat adaptor, and Claude bridged onto one.
// The fourth caller, the bridged chat round, is covered by
// TestTextHelperBridgedRoundReportsTheAnswerTheClientNeverRead.
func TestBridgedHandlersReportTheAnswerTheClientNeverRead(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previousBatch, previousLog := common.BatchUpdateEnabled, common.LogConsumeEnabled
	common.BatchUpdateEnabled, common.LogConsumeEnabled = true, false
	t.Cleanup(func() { common.BatchUpdateEnabled, common.LogConsumeEnabled = previousBatch, previousLog })

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, nativeChatResponse)
	}))
	defer server.Close()

	entries := []struct {
		name        string
		channelType int
		path        string
		model       string
		request     dto.Request
		relay       func(*gin.Context, *relaycommon.RelayInfo) *types.NewAPIError
	}{
		{
			name:        "gemini on moonshot",
			channelType: constant.ChannelTypeMoonshot,
			path:        "/v1beta/models/" + bridgeModel + ":generateContent",
			model:       bridgeModel,
			request: &dto.GeminiChatRequest{
				Contents: []dto.GeminiChatContent{{Role: "user", Parts: []dto.GeminiPart{{Text: "ping"}}}},
			},
			relay: GeminiHelper,
		},
		{
			name:        "responses on siliconflow",
			channelType: constant.ChannelTypeSiliconFlow,
			path:        "/v1/responses",
			model:       bridgeModel,
			request:     &dto.OpenAIResponsesRequest{Model: bridgeModel, Input: []byte(`"ping"`)},
			relay:       ResponsesHelper,
		},
		{
			name:        "claude on xai",
			channelType: constant.ChannelTypeXai,
			path:        "/v1/messages",
			model:       "grok-4",
			request: &dto.ClaudeRequest{
				Model:    "grok-4",
				Messages: []dto.ClaudeMessage{{Role: "user", Content: "ping"}},
			},
			relay: ClaudeHelper,
		},
	}

	for _, entry := range entries {
		t.Run(entry.name, func(t *testing.T) {
			recorder, c, info := bridgedHandlerContext(t, entry.channelType, entry.path, entry.model, server.URL, entry.request)
			// The client's connection refuses the body the handler sends it.
			c.Writer = &bridgeDeadConnectionWriter{ResponseWriter: c.Writer}

			apiErr := entry.relay(c, info)

			require.NotNil(t, apiErr,
				"an answer the client never read must not settle as delivered")
			assert.Equal(t, types.ErrorCodeBadResponse, apiErr.GetErrorCode())
			assert.True(t, types.IsSkipRetryError(apiErr),
				"the bytes the client never read must not be re-sent")
			assert.Zero(t, recorder.Body.Len(), "nothing reached the client")
		})
	}
}

// TestTextHelperBridgedRoundReportsTheAnswerTheClientNeverRead covers the fourth
// caller. legacyAccepts refuses every inbound protocol on a Codex channel, so a
// chat request is routed through textRequestViaResponses and never reaches the
// bridge. A /v1/completions request is not that mode: the bridge converts it
// into the Responses body the Codex adaptor speaks, and textRound.run's deferred
// restore is the only place that sees the refused answer.
func TestTextHelperBridgedRoundReportsTheAnswerTheClientNeverRead(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previousBatch, previousLog := common.BatchUpdateEnabled, common.LogConsumeEnabled
	common.BatchUpdateEnabled, common.LogConsumeEnabled = true, false
	t.Cleanup(func() { common.BatchUpdateEnabled, common.LogConsumeEnabled = previousBatch, previousLog })

	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/backend-api/codex/responses" {
			http.Error(writer, "unexpected upstream path", http.StatusBadRequest)
			return
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(writer, `{"id":"resp_1","object":"response","status":"completed","output":[{"type":"message","id":"m","role":"assistant","status":"completed","content":[{"type":"output_text","text":"hi","annotations":[]}]}],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}`)
	}))
	defer upstream.Close()

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/completions", nil)
	common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeCodex)
	common.SetContextKey(c, constant.ContextKeyChannelId, 1)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, upstream.URL)
	common.SetContextKey(c, constant.ContextKeyChannelKey, `{"access_token":"fixture-token","account_id":"fixture-account"}`)
	common.SetContextKey(c, constant.ContextKeyOriginalModel, "gpt-6.2-sol")

	request := &dto.GeneralOpenAIRequest{Model: "gpt-6.2-sol", Messages: []dto.Message{{Role: "user", Content: "hello"}}}
	info := relaycommon.GenRelayInfoOpenAI(c, request)
	info.RelayMode = relayconstant.RelayModeCompletions
	info.RelayFormat = types.RelayFormatOpenAI
	info.StreamStatus = relaycommon.NewStreamStatus()
	c.Writer = &bridgeDeadConnectionWriter{ResponseWriter: c.Writer}

	apiErr := TextHelper(c, info)

	require.NotNil(t, apiErr,
		"an answer the client never read must not settle as delivered")
	assert.Equal(t, types.ErrorCodeBadResponse, apiErr.GetErrorCode())
	assert.True(t, types.IsSkipRetryError(apiErr),
		"the bytes the client never read must not be re-sent")
	assert.Zero(t, recorder.Body.Len(), "nothing reached the client")
}

// The ledgers a bridged attempt reserves from.
//
// The reservation is 6, which both ledgers lose at pre-consume. The fixture
// upstream reports 3 prompt + 2 completion tokens, which the price snapshot below
// prices at (3 + 2 * 1) * 1 * 1 = 5, so a settlement refunds the 1 not used and
// leaves both ledgers at 995/795. A refund of a session that was never settled
// restores them fully to 1000/800. The assertions below read the two apart.
const (
	bridgeBillingUserQuota  = 1000
	bridgeBillingTokenQuota = 800
	bridgeBillingPreConsume = 6
)

// bridgeBillingPriceData is the snapshot the controller installs before the
// handler runs. Both token classes are priced at ratio 1, so the charge is the
// token count and nothing depends on the live price sheet.
func bridgeBillingPriceData() hosttypes.PriceData {
	return hosttypes.PriceData{
		ModelRatio:      1,
		CompletionRatio: 1,
		GroupRatioInfo:  hosttypes.GroupRatioInfo{GroupRatio: 1},
	}
}

// seedBridgeBilling creates the user and token a bridged attempt bills against.
func seedBridgeBilling(t *testing.T, database *gorm.DB, userID int) {
	t.Helper()
	require.NoError(t, database.Create(&model.User{
		Id:       userID,
		Username: fmt.Sprintf("bridge-billing-%d", userID),
		Password: "unused-password-hash",
		Status:   common.UserStatusEnabled,
		Group:    "default",
		Quota:    bridgeBillingUserQuota,
		AffCode:  fmt.Sprintf("bridge-billing-aff-%d", userID),
	}).Error)
	require.NoError(t, database.Create(&model.Token{
		Id:          userID + 1,
		UserId:      userID,
		Key:         fmt.Sprintf("bridge-billing-token-%d", userID),
		Name:        "bridge-billing-token",
		Status:      common.TokenStatusEnabled,
		RemainQuota: bridgeBillingTokenQuota,
	}).Error)
	require.NoError(t, database.Create(&model.Channel{
		Id:   1,
		Type: constant.ChannelTypeMoonshot,
		Key:  "fixture-key",
		Name: "bridge-billing-channel",
	}).Error)
}

// bridgeBillingQuotas reads the wallet and the token back from their rows.
func bridgeBillingQuotas(t *testing.T, database *gorm.DB, userID int) (int, int) {
	t.Helper()
	var user model.User
	require.NoError(t, database.Select("quota").Where("id = ?", userID).First(&user).Error)
	var token model.Token
	require.NoError(t, database.Select("remain_quota").Where("id = ?", userID+1).First(&token).Error)
	return user.Quota, token.RemainQuota
}

// bridgeBillingLane is one caller that settles a bridged answer, with the setup
// its own entry point needs: a Gemini, Responses or Claude body, or a Chat
// completion request the text round converts into the Responses body a Codex
// channel speaks.
type bridgeBillingLane struct {
	name string
	// relay is the handler the controller calls.
	relay func(*gin.Context, *relaycommon.RelayInfo) *types.NewAPIError
	// prepare builds the attempt's context, with the billing identity already on
	// the context so the relay info carries it.
	prepare func(t *testing.T, gateway string, userID int) (*httptest.ResponseRecorder, *gin.Context, *relaycommon.RelayInfo)
	// settledQuota is what the lane's fixture usage charges at the price snapshot
	// below.
	settledQuota int
	// nativeFormat is the format the lane's channel speaks, which the bridged
	// body is converted into. The handler appends it to the conversion chain
	// before it settles, so the early restore cannot move what the attempt is
	// billed as.
	nativeFormat types.RelayFormat
}

// bridgeBillingLanes returns the four callers that settle a bridged answer. All
// of them answer from the same chat body, so each lane's fixture usage settles
// at the same quota, 5.
func bridgeBillingLanes() []bridgeBillingLane {
	identity := func(c *gin.Context, userID int, token *relaycommon.RelayInfo) {
		common.SetContextKey(c, constant.ContextKeyUserId, userID)
		common.SetContextKey(c, constant.ContextKeyTokenId, userID+1)
		common.SetContextKey(c, constant.ContextKeyTokenKey, fmt.Sprintf("bridge-billing-token-%d", userID))
		token.UserId, token.TokenId, token.TokenKey = userID, userID+1, fmt.Sprintf("bridge-billing-token-%d", userID)
	}
	return []bridgeBillingLane{
		{
			name:         "gemini on moonshot",
			relay:        GeminiHelper,
			settledQuota: 5,
			nativeFormat: types.RelayFormatOpenAI,
			prepare: func(t *testing.T, gateway string, userID int) (*httptest.ResponseRecorder, *gin.Context, *relaycommon.RelayInfo) {
				recorder, c, info := bridgedHandlerContext(t, constant.ChannelTypeMoonshot,
					"/v1beta/models/"+bridgeModel+":generateContent", bridgeModel, gateway,
					&dto.GeminiChatRequest{Contents: []dto.GeminiChatContent{{Role: "user", Parts: []dto.GeminiPart{{Text: "ping"}}}}})
				identity(c, userID, info)
				return recorder, c, info
			},
		},
		{
			name:         "responses on siliconflow",
			relay:        ResponsesHelper,
			settledQuota: 5,
			nativeFormat: types.RelayFormatOpenAI,
			prepare: func(t *testing.T, gateway string, userID int) (*httptest.ResponseRecorder, *gin.Context, *relaycommon.RelayInfo) {
				recorder, c, info := bridgedHandlerContext(t, constant.ChannelTypeSiliconFlow,
					"/v1/responses", bridgeModel, gateway,
					&dto.OpenAIResponsesRequest{Model: bridgeModel, Input: []byte(`"ping"`)})
				identity(c, userID, info)
				return recorder, c, info
			},
		},
		{
			name:         "claude on xai",
			relay:        ClaudeHelper,
			settledQuota: 5,
			nativeFormat: types.RelayFormatOpenAI,
			prepare: func(t *testing.T, gateway string, userID int) (*httptest.ResponseRecorder, *gin.Context, *relaycommon.RelayInfo) {
				recorder, c, info := bridgedHandlerContext(t, constant.ChannelTypeXai,
					"/v1/messages", "grok-4", gateway,
					&dto.ClaudeRequest{Model: "grok-4", Messages: []dto.ClaudeMessage{{Role: "user", Content: "ping"}}})
				identity(c, userID, info)
				return recorder, c, info
			},
		},
		{
			name:         "chat completion bridged onto codex responses",
			relay:        TextHelper,
			settledQuota: 5,
			nativeFormat: types.RelayFormatOpenAIResponses,
			prepare: func(t *testing.T, gateway string, userID int) (*httptest.ResponseRecorder, *gin.Context, *relaycommon.RelayInfo) {
				recorder := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(recorder)
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/completions", nil)
				c.Request.Header.Set("Content-Type", "application/json")
				common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeCodex)
				common.SetContextKey(c, constant.ContextKeyChannelId, 1)
				common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, gateway)
				common.SetContextKey(c, constant.ContextKeyChannelKey, `{"access_token":"fixture-token","account_id":"fixture-account"}`)
				common.SetContextKey(c, constant.ContextKeyOriginalModel, "gpt-6.2-sol")
				common.SetContextKey(c, constant.ContextKeyUserId, userID)
				common.SetContextKey(c, constant.ContextKeyTokenId, userID+1)
				common.SetContextKey(c, constant.ContextKeyTokenKey, fmt.Sprintf("bridge-billing-token-%d", userID))

				request := &dto.GeneralOpenAIRequest{Model: "gpt-6.2-sol", Messages: []dto.Message{{Role: "user", Content: "hello"}}}
				info := relaycommon.GenRelayInfoOpenAI(c, request)
				info.RelayMode = relayconstant.RelayModeCompletions
				info.RelayFormat = types.RelayFormatOpenAI
				info.StreamStatus = relaycommon.NewStreamStatus()
				info.UserId, info.TokenId, info.TokenKey = userID, userID+1, fmt.Sprintf("bridge-billing-token-%d", userID)
				return recorder, c, info
			},
		},
	}
}

// startBridgeBilling reserves the lane's quota through a real BillingSession and
// returns the two ledgers it reserved from. The reservation is the evidence the
// rest of the test reads: a trust bypass would reserve nothing, and a test that
// reserves nothing cannot tell a charge from a refund.
func startBridgeBilling(t *testing.T, c *gin.Context, info *relaycommon.RelayInfo, database *gorm.DB, userID int) {
	t.Helper()
	// The user's quota starts above the reminder threshold and the charge
	// leaves it below, so the default would send a low-quota notice. The lane
	// opts out on the user: the notice goroutine outlives the lane's cleanup,
	// which restores the package-wide Redis flag while no client is configured.
	quotaWarningDisabled := false
	info.UserSetting = dto.UserSetting{
		BillingPreference:   "wallet_only",
		QuotaWarningEnabled: &quotaWarningDisabled,
	}
	info.ForcePreConsume = true
	info.PriceData = bridgeBillingPriceData()
	info.StartTime = time.Now()
	require.Nil(t, service.PreConsumeBilling(c, bridgeBillingPreConsume, info),
		"the wallet and the token both hold the reservation")
	require.NotNil(t, info.Billing, "the lane must bill through a session")
	wallet, token := bridgeBillingQuotas(t, database, userID)
	require.Equal(t, bridgeBillingUserQuota-bridgeBillingPreConsume, wallet)
	require.Equal(t, bridgeBillingTokenQuota-bridgeBillingPreConsume, token)
}

// bridgeBillingUpstream answers every lane's request from the same chat body.
// A Codex channel folds the Responses event stream itself, and the frame ending
// the answer carries the usage the settle path reads; a body with no such frame
// folds into an answer with no usage and nothing is charged. The media type
// stays JSON so the adaptor takes its buffered fold rather than the streaming
// handler.
func bridgeBillingUpstream() *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/backend-api/codex/responses" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, "data: "+
				`{"type":"response.completed","response":{"id":"resp_1","status":"completed","model":"gpt-6.2-sol","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}],"usage":{"input_tokens":3,"output_tokens":2,"total_tokens":5}}}`+
				"\n\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, nativeChatResponse)
	}))
}

// TestBridgedHandlersRefundTheAnswerTheClientNeverRead pins the billing outcome
// of the reporting, for all four callers: the handler returns the delivery
// error, the session is still refundable (so the settlement did not run), the
// controller's RefundFailedRequestBilling runs, and both ledgers are whole
// again.
//
// A settlement that runs before the restore is invisible in the returned error —
// which is how the three handlers used to bill a request that delivered nothing —
// but it is visible here: the session would already be settled, and the refund
// would leave the ledgers charged.
func TestBridgedHandlersRefundTheAnswerTheClientNeverRead(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service.InitHttpClient()

	upstream := bridgeBillingUpstream()
	defer upstream.Close()

	for index, lane := range bridgeBillingLanes() {
		t.Run(lane.name, func(t *testing.T) {
			database := setupBridgeBillingDB(t)
			userID := 5001 + index
			seedBridgeBilling(t, database, userID)
			recorder, c, info := lane.prepare(t, upstream.URL, userID)
			startBridgeBilling(t, c, info, database, userID)
			// The client's connection refuses the body the handler sends it.
			c.Writer = &bridgeDeadConnectionWriter{ResponseWriter: c.Writer}

			apiErr := lane.relay(c, info)

			require.NotNil(t, apiErr, "an answer the client never read must not settle as delivered")
			assert.Equal(t, types.ErrorCodeBadResponse, apiErr.GetErrorCode())
			assert.True(t, types.IsSkipRetryError(apiErr),
				"the bytes the client never read must not be re-sent")
			// The handler calls the restore before it settles, so info.RelayFormat
			// is back to the inbound protocol by now. The billed format reads the
			// conversion chain, whose last entry the bridged body appended, and it
			// must still name what this channel speaks.
			assert.Equal(t, lane.nativeFormat, info.GetFinalRequestRelayFormat(),
				"the early restore must not change the format the attempt is billed as")
			assert.True(t, info.Billing.NeedsRefund(),
				"the delivered-nothing answer must leave the reservation refundable, not settle it")

			// What the handler returns is handed to controller/relay.go's refund.
			RefundFailedRequestBilling(c, info, apiErr)
			_, finished := model.WaitDetachedQuotaWork(5 * time.Second)
			require.True(t, finished)

			assert.Zero(t, recorder.Body.Len(), "nothing reached the client")
			assert.False(t, info.Billing.NeedsRefund(), "the refund must have claimed the reservation")
			wallet, token := bridgeBillingQuotas(t, database, userID)
			assert.Equal(t, bridgeBillingUserQuota, wallet,
				"the wallet must be refunded, not charged for an answer the client never read")
			assert.Equal(t, bridgeBillingTokenQuota, token,
				"the token must be refunded, not charged for an answer the client never read")
		})
	}
}

// bridgeSearchPreviewModel is a Responses model the price sheet surcharges for
// web_search_preview when the request was not placed in Responses mode.
const bridgeSearchPreviewModel = "gpt-4o-search-preview"

// bridgeSearchPreviewSurcharge is what one web_search_preview call costs at the
// fixture price sheet: 25 USD/1K × QuotaPerUnit, with every ratio at 1.
const bridgeSearchPreviewSurcharge = 25 * 500

// startSearchPreviewBilling reserves the same 6 as every other lane, at the
// price snapshot below, for the model the surcharge hangs off.
func startSearchPreviewBilling(t *testing.T, c *gin.Context, info *relaycommon.RelayInfo, database *gorm.DB, userID int) {
	t.Helper()
	quotaWarningDisabled := false
	info.UserSetting = dto.UserSetting{
		BillingPreference:   "wallet_only",
		QuotaWarningEnabled: &quotaWarningDisabled,
	}
	info.ForcePreConsume = true
	info.PriceData = bridgeBillingPriceData()
	info.StartTime = time.Now()
	require.Nil(t, service.PreConsumeBilling(c, bridgeBillingPreConsume, info),
		"the wallet and the token both hold the reservation")
	require.NotNil(t, info.Billing, "the lane must bill through a session")
}

// bridgeSearchPreviewUpstream answers a Responses request and a chat request
// from the same chat body, so the two lanes see the same upstream tokens.
func bridgeSearchPreviewUpstream() *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, nativeChatResponse)
	}))
}

// TestBridgedResponsesChargesTheSameSurchargeAsANativeChatCall pins what a
// bridged Responses request costs. The price sheet charges one
// web_search_preview call when the model name ends in "search-preview" and the
// relay mode is not Responses (service/text_quota.go's surcharge branch). A
// Responses request bridged onto a chat-only channel is attempted in the chat
// mode, exactly as the same call placed natively in chat, so the two must bill
// the same amount. An early restore that put the inbound Responses mode back
// before settlement would silently stop charging the surcharge.
func TestBridgedResponsesChargesTheSameSurchargeAsANativeChatCall(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service.InitHttpClient()

	upstream := bridgeSearchPreviewUpstream()
	defer upstream.Close()

	settled := map[string]int{}
	for index, lane := range []struct {
		name    string
		prepare func(t *testing.T, gateway string, userID int) (*httptest.ResponseRecorder, *gin.Context, *relaycommon.RelayInfo)
		relay   func(*gin.Context, *relaycommon.RelayInfo) *types.NewAPIError
	}{
		{
			name: "responses bridged onto a chat channel",
			prepare: func(t *testing.T, gateway string, userID int) (*httptest.ResponseRecorder, *gin.Context, *relaycommon.RelayInfo) {
				recorder, c, info := bridgedHandlerContext(t, constant.ChannelTypeSiliconFlow,
					"/v1/responses", bridgeSearchPreviewModel, gateway,
					&dto.OpenAIResponsesRequest{Model: bridgeSearchPreviewModel, Input: []byte(`"ping"`)})
				common.SetContextKey(c, constant.ContextKeyUserId, userID)
				common.SetContextKey(c, constant.ContextKeyTokenId, userID+1)
				common.SetContextKey(c, constant.ContextKeyTokenKey, fmt.Sprintf("bridge-billing-token-%d", userID))
				info.UserId, info.TokenId, info.TokenKey = userID, userID+1, fmt.Sprintf("bridge-billing-token-%d", userID)
				return recorder, c, info
			},
			relay: ResponsesHelper,
		},
		{
			name: "the same call placed natively in chat",
			prepare: func(t *testing.T, gateway string, userID int) (*httptest.ResponseRecorder, *gin.Context, *relaycommon.RelayInfo) {
				recorder := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(recorder)
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
				c.Request.Header.Set("Content-Type", "application/json")
				common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeSiliconFlow)
				common.SetContextKey(c, constant.ContextKeyChannelId, 1)
				common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, gateway)
				common.SetContextKey(c, constant.ContextKeyChannelKey, "fixture-key")
				common.SetContextKey(c, constant.ContextKeyOriginalModel, bridgeSearchPreviewModel)
				common.SetContextKey(c, constant.ContextKeyUserId, userID)
				common.SetContextKey(c, constant.ContextKeyTokenId, userID+1)
				common.SetContextKey(c, constant.ContextKeyTokenKey, fmt.Sprintf("bridge-billing-token-%d", userID))
				request := &dto.GeneralOpenAIRequest{Model: bridgeSearchPreviewModel, Messages: []dto.Message{{Role: "user", Content: "ping"}}}
				info := relaycommon.GenRelayInfoOpenAI(c, request)
				info.UserId, info.TokenId, info.TokenKey = userID, userID+1, fmt.Sprintf("bridge-billing-token-%d", userID)
				return recorder, c, info
			},
			relay: TextHelper,
		},
	} {
		t.Run(lane.name, func(t *testing.T) {
			database := setupBridgeBillingDB(t)
			userID := 7101 + index
			seedBridgeBilling(t, database, userID)
			recorder, c, info := lane.prepare(t, upstream.URL, userID)
			startSearchPreviewBilling(t, c, info, database, userID)

			apiErr := lane.relay(c, info)

			require.Nil(t, apiErr, "the client read the whole answer")
			assert.NotZero(t, recorder.Body.Len(), "the client received the answer")
			wallet, _ := bridgeBillingQuotas(t, database, userID)
			settled[lane.name] = bridgeBillingUserQuota - wallet
			t.Logf("%s charged %d quota", lane.name, settled[lane.name])
		})
	}

	// The chat body reports 3 prompt + 2 completion tokens, 5 at ratio 1, plus
	// the 25/1K web_search_preview surcharge both lanes must carry.
	const expected = 5 + bridgeSearchPreviewSurcharge
	assert.Equal(t, expected, settled["responses bridged onto a chat channel"],
		"the bridged Responses call must carry the same surcharge as the chat call")
	assert.Equal(t, settled["the same call placed natively in chat"],
		settled["responses bridged onto a chat channel"],
		"the bridged call and the native chat call must cost the same")
}

// TestBridgedHandlersChargeADeliveredAnswer is the control for the test above:
// the same four lanes with a client that reads the answer settle the session and
// leave both ledgers charged, so a ledger that comes back whole above means the
// refund ran rather than that the reservation never happened.
func TestBridgedHandlersChargeADeliveredAnswer(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service.InitHttpClient()

	upstream := bridgeBillingUpstream()
	defer upstream.Close()

	for index, lane := range bridgeBillingLanes() {
		t.Run(lane.name, func(t *testing.T) {
			database := setupBridgeBillingDB(t)
			userID := 6101 + index
			seedBridgeBilling(t, database, userID)
			recorder, c, info := lane.prepare(t, upstream.URL, userID)
			startBridgeBilling(t, c, info, database, userID)

			apiErr := lane.relay(c, info)

			require.Nil(t, apiErr, "the client read the whole answer")
			assert.NotZero(t, recorder.Body.Len(), "the client received the answer")
			assert.False(t, info.Billing.NeedsRefund(),
				"a delivered answer settles the session, so nothing is left to refund")
			wallet, token := bridgeBillingQuotas(t, database, userID)
			assert.Equal(t, bridgeBillingUserQuota-lane.settledQuota, wallet,
				"a delivered answer is charged the settled quota")
			assert.Equal(t, bridgeBillingTokenQuota-lane.settledQuota, token,
				"a delivered answer is charged the settled quota")
		})
	}
}

// The Codex lane is the one channel whose native format is Responses, so it is
// the only place where the relay's own truncation lane and this bridge meet: the
// bridge converts Responses into the client's protocol while the adaptor's
// Responses handler runs inside it. The fixtures below drive that lane end to end
// through the real Codex adaptor.

const codexStreamOpened = `event: response.created` + "\n" +
	`data: {"type":"response.created","response":{"id":"resp_1","status":"in_progress","model":"gpt-5-codex","output":[]}}` + "\n\n" +
	`event: response.output_text.delta` + "\n" +
	`data: {"type":"response.output_text.delta","item_id":"item_1","output_index":0,"content_index":0,"delta":"ok"}` + "\n\n"

const codexStreamCompleted = `event: response.completed` + "\n" +
	`data: {"type":"response.completed","response":{"id":"resp_1","status":"completed","model":"gpt-5-codex","output":[{"type":"message","id":"item_1","role":"assistant","status":"completed","content":[{"type":"output_text","text":"ok"}]}],"usage":{"input_tokens":3,"output_tokens":1,"total_tokens":4}}}` + "\n\n"

const codexStreamFailed = `event: response.failed` + "\n" +
	`data: {"type":"response.failed","response":{"id":"resp_1","status":"failed","error":{"code":"server_error","type":"server_error","message":"boom"}}}` + "\n\n"

// writeCodexAnswer writes a Responses stream through the real Codex adaptor, the
// handler a bridged Codex attempt dispatches once the bridge switched the attempt
// to the channel's native format.
func writeCodexAnswer(t *testing.T, c *gin.Context, info *relaycommon.RelayInfo, body string) {
	t.Helper()
	info.IsStream = true
	httpResponse := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
	_, apiErr := (&codex.Adaptor{}).DoResponse(c, httpResponse, info)
	require.Nil(t, apiErr)
}

// TestProtocolBridgeFailsACodexStreamTheUpstreamDidNotFinish covers the lane
// where the relay's truncation lane and this bridge overlap: a Codex channel
// serving a Chat, Claude or Gemini client. A cut Responses stream makes the
// adaptor write response.failed into the bridge, the converter rejects that
// event, and the rejected frame used to leave the conclusion set: the client read
// the inbound protocol's success terminal for an answer the status had already
// recorded as failed. A failure is not a conclusion the converter may carry, so
// each inbound must read its own failure frame instead.
func TestProtocolBridgeFailsACodexStreamTheUpstreamDidNotFinish(t *testing.T) {
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })

	for _, tc := range []struct {
		name    string
		inbound types.RelayFormat
		stream  string
		// fabricated lists the frames a completed answer leaves behind. None of
		// them may reach the client for a stream that did not finish.
		fabricated []string
		// failureFrame is the frame this inbound defines for a stream that failed
		// after its first byte. Gemini has none: a client that already read
		// candidates cannot be told, so only the outcome carries the failure.
		failureFrame string
		answerDelta  string
	}{
		{
			name:         "openai cut short",
			inbound:      types.RelayFormatOpenAI,
			stream:       codexStreamOpened,
			fabricated:   []string{`"finish_reason":"stop"`, "data: [DONE]"},
			failureFrame: `"error":{`,
			answerDelta:  `"content":"ok"`,
		},
		{
			name:         "openai failed terminal",
			inbound:      types.RelayFormatOpenAI,
			stream:       codexStreamOpened + codexStreamFailed,
			fabricated:   []string{`"finish_reason":"stop"`, "data: [DONE]"},
			failureFrame: `"error":{`,
			answerDelta:  `"content":"ok"`,
		},
		{
			name:         "claude cut short",
			inbound:      types.RelayFormatClaude,
			stream:       codexStreamOpened,
			fabricated:   []string{"event: message_stop", `"stop_reason":"end_turn"`},
			failureFrame: "event: error",
			answerDelta:  `"text":"ok"`,
		},
		{
			name:         "claude failed terminal",
			inbound:      types.RelayFormatClaude,
			stream:       codexStreamOpened + codexStreamFailed,
			fabricated:   []string{"event: message_stop", `"stop_reason":"end_turn"`},
			failureFrame: "event: error",
			answerDelta:  `"text":"ok"`,
		},
		{
			name:        "gemini cut short",
			inbound:     types.RelayFormatGemini,
			stream:      codexStreamOpened,
			fabricated:  []string{`"finishReason":"STOP"`},
			answerDelta: `"text":"ok"`,
		},
		{
			name:        "gemini failed terminal",
			inbound:     types.RelayFormatGemini,
			stream:      codexStreamOpened + codexStreamFailed,
			fabricated:  []string{`"finishReason":"STOP"`},
			answerDelta: `"text":"ok"`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, info, recorder := bridgeTestContext(t, constant.ChannelTypeCodex, tc.inbound, "gpt-5-codex")
			info.ApiKey = `{"access_token":"test-token","account_id":"test-account"}`

			relayBridge := enterProtocolBridge(c, info, tc.inbound)
			require.NotNil(t, relayBridge, "Codex serves only Responses, so this inbound is bridged")

			writeCodexAnswer(t, c, info, tc.stream)
			require.Nil(t, relayBridge.Restore())

			body := recorder.Body.String()
			for _, fabricated := range tc.fabricated {
				assert.NotContains(t, body, fabricated,
					"the upstream never announced a completed answer, so the client must not read %s", fabricated)
			}
			assert.Contains(t, body, tc.answerDelta,
				"the delta the upstream did send must still reach the client")
			if tc.failureFrame != "" {
				assert.Contains(t, body, tc.failureFrame,
					"the client must be told the answer stopped short")
			}
			assert.True(t, info.StreamStatus.ResponseFailed(),
				"a stream that did not finish settles as failed")
		})
	}
}

// TestProtocolBridgeKeepsACodexStreamsOwnConclusion is the positive control for
// the test above: the same lane with a stream the upstream completed still emits
// exactly one success terminal, so the guard against a failure cannot be reading
// every stream as failed.
func TestProtocolBridgeKeepsACodexStreamsOwnConclusion(t *testing.T) {
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })

	for _, tc := range []struct {
		name     string
		inbound  types.RelayFormat
		terminal string
	}{
		{name: "openai", inbound: types.RelayFormatOpenAI, terminal: "data: [DONE]"},
		{name: "claude", inbound: types.RelayFormatClaude, terminal: "event: message_stop"},
		{name: "gemini", inbound: types.RelayFormatGemini, terminal: `"finishReason":"STOP"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, info, recorder := bridgeTestContext(t, constant.ChannelTypeCodex, tc.inbound, "gpt-5-codex")
			info.ApiKey = `{"access_token":"test-token","account_id":"test-account"}`

			relayBridge := enterProtocolBridge(c, info, tc.inbound)
			require.NotNil(t, relayBridge)

			writeCodexAnswer(t, c, info, codexStreamOpened+codexStreamCompleted)
			require.Nil(t, relayBridge.Restore())

			body := recorder.Body.String()
			assert.Equal(t, 1, strings.Count(body, tc.terminal),
				"a stream the upstream completed ends on its own terminal exactly once")
			assert.False(t, strings.Contains(body, "event: response.failed") ||
				strings.Contains(body, `"type":"error"`),
				"a completed answer must not read as a failure:\n%s", body)
		})
	}
}

// A failure terminal ends the stream for the client, and the bridge must treat
// it as the end of conversion too: the upstream that keeps sending after its own
// response.failed must not have those frames converted. Master reached the same
// end by accident (the converter rejected the event, the rejected write error
// stopped the adaptor's scan); the bridge drops the event on purpose, so it has
// to stop the scan on purpose as well. Otherwise the client reads a fabricated
// success terminal — a finish_reason chunk, message_stop, finishReason STOP —
// after it was already told the answer failed.
func TestProtocolBridgeStopsConvertingAfterAFailureTerminal(t *testing.T) {
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })

	const afterDelta = `event: response.output_text.delta` + "\n" +
		`data: {"type":"response.output_text.delta","item_id":"item_1","output_index":0,"content_index":0,"delta":"AFTER"}` + "\n\n"

	for _, tc := range []struct {
		name string
		// trailing is what the upstream sends after its own failure terminal.
		trailing string
		// forbidden lists frames that may only be written for a stream the
		// upstream concluded, or content it sent before the failure.
		forbidden []string
	}{
		{
			name:      "a delta after the failure",
			trailing:  afterDelta,
			forbidden: []string{"AFTER"},
		},
		{
			name:     "a success terminal after the failure",
			trailing: codexStreamCompleted,
			forbidden: []string{
				`"finish_reason":"stop"`, "data: [DONE]",
				"event: message_stop", `"stop_reason":"end_turn"`,
				`"finishReason":"STOP"`,
			},
		},
	} {
		for _, inbound := range []types.RelayFormat{
			types.RelayFormatOpenAI,
			types.RelayFormatClaude,
			types.RelayFormatGemini,
		} {
			t.Run(tc.name+"/"+string(inbound), func(t *testing.T) {
				c, info, recorder := bridgeTestContext(t, constant.ChannelTypeCodex, inbound, "gpt-5-codex")
				info.ApiKey = `{"access_token":"test-token","account_id":"test-account"}`

				relayBridge := enterProtocolBridge(c, info, inbound)
				require.NotNil(t, relayBridge)

				writeCodexAnswer(t, c, info, codexStreamOpened+codexStreamFailed+tc.trailing)
				require.Nil(t, relayBridge.Restore())

				body := recorder.Body.String()
				for _, forbidden := range tc.forbidden {
					assert.NotContains(t, body,
						forbidden,
						"the upstream announced the failure, so the client must not read %s", forbidden)
				}
				failure := bridgeFailureFrameFor(inbound)
				if failure != "" {
					// Gemini defines no failure frame, so there is no frame to
					// order: its stream is held by the forbidden list and the
					// outcome instead. Comparing the last frame with "" would
					// pass for any body and check nothing.
					frames := nonEmptySSEFrames(body)
					require.NotEmpty(t, frames)
					assert.Contains(t, frames[len(frames)-1], failure,
						"the failure frame is the last thing the client reads:\n%s", body)
				}
				assert.True(t, info.StreamStatus.ResponseFailed(),
					"the stream settles as failed")
			})
		}
	}
}

// bridgeFailureFrameFor is the frame each inbound protocol defines for a stream
// that failed after its first byte. Gemini has none: its streams record the
// failure and write no frame, so the last frame the client reads is the candidate
// the upstream sent before it failed.
func bridgeFailureFrameFor(inbound types.RelayFormat) string {
	switch inbound {
	case types.RelayFormatOpenAIResponses:
		return "event: response.failed"
	case types.RelayFormatClaude:
		return "event: error"
	case types.RelayFormatOpenAI:
		return `"type":"server_error"`
	}
	return ""
}

// nonEmptySSEFrames splits a client body into the frames a reader receives, so a
// test can name the frame the stream ends on.
func nonEmptySSEFrames(body string) []string {
	var frames []string
	for _, frame := range strings.Split(body, "\n\n") {
		if strings.TrimSpace(frame) == "" {
			continue
		}
		frames = append(frames, frame)
	}
	return frames
}

// TestProtocolBridgeStopsConvertingAfterTheDoneMarker covers the same rule on
// the chat lane, where the marker itself ends the stream. A frame that carries
// the marker and another payload after it is a shape the decoder accepts (it
// reads every data line of a frame), so the payload after the marker must be
// dropped like any other frame that follows the bridge's terminal.
func TestProtocolBridgeStopsConvertingAfterTheDoneMarker(t *testing.T) {
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })

	c, info, recorder := bridgeTestContext(t, constant.ChannelTypeSiliconFlow, types.RelayFormatOpenAIResponses, bridgeModel)
	info.StreamStatus = relaycommon.NewStreamStatus()

	relayBridge := enterProtocolBridge(c, info, types.RelayFormatOpenAIResponses)
	require.NotNil(t, relayBridge)

	// One frame: the terminal chunk, the marker, then a delta the client must
	// never read.
	const afterDone = `data: {"id":"chatcmpl_1","object":"chat.completion.chunk","model":"Qwen/Qwen3-8B","choices":[{"index":0,"delta":{"content":"AFTER"}}]}` + "\n"
	stream := `data: {"id":"chatcmpl_1","object":"chat.completion.chunk","model":"Qwen/Qwen3-8B","choices":[{"index":0,"delta":{"content":"ok"},"finish_reason":"stop"}]}` + "\n" +
		"data: [DONE]\n" + afterDone + "\n"

	c.Writer.Header().Set("Content-Type", "text/event-stream")
	_, err := c.Writer.Write([]byte(stream))
	require.NoError(t, err, "the bridge buffers the stream, so the adaptor's write succeeds")

	require.Nil(t, relayBridge.Restore())

	body := recorder.Body.String()
	assert.NotContains(t, body, "AFTER",
		"the marker ended the stream, so nothing after it reaches the client:\n%s", body)
	assert.Equal(t, 1, strings.Count(body, "event: response.completed"),
		"the stream still ends on its own terminal exactly once")
}

// TestProtocolBridgeStopsConvertingAfterAFailureTerminalInOneFrame puts the
// failure terminal and the payload after it in the same SSE frame. Every other
// fixture writes them as two frames, so only the frame-level guard at the top of
// convertFrame is exercised there; a payload that follows the failure inside one
// frame is stopped by the failure branch returning from the frame, and nothing
// else. Splitting the frame is exactly the refactor that would restore the
// trailing-content leak with a green suite.
func TestProtocolBridgeStopsConvertingAfterAFailureTerminalInOneFrame(t *testing.T) {
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })

	// The first frame gives the bridge something to convert, so the failure
	// frame has a stream to close; without it finalizeStream returns early and
	// the fixture would assert nothing.
	const openingDelta = `event: response.output_text.delta` + "\n" +
		`data: {"type":"response.output_text.delta","item_id":"item_1","output_index":0,"content_index":0,"delta":"ok"}` + "\n\n"
	// One frame: the failure terminal, then a delta the client must never read.
	const failedFrame = `event: response.failed` + "\n" +
		`data: {"type":"response.failed","response":{"id":"resp_1","status":"failed","error":{"code":"server_error","type":"server_error","message":"boom"}}}` + "\n" +
		`data: {"type":"response.output_text.delta","item_id":"item_1","output_index":0,"content_index":0,"delta":"AFTER"}` + "\n\n"

	for _, tc := range []struct {
		name        string
		inbound     types.RelayFormat
		answerDelta string
	}{
		{name: "openai", inbound: types.RelayFormatOpenAI, answerDelta: `"content":"ok"`},
		{name: "claude", inbound: types.RelayFormatClaude, answerDelta: `"text":"ok"`},
		{name: "gemini", inbound: types.RelayFormatGemini, answerDelta: `"text":"ok"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, info, recorder := bridgeTestContext(t, constant.ChannelTypeCodex, tc.inbound, "gpt-5-codex")
			info.StreamStatus = relaycommon.NewStreamStatus()

			relayBridge := enterProtocolBridge(c, info, tc.inbound)
			require.NotNil(t, relayBridge, "Codex serves only Responses, so this inbound is bridged")

			c.Writer.Header().Set("Content-Type", "text/event-stream")
			_, err := c.Writer.Write([]byte(openingDelta + failedFrame))
			require.NoError(t, err, "the bridge buffers the stream, so the adaptor's write succeeds")

			require.Nil(t, relayBridge.Restore())

			body := recorder.Body.String()
			assert.NotContains(t, body, "AFTER",
				"the failure terminal ended the frame, so its trailing payload never reaches the client:\n%s", body)
			assert.Contains(t, body, tc.answerDelta,
				"the delta the upstream sent before the failure must still reach the client")
			if failure := bridgeFailureFrameFor(tc.inbound); failure != "" {
				frames := nonEmptySSEFrames(body)
				require.NotEmpty(t, frames)
				assert.Contains(t, frames[len(frames)-1], failure,
					"the failure frame is the last thing the client reads:\n%s", body)
			}
			assert.True(t, info.StreamStatus.ResponseFailed(),
				"the stream settles as failed")
		})
	}
}
