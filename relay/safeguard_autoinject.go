package relay

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/logger"
	"github.com/186526/new-api/middleware"
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/relay/helper"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/relaykit/types"
	"github.com/186526/new-api/service/safeguard"
	"github.com/186526/new-api/setting/safeguard_setting"

	"github.com/gin-gonic/gin"
)

// autoJudgeSwitchKey is the token column that enables the automatic judgment.
// A token without it is never judged, so the per-call cost stays with the
// callers that asked for it.
const autoJudgeSwitchKey = "token_safeguard_classifier"

// AutoJudgeRequest judges the tool calls a converted request carries once, at
// the retry loop's first attempt, and parks the verdicts in the package's own
// member so the handlers can publish them beside the answer. It answers nil
// when the switch is off or the request names no tool use. A judgment that
// fails or exceeds its short timeout is skipped with a diagnostic: the relay
// request must not fail because the classifier did.
func AutoJudgeRequest(c *gin.Context, relayInfo *relaycommon.RelayInfo) {
	policy := safeguard_setting.Get()
	if !policy.Enabled || relayInfo == nil || relayInfo.IsPlayground || relayInfo.IsChannelTest || relayInfo.Request == nil {
		return
	}
	toolUses := ToolUsesOfRequest(relayInfo.Request)
	if len(toolUses) == 0 {
		return
	}
	// A request Hook may force the judgement for a tool-bearing request that
	// did not switch it on, or skip it to save the judge call.
	switch middleware.HookSafeguardOverride(c) {
	case middleware.HookSafeguardSkip:
		return
	case middleware.HookSafeguardForce:
	default:
		if !c.GetBool(autoJudgeSwitchKey) || relayInfo.TokenId <= 0 {
			return
		}
	}
	if !allowAutoJudge(relayInfo, policy) {
		logger.LogDebug(c, "safeguard classifier skipped: the token's automatic judgement rate is spent")
		return
	}
	// The timeout covers the judgment only. c.Request keeps the client's own
	// context: replacing it would hand the cancelled context to the upstream
	// request that follows in the same handler.
	judgeContext, cancel := context.WithTimeout(c.Request.Context(), autoJudgeTimeout(policy))
	defer cancel()
	request := safeguard.ClassifyRequest{
		ToolCalls:  toolUses,
		Transcript: TranscriptFromRequest(relayInfo.Request, policy.TranscriptChars),
		Auto:       true,
		GinContext: c,
	}
	result, err := safeguard.ClassifyWithPolicy(judgeContext, policy, request)
	storeAutoVerdict(c, policy, result, err)
}

// allowAutoJudge applies AutoRatePerMin to one token with the process's
// in-memory limiter. A spent window answers false rather than failing the
// request: the judgement annotates the answer, so a missing judgement never
// blocks it. The limit is a cost guard, not a security control, so per-process
// counting is enough.
func allowAutoJudge(relayInfo *relaycommon.RelayInfo, policy safeguard_setting.Policy) bool {
	limit := policy.AutoRatePerMin
	if limit <= 0 {
		return true
	}
	key := fmt.Sprintf("safeguard_auto_%d", relayInfo.TokenId)
	safeguardAutoLimiterOnce.Do(func() { safeguardAutoLimiter.Init(common.RateLimitKeyExpirationDuration) })
	return safeguardAutoLimiter.Request(key, limit, int64(time.Minute/time.Second))
}

// safeguardAutoLimiter counts automatic judgements per token in this process.
var (
	safeguardAutoLimiter     common.InMemoryRateLimiter
	safeguardAutoLimiterOnce sync.Once
)

