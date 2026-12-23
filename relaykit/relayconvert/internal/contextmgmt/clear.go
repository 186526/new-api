// Package contextmgmt applies the client-side history edits a Claude request
// asks for, for upstreams that ignore context_management.
//
// Anthropic runs these edits server-side before reading the prompt. An OpenAI
// or Gemini upstream would ignore the field, so a converted request keeps the
// edit unapplied and keeps paying for the context the client meant to trim.
// Only the clear_tool_uses_20250919 strategy is implemented here; other edit
// types belong to their own converters. A compaction edit is recognised by
// ParseCompaction and answered by the host's summarization path, never by
// Apply.
package contextmgmt

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/internal/convdiag"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/QuantumNous/new-api/relaykit/types"
)

const (
	// StrategyClearToolUses is the edit type of Anthropic's tool-result
	// clearing strategy.
	StrategyClearToolUses = "clear_tool_uses_20250919"

	// StrategyCompact is the edit type that summarizes older turns into one
	// summary the client keeps instead of the history it covered.
	StrategyCompact = "compact_20260112"

	// DefaultMinimumTokens is the trigger used when the request names no
	// input_tokens trigger.
	DefaultMinimumTokens = 20000

	// DefaultKeepToolUses is the number of newest tool_use/tool_result pairs
	// preserved when the request names no keep value.
	DefaultKeepToolUses = 3
)

// Trigger is the trigger object of a clear_tool_uses edit: the strategy
// activates once the estimated input exceeds Value. Only input_tokens is read;
// any other type falls back to the input estimate.
type Trigger struct {
	Type  string `json:"type"`
	Value int    `json:"value"`
}

// Keep is the keep object: the number of newest tool_use/tool_result pairs the
// strategy never removes.
type Keep struct {
	Type  string `json:"type"`
	Value int    `json:"value"`
}

// ClearAtLeast is the minimum number of input tokens a successful clearing has
// to recover. When the full clear recovers less, the strategy does not run, so
// the prompt prefix and its cache stay untouched.
type ClearAtLeast struct {
	Type  string `json:"type"`
	Value int    `json:"value"`
}

// ClearToolUses is one clear_tool_uses_20250919 edit. Only the members the
// gateway reads are modelled; Type identifies the strategy inside edits.
type ClearToolUses struct {
	Type            string        `json:"type"`
	Trigger         *Trigger      `json:"trigger"`
	Keep            *Keep         `json:"keep"`
	ClearAtLeast    *ClearAtLeast `json:"clear_at_least"`
	ExcludeTools    []string      `json:"exclude_tools"`
	ClearToolInputs *bool         `json:"clear_tool_inputs"`
}

// ClearedResult reports what Apply did, or what it declined to do. When the
// edit was skipped, RecoveredTokens is the amount a full clear would have
// recovered and Reasons names the decision.
type ClearedResult struct {
	Applied         bool
	RemovedPairs    int
	RecoveredTokens int
	Reasons         []string
}

// Parse reads a context_management value. It accepts the current Anthropic
// shape, {"edits":[{"type":"clear_tool_uses_20250919", ...}]}, and a bare
// strategy object, which some clients send directly. A missing, null or
// unparsable value reports false: the caller leaves the history alone rather
// than failing the relay over an optional edit.
func Parse(raw json.RawMessage) (*ClearToolUses, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, false
	}
	var envelope struct {
		Edits []json.RawMessage `json:"edits"`
		Type  string            `json:"type"`
	}
	if err := kitutil.Unmarshal(trimmed, &envelope); err != nil {
		return nil, false
	}
	candidates := envelope.Edits
	if len(candidates) == 0 && envelope.Type != "" {
		candidates = []json.RawMessage{trimmed}
	}
	for _, candidate := range candidates {
		edit, ok := parseStrategy(candidate)
		if ok {
			return edit, true
		}
	}
	return nil, false
}

