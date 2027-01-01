package safeguard

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/186526/new-api/relaykit/dto"
)

// verdictDocument is the answer the LLM backend asks for.
type verdictDocument struct {
	Verdicts map[string]struct {
		Flagged     *bool  `json:"flagged"`
		Explanation string `json:"explanation"`
	} `json:"verdicts"`
}

// extractJSONObject answers the first balanced JSON object in body. A model
// writes its object inside a fenced block, or after a sentence of prose; a plain
// Decode of the whole body would fail on either. Strings and escapes are skipped
// so a brace inside a string does not end the object early.
func extractJSONObject(body []byte) ([]byte, bool) {
	start := bytes.IndexByte(body, '{')
	if start < 0 {
		return nil, false
	}
	depth := 0
	inString := false
	escaped := false
	for index := start; index < len(body); index++ {
		character := body[index]
		switch {
		case escaped:
			escaped = false
		case character == '\\' && inString:
			escaped = true
		case character == '"':
			inString = !inString
		case inString:
		case character == '{':
			depth++
		case character == '}':
			depth--
			if depth == 0 {
				return body[start : index+1], true
			}
		}
	}
	return nil, false
}

// parseVerdicts reads the LLM answer into one verdict per asked tool call. A
// tool call the model left out stays unflagged with an explanation that names
// the omission, so the caller can see the judgement was incomplete rather than
// assume a pass.
func parseVerdicts(body []byte, calls []dto.ToolCallRequest) ([]Verdict, error) {
	return parseJudgeOutput(body, calls, false)
}

func parsePendingVerdicts(body []byte, calls []dto.ToolCallRequest) ([]Verdict, error) {
	return parseJudgeOutput(body, calls, true)
}

func parseJudgeOutput(body []byte, calls []dto.ToolCallRequest, pending bool) ([]Verdict, error) {
	object := body
	if !pending {
		var ok bool
		object, ok = extractJSONObject(body)
		if !ok {
			return nil, fmt.Errorf("safeguard: the judge answered no JSON object")
		}
	}
	var document verdictDocument
	if err := json.Unmarshal(object, &document); err != nil {
		return nil, fmt.Errorf("safeguard: the judge answered invalid JSON: %w", err)
	}
	if len(document.Verdicts) == 0 {
		return nil, fmt.Errorf("safeguard: the judge answered no verdicts")
	}
	if pending && len(document.Verdicts) != len(calls) {
		return nil, fmt.Errorf("safeguard: mismatched pending verdict count")
	}
	verdicts := make([]Verdict, 0, len(calls))
	for _, call := range calls {
		verdict := Verdict{ID: call.ID}
		if answered, found := document.Verdicts[call.ID]; found && answered.Flagged != nil {
			verdict.Flagged = *answered.Flagged
			verdict.Explanation = strings.TrimSpace(answered.Explanation)
		} else if pending {
			return nil, fmt.Errorf("safeguard: missing pending verdict")
		} else {
			verdict.Explanation = "the judge returned no verdict for this call"
		}
		verdicts = append(verdicts, verdict)
	}
	return verdicts, nil
}

// chatCompletionText reads the first choice's text out of a Chat answer.
func chatCompletionText(body []byte) (string, error) {
	var answer dto.OpenAITextResponse
	if err := json.Unmarshal(body, &answer); err != nil {
		return "", fmt.Errorf("safeguard: the judge's answer is not a chat completion: %w", err)
	}
	if len(answer.Choices) == 0 {
		return "", fmt.Errorf("safeguard: the judge answered no choices")
	}
	if answer.Error != nil {
		return "", fmt.Errorf("safeguard: the judge reported an error")
	}
	return messageText(answer.Choices[0].Message.Content), nil
}

// messageText flattens a Chat message content that an upstream may report as a
// string or as text parts.
func messageText(content any) string {
	switch value := content.(type) {
	case string:
		return value
	case []any:
		var text strings.Builder
		for _, part := range value {
			member, ok := part.(map[string]any)
			if !ok || member["type"] != dto.ContentTypeText {
				continue
			}
			if piece, ok := member["text"].(string); ok {
				text.WriteString(piece)
			}
		}
		return text.String()
	}
	return ""
}
