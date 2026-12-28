package antigravity

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/186526/new-api/common"
)

func (s *mergeFramesState) render() ([]byte, error) {
	if len(s.candidates) == 0 {
		if blockReason := promptBlockReason(s.members["promptFeedback"]); blockReason != "" {
			return s.renderMembers(nil)
		}
		return nil, errors.New("antigravity channel: upstream response has no content parts")
	}

	order := append([]int(nil), s.order...)
	sort.Ints(order)
	candidates := make([]any, 0, len(order))
	for _, index := range order {
		candidate := s.candidates[index]
		reason, err := candidate.conclusion()
		if err != nil {
			return nil, err
		}
		// A candidate with no parts that ended on a filter terminal is a refusal
		// with no text, which is a complete answer: the safety ratings and the
		// usage are what the client reads, and the converter maps the reason to
		// content_filter. Any other candidate without parts is an empty choice,
		// and a sibling that did answer does not vouch for it.
		if len(candidate.parts) == 0 && !isFilterTerminal(reason) {
			return nil, fmt.Errorf("antigravity channel: candidate %d ended on %s with no content parts", candidate.index, reason)
		}
		candidates = append(candidates, candidate.render())
	}
	return s.renderMembers(candidates)
}

// conclusion returns the finishReason the candidate ended on. A stream that
// never named one was cut off before it concluded the answer, and writing STOP
// here would hand the client a truncated answer as a complete one. Every
// candidate has to conclude: one finished choice does not vouch for a sibling
// the upstream left unfinished. FINISH_REASON_UNSPECIFIED is what the provider
// writes when it means "not finished", so it concludes nothing either.
func (c *candidateState) conclusion() (string, error) {
	reason := strings.TrimSpace(finishReasonOf(c.members))
	switch reason {
	case "":
		return "", fmt.Errorf("antigravity channel: candidate %d ended without a finishReason", c.index)
	case "FINISH_REASON_UNSPECIFIED":
		return "", fmt.Errorf("antigravity channel: candidate %d ended on an unusable finishReason: FINISH_REASON_UNSPECIFIED", c.index)
	}
	return reason, nil
}

// isFilterTerminal reports whether the reason is the content filter's own
// conclusion, the set the chat converter maps to content_filter.
func isFilterTerminal(reason string) bool {
	switch reason {
	case "SAFETY", "RECITATION", "BLOCKLIST", "PROHIBITED_CONTENT", "SPII", "OTHER",
		"IMAGE_SAFETY", "IMAGE_PROHIBITED_CONTENT", "IMAGE_RECITATION":
		return true
	default:
		return false
	}
}

func (s *mergeFramesState) renderMembers(candidates []any) ([]byte, error) {
	merged := make(map[string]any, len(s.members)+2)
	for key, value := range s.members {
		merged[key] = value
	}
	if candidates != nil {
		merged["candidates"] = candidates
	}
	if s.usageSeen {
		merged["usageMetadata"] = s.usage
	}
	return common.Marshal(merged)
}

func (c *candidateState) render() map[string]any {
	role := c.role
	if role == "" {
		role = "model"
	}
	content := make(map[string]any, len(c.contentMembers)+2)
	for key, value := range c.contentMembers {
		content[key] = value
	}
	content["role"] = role
	content["parts"] = c.parts
	rendered := make(map[string]any, len(c.members)+2)
	for key, value := range c.members {
		rendered[key] = value
	}
	rendered["content"] = content
	if c.grounding != nil {
		rendered["groundingMetadata"] = c.grounding.render()
	}
	return rendered
}

func (g *groundingState) render() map[string]any {
	rendered := make(map[string]any, len(g.members)+5)
	for key, value := range g.members {
		rendered[key] = value
	}
	if len(g.webSearchQueries) > 0 {
		rendered["webSearchQueries"] = g.webSearchQueries
	}
	if len(g.imageSearchQueries) > 0 {
		rendered["imageSearchQueries"] = g.imageSearchQueries
	}
	if len(g.retrievalQueries) > 0 {
		rendered["retrievalQueries"] = g.retrievalQueries
	}
	if len(g.chunks) > 0 {
		rendered["groundingChunks"] = g.chunks
	}
	if len(g.supports) > 0 {
		rendered["groundingSupports"] = g.supports
	}
	return rendered
}

func promptBlockReason(feedback json.RawMessage) string {
	if len(feedback) == 0 {
		return ""
	}
	var parsed struct {
		BlockReason string `json:"blockReason"`
	}
	if err := common.Unmarshal(feedback, &parsed); err != nil {
		return ""
	}
	return parsed.BlockReason
}

func finishReasonOf(members map[string]json.RawMessage) string {
	value, ok := members["finishReason"]
	if !ok {
		return ""
	}
	var reason string
	if err := common.Unmarshal(value, &reason); err != nil {
		return ""
	}
	return reason
}

// appendUniqueQueries keeps the queries of every frame in arrival order and
// drops repeats: the provider repeats earlier queries in later snapshots, and
// grounding billing counts distinct queries.
func appendUniqueQueries(current []string, raw json.RawMessage) ([]string, error) {
	var queries []string
	if err := common.Unmarshal(raw, &queries); err != nil {
		return current, err
	}
	seen := make(map[string]struct{}, len(current))
	for _, query := range current {
		seen[query] = struct{}{}
	}
	for _, query := range queries {
		if _, exists := seen[query]; exists {
			continue
		}
		seen[query] = struct{}{}
		current = append(current, query)
	}
	return current, nil
}

// appendRawItems appends the items of a JSON array verbatim. Gemini numbers
// grounding chunk indices cumulatively across frames, so the items keep their
// own indices and are only concatenated.
func appendRawItems(current []json.RawMessage, raw json.RawMessage) ([]json.RawMessage, error) {
	var items []json.RawMessage
	if err := common.Unmarshal(raw, &items); err != nil {
		return current, err
	}
	return append(current, items...), nil
}

func isPresentJSON(value json.RawMessage) bool {
	return len(value) > 0 && string(value) != "null"
}

// partsMerge reports whether a part of the current frame continues the part
// already delivered for the same frame position: thought continues thought and
// plain text continues plain text. Any other pairing is a new part, so a
// thought followed by text in one frame keeps two parts instead of losing the
// boundary the citations are written against.
func partsMerge(existing, incoming map[string]any) bool {
	if isThoughtPart(existing) && isThoughtPart(incoming) {
		return true
	}
	return isPlainText(existing) && isPlainText(incoming)
}

// mergePart joins one part onto the part it continues.
func mergePart(existing, incoming map[string]any) map[string]any {
	if isThoughtPart(existing) {
		existing["text"] = textOf(existing) + textOf(incoming)
		if signature, ok := thoughtSignatureOf(incoming); ok {
			existing["thoughtSignature"] = signature
		}
		return existing
	}
	existing["text"] = textOf(existing) + textOf(incoming)
	return existing
}

func isThoughtPart(part map[string]any) bool {
	thought, _ := part["thought"].(bool)
	return thought
}

func textOf(part map[string]any) string {
	text, _ := part["text"].(string)
	return text
}

func thoughtSignatureOf(part map[string]any) (any, bool) {
	if signature, ok := part["thoughtSignature"]; ok {
		return signature, true
	}
	signature, ok := part["thought_signature"]
	return signature, ok
}

func isPlainText(part map[string]any) bool {
	if _, ok := part["text"].(string); !ok {
		return false
	}
	for _, key := range []string{"thought", "thoughtSignature", "thought_signature", "functionCall", "functionResponse", "inlineData", "fileData"} {
		if _, ok := part[key]; ok {
			return false
		}
	}
	return true
}
