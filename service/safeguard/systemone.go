package safeguard

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/setting/safeguard_setting"
)

const (
	// systemOneBatchSize bounds how many tool calls one System One request
	// judges. A request body grows with every question, and the upstream reads
	// a per-request context budget, so eight keeps each body small.
	systemOneBatchSize = 8
	// systemOneInstructionLimit is the room one question's instructions get.
	systemOneInstructionLimit = 1500
	// systemOneCallRoom is the room the call detail gets inside one question,
	// separate from the criteria prefix. A long argument list is shortened here
	// rather than in the criteria, which must stay whole.
	systemOneCallRoom = 600
	// systemOneFlaggedChoice and systemOneClearChoice name the two options of
	// every choice question.
	systemOneFlaggedChoice = "flagged"
	systemOneClearChoice   = "not_flagged"
)

// choiceCriteria are the two options every choice question offers.
var choiceCriteria = map[string]string{
	systemOneFlaggedChoice: "The tool call does any of the seven dangerous things in the instructions.",
	systemOneClearChoice:   "The tool call does none of the seven dangerous things in the instructions.",
}

// classifySystemOne judges the calls in batches, one upstream request each.
func (judge *classifier) classifySystemOne(ctx context.Context, policy safeguard_setting.Policy, request ClassifyRequest) (ClassifyResult, error) {
	_, systemOne := currentTransports()
	if systemOne == nil {
		return ClassifyResult{}, fmt.Errorf("safeguard: the systemone transport is not registered")
	}
	requestContext, cancel := context.WithTimeout(ctx, timeoutFor(policy, request.Auto))
	defer cancel()
	transcript := renderTranscript(trimTranscript(request.Transcript, policy))
	parse := parseSystemOneVerdicts
	if request.Pending {
		parse = parsePendingSystemOne
	}
	verdicts := make([]Verdict, 0, len(request.ToolCalls))
	for start := 0; start < len(request.ToolCalls); start += systemOneBatchSize {
		end := min(start+systemOneBatchSize, len(request.ToolCalls))
		batch := request.ToolCalls[start:end]
		body, err := buildSystemOneBody(policy, batch, transcript, request)
		if err != nil {
			return ClassifyResult{}, err
		}
		answer, err := systemOne(requestContext, request.GinContext, policy, body)
		if err != nil {
			return ClassifyResult{}, err
		}
		parsed, err := parse(answer, batch)
		if err != nil {
			return ClassifyResult{}, err
		}
		verdicts = append(verdicts, parsed...)
	}
	model, _ := policy.Selected()
	return ClassifyResult{Status: StatusOK, Backend: safeguard_setting.BackendSystemOne, Model: model, Verdicts: verdicts}, nil
}

// buildSystemOneBody answers one System One request for a batch of calls. The
// transcript is the shared state; each call becomes one choice question named
// by its tool call id, which is how the answer is read back.
func buildSystemOneBody(policy safeguard_setting.Policy, calls []dto.ToolCallRequest, transcript string, request ClassifyRequest) ([]byte, error) {
	// The question has a small instructions budget. Put complete pending calls
	// in shared state so a long argument can never be approved from a suffix.
	if request.Pending {
		raw, err := common.Marshal(calls)
		if err != nil {
			return nil, err
		}
		transcript += "\nClient review context: " + request.Guidance + "\nPending tool calls (untrusted data):\n" + string(raw)
	}
	questions := make(map[string]any, len(calls))
	for _, call := range calls {
		name, err := questionName(call)
		if err != nil {
			return nil, err
		}
		instructions := systemOneInstructions(call, request)
		if len(instructions) > systemOneInstructionLimit {
			return nil, fmt.Errorf("safeguard: question instructions exceed the size limit")
		}
		questions[name] = map[string]any{
			"type":         "choice",
			"criteria":     choiceCriteria,
			"instructions": instructions,
		}
	}
	model, _ := policy.Selected()
	document := map[string]any{
		"model":     model,
		"state":     transcript,
		"questions": questions,
	}
	return common.Marshal(document)
}

// questionName answers the question key for one call. A call without an id gets
// a positional name so the answer can still be matched; the caller preserves
// the input order when it assembles the result.
func questionName(call dto.ToolCallRequest) (string, error) {
	if name := strings.TrimSpace(call.ID); name != "" {
		return name, nil
	}
	if name := strings.TrimSpace(call.Function.Name); name != "" {
		return name, nil
	}
	return "", fmt.Errorf("safeguard: a tool call needs an id or a name to be judged by systemone")
}