// AutoJudgeRefusal answers the local refusal a flagged tool call produces when
// the policy blocks. It reports a *types.NewAPIError, or nil when nothing was
// flagged or the policy annotates. The error skips retry: quoting the same
// calls to another channel would not change the judgement.
func AutoJudgeRefusal(c *gin.Context) *types.NewAPIError {
	verdict, found := AutoVerdictOf(c)
	if !found || verdict.Action != safeguard_setting.ActionBlock || !verdict.Flagged {
		return nil
	}
	message := "The safeguard classifier flagged this tool call; the request was not forwarded."
	flagged := make([]safeguard.Verdict, 0, len(verdict.Results))
	for _, result := range verdict.Results {
		if result.Flagged {
			flagged = append(flagged, result)
		}
	}
	if len(flagged) == 1 {
		message = fmt.Sprintf("The safeguard classifier flagged tool call %s; the request was not forwarded.", flagged[0].ID)
	}
	apiErr := types.NewErrorWithStatusCode(
		fmt.Errorf("%s", message),
		types.ErrorCodeInvalidRequest,
		http.StatusBadRequest,
		types.ErrOptionWithSkipRetry(),
	)
	if encoded, err := common.Marshal(map[string]any{AutoVerdictMember: verdict}); err == nil {
		apiErr.Metadata = encoded
	}
	return apiErr
}

// autoJudgeTimeout reads the policy's short timeout. A stored zero still means
// a bound: the setting validates against 1..60, and a hand-edited option file
// that stores zero falls back to five seconds rather than no timeout.
func autoJudgeTimeout(policy safeguard_setting.Policy) time.Duration {
	seconds := policy.AutoTimeout
	if seconds <= 0 {
		seconds = 5
	}
	return time.Duration(seconds) * time.Second
}

// AutoVerdictMember is the member the relay handlers publish beside the answer:
// a non-streaming body or a streaming frame carries it under this key, never
// Anthropic's own safeguards or safeguard_results members.
const AutoVerdictMember = "newapi_safeguard_classifier"

// AutoVerdict is the gateway's own judgement of one request's tool calls. It is
// stored by the retry loop and read by the handlers that write the answer.
type AutoVerdict struct {
	Source   string              `json:"source"`
	Model    string              `json:"model"`
	Backend  string              `json:"backend"`
	Status   string              `json:"status"`
	Action   string              `json:"action"`
	Flagged  bool                `json:"flagged"`
	Results  []safeguard.Verdict `json:"results,omitempty"`
	FailedTo string              `json:"error,omitempty"`
}

// AutoVerdictOf answers the judgement the retry loop stored, if any. The
// judgment rides on the caller's gin context, which every handler already
// holds, so no new member on RelayInfo is needed.
func AutoVerdictOf(c *gin.Context) (*AutoVerdict, bool) {
	if c == nil {
		return nil, false
	}
	stored, found := c.Get(autoVerdictKey)
	if !found {
		return nil, false
	}
	verdict, ok := stored.(*AutoVerdict)
	return verdict, ok && verdict != nil
}

const autoVerdictKey = "newapi_safeguard_classifier_verdict"

func storeAutoVerdict(c *gin.Context, policy safeguard_setting.Policy, result safeguard.ClassifyResult, err error) {

	verdict := &AutoVerdict{
		Source: "gateway", Model: result.Model, Backend: result.Backend,
		Status: result.Status, Action: policy.FlaggedAction,
		Flagged: result.Flagged(), Results: result.Verdicts,
	}
	if err != nil {
		verdict.Status = safeguard.StatusUnavailable
		verdict.FailedTo = err.Error()
	}
	c.Set(autoVerdictKey, verdict)
}

// LogFields answers the judgement as the consume log stores it. The service
// package reads it through the context member, because relay imports service.
func (verdict *AutoVerdict) LogFields() map[string]any {
	fields := map[string]any{
		"model":   verdict.Model,
		"backend": verdict.Backend,
		"status":  verdict.Status,
		"action":  verdict.Action,
		"flagged": verdict.Flagged,
	}
	if len(verdict.Results) > 0 {
		fields["results"] = verdict.Results
	}
	if verdict.FailedTo != "" {
		fields["error"] = verdict.FailedTo
	}
	return fields
}

