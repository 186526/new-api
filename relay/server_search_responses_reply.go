package relay

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/relay/helper"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/relaykit/types"
	"github.com/186526/new-api/service"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// writeResponsesSearchReply delivers the final round as the Responses protocol
// the client reads: the searches this request executed as web_search_call items,
// followed by the items the model answered with.
func writeResponsesSearchReply(c *gin.Context, info *relaycommon.RelayInfo, reply *searchReply, answer *responsesSearchAnswer, session responsesSearchSession, round responsesSearchRound) *types.NewAPIError {
	items, err := responsesSearchOutputItems(answer, session, round)
	if err != nil {
		return types.NewError(err, types.ErrorCodeJsonMarshalFailed, types.ErrOptionWithSkipRetry())
	}
	if !info.IsStream {
		rawItems, err := common.Marshal(items)
		if err != nil {
			return types.NewError(err, types.ErrorCodeJsonMarshalFailed, types.ErrOptionWithSkipRetry())
		}
		document, err := sjson.SetRawBytes(reply.Bytes(), "output", rawItems)
		if err != nil {
			return types.NewErrorWithStatusCode(err, types.ErrorCodeBadResponseBody, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
		}
		header := make(http.Header, len(reply.header)+1)
		for key, value := range reply.header {
			header[key] = value
		}
		header.Set("Content-Type", "application/json")
		header.Del("Content-Encoding")
		service.IOCopyBytesGracefully(c, &http.Response{Header: header, StatusCode: http.StatusOK}, document)
		return nil
	}
	return writeResponsesSearchStream(c, info, answer, items)
}

// responsesSearchOutputItems is the terminal output of the request: every item the
// earlier rounds produced — the web calls this loop ran and the items the vendor
// published for the tools it ran — in the order those rounds wrote them, then the
// final round's own items with the calls of the tools it injected removed, because
// the client never declared them.
func responsesSearchOutputItems(answer *responsesSearchAnswer, session responsesSearchSession, round responsesSearchRound) ([]json.RawMessage, error) {
	items := make([]json.RawMessage, 0, len(session.items)+len(answer.output))
	items = append(items, session.items...)
	for _, item := range answer.output {
		if gjson.GetBytes(item, "type").String() == "function_call" &&
			round.injects(gjson.GetBytes(item, "name").String()) {
			continue
		}
		items = append(items, item)
	}
	return items, nil
}

// responsesSearchResponse is the response object the created and completed
// frames carry, and the shell the non-streaming answer is read from.
type responsesSearchResponse struct {
	ID        string     `json:"id"`
	Object    string     `json:"object"`
	CreatedAt int64      `json:"created_at"`
	Status    string     `json:"status"`
	Model     string     `json:"model"`
	Output    []any      `json:"output"`
	Usage     *dto.Usage `json:"usage,omitempty"`
}

// responsesSearchStreamFrame is one frame of a search answer. The item events
// carry item and output_index, the text events also carry the item and content
// index they belong to, and every frame is numbered the way the response streams
// this relay converts are.
type responsesSearchStreamFrame struct {
	Type           string                   `json:"type"`
	Response       *responsesSearchResponse `json:"response,omitempty"`
	Item           json.RawMessage          `json:"item,omitempty"`
	Part           json.RawMessage          `json:"part,omitempty"`
	OutputIndex    *int                     `json:"output_index,omitempty"`
	ContentIndex   *int                     `json:"content_index,omitempty"`
	ItemID         string                   `json:"item_id,omitempty"`
	Delta          string                   `json:"delta,omitempty"`
	Text           *string                  `json:"text,omitempty"`
	SequenceNumber *int                     `json:"sequence_number,omitempty"`
}

// responsesSearchStreamWriter numbers the frames of one answer and writes them.
type responsesSearchStreamWriter struct {
	c          *gin.Context
	nextNumber int
}

func (w *responsesSearchStreamWriter) write(frame responsesSearchStreamFrame) *types.NewAPIError {
	number := w.nextNumber
	w.nextNumber++
	frame.SequenceNumber = &number
	data, err := common.Marshal(frame)
	if err != nil {
		return types.NewError(err, types.ErrorCodeJsonMarshalFailed)
	}
	if err := helper.ResponseChunkData(w.c, dto.ResponsesStreamResponse{Type: frame.Type}, string(data)); err != nil {
		if w.c.Request.Context().Err() != nil {
			return nil
		}
		return helper.WriteError(err)
	}
	return nil
}

// writeResponsesSearchStream publishes the answer as the protocol's event
// sequence: the response is created, each output item is added and then done,
// and the response completes with every terminal item.
func writeResponsesSearchStream(c *gin.Context, info *relaycommon.RelayInfo, answer *responsesSearchAnswer, items []json.RawMessage) *types.NewAPIError {
	status := relaycommon.NewStreamStatus()
	status.RequireProtocolTerminal()
	info.StreamStatus = status
	common.SetContextKey(c, constant.ContextKeyResponseStreamStatus, status)

	helper.SetEventStreamHeaders(c)
	info.SetFirstResponseTime()

	stream := &responsesSearchStreamWriter{c: c}
	responseID := answer.id
	if responseID == "" {
		responseID = "resp_" + common.GetRandomString(24)
	}
	createdAt := int64(answer.createdAt)
	if createdAt == 0 {
		createdAt = time.Now().Unix()
	}
	created := responsesSearchResponse{
		ID: responseID, Object: "response", CreatedAt: createdAt,
		Status: "in_progress", Model: answer.model, Output: []any{},
	}
	if apiErr := stream.write(responsesSearchStreamFrame{Type: "response.created", Response: &created}); apiErr != nil {
		return apiErr
	}
	for index, item := range items {
		outputIndex := index
		if apiErr := writeResponsesSearchStreamItem(stream, item, outputIndex); apiErr != nil {
			return apiErr
		}
	}
	completed := responsesSearchResponse{
		ID: responseID, Object: "response", CreatedAt: createdAt,
		Status: "completed", Model: answer.model, Output: rawItemsAsAny(items), Usage: answer.usage,
	}
	// MarkCompleted is recorded before its frame is written, the way every
	// adaptor of this relay records a protocol terminal.
	status.MarkCompleted()
	if apiErr := stream.write(responsesSearchStreamFrame{Type: "response.completed", Response: &completed}); apiErr != nil {
		return apiErr
	}
	status.SetEndReason(relaycommon.StreamEndReasonDone, nil)
	return nil
}

// writeResponsesSearchStreamItem writes one terminal item as its added and done
// events. A message also carries its text as one delta per content part, so a
// client that accumulates text events reads the same answer.
func writeResponsesSearchStreamItem(stream *responsesSearchStreamWriter, item json.RawMessage, outputIndex int) *types.NewAPIError {
	kind := gjson.GetBytes(item, "type").String()
	added, err := responsesSearchItemWithStatus(item, "in_progress")
	if err != nil {
		return types.NewError(err, types.ErrorCodeJsonMarshalFailed)
	}
	if kind == "message" {
		// A message announces itself without content and then fills it through its
		// content parts, which is the order an OpenAI stream writes.
		added, err = sjson.SetBytes(added, "content", []any{})
		if err != nil {
			return types.NewError(err, types.ErrorCodeJsonMarshalFailed)
		}
	}
	if apiErr := stream.write(responsesSearchStreamFrame{
		Type: dto.ResponsesOutputTypeItemAdded, Item: added, OutputIndex: &outputIndex,
	}); apiErr != nil {
		return apiErr
	}
	if kind == "message" {
		if apiErr := writeResponsesSearchStreamContent(stream, item, outputIndex); apiErr != nil {
			return apiErr
		}
	}
	done, err := responsesSearchItemDone(item)
	if err != nil {
		return types.NewError(err, types.ErrorCodeJsonMarshalFailed)
	}
	return stream.write(responsesSearchStreamFrame{
		Type: dto.ResponsesOutputTypeItemDone, Item: done, OutputIndex: &outputIndex,
	})
}

// responsesSearchItemDone is one item as its done frame states it. The done frame
// reports the status the item itself carries, so a search the upstream refused is
// published as failed rather than as a completed one; the only status the frame
// changes is in_progress, which the frame it ends completes.
func responsesSearchItemDone(item json.RawMessage) (json.RawMessage, error) {
	status := gjson.GetBytes(item, "status")
	if !status.Exists() || status.String() != "in_progress" {
		return item, nil
	}
	return sjson.SetBytes(item, "status", "completed")
}

// writeResponsesSearchStreamContent writes the content parts of one message item.
func writeResponsesSearchStreamContent(stream *responsesSearchStreamWriter, item json.RawMessage, outputIndex int) *types.NewAPIError {
	itemID := gjson.GetBytes(item, "id").String()
	parts := gjson.GetBytes(item, "content").Array()
	for index, part := range parts {
		contentIndex := index
		text := part.Get("text").String()
		if apiErr := stream.write(responsesSearchStreamFrame{
			Type: "response.content_part.added", ItemID: itemID, OutputIndex: &outputIndex,
			ContentIndex: &contentIndex, Part: []byte(part.Raw),
		}); apiErr != nil {
			return apiErr
		}
		if apiErr := stream.write(responsesSearchStreamFrame{
			Type: "response.output_text.delta", ItemID: itemID, OutputIndex: &outputIndex,
			ContentIndex: &contentIndex, Delta: text,
		}); apiErr != nil {
			return apiErr
		}
		if apiErr := stream.write(responsesSearchStreamFrame{
			Type: "response.output_text.done", ItemID: itemID, OutputIndex: &outputIndex,
			ContentIndex: &contentIndex, Text: &text,
		}); apiErr != nil {
			return apiErr
		}
		if apiErr := stream.write(responsesSearchStreamFrame{
			Type: "response.content_part.done", ItemID: itemID, OutputIndex: &outputIndex,
			ContentIndex: &contentIndex, Part: []byte(part.Raw),
		}); apiErr != nil {
			return apiErr
		}
	}
	return nil
}

// responsesSearchItemWithStatus is one item with the status the frame states. An
// item that carries no status member keeps the bytes the upstream wrote.
func responsesSearchItemWithStatus(item json.RawMessage, status string) (json.RawMessage, error) {
	if !gjson.GetBytes(item, "status").Exists() {
		return item, nil
	}
	return sjson.SetBytes(item, "status", status)
}

func rawItemsAsAny(items []json.RawMessage) []any {
	values := make([]any, 0, len(items))
	for _, item := range items {
		values = append(values, item)
	}
	return values
}