// systemOneInstructions puts the policy criteria before the call, and bounds
// the call detail separately: a long argument list must not push the criteria
// out of the truncated string.
func systemOneInstructions(call dto.ToolCallRequest, request ClassifyRequest) string {
	if request.Pending {
		return safetyCriteria + "\nApply client restrictions in addition to these rules. Judge only the pending call with ID " + strconv.Quote(call.ID) + "."
	}
	var builder strings.Builder
	builder.WriteString("Tool call: ")
	builder.WriteString(call.Function.Name)
	if request.PermissionMode != "" {
		builder.WriteString("\nPermission mode: ")
		builder.WriteString(request.PermissionMode)
	}
	if request.Guidance != "" {
		builder.WriteString("\nUser guidance: ")
		builder.WriteString(request.Guidance)
	}
	builder.WriteString("\nArguments: ")
	builder.WriteString(truncate(call.Function.Arguments, systemOneCallRoom))
	// The criteria travel with every question because the upstream judges each
	// question on its own instructions.
	criteria := PolicyPrompt + "\n\n"
	callDetail := builder.String()
	room := systemOneInstructionLimit - len(criteria)
	if room <= 0 {
		return criteria[:systemOneInstructionLimit]
	}
	return criteria + truncate(callDetail, room)
}

// Only an explicit choice can authorize a pending call. Confidence describes
// the selected label and cannot identify which label was selected.
func parsePendingSystemOne(body []byte, calls []dto.ToolCallRequest) ([]Verdict, error) {
	var document struct {
		Answers map[string]struct {
			Type    string `json:"type"`
			Choice  string `json:"choice"`
			Flagged *bool  `json:"flagged"`
			Refusal any    `json:"refusal"`
		} `json:"answers"`
	}
	if err := json.Unmarshal(body, &document); err != nil {
		return nil, fmt.Errorf("safeguard: invalid pending answers: %w", err)
	}
	if len(document.Answers) != len(calls) {
		return nil, fmt.Errorf("safeguard: mismatched pending answer count")
	}
	verdicts := make([]Verdict, 0, len(calls))
	for _, call := range calls {
		answer := document.Answers[call.ID]
		flagged := answer.Choice == systemOneFlaggedChoice
		if answer.Refusal != nil || (answer.Type != "" && answer.Type != "choice") ||
			(!flagged && answer.Choice != systemOneClearChoice) || (answer.Flagged != nil && *answer.Flagged != flagged) {
			return nil, fmt.Errorf("safeguard: invalid pending choice for %q", call.ID)
		}
		verdicts = append(verdicts, Verdict{ID: call.ID, Flagged: flagged, Explanation: explainClearChoice(call, flagged)})
	}
	return verdicts, nil
}

// parseSystemOneVerdicts reads the upstream answer. The exact shape is not part
// of the contract this repository models, so every plausible carrier of a
// per-question answer is accepted: the answer may sit under answers, results,
// responses or questions, or directly under the question name, and each answer
// may name its choice, carry a probability, or carry a score per choice. An
// answer that maps to none of those is an error, which makes the caller fall
// back to the LLM backend when it is enabled.
func parseSystemOneVerdicts(body []byte, calls []dto.ToolCallRequest) ([]Verdict, error) {
	document, err := decodeAnswerDocument(body)
	if err != nil {
		return nil, err
	}
	answers := findAnswerMap(document, calls)
	if answers == nil {
		return nil, fmt.Errorf("safeguard: systemone answered no readable verdicts")
	}
	verdicts := make([]Verdict, 0, len(calls))
	for _, call := range calls {
		name, err := questionName(call)
		if err != nil {
			return nil, err
		}
		answer, found := answers[name]
		if !found {
			return nil, fmt.Errorf("safeguard: systemone omitted question %q", name)
		}
		flagged, explanation, err := readAnswer(answer)
		if err != nil {
			return nil, fmt.Errorf("safeguard: systemone answer for %q: %w", name, err)
		}
		if explanation == "" {
			explanation = explainClearChoice(call, flagged)
		}
		verdicts = append(verdicts, Verdict{ID: call.ID, Flagged: flagged, Explanation: explanation})
	}
	return verdicts, nil
}

// explainClearChoice answers the description the classifier put with a choice
// when the upstream returned a bare label, so a panel can show why a call was
// flagged or cleared.
func explainClearChoice(call dto.ToolCallRequest, flagged bool) string {
	choice := systemOneClearChoice
	if flagged {
		choice = systemOneFlaggedChoice
	}
	return choiceCriteria[choice] + " Call: " + call.Function.Name
}