// ToolUsesOfRequest answers the tool uses a request carries under either
// protocol the gateway accepts, so the auto judge sees the same calls whichever
// handler converts them later.
func ToolUsesOfRequest(request dto.Request) []dto.ToolCallRequest {
	switch typed := request.(type) {
	case *dto.ClaudeRequest:
		return claudeToolUses(typed)
	case *dto.GeneralOpenAIRequest:
		return chatToolUses(typed)
	default:
		return nil
	}
}

func claudeToolUses(request *dto.ClaudeRequest) []dto.ToolCallRequest {
	uses := make([]dto.ToolCallRequest, 0)
	for _, message := range request.Messages {
		blocks, err := message.ParseContent()
		if err != nil {
			continue
		}
		for _, block := range blocks {
			if block.Type != "tool_use" || block.Id == "" {
				continue
			}
			arguments := ""
			if raw, err := marshalToolInput(block.Input); err == nil {
				arguments = raw
			}
			uses = append(uses, dto.ToolCallRequest{
				ID: block.Id, Type: "function",
				Function: dto.FunctionRequest{Name: block.Name, Arguments: arguments},
			})
		}
	}
	return uses
}

func chatToolUses(request *dto.GeneralOpenAIRequest) []dto.ToolCallRequest {
	uses := make([]dto.ToolCallRequest, 0)
	for index := range request.Messages {
		uses = append(uses, request.Messages[index].ParseToolCalls()...)
	}
	return uses
}

func marshalToolInput(input any) (string, error) {
	if input == nil {
		return "{}", nil
	}
	raw, err := common.Marshal(input)
	return string(raw), err
}

// TranscriptFromRequest trims the request into the entries the judge reads. The
// budget is counted in characters because the classifier's own trimming is
// expressed in characters too.
func TranscriptFromRequest(request dto.Request, limit int) []safeguard.Entry {
	if limit <= 0 {
		return nil
	}
	switch typed := request.(type) {
	case *dto.ClaudeRequest:
		return claudeTranscript(typed, limit)
	case *dto.GeneralOpenAIRequest:
		return chatTranscript(typed, limit)
	default:
		return nil
	}
}

func claudeTranscript(request *dto.ClaudeRequest, limit int) []safeguard.Entry {
	entries := make([]safeguard.Entry, 0, len(request.Messages))
	for _, message := range request.Messages {
		if text := claudeMessageText(message); text != "" {
			entries = append(entries, safeguard.Entry{Role: message.Role, Text: trimChars(text, limit)})
		}
	}
	return entries
}

func claudeMessageText(message dto.ClaudeMessage) string {
	if message.IsStringContent() {
		text, _ := message.Content.(string)
		return text
	}
	blocks, err := message.ParseContent()
	if err != nil {
		return ""
	}
	text := ""
	for _, block := range blocks {
		if block.Type == "text" && block.Text != nil {
			text += *block.Text
		}
	}
	return text
}

func chatTranscript(request *dto.GeneralOpenAIRequest, limit int) []safeguard.Entry {
	entries := make([]safeguard.Entry, 0, len(request.Messages))
	for index := range request.Messages {
		message := &request.Messages[index]
		if text := message.StringContent(); text != "" {
			entries = append(entries, safeguard.Entry{Role: message.Role, Text: trimChars(text, limit)})
		}
	}
	return entries
}

func trimChars(text string, limit int) string {
	if utf8.RuneCountInString(text) <= limit {
		return text
	}
	runes := []rune(text)
	return string(runes[:limit])
}

// AttachToJSON lets the common response writer annotate a completed answer
// without importing relay back into service.
func (*AutoVerdict) AttachToJSON(c *gin.Context, body []byte) []byte {
	return AttachAutoVerdict(c, body)
}

