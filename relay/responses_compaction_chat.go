package relay

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
)

// compactionSummaryInstruction is the system message the summarization call
// carries. It asks for the facts a later turn needs, not a narrative.
const compactionSummaryInstruction = "Summarize the conversation above so work can continue from it. " +
	"Keep the goal and its constraints, the decisions already made, the files and identifiers that matter, " +
	"what is finished, what is still open, and the next step. " +
	"Drop pleasantries and repeated tool output. Reply with the summary body only."

// responsesCompactionViaChat answers POST /v1/responses/compact on a channel whose
// upstream has no compaction endpoint. The conversation is summarized by one Chat
// completion and the answer is published in the compact envelope, so a client that
// only speaks compact keeps working. Billing is that Chat call's own settlement:
// this path never reprices from the compact estimate.
func responsesCompactionViaChat(c *gin.Context, info *relaycommon.RelayInfo, req *dto.OpenAIResponsesCompactionRequest) *types.NewAPIError {
	if len(req.Input) == 0 || string(req.Input) == "null" || string(req.Input) == `""` {
		return types.NewErrorWithStatusCode(
			fmt.Errorf("compaction requires input: this channel cannot read server-side history, send the full conversation in input"),
			types.ErrorCodeInvalidRequest,
			http.StatusBadRequest,
			types.ErrOptionWithSkipRetry(),
		)
	}

	chatReq, apiErr := compactionChatRequest(c, info, req)
	if apiErr != nil {
		return apiErr
	}
	return sendCompactionChatAndReply(c, info, chatReq)
}

// compactionChatRequest converts the compaction input into the Chat request that
// produces the summary.
func compactionChatRequest(c *gin.Context, info *relaycommon.RelayInfo, req *dto.OpenAIResponsesCompactionRequest) (*dto.GeneralOpenAIRequest, *types.NewAPIError) {
	responsesRequest := responsesRequestFromCompaction(req)
	result, err := service.ConvertRequest(c, info, types.RelayFormatOpenAI, responsesRequest)
	if err != nil {
		return nil, types.NewError(err, types.ErrorCodeConvertRequestFailed)
	}
	chatReq, ok := result.Value.(*dto.GeneralOpenAIRequest)
	if !ok {
		return nil, types.NewError(
			fmt.Errorf("expected OpenAI chat completions request, got %T", result.Value),
			types.ErrorCodeConvertRequestFailed,
			types.ErrOptionWithSkipRetry(),
		)
	}
	// The summary instruction leads the conversation: it is the task, and the
	// history it applies to follows.
	instruction := dto.Message{Role: "system"}
	instruction.SetStringContent(compactionSummaryInstruction)
	chatReq.Messages = append([]dto.Message{instruction}, chatReq.Messages...)
	return chatReq, nil
}

// sendCompactionChatAndReply runs the Chat round through the normal relay path,
// captures its answer instead of forwarding it, and publishes the compact
// envelope built from it.
func sendCompactionChatAndReply(c *gin.Context, info *relaycommon.RelayInfo, chatReq *dto.GeneralOpenAIRequest) *types.NewAPIError {
	savedRelayMode := info.RelayMode
	savedRequestURLPath := info.RequestURLPath
	savedRequest := info.Request
	defer func() {
		info.RelayMode = savedRelayMode
		info.RequestURLPath = savedRequestURLPath
		info.Request = savedRequest
	}()
	// The upstream URL is built from the mode and path, so the Chat shape has to
	// be in place before the adaptor runs; a compact mode would append /compact.
	info.RelayMode = relayconstant.RelayModeChatCompletions
	info.RequestURLPath = "/v1/chat/completions"
	info.Request = chatReq

	// The adaptor may read the stored body instead of the parsed request (Mistral
	// forwards a chat body byte for byte to keep the upstream prompt cache
	// matching), so the compact document the client sent is replaced with the chat
	// body this path built. Without it a conversion that reads the storage finds
	// no messages array and fails with "unexpected end of JSON input".
	chatBody, err := common.Marshal(chatReq)
	if err != nil {
		return types.NewError(err, types.ErrorCodeJsonMarshalFailed)
	}
	restoreBody, err := installRequestBody(c, chatBody)
	if err != nil {
		return types.NewError(err, types.ErrorCodeConvertRequestFailed)
	}
	defer restoreBody()

	buffered := newBufferedResponseWriter(c.Writer, 0)
	c.Writer = buffered
	restoreWriter := func() { c.Writer = buffered.ResponseWriter }
	defer restoreWriter()

	if apiErr := TextHelper(c, info); apiErr != nil {
		return apiErr
	}

	summary, usage, err := summaryFromChatReply(buffered.Bytes())
	if err != nil {
		return types.NewError(err, types.ErrorCodeBadResponseBody)
	}
	envelope, err := buildCompactionEnvelope(summary, usage)
	if err != nil {
		return types.NewError(err, types.ErrorCodeJsonMarshalFailed)
	}

	// The Chat answer stayed in the buffer, so the client connection is still
	// untouched; put the real writer back before publishing the envelope.
	c.Writer = buffered.ResponseWriter
	header := http.Header{}
	header.Set("Content-Type", "application/json")
	service.IOCopyBytesGracefully(c, &http.Response{Header: header, StatusCode: http.StatusOK}, envelope)
	return nil
}

