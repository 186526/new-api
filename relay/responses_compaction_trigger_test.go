package relay

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/samber/lo"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const compactionTriggerModel = "gpt-4o"

const compactionTriggerSummary = "目标：修复登录超时。已改 relay/login.go:42。下一步补回归测试。"

// compactionTriggerConversation is the conversation the trigger summarizes, and
// the item the client appends to ask for the summary.
const compactionTriggerConversation = `{"role":"user","content":[{"type":"input_text","text":"帮我看下登录超时"}]}`

func compactionTriggerInput() string {
	return `[` + compactionTriggerConversation + `,{"type":"compaction_trigger"}]`
}

// compactionTriggerCompactAnswer is the compact envelope a native upstream
// returns: the readable summary, then the compaction item, under one id.
func compactionTriggerCompactAnswer() string {
	return `{"id":"resp_cmp1","object":"response.compaction","created_at":1730000000,"status":"completed","output":[` +
		`{"id":"cmp_fixture","type":"message","status":"completed","role":"user","content":[{"type":"input_text","text":"` + compactionTriggerSummary + `"}]},` +
		`{"id":"cmp_fixture","type":"compaction","encrypted_content":"` + dto.EncodeCompactionContent(compactionTriggerSummary) + `"}],` +
		`"usage":{"input_tokens":120,"output_tokens":30,"total_tokens":150}}`
}