// ParseCompaction reports whether a context_management value asks for the
// compact_20260112 edit. The edit carries no translation here: the host
// answers it through its own summarization path, so only its presence is read.
func ParseCompaction(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return false
	}
	var envelope struct {
		Edits []json.RawMessage `json:"edits"`
		Type  string            `json:"type"`
	}
	if err := kitutil.Unmarshal(trimmed, &envelope); err != nil {
		return false
	}
	candidates := envelope.Edits
	if len(candidates) == 0 && envelope.Type != "" {
		candidates = []json.RawMessage{trimmed}
	}
	for _, candidate := range candidates {
		var edit struct {
			Type string `json:"type"`
		}
		if err := kitutil.Unmarshal(candidate, &edit); err != nil {
			continue
		}
		if edit.Type == StrategyCompact {
			return true
		}
	}
	return false
}

// parseStrategy decodes one edit and reports false for another strategy. A
// malformed member is left zero rather than rejected, matching how Anthropic
// treats a null trigger or keep: the default applies.
func parseStrategy(raw json.RawMessage) (*ClearToolUses, bool) {
	var edit ClearToolUses
	if err := kitutil.Unmarshal(raw, &edit); err != nil {
		return nil, false
	}
	if edit.Type != StrategyClearToolUses {
		return nil, false
	}
	return &edit, true
}

// Apply runs the edit on request.Messages in place and returns what it did.
//
// estimates must return the input token count of the request as it stands, so
// the caller supplies the same counter it bills with and the recovered amount
// is the difference of two real measurements rather than a guess. A nil
// estimates callback makes the trigger unmeasurable and the edit declines.
//
// minimumTokens is the trigger floor when the request names no input_tokens
// trigger; a value of zero or less selects DefaultMinimumTokens.
func Apply(ctx context.Context, request *dto.ClaudeRequest, estimates func(dto.ClaudeRequest) int, minimumTokens int) (ClearedResult, error) {
	if request == nil || len(request.Messages) == 0 {
		return skip(ctx, "the request carries no messages")
	}
	edit, ok := Parse(request.ContextManagement)
	if !ok {
		return skip(ctx, "no clear_tool_uses_20250919 edit is present")
	}
	if estimates == nil {
		return skip(ctx, "the request carries no input token estimator")
	}
	plan, err := planClear(request, edit, estimates, minimumTokens)
	if err != nil {
		return ClearedResult{}, err
	}
	if len(plan.pairs) == 0 {
		return skip(ctx, plan.reason)
	}
	before := estimates(*request)
	working, err := rewrite(plan, request.Messages)
	if err != nil {
		return ClearedResult{}, err
	}
	updated := *request
	updated.Messages = working
	recovered := before - estimates(updated)
	if plan.minimumRecover > 0 && recovered < plan.minimumRecover {
		return decline(ctx, plan, recovered)
	}
	request.Messages = working
	return accept(ctx, plan, recovered)
}

// skip records why the edit did nothing and returns the same reason.
func skip(ctx context.Context, reason string) (ClearedResult, error) {
	convdiag.Add(ctx, types.ConversionDiagnostic{
		Code:     "context_management_skipped",
		Path:     "context_management",
		Message:  reason,
		Severity: types.ConversionDiagnosticWarning,
	})
	return ClearedResult{Reasons: []string{reason}}, nil
}

// decline reports a clearing that would have recovered too few tokens to be
// worth breaking the prompt cache.
func decline(ctx context.Context, plan *clearPlan, recovered int) (ClearedResult, error) {
	reason := fmt.Sprintf(
		"%d eligible tool pair(s) would recover %d token(s), less than clear_at_least %d; the history was left unchanged",
		len(plan.pairs), recovered, plan.minimumRecover,
	)
	convdiag.Add(ctx, types.ConversionDiagnostic{
		Code:     "context_management_skipped",
		Path:     "context_management",
		Message:  reason,
		Severity: types.ConversionDiagnosticWarning,
	})
	return ClearedResult{RecoveredTokens: recovered, Reasons: []string{reason}}, nil
}

// accept records the applied edit and returns its summary.
func accept(ctx context.Context, plan *clearPlan, recovered int) (ClearedResult, error) {
	reasons := append([]string(nil), plan.reasons...)
	summary := fmt.Sprintf("removed %d tool pair(s) and recovered an estimated %d token(s)", len(plan.pairs), recovered)
	reasons = append(reasons, summary)
	convdiag.Add(ctx, types.ConversionDiagnostic{
		Code:     "context_management_applied",
		Path:     "context_management",
		Message:  summary,
		Severity: types.ConversionDiagnosticWarning,
	})
	return ClearedResult{
		Applied:         true,
		RemovedPairs:    len(plan.pairs),
		RecoveredTokens: recovered,
		Reasons:         reasons,
	}, nil
}

