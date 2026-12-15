package relay

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
)

// CompactionTriggerItemType is the input item a Responses client appends when it
// wants the conversation summarized instead of answered. Codex sends it on
// POST /v1/responses and reads one compaction item out of the answer, so a relay
// that treated it as an ordinary message answered a question nobody asked and
// the client reported the missing compaction item.
const CompactionTriggerItemType = "compaction_trigger"

// responsesCompactionTriggerAnswer answers a /v1/responses request whose input
// carries a compaction_trigger item. handled is false for a request without one,
// and then the ordinary answer path runs unchanged.
//
// The summarization itself is the compact endpoint's: the same Chat round on a
// channel without a compact endpoint, the same native compact round on a channel
// with one. Only the envelope differs, because this answer is a Responses answer
// and the client reads it as one. The trigger item is never forwarded upstream,
// and it is never echoed into the output: a client that read it back would send
// it as history and ask for compaction again on every later turn.
func responsesCompactionTriggerAnswer(c *gin.Context, info *relaycommon.RelayInfo, req *dto.OpenAIResponsesRequest) (bool, *types.NewAPIError) {
	stripped, triggered, err := stripCompactionTrigger(req.Input)
	if err != nil {
		return true, types.NewErrorWithStatusCode(err, types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	if !triggered {
		return false, nil
	}

	compactionReq := &dto.OpenAIResponsesCompactionRequest{
		Model:                req.Model,
		Input:                stripped,
		Instructions:         req.Instructions,
		PreviousResponseID:   req.PreviousResponseID,
		ParallelToolCalls:    req.ParallelToolCalls,
		ServiceTier:          req.ServiceTier,
		PromptCacheKey:       req.PromptCacheKey,
		PromptCacheOptions:   req.PromptCacheOptions,
		PromptCacheRetention: req.PromptCacheRetention,
	}
	if compactionInputMissing(compactionReq) || emptyResponsesInput(stripped) {
		return true, types.NewErrorWithStatusCode(
			fmt.Errorf("compaction requires input: the compaction_trigger item must follow the conversation it summarizes"),
			types.ErrorCodeInvalidRequest,
			http.StatusBadRequest,
			types.ErrOptionWithSkipRetry(),
		)
	}

	info.InitChannelMeta(c)

	var answer compactionAnswer
	var usage *dto.Usage
	var apiErr *types.NewAPIError
	// A trigger is a compact round, so the summarizer is chosen on what the
	// channel can answer. A channel without a compact endpoint has only the Chat
	// summarizer, whether or not its administrator opted into the compact
	// endpoint's own fallback: refusing here would turn a wrong answer (the
	// trigger read as a message) into a 400 naming an endpoint the client never
	// called.
	if common.SupportsResponsesCompact(info.ChannelType, info.ApiType) {
		answer, usage, apiErr = runNativeCompactionSummary(c, info, compactionReq)
	} else {
		answer.summary, usage, apiErr = runCompactionChatSummary(c, info, compactionReq)
	}
	if apiErr != nil {
		return true, apiErr
	}

	model := info.OriginModelName
	if model == "" {
		model = req.Model
	}
	if info.IsStream {
		return true, writeCompactionResponsesStream(c, info, model, answer, usage)
	}
	return true, writeCompactionResponsesDocument(c, info, model, answer, usage)
}

// emptyResponsesInput reports an input array that carries no item after the
// trigger is removed.
func emptyResponsesInput(raw json.RawMessage) bool {
	return strings.TrimSpace(string(raw)) == "[]"
}

// stripCompactionTrigger removes every compaction_trigger item from a Responses
// input array and reports whether one was there. Input that is not an array is a
// single message and carries no trigger.
func stripCompactionTrigger(input json.RawMessage) (json.RawMessage, bool, error) {
	trimmed := bytes.TrimSpace(input)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return input, false, nil
	}
	var items []json.RawMessage
	if err := json.Unmarshal(trimmed, &items); err != nil {
		return nil, false, fmt.Errorf("invalid responses input array: %w", err)
	}
	kept := make([]json.RawMessage, 0, len(items))
	triggered := false
	for _, item := range items {
		var header struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal(item, &header); err == nil && strings.TrimSpace(header.Type) == CompactionTriggerItemType {
			triggered = true
			continue
		}
		kept = append(kept, item)
	}
	if !triggered {
		return input, false, nil
	}
	encoded, err := json.Marshal(kept)
	if err != nil {
		return nil, false, fmt.Errorf("failed to encode the responses input without the compaction trigger: %w", err)
	}
	return encoded, true, nil
}

// compactionAnswer is what a summarization round produced: the readable summary
// when the upstream stated one, and the encrypted blob to publish when it did
// not. A native compact endpoint may answer with an opaque compaction item only,
// and this relay cannot read that blob, so it publishes it unchanged instead of
// inventing a summary. When the upstream states both a readable message and an
// opaque blob, the message wins: the published blob is regenerated from the
// summary this relay read, because a client resumes the conversation this
// gateway compacted and that blob is the one it can prove.
type compactionAnswer struct {
	summary   string
	encrypted string
}

func (a compactionAnswer) encryptedContent() string {
	if a.summary != "" {
		return dto.EncodeCompactionContent(a.summary)
	}
	return a.encrypted
}

// messageItem is the readable half of the answer, and is published only when the
// upstream stated a summary to read. It is a Responses output message, so it
// carries the role and the part type that schema names: an input-item shape
// (role user, input_text) belongs to the answer of the compact endpoint, not to
// a response.
func (a compactionAnswer) messageItem(id, status string, withContent bool) compactionMessageItem {
	item := compactionMessageItem{
		ID:      id,
		Type:    "message",
		Status:  status,
		Role:    "assistant",
		Content: []compactionTextPart{},
	}
	if withContent {
		item.Content = []compactionTextPart{{Type: "output_text", Text: a.summary}}
	}
	return item
}

func (a compactionAnswer) hasSummary() bool {
	return a.summary != ""
}

// runNativeCompactionSummary answers the compaction round on the channel's own
// compact endpoint and returns what the answer carried. The round is priced and
// settled exactly as POST /v1/responses/compact settles: this path delivers a
// Responses answer built from the compact call, so the compact call is what was
// billed, not the client's estimate.
func runNativeCompactionSummary(c *gin.Context, info *relaycommon.RelayInfo, req *dto.OpenAIResponsesCompactionRequest) (compactionAnswer, *dto.Usage, *types.NewAPIError) {
	projected := responsesRequestFromCompaction(req)

	savedMode := info.RelayMode
	savedPath := info.RequestURLPath
	savedRequest := info.Request
	savedStream := info.IsStream
	defer func() {
		info.RelayMode = savedMode
		info.RequestURLPath = savedPath
		info.Request = savedRequest
		info.IsStream = savedStream
	}()
	// The upstream URL is built from the mode and path, and the compact endpoint
	// never streams: a client that asked this answer to be a stream still has its
	// summarization read as one document.
	info.RelayMode = relayconstant.RelayModeResponsesCompact
	info.RequestURLPath = "/v1/responses/compact"
	info.Request = projected
	info.IsStream = false

	// A passthrough channel forwards the stored body, so the projection is
	// installed in place of the client's document: that document still carries
	// the trigger item, and this endpoint must not forward it.
	body, err := common.Marshal(projected)
	if err != nil {
		return compactionAnswer{}, nil, types.NewError(err, types.ErrorCodeJsonMarshalFailed)
	}
	restoreBody, err := installRequestBody(c, body)
	if err != nil {
		return compactionAnswer{}, nil, types.NewError(err, types.ErrorCodeConvertRequestFailed)
	}
	defer restoreBody()

	buffered := newBufferedResponseWriter(c.Writer, 0)
	c.Writer = buffered
	defer func() { c.Writer = buffered.ResponseWriter }()

	adaptor, requestBody, closer, apiErr := PrepareResponsesRequest(c, info, projected)
	if apiErr != nil {
		return compactionAnswer{}, nil, apiErr
	}
	defer closer.Close()

	resp, err := adaptor.DoRequest(c, info, requestBody)
	if err != nil {
		return compactionAnswer{}, nil, types.NewOpenAIError(err, types.ErrorCodeDoRequestFailed, http.StatusInternalServerError)
	}
	httpResp, _ := resp.(*http.Response)
	statusCodeMappingStr := c.GetString("status_code_mapping")
	if httpResp != nil && httpResp.StatusCode != http.StatusOK {
		apiErr := service.RelayErrorHandler(c.Request.Context(), httpResp, false)
		service.ResetStatusCode(apiErr, statusCodeMappingStr)
		return compactionAnswer{}, nil, apiErr
	}
	usageValue, apiErr := adaptor.DoResponse(c, httpResp, info)
	if apiErr != nil {
		service.ResetStatusCode(apiErr, statusCodeMappingStr)
		return compactionAnswer{}, nil, apiErr
	}
	usage, _ := usageValue.(*dto.Usage)
	if usage == nil {
		usage = &dto.Usage{}
	}
	answer, apiErr := compactionAnswerFromCompactBody(buffered.Bytes())
	if apiErr != nil {
		return compactionAnswer{}, nil, apiErr
	}

	originModelName := info.OriginModelName
	originPriceData := info.PriceData
	if _, err := helper.ModelPriceHelper(c, info, info.GetEstimatePromptTokens(), &types.TokenCountMeta{}); err != nil {
		info.OriginModelName = originModelName
		info.PriceData = originPriceData
		return compactionAnswer{}, nil, types.NewError(err, types.ErrorCodeModelPriceError, types.ErrOptionWithSkipRetry(), types.ErrOptionWithStatusCode(http.StatusBadRequest))
	}
	service.PostTextConsumeQuota(c, info, usage, nil)
	info.OriginModelName = originModelName
	info.PriceData = originPriceData

	// The compact document stayed in the buffer: the client reads the Responses
	// answer this function's caller builds, never the endpoint's own envelope.
	c.Writer = buffered.ResponseWriter
	return answer, usage, nil
}

// compactionAnswerFromCompactBody reads the summary out of one compact answer.
// The readable message is preferred; a compaction item this relay produced is
// read from its own blob; an opaque upstream blob is kept for publishing
// unchanged only when the upstream stated no readable text, because a summary
// this relay can read is regenerated into a blob it can verify.
func compactionAnswerFromCompactBody(raw []byte) (compactionAnswer, *types.NewAPIError) {
	if len(raw) == 0 {
		return compactionAnswer{}, types.NewError(fmt.Errorf("upstream returned an empty compact answer"), types.ErrorCodeBadResponseBody)
	}
	var answer struct {
		Output json.RawMessage `json:"output"`
	}
	if err := common.Unmarshal(raw, &answer); err != nil {
		return compactionAnswer{}, types.NewError(fmt.Errorf("failed to read the compact answer: %w", err), types.ErrorCodeBadResponseBody)
	}
	var items []map[string]any
	if len(answer.Output) > 0 && string(bytes.TrimSpace(answer.Output)) != "null" {
		if err := common.Unmarshal(answer.Output, &items); err != nil {
			return compactionAnswer{}, types.NewError(fmt.Errorf("failed to read the compact answer output: %w", err), types.ErrorCodeBadResponseBody)
		}
	}

	result := compactionAnswer{}
	var readable strings.Builder
	for _, item := range items {
		itemType, _ := item["type"].(string)
		switch strings.TrimSpace(itemType) {
		case "message":
			readable.WriteString(compactionMessageText(item["content"]))
		case dto.CompactionItemType:
			encrypted, _ := item["encrypted_content"].(string)
			if result.encrypted == "" {
				result.encrypted = encrypted
			}
			if decoded, ok := dto.DecodeCompactionContent(encrypted); ok && result.summary == "" {
				result.summary = strings.TrimSpace(decoded)
			}
		}
	}
	// Readable text wins over any blob: it is what the message item publishes, and
	// the blob is regenerated from it so the two halves of the answer agree.
	if text := strings.TrimSpace(readable.String()); text != "" {
		result.summary = text
	}
	if result.summary == "" && result.encrypted == "" {
		return compactionAnswer{}, types.NewError(
			fmt.Errorf("upstream compact answer carried neither a summary nor a compaction item"),
			types.ErrorCodeBadResponseBody,
		)
	}
	return result, nil
}

// compactionMessageText flattens the content of a Responses message item, which
// may be a plain string or the protocol's text parts.
func compactionMessageText(content any) string {
	switch value := content.(type) {
	case string:
		return value
	case []any:
		var text strings.Builder
		for _, rawPart := range value {
			part, ok := rawPart.(map[string]any)
			if !ok {
				continue
			}
			partType, _ := part["type"].(string)
			switch strings.TrimSpace(partType) {
			case "input_text", "output_text", "text":
			default:
				continue
			}
			value, _ := part["text"].(string)
			text.WriteString(value)
		}
		return text.String()
	}
	return ""
}

// compactionResponsesDocument is the non-streaming Responses answer a compaction
// round publishes.
type compactionResponsesDocument struct {
	ID        string     `json:"id"`
	Object    string     `json:"object"`
	CreatedAt int64      `json:"created_at"`
	Status    string     `json:"status"`
	Model     string     `json:"model"`
	Output    []any      `json:"output"`
	Usage     *dto.Usage `json:"usage,omitempty"`
}

// compactionResponsesStreamResponse is the response object the created and
// completed frames carry.
type compactionResponsesStreamResponse struct {
	ID        string     `json:"id"`
	Object    string     `json:"object"`
	CreatedAt int64      `json:"created_at"`
	Status    string     `json:"status"`
	Model     string     `json:"model"`
	Output    []any      `json:"output"`
	Usage     *dto.Usage `json:"usage,omitempty"`
}

// compactionResponsesStreamFrame is one frame of a compaction answer. The
// protocol's item events carry item and output_index; the response events carry
// response. Every frame is numbered, the way the response streams this relay
// converts also are.
type compactionResponsesStreamFrame struct {
	Type           string                             `json:"type"`
	Response       *compactionResponsesStreamResponse `json:"response,omitempty"`
	Item           any                                `json:"item,omitempty"`
	OutputIndex    *int                               `json:"output_index,omitempty"`
	SequenceNumber *int                               `json:"sequence_number,omitempty"`
}

// writeCompactionResponsesDocument publishes the answer as one Responses
// document: the readable message, then the compaction item.
func writeCompactionResponsesDocument(c *gin.Context, info *relaycommon.RelayInfo, model string, answer compactionAnswer, usage *dto.Usage) *types.NewAPIError {
	itemID := dto.NewCompactionItemID()
	document := compactionResponsesDocument{
		ID:        compactionResponseID(),
		Object:    "response",
		CreatedAt: time.Now().Unix(),
		Status:    "completed",
		Model:     model,
		Output:    compactionOutputItems(answer, itemID, "completed"),
		Usage:     usage,
	}
	body, err := common.Marshal(document)
	if err != nil {
		return types.NewError(err, types.ErrorCodeJsonMarshalFailed)
	}
	writeCompactionJSON(c, body)
	return nil
}

// writeCompactionResponsesStream publishes the answer as the protocol's event
// sequence: the response is created, each output item is added and then done, and
// the response completes with every terminal item. The compaction item is added
// with an empty encrypted_content, because a client reads that member when the
// item is done and a placeholder would be mistaken for the summary.
func writeCompactionResponsesStream(c *gin.Context, info *relaycommon.RelayInfo, model string, answer compactionAnswer, usage *dto.Usage) *types.NewAPIError {
	status := relaycommon.NewStreamStatus()
	status.RequireProtocolTerminal()
	info.StreamStatus = status
	common.SetContextKey(c, constant.ContextKeyResponseStreamStatus, status)

	helper.SetEventStreamHeaders(c)

	stream := &compactionStreamWriter{c: c}
	responseID := compactionResponseID()
	createdAt := time.Now().Unix()
	itemID := dto.NewCompactionItemID()

	created := compactionResponsesStreamResponse{
		ID:        responseID,
		Object:    "response",
		CreatedAt: createdAt,
		Status:    "in_progress",
		Model:     model,
		Output:    []any{},
	}
	if apiErr := stream.write(compactionResponsesStreamFrame{Type: "response.created", Response: &created}); apiErr != nil {
		return apiErr
	}

	messageIndex := 0
	compactionIndex := 0
	if answer.hasSummary() {
		compactionIndex = 1
		if apiErr := stream.write(compactionResponsesStreamFrame{
			Type:        dto.ResponsesOutputTypeItemAdded,
			Item:        answer.messageItem(itemID, "in_progress", false),
			OutputIndex: &messageIndex,
		}); apiErr != nil {
			return apiErr
		}
		if apiErr := stream.write(compactionResponsesStreamFrame{
			Type:        dto.ResponsesOutputTypeItemDone,
			Item:        answer.messageItem(itemID, "completed", true),
			OutputIndex: &messageIndex,
		}); apiErr != nil {
			return apiErr
		}
	}

	if apiErr := stream.write(compactionResponsesStreamFrame{
		Type:        dto.ResponsesOutputTypeItemAdded,
		Item:        compactionItem{ID: itemID, Type: dto.CompactionItemType, EncryptedContent: ""},
		OutputIndex: &compactionIndex,
	}); apiErr != nil {
		return apiErr
	}
	if apiErr := stream.write(compactionResponsesStreamFrame{
		Type:        dto.ResponsesOutputTypeItemDone,
		Item:        compactionItem{ID: itemID, Type: dto.CompactionItemType, EncryptedContent: answer.encryptedContent()},
		OutputIndex: &compactionIndex,
	}); apiErr != nil {
		return apiErr
	}

	completed := compactionResponsesStreamResponse{
		ID:        responseID,
		Object:    "response",
		CreatedAt: createdAt,
		Status:    "completed",
		Model:     model,
		Output:    compactionOutputItems(answer, itemID, "completed"),
		Usage:     usage,
	}
	// MarkCompleted is recorded before its frame is written, the way every
	// adaptor of this relay records a protocol terminal; the write helper records
	// the delivery itself, so a refused frame is not counted as delivered.
	status.MarkCompleted()
	if apiErr := stream.write(compactionResponsesStreamFrame{Type: "response.completed", Response: &completed}); apiErr != nil {
		return apiErr
	}
	status.SetEndReason(relaycommon.StreamEndReasonDone, nil)
	return nil
}

// compactionStreamWriter numbers the frames of one answer and writes them. The
// protocol numbers every event of a stream from zero in the order it is sent.
type compactionStreamWriter struct {
	c          *gin.Context
	nextNumber int
}

// write stamps the frame with the next number and writes it.
func (w *compactionStreamWriter) write(frame compactionResponsesStreamFrame) *types.NewAPIError {
	number := w.nextNumber
	w.nextNumber++
	frame.SequenceNumber = &number
	return writeCompactionFrame(w.c, frame)
}

// writeCompactionFrame marshals one frame and writes it. A refused write is a
// failure of the request unless the client left, because nothing written can
// reach a closed connection and the summarization already ran.
func writeCompactionFrame(c *gin.Context, frame compactionResponsesStreamFrame) *types.NewAPIError {
	data, err := common.Marshal(frame)
	if err != nil {
		return types.NewError(err, types.ErrorCodeJsonMarshalFailed)
	}
	if err := helper.ResponseChunkData(c, dto.ResponsesStreamResponse{Type: frame.Type}, string(data)); err != nil {
		if c.Request.Context().Err() != nil {
			return nil
		}
		return helper.WriteError(err)
	}
	return nil
}

// compactionOutputItems is the terminal output of the answer: the readable
// message first when the upstream stated a summary, then the compaction item. The
// two items share the id the stream events of the same answer use.
func compactionOutputItems(answer compactionAnswer, itemID, status string) []any {
	items := make([]any, 0, 2)
	if answer.hasSummary() {
		items = append(items, answer.messageItem(itemID, status, true))
	}
	items = append(items, compactionItem{
		ID:               itemID,
		Type:             dto.CompactionItemType,
		EncryptedContent: answer.encryptedContent(),
	})
	return items
}

// compactionResponseID is the id a Responses answer publishes, derived from the
// item id the answer shares between its two items the way the compact envelope
// derives it.
func compactionResponseID() string {
	return "resp_" + strings.TrimPrefix(dto.NewCompactionItemID(), "cmp_")
}