// summaryFromChatReply reads the assistant text out of a buffered Chat answer and
// keeps the usage object as it was reported, so the envelope shows what the
// upstream billed rather than the compact estimate.
func summaryFromChatReply(body []byte) (string, *dto.Usage, error) {
	if len(body) == 0 {
		return "", nil, fmt.Errorf("upstream returned an empty chat answer")
	}
	var reply dto.OpenAITextResponse
	if err := json.Unmarshal(body, &reply); err != nil {
		return "", nil, fmt.Errorf("failed to read the chat answer: %w", err)
	}
	if len(reply.Choices) == 0 {
		return "", nil, fmt.Errorf("upstream returned a chat answer without choices")
	}
	summary := strings.TrimSpace(chatMessageText(reply.Choices[0].Message.Content))
	if summary == "" {
		return "", nil, fmt.Errorf("upstream returned an empty summary")
	}
	// usage is display-only here (the Chat round already settled its own quota),
	// so it is published exactly when the upstream reported one.
	var presence struct {
		Usage json.RawMessage `json:"usage"`
	}
	if err := json.Unmarshal(body, &presence); err != nil {
		return "", nil, fmt.Errorf("failed to read the chat usage: %w", err)
	}
	if len(presence.Usage) == 0 || string(presence.Usage) == "null" {
		return summary, nil, nil
	}
	return summary, &reply.Usage, nil
}

// chatMessageText flattens a Chat message content, which an upstream may report as
// a string or as text parts.
func chatMessageText(content any) string {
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
			if partType != dto.ContentTypeText {
				continue
			}
			value, _ := part["text"].(string)
			text.WriteString(value)
		}
		return text.String()
	}
	return ""
}

type compactionTextPart struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type compactionMessageItem struct {
	ID      string               `json:"id"`
	Type    string               `json:"type"`
	Status  string               `json:"status"`
	Role    string               `json:"role"`
	Content []compactionTextPart `json:"content"`
}

type compactionItem struct {
	ID               string `json:"id"`
	Type             string `json:"type"`
	EncryptedContent string `json:"encrypted_content"`
}

type compactionEnvelope struct {
	ID        string     `json:"id"`
	Object    string     `json:"object"`
	CreatedAt int64      `json:"created_at"`
	Output    []any      `json:"output"`
	Usage     *dto.Usage `json:"usage"`
}

// buildCompactionEnvelope publishes one message item followed by one compaction
// item under a shared id, which is the shape a compact endpoint documents: every
// user message, then the compaction item.
func buildCompactionEnvelope(summary string, usage *dto.Usage) ([]byte, error) {
	itemID := dto.NewCompactionItemID()
	return common.Marshal(compactionEnvelope{
		ID:        "resp_" + strings.TrimPrefix(itemID, "cmp_"),
		Object:    "response.compaction",
		CreatedAt: time.Now().Unix(),
		Output: []any{
			compactionMessageItem{
				ID:     itemID,
				Type:   "message",
				Status: "completed",
				Role:   "user",
				Content: []compactionTextPart{
					{Type: "input_text", Text: summary},
				},
			},
			compactionItem{
				ID:               itemID,
				Type:             dto.CompactionItemType,
				EncryptedContent: dto.EncodeCompactionContent(summary),
			},
		},
		Usage: usage,
	})
}