// initCompactionTriggerBilling prices the model the trigger tests relay, the way
// a deployment's price table does: the summarization round is settled, and a
// model without a ratio is refused before the upstream is reached.
func initCompactionTriggerBilling(t *testing.T) {
	t.Helper()
	service.InitHttpClient()
	bridgeTestBilling(t)
	previousRatios := ratio_setting.ModelRatio2JSONString()
	previousTimeout := constant.StreamingTimeout
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(previousRatios))
		constant.StreamingTimeout = previousTimeout
	})
	// The summarization round must not stream, so a regression that lets it
	// stream has to fail on the assertion rather than on a scanner without a
	// timeout to tick.
	constant.StreamingTimeout = 30
	// The blob the fixtures round-trip is the one this relay writes. Pinning the
	// secret keeps that blob encrypted once the format is keyed on it, instead of
	// silently exercising the cleartext transition form.
	t.Setenv("CRYPTO_SECRET", "compaction-trigger-test-secret")
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"`+compactionTriggerModel+`":1.25}`))
}

// newCompactionTriggerContext builds the context POST /v1/responses reaches its
// handler with on an OpenAI channel. The client body is stored the way the relay
// stores it, so the validator and the passthrough body both read what the client
// sent.
func newCompactionTriggerContext(t *testing.T, upstream *compactionUpstream, clientBody string, channelType int, setting dto.ChannelSettings) (*gin.Context, *httptest.ResponseRecorder) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	c.Request.Header.Set("Content-Type", "application/json")

	storage, err := common.CreateBodyStorage([]byte(clientBody))
	require.NoError(t, err)
	t.Cleanup(func() { _ = storage.Close() })
	c.Set(common.KeyBodyStorage, storage)

	common.SetContextKey(c, constant.ContextKeyChannelType, channelType)
	common.SetContextKey(c, constant.ContextKeyChannelId, 4243)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, upstream.server.URL)
	common.SetContextKey(c, constant.ContextKeyChannelKey, "sk-fixture-key")
	common.SetContextKey(c, constant.ContextKeyOriginalModel, compactionTriggerModel)
	common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
	common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
	c.Set(string(constant.ContextKeyChannelSetting), setting)
	return c, recorder
}

// runCompactionTriggerRequest drives one /v1/responses request through the
// validator and the handler, the way the relay does.
func runCompactionTriggerRequest(t *testing.T, c *gin.Context) *relaycommon.RelayInfo {
	t.Helper()
	request, err := helper.GetAndValidateResponsesRequest(c)
	require.NoError(t, err)
	info := relaycommon.GenRelayInfoResponses(c, request)
	apiErr := ResponsesHelper(c, info)
	require.Nil(t, apiErr)
	return info
}

// compactionStreamFrame is one event of the answer's SSE body.
type compactionStreamFrame struct {
	event string
	data  map[string]any
}

// compactionStreamFrames splits an SSE body into its events. Every frame this
// relay writes ends with the blank line its data render appends.
func compactionStreamFrames(t *testing.T, body string) []compactionStreamFrame {
	t.Helper()
	var frames []compactionStreamFrame
	for _, block := range strings.Split(body, "\n\n") {
		block = strings.TrimSpace(block)
		if block == "" {
			continue
		}
		var event string
		var payload string
		for _, line := range strings.Split(block, "\n") {
			switch {
			case strings.HasPrefix(line, "event: "):
				event = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				payload = strings.TrimPrefix(line, "data: ")
			}
		}
		require.NotEmpty(t, event, "every frame names its event")
		var data map[string]any
		require.NoError(t, json.Unmarshal([]byte(payload), &data), "frame %q carries one JSON object", event)
		frames = append(frames, compactionStreamFrame{event: event, data: data})
	}
	return frames
}

// compactionOutput reads the terminal output of a Responses document or of a
// response.completed frame.
func compactionOutput(t *testing.T, response map[string]any) []map[string]any {
	t.Helper()
	raw, ok := response["output"].([]any)
	require.True(t, ok, "a response carries an output array")
	items := make([]map[string]any, 0, len(raw))
	for _, item := range raw {
		object, ok := item.(map[string]any)
		require.True(t, ok)
		items = append(items, object)
	}
	return items
}

// decodeCompactionDocument reads one non-streaming answer.
func decodeCompactionDocument(t *testing.T, recorder *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var document map[string]any
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &document))
	require.Equal(t, "response", document["object"])
	return document
}

// TestResponsesCompactionTriggerAnswersACompactionItem covers the reported
// failure: Codex appends a compaction_trigger item and reads the answer as a
// compaction answer. The trigger must summarize the conversation instead of
// being treated as a message, and must not reach the upstream.
func TestResponsesCompactionTriggerAnswersACompactionItem(t *testing.T) {
	initCompactionTriggerBilling(t)
	upstream := newCompactionUpstream(t)
	upstream.answer = compactionTriggerCompactAnswer()

	clientBody := `{"model":"` + compactionTriggerModel + `","input":` + compactionTriggerInput() + `}`
	c, recorder := newCompactionTriggerContext(t, upstream, clientBody, constant.ChannelTypeOpenAI, dto.ChannelSettings{})
	runCompactionTriggerRequest(t, c)

	require.Equal(t, http.StatusOK, recorder.Code, "the answer is a Responses document: %s", recorder.Body.String())
	require.Equal(t, 1, upstream.hits)
	assert.Equal(t, "/v1/responses/compact", upstream.path,
		"the summary comes from the channel's compact endpoint")
	assert.NotContains(t, upstream.body, "compaction_trigger",
		"the trigger asks for a summary and is never forwarded upstream")
	assert.Contains(t, upstream.body, "帮我看下登录超时",
		"the conversation it summarizes must reach the upstream")

	var document map[string]any
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &document))
	assert.Equal(t, "response", document["object"])
	assert.Equal(t, "completed", document["status"])

	output := compactionOutput(t, document)
	require.Len(t, output, 2, "the answer carries the readable message and the compaction item")
	assert.Equal(t, "message", output[0]["type"])
	assert.Equal(t, "compaction", output[1]["type"])
	assert.Equal(t, output[0]["id"], output[1]["id"], "both items share one id")

	encrypted, ok := output[1]["encrypted_content"].(string)
	require.True(t, ok)
	summary, ok := dto.DecodeCompactionContent(encrypted)
	require.True(t, ok, "the compaction item carries the summary this relay can read back")
	assert.Equal(t, compactionTriggerSummary, summary)

	assert.Equal(t, "assistant", output[0]["role"],
		"inside a response the readable half is an output message, not an input item")
	messageContent, ok := output[0]["content"].([]any)
	require.True(t, ok)
	require.Len(t, messageContent, 1)
	part, ok := messageContent[0].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "output_text", part["type"], "a response message carries output_text parts")
	assert.Equal(t, compactionTriggerSummary, part["text"])

	assert.NotContains(t, recorder.Body.String(), "compaction_trigger",
		"the trigger must not be echoed into the answer")
}

// TestResponsesCompactionTriggerStreamsTheProtocolEventOrder covers the streamed
// shape: the client reads created, then added and done for each item in output
// order, then completed. The compaction item is added with an empty
// encrypted_content and carries the summary only when it is done.
func TestResponsesCompactionTriggerStreamsTheProtocolEventOrder(t *testing.T) {
	initCompactionTriggerBilling(t)
	upstream := newCompactionUpstream(t)
	upstream.answer = compactionTriggerCompactAnswer()

	clientBody := `{"model":"` + compactionTriggerModel + `","stream":true,"input":` + compactionTriggerInput() + `}`
	c, recorder := newCompactionTriggerContext(t, upstream, clientBody, constant.ChannelTypeOpenAI, dto.ChannelSettings{})
	info := runCompactionTriggerRequest(t, c)

	assert.NotContains(t, upstream.body, "compaction_trigger",
		"the trigger must not reach the upstream")
	assert.NotContains(t, upstream.body, `"stream":true`,
		"the summarization round is read as one document even when the answer streams")

	frames := compactionStreamFrames(t, recorder.Body.String())
	events := make([]string, 0, len(frames))
	for _, frame := range frames {
		events = append(events, frame.event)
	}
	assert.Equal(t, []string{
		"response.created",
		"response.output_item.added",
		"response.output_item.done",
		"response.output_item.added",
		"response.output_item.done",
		"response.completed",
	}, events, "the client reads one added/done pair per item, in output order")

	// Every frame is numbered from zero in send order: a client rejects a stream
	// that repeats or skips a number.
	for index, frame := range frames {
		number, ok := frame.data["sequence_number"].(float64)
		require.True(t, ok, "frame %q carries a sequence_number", frame.event)
		assert.Equal(t, float64(index), number, "frame %q is numbered in send order", frame.event)
	}

	created := frames[0].data["response"].(map[string]any)
	assert.Equal(t, "in_progress", created["status"])
	assert.Equal(t, "response", created["object"])

	messageAdded := frames[1].data
	messageDone := frames[2].data
	compactionAdded := frames[3].data
	compactionDone := frames[4].data

	assert.Equal(t, float64(0), messageAdded["output_index"])
	assert.Equal(t, float64(0), messageDone["output_index"])
	assert.Equal(t, float64(1), compactionAdded["output_index"])
	assert.Equal(t, float64(1), compactionDone["output_index"])

	addedMessage := messageAdded["item"].(map[string]any)
	addedCompaction := compactionAdded["item"].(map[string]any)
	doneCompaction := compactionDone["item"].(map[string]any)
	assert.Equal(t, "message", addedMessage["type"])
	assert.Equal(t, "assistant", addedMessage["role"],
		"the streamed message is an output item of a response")
	addedContent, ok := addedMessage["content"].([]any)
	require.True(t, ok)
	assert.Empty(t, addedContent, "the added frame carries no content yet")
	doneMessage := frames[2].data["item"].(map[string]any)
	doneContent, ok := doneMessage["content"].([]any)
	require.True(t, ok)
	require.Len(t, doneContent, 1)
	donePart, ok := doneContent[0].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "output_text", donePart["type"])
	assert.Equal(t, compactionTriggerSummary, donePart["text"])
	assert.Equal(t, "compaction", addedCompaction["type"])
	assert.Equal(t, "compaction", doneCompaction["type"])
	assert.Equal(t, addedMessage["id"], addedCompaction["id"],
		"the added and done items share the id the completed output lists")
	assert.Equal(t, addedCompaction["id"], doneCompaction["id"])
	assert.Equal(t, "", addedCompaction["encrypted_content"],
		"the added frame carries no content: a client reads the summary when the item is done")
	summary, ok := dto.DecodeCompactionContent(doneCompaction["encrypted_content"].(string))
	require.True(t, ok)
	assert.Equal(t, compactionTriggerSummary, summary)

	completed := frames[5].data["response"].(map[string]any)
	assert.Equal(t, "completed", completed["status"])
	output := compactionOutput(t, completed)
	require.Len(t, output, 2)
	assert.Equal(t, "message", output[0]["type"])
	assert.Equal(t, "compaction", output[1]["type"])
	assert.Equal(t, addedCompaction["id"], output[1]["id"],
		"the completed output lists the item the client already read")
	completedSummary, ok := dto.DecodeCompactionContent(output[1]["encrypted_content"].(string))
	require.True(t, ok)
	assert.Equal(t, compactionTriggerSummary, completedSummary)

	require.NotNil(t, info.StreamStatus)
	assert.Equal(t, string(relaycommon.ResponseOutcomeCompleted), info.StreamStatus.ResponseOutcome(),
		"the stream ends on its protocol terminal")
}

// TestResponsesCompactionTriggerSummarizesThroughChat covers a channel without a
// compact endpoint: the trigger is summarized by one Chat completion, and the
// client still reads a Responses answer.
func TestResponsesCompactionTriggerSummarizesThroughChat(t *testing.T) {
	initCompactionTriggerBilling(t)
	upstream := newCompactionUpstream(t)
	upstream.answer = compactionChatAnswer()

	clientBody := `{"model":"` + compactionTriggerModel + `","input":` + compactionTriggerInput() + `}`
	c, recorder := newCompactionTriggerContext(t, upstream, clientBody, constant.ChannelTypeMistral,
		dto.ChannelSettings{ResponsesCompaction: dto.ResponsesCompactionChat})
	runCompactionTriggerRequest(t, c)

	require.Equal(t, http.StatusOK, recorder.Code, "answer: %s", recorder.Body.String())
	assert.Equal(t, "/v1/chat/completions", upstream.path,
		"the fallback summarizes through the channel's chat endpoint")
	assert.Contains(t, upstream.body, "Summarize the conversation")
	assert.Contains(t, upstream.body, "帮我看下登录超时")
	assert.NotContains(t, upstream.body, "compaction_trigger",
		"the trigger must not reach the upstream")
	assert.NotContains(t, upstream.body, `"input"`,
		"a chat upstream reads messages, not a Responses input")

	var document map[string]any
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &document))
	assert.Equal(t, "response", document["object"])
	output := compactionOutput(t, document)
	require.Len(t, output, 2)
	assert.Equal(t, "message", output[0]["type"])
	assert.Equal(t, "compaction", output[1]["type"])
	summary, ok := dto.DecodeCompactionContent(output[1]["encrypted_content"].(string))
	require.True(t, ok)
	assert.Equal(t, compactionChatSummary, summary)
}

// TestResponsesCompactionTriggerSummarizesThroughChatAtDefaultSettings covers the
// channel the chat fallback's opt-in never reached. A trigger is a compact round,
// so a channel with no compact endpoint is summarized through Chat whether or not
// its administrator set responses_compaction: master answered such a request 200,
// and a 400 here would name an endpoint the client never called.
func TestResponsesCompactionTriggerSummarizesThroughChatAtDefaultSettings(t *testing.T) {
	initCompactionTriggerBilling(t)
	upstream := newCompactionUpstream(t)
	upstream.answer = compactionChatAnswer()

	clientBody := `{"model":"` + compactionTriggerModel + `","input":` + compactionTriggerInput() + `}`
	c, recorder := newCompactionTriggerContext(t, upstream, clientBody, constant.ChannelTypeMistral, dto.ChannelSettings{})
	runCompactionTriggerRequest(t, c)

	require.Equal(t, http.StatusOK, recorder.Code, "answer: %s", recorder.Body.String())
	assert.Equal(t, "/v1/chat/completions", upstream.path,
		"a channel without a compact endpoint summarizes through its chat endpoint")
	assert.Contains(t, upstream.body, "帮我看下登录超时")
	assert.NotContains(t, upstream.body, "compaction_trigger")

	output := compactionOutput(t, decodeCompactionDocument(t, recorder))
	require.Len(t, output, 2)
	summary, ok := dto.DecodeCompactionContent(output[1]["encrypted_content"].(string))
	require.True(t, ok)
	assert.Equal(t, compactionChatSummary, summary)
}

// TestResponsesCompactionTriggerStreamsAtDefaultSettings is the streamed half of
// the same channel: the answer is still the protocol's event sequence.
func TestResponsesCompactionTriggerStreamsAtDefaultSettings(t *testing.T) {
	initCompactionTriggerBilling(t)
	upstream := newCompactionUpstream(t)
	upstream.answer = compactionChatAnswer()

	clientBody := `{"model":"` + compactionTriggerModel + `","stream":true,"input":` + compactionTriggerInput() + `}`
	c, recorder := newCompactionTriggerContext(t, upstream, clientBody, constant.ChannelTypeMistral, dto.ChannelSettings{})
	runCompactionTriggerRequest(t, c)

	assert.Equal(t, "/v1/chat/completions", upstream.path)
	frames := compactionStreamFrames(t, recorder.Body.String())
	require.NotEmpty(t, frames)
	assert.Equal(t, "response.completed", frames[len(frames)-1].event)
	output := compactionOutput(t, frames[len(frames)-1].data["response"].(map[string]any))
	require.Len(t, output, 2)
	summary, ok := dto.DecodeCompactionContent(output[1]["encrypted_content"].(string))
	require.True(t, ok)
	assert.Equal(t, compactionChatSummary, summary)
}

// TestResponsesCompactionTriggerPrefersTheReadableSummaryOverTheUpstreamBlob pins
// the tie-break when an upstream answer carries both: the readable message wins
// and the published blob is regenerated from it, so the message item and the blob
// state the same summary. Only an answer with no readable text forwards the
// upstream blob unchanged.
func TestResponsesCompactionTriggerPrefersTheReadableSummaryOverTheUpstreamBlob(t *testing.T) {
	initCompactionTriggerBilling(t)
	upstream := newCompactionUpstream(t)
	opaque := "opaque-upstream-state-that-this-relay-cannot-read"
	upstream.answer = `{"id":"resp_cmp2","object":"response.compaction","created_at":1730000000,"status":"completed","output":[` +
		`{"id":"cmp_fixture","type":"message","status":"completed","role":"user","content":[{"type":"input_text","text":"` + compactionTriggerSummary + `"}]},` +
		`{"id":"cmp_fixture","type":"compaction","encrypted_content":"` + opaque + `"}]}`

	clientBody := `{"model":"` + compactionTriggerModel + `","input":` + compactionTriggerInput() + `}`
	c, recorder := newCompactionTriggerContext(t, upstream, clientBody, constant.ChannelTypeOpenAI, dto.ChannelSettings{})
	runCompactionTriggerRequest(t, c)

	require.Equal(t, http.StatusOK, recorder.Code, "answer: %s", recorder.Body.String())
	output := compactionOutput(t, decodeCompactionDocument(t, recorder))
	require.Len(t, output, 2)
	encrypted, ok := output[1]["encrypted_content"].(string)
	require.True(t, ok)
	assert.NotEqual(t, opaque, encrypted,
		"a readable summary is regenerated into a blob this relay can verify")
	assert.True(t, strings.HasPrefix(encrypted, dto.CompactionContentPrefix),
		"the published blob is the relay's own, not the upstream's")
	summary, ok := dto.DecodeCompactionContent(encrypted)
	require.True(t, ok)
	assert.Equal(t, compactionTriggerSummary, summary,
		"the blob states the summary the message item carries")

	messageContent, ok := output[0]["content"].([]any)
	require.True(t, ok)
	require.Len(t, messageContent, 1)
	part, ok := messageContent[0].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, compactionTriggerSummary, part["text"])
}

// TestResponsesCompactionTriggerForwardsAnOpaqueBlobWithoutReadableText is the
// other half of the tie-break: an upstream answer that states no readable summary
// has its blob published unchanged rather than replaced by an invented one.
func TestResponsesCompactionTriggerForwardsAnOpaqueBlobWithoutReadableText(t *testing.T) {
	initCompactionTriggerBilling(t)
	upstream := newCompactionUpstream(t)
	opaque := "opaque-upstream-state-that-this-relay-cannot-read"
	upstream.answer = `{"id":"resp_cmp3","object":"response.compaction","created_at":1730000000,"status":"completed","output":[` +
		`{"id":"cmp_fixture","type":"compaction","encrypted_content":"` + opaque + `"}]}`

	clientBody := `{"model":"` + compactionTriggerModel + `","input":` + compactionTriggerInput() + `}`
	c, recorder := newCompactionTriggerContext(t, upstream, clientBody, constant.ChannelTypeOpenAI, dto.ChannelSettings{})
	runCompactionTriggerRequest(t, c)

	require.Equal(t, http.StatusOK, recorder.Code, "answer: %s", recorder.Body.String())
	output := compactionOutput(t, decodeCompactionDocument(t, recorder))
	require.Len(t, output, 1, "no readable message is published when the upstream stated none")
	assert.Equal(t, "compaction", output[0]["type"])
	assert.Equal(t, opaque, output[0]["encrypted_content"],
		"a blob this relay cannot read is forwarded unchanged")
}

// TestResponsesCompactionTriggerStreamsAChannelThatSummarizesWithChat covers a
// streamed answer whose summary comes from a Chat completion: the summarization
// round itself must stay one document, or the chat frames land in the buffer the
// summary is read out of and the answer reaches the client as chat events.
func TestResponsesCompactionTriggerStreamsAChannelThatSummarizesWithChat(t *testing.T) {
	initCompactionTriggerBilling(t)
	upstream := newCompactionUpstream(t)
	upstream.answer = compactionChatAnswer()

	clientBody := `{"model":"` + compactionTriggerModel + `","stream":true,"input":` + compactionTriggerInput() + `}`
	c, recorder := newCompactionTriggerContext(t, upstream, clientBody, constant.ChannelTypeMistral,
		dto.ChannelSettings{ResponsesCompaction: dto.ResponsesCompactionChat})
	info := runCompactionTriggerRequest(t, c)

	assert.Equal(t, "/v1/chat/completions", upstream.path)
	assert.NotContains(t, upstream.body, `"stream":true`,
		"the summary is read out of one document even when the answer streams")
	assert.NotContains(t, recorder.Body.String(), "chat.completion.chunk",
		"the client asked for a Responses stream and must read only its events")

	frames := compactionStreamFrames(t, recorder.Body.String())
	require.NotEmpty(t, frames)
	assert.Equal(t, "response.created", frames[0].event)
	assert.Equal(t, "response.completed", frames[len(frames)-1].event)
	completed := frames[len(frames)-1].data["response"].(map[string]any)
	summary, ok := dto.DecodeCompactionContent(completed["output"].([]any)[1].(map[string]any)["encrypted_content"].(string))
	require.True(t, ok)
	assert.Equal(t, compactionChatSummary, summary)
	require.NotNil(t, info.StreamStatus)
	assert.Equal(t, string(relaycommon.ResponseOutcomeCompleted), info.StreamStatus.ResponseOutcome())
}

// TestResponsesWithoutATriggerKeepsTheOrdinaryAnswer guards the branch that
// decides whether a request is a compaction round: an input without the trigger
// item is answered as a conversation.
func TestResponsesWithoutATriggerKeepsTheOrdinaryAnswer(t *testing.T) {
	bridgeTestBilling(t)
	upstream := newCompactionUpstream(t)
	upstream.answer = `{"id":"resp_plain","object":"response","created_at":1730000000,"status":"completed",` +
		`"model":"` + compactionTriggerModel + `","output":[{"id":"msg_plain","type":"message","status":"completed",` +
		`"role":"assistant","content":[{"type":"output_text","text":"ok"}]}],` +
		`"usage":{"input_tokens":3,"output_tokens":1,"total_tokens":4}}`

	clientBody := `{"model":"` + compactionTriggerModel + `","input":[` + compactionTriggerConversation + `]}`
	c, recorder := newCompactionTriggerContext(t, upstream, clientBody, constant.ChannelTypeOpenAI, dto.ChannelSettings{})
	runCompactionTriggerRequest(t, c)

	require.Equal(t, http.StatusOK, recorder.Code)
	assert.Equal(t, "/v1/responses", upstream.path,
		"a conversation is answered by the Responses endpoint, not summarized")
	assert.Contains(t, recorder.Body.String(), "resp_plain",
		"the upstream answer reaches the client unchanged")
}

// TestCompactEndpointRefusesAStream covers the other half of the trigger
// contract: the compact endpoint answers one document, so a client that asks it
// for a stream is told rather than quietly given a body it would read as events.
func TestCompactEndpointRefusesAStream(t *testing.T) {
	initCompactionTriggerBilling(t)
	upstream := newCompactionUpstream(t)
	upstream.answer = compactionTriggerCompactAnswer()

	request := newCompactionChatRequest(`[` + compactionTriggerConversation + `]`)
	request.Stream = lo.ToPtr(true)
	c, recorder := newCompactionChatContext(t, upstream, `{"model":"`+compactionChatModel+`","stream":true,"input":[`+compactionTriggerConversation+`]}`,
		dto.ChannelSettings{ResponsesCompaction: dto.ResponsesCompactionChat})
	info := relaycommon.GenRelayInfoResponsesCompaction(c, request)

	apiErr := ResponsesHelper(c, info)
	require.NotNil(t, apiErr, "an explicit stream must be refused, not answered as one document")
	assert.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
	assert.Contains(t, apiErr.Error(), "does not support streaming")
	assert.Zero(t, upstream.hits, "the refusal is decided before anything reaches the upstream")
	assert.Zero(t, recorder.Body.Len(), "a refused request writes no answer body")
}

// TestCompactEndpointAcceptsAnExplicitNonStream is the counterpart: stream:false
// is what the endpoint promises, so it answers normally.
func TestCompactEndpointAcceptsAnExplicitNonStream(t *testing.T) {
	initCompactionTriggerBilling(t)
	upstream := newCompactionUpstream(t)

	request := newCompactionChatRequest(`[` + compactionTriggerConversation + `]`)
	request.Stream = lo.ToPtr(false)
	c, recorder := newCompactionChatContext(t, upstream, `{"model":"`+compactionChatModel+`","stream":false,"input":[`+compactionTriggerConversation+`]}`,
		dto.ChannelSettings{ResponsesCompaction: dto.ResponsesCompactionChat})
	info := relaycommon.GenRelayInfoResponsesCompaction(c, request)

	require.Nil(t, ResponsesHelper(c, info))
	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.Equal(t, 1, upstream.hits, "an explicit non-stream is answered by the upstream")
}