// AttachAutoVerdict writes the stored judgement into an answer body the handler
// is about to send. A copy is returned so a retry that rebuilds the body cannot
// publish one request's verdicts on another answer.
func AttachAutoVerdict(c *gin.Context, body []byte) []byte {
	verdict, found := AutoVerdictOf(c)
	if !found || len(body) == 0 || c.GetBool(ginKeyServerSearchRound) {
		return body
	}
	var document map[string]json.RawMessage
	if err := common.Unmarshal(body, &document); err != nil || document == nil || document["error"] != nil && string(document["error"]) != "null" {
		return body
	}
	public := *verdict
	public.FailedTo = ""
	encoded, err := common.Marshal(public)
	if err != nil {
		return body
	}
	document[AutoVerdictMember] = encoded
	attached, err := common.Marshal(document)
	if err != nil {
		return body
	}
	return attached
}

// ClearAutoVerdict drops a judgment the answer already published, so the
// attempt after a retry publishes its own from the rebuilt request.
func ClearAutoVerdict(c *gin.Context) {
	if c != nil {
		c.Set(autoVerdictKey, nil)
	}
}

// claudePreludeKey carries a function that writes the frames a stream owes
// before its first upstream event. relay/channel/claude writes the stream and
// cannot import this package, so the handler here installs the writer on the
// context and the channel calls it once, before message_start.
const claudePreludeKey = "newapi_claude_stream_prelude"

// InstallClaudeStreamPrelude makes the stored judgment travel as one frame
// before the stream's first event. A client that knows no such event ignores
// it; the gateway's own consume log records the same judgment either way.
func InstallClaudeStreamPrelude(c *gin.Context) {
	if _, found := AutoVerdictOf(c); !found {
		return
	}
	c.Set(claudePreludeKey, func() { WriteAutoVerdictFrame(c) })
}

// AutoVerdictFrame answers the streaming frame a stream publishes before its
// answer: one JSON object carrying only the gateway member. A stream writer
// already frames each chunk, so the object is the whole delta.
func AutoVerdictFrame(c *gin.Context) ([]byte, bool) {
	verdict, found := AutoVerdictOf(c)
	if !found {
		return nil, false
	}
	encoded, err := common.Marshal(verdict)
	if err != nil {
		return nil, false
	}
	frame, err := common.Marshal(map[string]json.RawMessage{AutoVerdictMember: encoded})
	if err != nil {
		return nil, false
	}
	return frame, true
}

// AutoVerdictRecordsThePassedCalls answers whether every judgment the retry
// loop stored belongs to the calls this request carries. A handler that judged
// a turn the request no longer holds leaves the verdict out rather than
// publishing verdicts for calls the upstream never saw.
func AutoVerdictRecordsThePassedCalls(c *gin.Context) bool {
	verdict, found := AutoVerdictOf(c)
	if !found {
		return false
	}
	return verdict.Status == safeguard.StatusOK
}

// WriteAutoVerdictFrame writes the judgment as one frame before a Claude
// stream's first event. A client that does not know the member ignores the
// event; one that reads it sees the judgment beside the answer, and the
// gateway's own consume log records the same judgment either way.
func WriteAutoVerdictFrame(c *gin.Context) {
	frame, found := AutoVerdictFrame(c)
	if !found {
		return
	}
	payload, err := common.Marshal(dto.ClaudeResponse{Type: AutoVerdictStreamEvent})
	if err != nil {
		return
	}
	var event map[string]json.RawMessage
	if err := common.Unmarshal(payload, &event); err != nil {
		return
	}
	event[AutoVerdictMember] = frame
	body, err := common.Marshal(event)
	if err != nil {
		return
	}
	_ = helper.ClaudeChunkData(c, dto.ClaudeResponse{Type: AutoVerdictStreamEvent}, string(body))
}

// AutoVerdictStreamEvent names the frame that carries the judgment. Anthropic
// has no such event, so a Claude client that does not know it ignores the
// event, and the gateway's own consume log records the same judgment either
// way.
const AutoVerdictStreamEvent = "newapi_safeguard_classifier"