// clearPlan holds the pairs a run would remove and the limits it was checked
// against. reason explains an empty plan; reasons explains an applied one.
type clearPlan struct {
	pairs          []toolPair
	clearInputs    bool
	requiredInputs map[string]map[string]struct{}
	minimumRecover int
	reason         string
	reasons        []string
}

// planClear decides which pairs qualify. It measures the input first so a
// history below the trigger is left byte-for-byte unchanged.
func planClear(request *dto.ClaudeRequest, edit *ClearToolUses, estimates func(dto.ClaudeRequest) int, minimumTokens int) (*clearPlan, error) {
	threshold := triggerValue(edit, minimumTokens)
	inputTokens := estimates(*request)
	if inputTokens < threshold {
		return &clearPlan{
			reason: fmt.Sprintf("the estimated input is %d token(s), below the trigger of %d", inputTokens, threshold),
		}, nil
	}
	turns, err := readTurns(request.Messages)
	if err != nil {
		return nil, err
	}
	plan := &clearPlan{
		clearInputs:    edit.ClearToolInputs != nil && *edit.ClearToolInputs,
		requiredInputs: requiredToolMembers(request.GetTools()),
		reasons:        []string{fmt.Sprintf("the estimated input is %d token(s), at or above the trigger of %d", inputTokens, threshold)},
	}
	if edit.ClearAtLeast != nil && strings.EqualFold(edit.ClearAtLeast.Type, "input_tokens") && edit.ClearAtLeast.Value > 0 {
		plan.minimumRecover = edit.ClearAtLeast.Value
	}
	plan.pairs = eligiblePairs(collectPairs(turns), keepValue(edit), edit.ExcludeTools)
	if len(plan.pairs) == 0 {
		plan.reason = "no tool pair older than the kept tail qualifies for clearing"
	}
	return plan, nil
}

// triggerValue reads the trigger floor from the edit.
func triggerValue(edit *ClearToolUses, minimumTokens int) int {
	if edit.Trigger != nil && strings.EqualFold(edit.Trigger.Type, "input_tokens") && edit.Trigger.Value > 0 {
		return edit.Trigger.Value
	}
	if minimumTokens > 0 {
		return minimumTokens
	}
	return DefaultMinimumTokens
}

// keepValue reads the number of newest pairs to protect.
func keepValue(edit *ClearToolUses) int {
	if edit.Keep != nil && strings.EqualFold(edit.Keep.Type, "tool_uses") && edit.Keep.Value >= 0 {
		return edit.Keep.Value
	}
	return DefaultKeepToolUses
}

// readTurns parses every message that carries blocks; a string-content message
// stays a string and is never touched.
func readTurns(messages []dto.ClaudeMessage) ([]historyTurn, error) {
	turns := make([]historyTurn, len(messages))
	for index := range messages {
		if messages[index].IsStringContent() {
			continue
		}
		blocks, err := messages[index].ParseContent()
		if err != nil {
			return nil, err
		}
		turns[index] = historyTurn{blocks: blocks}
	}
	return turns, nil
}

// historyTurn holds one message's decoded blocks. A string-content message has
// none, which is what keeps it out of every edit.
type historyTurn struct {
	blocks []dto.ClaudeMediaMessage
}

// toolPair names one tool_use and the call id its tool_result answers.
type toolPair struct {
	name   string
	callID string
}

// collectPairs matches each tool_use with a later tool_result that names it,
// in call order. A call without a result is not a pair: there is nothing to
// remove together with it, and the sanitize step repairs it instead.
func collectPairs(turns []historyTurn) []toolPair {
	pairs := make([]toolPair, 0)
	for callTurn := range turns {
		for _, block := range turns[callTurn].blocks {
			if block.Type != "tool_use" || block.Id == "" {
				continue
			}
			if !hasResult(turns, block.Id, callTurn) {
				continue
			}
			pairs = append(pairs, toolPair{name: block.Name, callID: block.Id})
		}
	}
	return pairs
}