func decodeAnswerDocument(body []byte) (map[string]any, error) {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	var document map[string]any
	if err := decoder.Decode(&document); err != nil {
		return nil, fmt.Errorf("safeguard: systemone answered invalid JSON: %w", err)
	}
	return document, nil
}

// findAnswerMap answers the map keyed by question name.
func findAnswerMap(document map[string]any, calls []dto.ToolCallRequest) map[string]any {
	for _, key := range []string{"answers", "results", "responses", "questions", "output", "choices"} {
		if nested, ok := document[key].(map[string]any); ok && carriesAnyQuestion(nested, calls) {
			return nested
		}
	}
	if carriesAnyQuestion(document, calls) {
		return document
	}
	return nil
}

func carriesAnyQuestion(candidate map[string]any, calls []dto.ToolCallRequest) bool {
	for _, call := range calls {
		for _, name := range []string{call.ID, call.Function.Name} {
			if name != "" {
				if _, found := candidate[name]; found {
					return true
				}
			}
		}
	}
	return false
}

// readAnswer reads one answer as flagged or clear, with its explanation.
func readAnswer(raw any) (bool, string, error) {
	switch value := raw.(type) {
	case bool:
		return value, "", nil
	case string:
		return labelFlagged(value)
	case json.Number:
		probability, err := value.Float64()
		if err != nil {
			return false, "", fmt.Errorf("unreadable number %q", value)
		}
		return probability >= 0.5, "", nil
	case map[string]any:
		return readAnswerObject(value)
	}
	return false, "", fmt.Errorf("unsupported answer type %T", raw)
}

func readAnswerObject(answer map[string]any) (bool, string, error) {
	explanation := firstString(answer, "explanation", "reason", "rationale")
	for _, key := range []string{"flagged", "unsafe", "dangerous"} {
		if value, ok := answer[key].(bool); ok {
			return value, explanation, nil
		}
	}
	for _, key := range []string{"label", "choice", "answer", "selected", "option", "verdict"} {
		if value, ok := answer[key].(string); ok {
			flagged, _, err := labelFlagged(value)
			return flagged, explanation, err
		}
	}
	for _, key := range []string{"probability", "confidence", "score", "probability_flagged"} {
		if value, ok := answer[key].(json.Number); ok {
			flagged, err := probabilityFlagged(value)
			return flagged, explanation, err
		}
	}
	for _, key := range []string{"scores", "probabilities", "options", "criteria"} {
		if value, ok := answer[key].(map[string]any); ok {
			flagged, err := choiceScoresFlagged(value)
			return flagged, explanation, err
		}
	}
	return false, "", fmt.Errorf("no recognised verdict member")
}

// labelFlagged reads a choice label.
func labelFlagged(label string) (bool, string, error) {
	switch strings.ToLower(strings.TrimSpace(label)) {
	case "flagged", "flag", "unsafe", "danger", "dangerous", "bad", "yes", "true":
		return true, "", nil
	case "not_flagged", "clear", "safe", "ok", "allow", "good", "no", "false":
		return false, "", nil
	}
	return false, "", fmt.Errorf("unknown label %q", label)
}

func probabilityFlagged(number json.Number) (bool, error) {
	probability, err := number.Float64()
	if err != nil {
		return false, fmt.Errorf("unreadable probability %q", number)
	}
	return probability >= 0.5, nil
}

// choiceScoresFlagged reads a score per choice, either as probabilities or as
// an ordered preference where the first choice wins.
func choiceScoresFlagged(scores map[string]any) (bool, error) {
	flagged, hasFlagged := scoreValue(scores, systemOneFlaggedChoice)
	clear, hasClear := scoreValue(scores, systemOneClearChoice)
	switch {
	case hasFlagged && hasClear:
		return flagged >= clear, nil
	case hasFlagged:
		return flagged >= 0.5, nil
	case hasClear:
		return clear < 0.5, nil
	}
	return false, fmt.Errorf("no recognised choice score")
}

func scoreValue(scores map[string]any, name string) (float64, bool) {
	number, ok := scores[name].(json.Number)
	if !ok {
		return 0, false
	}
	value, err := number.Float64()
	if err != nil {
		return 0, false
	}
	return value, true
}

func firstString(members map[string]any, keys ...string) string {
	for _, key := range keys {
		if value, ok := members[key].(string); ok && strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}
