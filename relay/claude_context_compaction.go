package relay

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/relaykit/types"

	"github.com/gin-gonic/gin"
)

// compactEditSummaries is how many of the newest assistant turns stay verbatim
// under a compact_20260112 edit. The summary replaces everything older, and the
// newest turns are the ones the model continues from.
const compactEditSummaries = 2

// compactedHistory is the conversation a compact edit left: one summary carried
// as the first user message, then the recent turns.
type compactedHistory struct {
	messages []dto.ClaudeMessage
	summary  string
	usage    *dto.Usage
}

// contextCompactionRequested reports whether a Claude request asks for the
// compact_20260112 edit.
func contextCompactionRequested(request *dto.ClaudeRequest) bool {
	return relayconvert.ContextCompactionRequested(request)
}

// applyContextCompaction answers a compact_20260112 edit on a channel that
// cannot run it: the older turns are summarized by one Chat completion on the
// same channel, the summary takes their place, and the edit is removed so the
// upstream never sees a strategy it cannot apply.
//
// The summarization round bills through the Claude request's own billing
// session: it was pre-charged by PrepareRequestBilling with the Claude request,
// and settling it separately would write a second consume log for one inbound
// request.
func applyContextCompaction(c *gin.Context, info *relaycommon.RelayInfo, request *dto.ClaudeRequest) *types.NewAPIError {
	if !contextCompactionRequested(request) || len(request.Messages) <= compactEditSummaries {
		return nil
	}
	summarized, apiErr := compactClaudeHistory(c, info, request)
	if apiErr != nil {
		return apiErr
	}
	// The clear edit runs after the summary: the summary itself is a turn the
	// clear strategy may keep, and running it first would leave the old tool
	// results it meant to drop in the summarized history.
	if _, err := relayconvert.ApplyContextManagement(context.Background(), request, 0); err != nil {
		return types.NewErrorWithStatusCode(err, types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	replaced := len(request.Messages) - compactEditSummaries - 1
	request.Messages = summarized.messages
	request.ContextManagement = nil
	RecordContextCompaction(info, replaced, summarized.usage)
	return nil
}

// compactClaudeHistory runs the summarization round and returns the history the
// edit leaves. The summary is written as a user turn naming itself, so a later
// conversion keeps it in the conversation rather than in a system prompt.
func compactClaudeHistory(c *gin.Context, info *relaycommon.RelayInfo, request *dto.ClaudeRequest) (*compactedHistory, *types.NewAPIError) {
	older := request.Messages[:len(request.Messages)-compactEditSummaries]
	recent := request.Messages[len(request.Messages)-compactEditSummaries:]
	stream := false
	summaryRequest := &dto.ClaudeRequest{
		Model:     request.Model,
		MaxTokens: request.MaxTokens,
		System:    "Summarize the conversation below so work can continue from it. Keep the goal and its constraints, the decisions already made, the files and identifiers that matter, what is finished, what is still open, and the next step. Drop pleasantries and repeated tool output. Reply with the summary body only.",
		Messages:  append([]dto.ClaudeMessage{}, older...),
		Stream:    &stream,
	}
	summaryRequest.Messages = append(summaryRequest.Messages, dto.ClaudeMessage{
		Role:    "user",
		Content: "Summarize the conversation so far.",
	})
	summary, usage, apiErr := runClaudeSummaryRound(c, info, summaryRequest)
	if apiErr != nil {
		return nil, apiErr
	}
	messages := []dto.ClaudeMessage{{
		Role:    "user",
		Content: "Summary of the conversation before this point:\n" + summary,
	}}
	messages = append(messages, recent...)
	return &compactedHistory{messages: messages, summary: summary, usage: usage}, nil
}

// runClaudeSummaryRound runs one non-streaming Claude round through the relay
// and reads the assistant text out of the buffered answer.
func runClaudeSummaryRound(c *gin.Context, info *relaycommon.RelayInfo, request *dto.ClaudeRequest) (string, *dto.Usage, *types.NewAPIError) {
	savedRelayMode := info.RelayMode
	savedRequestURLPath := info.RequestURLPath
	savedRequest := info.Request
	savedStream := info.IsStream
	defer func() {
		info.RelayMode = savedRelayMode
		info.RequestURLPath = savedRequestURLPath
		info.Request = savedRequest
		info.IsStream = savedStream
	}()
	info.RequestURLPath = "/v1/messages"
	info.Request = request
	info.IsStream = false

	body, err := common.Marshal(request)
	if err != nil {
		return "", nil, types.NewError(err, types.ErrorCodeJsonMarshalFailed)
	}
	restoreBody, err := installRequestBody(c, body)
	if err != nil {
		return "", nil, types.NewError(err, types.ErrorCodeConvertRequestFailed)
	}
	defer restoreBody()

	buffered := newBufferedResponseWriter(c.Writer, 0)
	c.Writer = buffered
	defer func() { c.Writer = buffered.ResponseWriter }()

	if apiErr := ClaudeHelper(c, info); apiErr != nil {
		return "", nil, apiErr
	}
	c.Writer = buffered.ResponseWriter

	var reply dto.ClaudeResponse
	if err := common.Unmarshal(buffered.Bytes(), &reply); err != nil {
		return "", nil, types.NewError(fmt.Errorf("read the compaction summary: %w", err), types.ErrorCodeBadResponseBody)
	}
	var parts []string
	for _, block := range reply.Content {
		if block.Type == dto.ContentTypeText {
			parts = append(parts, block.GetText())
		}
	}
	summary := strings.TrimSpace(strings.Join(parts, "\n"))
	if summary == "" {
		return "", nil, types.NewErrorWithStatusCode(fmt.Errorf("the upstream returned an empty summary"), types.ErrorCodeBadResponseBody, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
	}
	compactionUsage := &dto.Usage{}
	if reply.Usage != nil {
		compactionUsage.PromptTokens = reply.Usage.InputTokens
		compactionUsage.CompletionTokens = reply.Usage.OutputTokens
		compactionUsage.TotalTokens = reply.Usage.InputTokens + reply.Usage.OutputTokens
	}
	return summary, compactionUsage, nil
}

// RecordContextCompaction attaches the replaced turn count and the summary
// round's usage to the inbound request's log, so the operator sees one billed
// request that spent extra tokens summarizing.
func RecordContextCompaction(info *relaycommon.RelayInfo, replaced int, usage *dto.Usage) {
	if info == nil {
		return
	}
	info.ContextCompaction = &relaycommon.ContextCompaction{ReplacedTurns: replaced}
	if usage != nil {
		info.ContextCompaction.PromptTokens = usage.PromptTokens
		info.ContextCompaction.CompletionTokens = usage.CompletionTokens
	}
}