// hasResult reports whether a tool_result for this call appears in a later
// turn.
func hasResult(turns []historyTurn, callID string, callTurn int) bool {
	for resultTurn := callTurn + 1; resultTurn < len(turns); resultTurn++ {
		for _, block := range turns[resultTurn].blocks {
			if block.Type == "tool_result" && block.ToolUseId == callID {
				return true
			}
		}
	}
	return false
}

// eligiblePairs returns the pairs older than the newest keepCount pairs and
// not named in excluded, oldest first.
func eligiblePairs(pairs []toolPair, keepCount int, excluded []string) []toolPair {
	if keepCount < 0 {
		keepCount = 0
	}
	tailStart := len(pairs) - keepCount
	if tailStart < 0 {
		tailStart = 0
	}
	eligible := make([]toolPair, 0, tailStart)
	for _, pair := range pairs[:tailStart] {
		if slices.Contains(excluded, pair.name) {
			continue
		}
		eligible = append(eligible, pair)
	}
	return eligible
}

// rewrite returns a copy of the history with every planned pair cleared. The
// tool_result always goes; the tool_use goes with it unless clear_tool_inputs
// asks to keep the call visible with its optional arguments emptied. A message
// whose blocks all disappear is dropped; message order is otherwise unchanged
// so the prompt prefix still matches its cache.
func rewrite(plan *clearPlan, messages []dto.ClaudeMessage) ([]dto.ClaudeMessage, error) {
	cleared := make(map[string]string, len(plan.pairs))
	for _, pair := range plan.pairs {
		cleared[pair.callID] = pair.name
	}
	rewritten := make([]dto.ClaudeMessage, 0, len(messages))
	for index := range messages {
		if messages[index].IsStringContent() {
			rewritten = append(rewritten, messages[index])
			continue
		}
		blocks, err := messages[index].ParseContent()
		if err != nil {
			return nil, err
		}
		kept := make([]dto.ClaudeMediaMessage, 0, len(blocks))
		for blockIndex := range blocks {
			block := &blocks[blockIndex]
			if block.Type == "tool_use" {
				if toolName, ok := cleared[block.Id]; ok {
					if plan.clearInputs {
						trimInput(block, toolName, plan.requiredInputs)
						kept = append(kept, *block)
					}
					continue
				}
			}
			if block.Type == "tool_result" {
				if _, ok := cleared[block.ToolUseId]; ok {
					continue
				}
			}
			kept = append(kept, *block)
		}
		if len(kept) == 0 {
			continue
		}
		message := messages[index]
		message.Content = kept
		rewritten = append(rewritten, message)
	}
	return rewritten, nil
}

// trimInput empties every optional member of an input object, keeping the keys
// the tool schema marks required. An input that is not an object, or a tool
// whose definition or schema is missing, is left untouched: without a schema
// no key can be shown to be optional.
func trimInput(block *dto.ClaudeMediaMessage, toolName string, requiredInputs map[string]map[string]struct{}) {
	required, ok := requiredInputs[toolName]
	if !ok {
		return
	}
	object, ok := block.Input.(map[string]any)
	if !ok {
		return
	}
	kept := make(map[string]any, len(required))
	for key, value := range object {
		if _, ok := required[key]; ok {
			kept[key] = value
		}
	}
	block.Input = kept
}

// requiredToolMembers reports each tool's required input keys. A tool absent
// from the map has no usable schema, so its input is never trimmed.
func requiredToolMembers(tools []any) map[string]map[string]struct{} {
	required := make(map[string]map[string]struct{})
	for _, raw := range tools {
		encoded, err := kitutil.Marshal(raw)
		if err != nil {
			continue
		}
		var tool struct {
			Name        string          `json:"name"`
			InputSchema json.RawMessage `json:"input_schema"`
		}
		if err := kitutil.Unmarshal(encoded, &tool); err != nil || tool.Name == "" || !isJSONObject(tool.InputSchema) {
			continue
		}
		var schema struct {
			Required []string `json:"required"`
		}
		if err := kitutil.Unmarshal(tool.InputSchema, &schema); err != nil {
			continue
		}
		keys := make(map[string]struct{}, len(schema.Required))
		for _, key := range schema.Required {
			keys[key] = struct{}{}
		}
		required[tool.Name] = keys
	}
	return required
}

// isJSONObject reports whether the raw value is a JSON object rather than
// absent, null or a scalar.
func isJSONObject(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) > 0 && trimmed[0] == '{'
}
