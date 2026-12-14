package antigravity

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
)

type upstreamErrorEnvelope struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Status  string `json:"status"`
}

// errNoUpstreamFrame is the failure of an upstream that accepted the request and
// then wrote no data frame at all. It is refused like a first frame that cannot
// be read: there is no answer to start, so the stream must not be closed with a
// fabricated one.
var errNoUpstreamFrame = errors.New("antigravity upstream wrote no readable frame")

func upstreamError(raw []byte) error {
	var payload upstreamErrorEnvelope
	if err := common.Unmarshal(raw, &payload); err != nil || payload.Message == "" {
		return fmt.Errorf("antigravity upstream error: %s", strings.TrimSpace(string(raw)))
	}
	status := payload.Status
	if status == "" {
		status = fmt.Sprintf("code=%d", payload.Code)
	}
	return fmt.Errorf("antigravity upstream error: %s: %s", status, payload.Message)
}

// unwrapResponseBody 把非流式上游响应（SSE 聚合成一个 JSON，或单个信封）还原成 Gemini 响应。
func unwrapResponseBody(raw []byte) ([]byte, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, errors.New("antigravity channel: empty upstream response")
	}
	if !bytes.HasPrefix(trimmed, []byte("data:")) {
		return unwrapFrame(trimmed)
	}

	frames := make([][]byte, 0, 16)
	scanner := bufio.NewScanner(bytes.NewReader(trimmed))
	scanner.Buffer(make([]byte, 0, 64*1024), sseMaxBytes)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "" || payload == "[DONE]" {
			continue
		}
		frame, err := unwrapFrame([]byte(payload))
		if err != nil {
			return nil, err
		}
		frames = append(frames, frame)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if len(frames) == 0 {
		return nil, errors.New("antigravity channel: no frames in upstream response")
	}
	return mergeFrames(frames)
}

// unwrapFrame returns the Gemini response one frame carries, or the error it
// states. The frame has to be a JSON object: a null, an array or a bare scalar
// states no answer, and treating it as a missing member silently merged the
// frames after it as if nothing had gone wrong. A frame that names a failure —
// a top-level error, a response.failed envelope, a response whose error or
// status says failed — states that the answer ended badly, so it is refused
// rather than delivered as content.
func unwrapFrame(payload []byte) ([]byte, error) {
	var envelope map[string]json.RawMessage
	if err := common.Unmarshal(payload, &envelope); err != nil || envelope == nil {
		if err == nil {
			err = errors.New("frame is not a JSON object")
		}
		return nil, fmt.Errorf("antigravity channel: invalid frame: %w", err)
	}
	if failure, ok := statedFailure(envelope); ok {
		return nil, failure
	}
	response, ok := envelope["response"]
	if !ok {
		return payload, nil
	}
	if !isPresentJSON(response) {
		return nil, invalidFrame("response", errors.New("frame carries no response object"))
	}
	var fields map[string]json.RawMessage
	if err := common.Unmarshal(response, &fields); err != nil || fields == nil {
		if err == nil {
			err = errors.New("frame carries no response object")
		}
		return nil, invalidFrame("response", err)
	}
	if failure, ok := statedFailure(fields); ok {
		return nil, failure
	}
	if status := statusOf(fields["status"]); status == "failed" {
		return nil, fmt.Errorf("antigravity channel: upstream reported a failed response")
	}
	return response, nil
}

// statedFailure reports the failure a frame or a response states outright: a
// top-level error, an explicit error envelope type, or an error member. An
// explicit envelope names the failure even when the member is empty, so a
// response.failed frame without details still ends the answer as failed.
func statedFailure(fields map[string]json.RawMessage) (error, bool) {
	if kind := statusOf(fields["type"]); kind == "response.failed" || kind == "error" {
		if member, ok := fields["error"]; ok && isPresentJSON(member) {
			return upstreamError(member), true
		}
		if nested, ok := fields["response"]; ok && isPresentJSON(nested) {
			var inner map[string]json.RawMessage
			if common.Unmarshal(nested, &inner) == nil {
				if member, ok := inner["error"]; ok && isPresentJSON(member) {
					return upstreamError(member), true
				}
			}
		}
		return fmt.Errorf("antigravity channel: upstream reported an error frame"), true
	}
	if member, ok := fields["error"]; ok && isPresentJSON(member) {
		return upstreamError(member), true
	}
	return nil, false
}

func statusOf(raw json.RawMessage) string {
	if !isPresentJSON(raw) {
		return ""
	}
	var value string
	if err := common.Unmarshal(raw, &value); err != nil {
		return ""
	}
	return value
}

// mergeFramesState accumulates the members of every frame. A Gemini answer can
// spread one response over many frames: text and candidates arrive in pieces,
// grounding metadata trails the text it cites, and usage is reported in
// cumulative snapshots. Each member is merged the way its own protocol defines,
// so nothing a client reads is dropped between frames.
type mergeFramesState struct {
	candidates map[int]*candidateState
	order      []int
	members    map[string]json.RawMessage
	usage      *dto.GeminiUsageMetadata
	usageSeen  bool
}

type candidateState struct {
	index          int
	parts          []map[string]any
	role           string
	grounding      *groundingState
	contentMembers map[string]json.RawMessage
	members        map[string]json.RawMessage
	// positions maps a part position inside the current frame to the part this
	// candidate already delivered for it. The table is rebuilt for every frame
	// that carries parts, so a citation always resolves against the parts of
	// the frame it arrived with; a frame that starts a new part at position 0
	// does not continue the part the previous frame put there.
	positions []int
	// kinds is the kind of every part the previous parts frame carried. A
	// position may continue the part the previous frame delivered there only
	// while the two frames agree on the kind at every position up to it: a
	// frame that opens with a thought where the last one opened with text
	// starts its own parts, so its text at position 1 no longer joins the text
	// the previous frame left at position 1.
	kinds []partKind
	// frameSpan is the number of parts the frame being absorbed carried. A
	// frame without parts states no positions, so its citations are left as
	// written.
	frameSpan int
}

// partKind is the kind of text a part carries. Only parts of the same kind
// continue each other, so the kinds of the previous frame are what tells the
// frame being absorbed which of its positions still name a part it may join.
type partKind int

const (
	partKindOther partKind = iota
	partKindThought
	partKindPlain
)

func kindOfPart(part map[string]any) partKind {
	if isThoughtPart(part) {
		return partKindThought
	}
	if isPlainText(part) {
		return partKindPlain
	}
	return partKindOther
}

type groundingState struct {
	webSearchQueries   []string
	imageSearchQueries []string
	retrievalQueries   []string
	chunks             []json.RawMessage
	supports           []json.RawMessage
	members            map[string]json.RawMessage
}

// mergeFrames 把多个流式帧合并成一个 Gemini 响应，供非流式下游使用。
func mergeFrames(frames [][]byte) ([]byte, error) {
	state := &mergeFramesState{
		candidates: make(map[int]*candidateState),
		members:    make(map[string]json.RawMessage),
	}
	for _, frame := range frames {
		var parsed map[string]json.RawMessage
		if err := common.Unmarshal(frame, &parsed); err != nil {
			return nil, fmt.Errorf("antigravity channel: invalid frame: %w", err)
		}
		if parsed == nil {
			return nil, errors.New("antigravity channel: invalid frame: not a JSON object")
		}
		if err := state.absorb(parsed); err != nil {
			return nil, err
		}
	}
	return state.render()
}

func (s *mergeFramesState) absorb(frame map[string]json.RawMessage) error {
	for key, value := range frame {
		switch key {
		case "candidates":
			var candidates []map[string]json.RawMessage
			if err := common.Unmarshal(value, &candidates); err != nil {
				return invalidFrame(key, err)
			}
			for _, raw := range candidates {
				candidate, err := s.candidateFor(raw)
				if err != nil {
					return err
				}
				if err := candidate.absorb(raw); err != nil {
					return err
				}
			}
		case "usageMetadata":
			if !isPresentJSON(value) {
				continue
			}
			var incoming dto.GeminiUsageMetadata
			if err := common.Unmarshal(value, &incoming); err != nil {
				return invalidFrame(key, err)
			}
			s.usage = dto.MergeGeminiUsageMetadataNonZero(s.usage, &incoming)
			s.usageSeen = true
		default:
			if isPresentJSON(value) {
				s.members[key] = value
			}
		}
	}
	return nil
}

// candidateFor returns the state the candidate at the frame's index accumulates
// into. An index that is not a number names no candidate, so it is refused
// rather than merged into candidate 0.
func (s *mergeFramesState) candidateFor(raw map[string]json.RawMessage) (*candidateState, error) {
	if len(raw) == 0 {
		return nil, invalidFrame("candidates", errors.New("candidate is not an object"))
	}
	index := 0
	if value, ok := raw["index"]; ok {
		if !isPresentJSON(value) {
			return nil, invalidFrame("index", errors.New("candidate index is null"))
		}
		if err := common.Unmarshal(value, &index); err != nil {
			return nil, invalidFrame("index", err)
		}
	}
	if candidate, ok := s.candidates[index]; ok {
		return candidate, nil
	}
	candidate := &candidateState{
		index:          index,
		contentMembers: make(map[string]json.RawMessage),
		members:        make(map[string]json.RawMessage),
	}
	s.candidates[index] = candidate
	s.order = append(s.order, index)
	return candidate, nil
}

// absorb merges one frame of this candidate. The members are handled in a fixed
// order rather than map order: the parts of the frame decide what its citations
// point at, so the content has to be placed before the grounding metadata that
// names its positions is read.
func (c *candidateState) absorb(raw map[string]json.RawMessage) error {
	c.frameSpan = 0
	if value, ok := raw["content"]; ok {
		var content map[string]json.RawMessage
		if err := common.Unmarshal(value, &content); err != nil {
			return invalidFrame("content", err)
		}
		if err := c.absorbContent(content); err != nil {
			return err
		}
	}
	if value, ok := raw["groundingMetadata"]; ok && isPresentJSON(value) {
		if c.grounding == nil {
			c.grounding = &groundingState{members: make(map[string]json.RawMessage)}
		}
		if err := c.grounding.absorb(value, c.positionMap()); err != nil {
			return err
		}
	}
	for key, value := range raw {
		switch key {
		case "content", "groundingMetadata":
		case "finishReason":
			var reason string
			if err := common.Unmarshal(value, &reason); err != nil {
				return invalidFrame(key, err)
			}
			// A trailing frame that restates the conclusion as null, as a blank
			// string or as FINISH_REASON_UNSPECIFIED states no conclusion of its
			// own. It must not replace the reason an earlier frame recorded: the
			// merged answer would end without a usable finishReason, and the
			// non-stream lane would report a 502 for an answer the upstream
			// concluded.
			if !isPresentJSON(value) || strings.TrimSpace(reason) == "" || reason == "FINISH_REASON_UNSPECIFIED" {
				continue
			}
			c.members[key] = value
		default:
			if isPresentJSON(value) {
				c.members[key] = value
			}
		}
	}
	return nil
}

// positionMap rewrites a part position inside the frame being absorbed to the
// part this candidate delivered for it. Only the positions this frame wrote are
// known to it: a frame that carried no parts states no positions of its own, and
// a citation beyond the frame's own span names nothing this frame delivered, so
// neither is rewritten.
func (c *candidateState) positionMap() []int {
	if c.frameSpan == 0 || len(c.positions) == 0 {
		return nil
	}
	if c.frameSpan < len(c.positions) {
		return c.positions[:c.frameSpan]
	}
	return c.positions
}

func (c *candidateState) absorbContent(content map[string]json.RawMessage) error {
	// The parts of one frame are positions in the candidate: the streaming lane
	// reads them that way, and grounding supports index them. A part continues
	// the part this frame's position already delivered when the two are the same
	// kind of text, and starts one of its own otherwise. The position is then
	// recorded in positions, so a citation the same frame writes is rewritten to
	// the part it actually quotes.
	for key, value := range content {
		switch key {
		case "parts":
			var parts []map[string]any
			if err := common.Unmarshal(value, &parts); err != nil {
				return invalidFrame(key, err)
			}
			// A frame that restates the content with an empty or null parts list
			// delivers no part of its own. Its span is already empty, so a
			// citation it carries stays as written; the part kinds and positions
			// of the frame before it stay in place, because the next frame
			// continues that frame's text instead of starting a part of its own.
			if len(parts) == 0 {
				continue
			}
			c.frameSpan = len(parts)
			kinds := make([]partKind, len(parts))
			for position, part := range parts {
				if part == nil {
					return invalidFrame(key, errors.New("part is not an object"))
				}
				kinds[position] = kindOfPart(part)
			}
			previous := c.positions
			aligned := alignedPartKinds(kinds, c.kinds)
			c.positions = nil
			for position, part := range parts {
				out := c.placePart(part, position, previous, aligned)
				c.setPosition(position, out)
			}
			c.kinds = kinds
		case "role":
			var role string
			if err := common.Unmarshal(value, &role); err != nil {
				return invalidFrame(key, err)
			}
			if role != "" {
				c.role = role
			}
		default:
			if isPresentJSON(value) {
				c.contentMembers[key] = value
			}
		}
	}
	return nil
}

// alignedPartKinds counts the positions at the start of the two frames that
// carry the same kind of part. Up to that point a frame continues what the
// previous one delivered at the same position; past it the frame starts its own
// parts, because the parts no longer line up with the ones the previous frame
// left there.
func alignedPartKinds(current, previous []partKind) int {
	limit := len(current)
	if len(previous) < limit {
		limit = len(previous)
	}
	aligned := 0
	for aligned < limit && current[aligned] == previous[aligned] {
		aligned++
	}
	return aligned
}

// placePart merges one part of the frame into the parts already delivered and
// returns the index it landed on. Only the part this frame's own position
// delivered, and only while the frame still lines up with the previous one, is a
// candidate for continuation: a later position never joins the part an earlier
// position just appended, which is what turned [thought, alpha, beta] into
// [thought, alphabeta].
func (c *candidateState) placePart(part map[string]any, position int, previous []int, aligned int) int {
	if position < aligned {
		out := previous[position]
		if out >= 0 && out < len(c.parts) && partsMerge(c.parts[out], part) {
			c.parts[out] = mergePart(c.parts[out], part)
			return out
		}
	}
	copied := make(map[string]any, len(part))
	for key, value := range part {
		copied[key] = value
	}
	c.parts = append(c.parts, copied)
	return len(c.parts) - 1
}

// setPosition records the part a frame position delivered. Positions a frame
// skipped stay unknown rather than borrowing a neighbour's part.
func (c *candidateState) setPosition(position, out int) {
	for len(c.positions) <= position {
		c.positions = append(c.positions, -1)
	}
	c.positions[position] = out
}

// absorb merges the grounding metadata of one frame. supports names part
// positions of the frame it arrived with, so the caller passes the mapping from
// those positions to the parts the candidate delivered; a nil mapping leaves
// the citations as written.
func (g *groundingState) absorb(raw json.RawMessage, positions []int) error {
	var members map[string]json.RawMessage
	if err := common.Unmarshal(raw, &members); err != nil {
		return invalidFrame("groundingMetadata", err)
	}
	if members == nil {
		return invalidFrame("groundingMetadata", errors.New("groundingMetadata is not an object"))
	}
	for key, value := range members {
		if !isPresentJSON(value) {
			if key == "webSearchQueries" || key == "imageSearchQueries" || key == "retrievalQueries" || key == "groundingChunks" || key == "groundingSupports" {
				return invalidFrame(key, errors.New("member is null"))
			}
			continue
		}
		var err error
		switch key {
		case "webSearchQueries":
			g.webSearchQueries, err = appendUniqueQueries(g.webSearchQueries, value)
		case "imageSearchQueries":
			g.imageSearchQueries, err = appendUniqueQueries(g.imageSearchQueries, value)
		case "retrievalQueries":
			g.retrievalQueries, err = appendUniqueQueries(g.retrievalQueries, value)
		case "groundingChunks":
			g.chunks, err = appendRawItems(g.chunks, value)
		case "groundingSupports":
			g.supports, err = appendMappedSupports(g.supports, value, positions)
		default:
			g.members[key] = value
		}
		if err != nil {
			return invalidFrame(key, err)
		}
	}
	return nil
}

// appendMappedSupports appends the supports of one frame, rewriting the part
// each one cites to the part of the delivered answer it names. The upstream
// numbers a support inside its own frame, while a client reads the merged
// answer, so a support that arrived with the second frame of a candidate and
// cites position 0 quotes the part that frame delivered at position 0 — not the
// part frame 1 delivered there. A position the mapping does not know is left as
// written; the converter skips a citation it cannot place.
func appendMappedSupports(current []json.RawMessage, raw json.RawMessage, positions []int) ([]json.RawMessage, error) {
	var items []json.RawMessage
	if err := common.Unmarshal(raw, &items); err != nil {
		return current, err
	}
	for _, item := range items {
		if len(positions) > 0 {
			mapped, err := mapSupportPart(item, positions)
			if err != nil {
				return current, err
			}
			item = mapped
		}
		current = append(current, item)
	}
	return current, nil
}

// mapSupportPart rewrites the segment.partIndex of one support through the
// position mapping, keeping every other member byte for byte.
func mapSupportPart(raw json.RawMessage, positions []int) (json.RawMessage, error) {
	var support map[string]json.RawMessage
	if err := common.Unmarshal(raw, &support); err != nil || support == nil {
		if err == nil {
			err = errors.New("support is not an object")
		}
		return nil, err
	}
	segment, ok := support["segment"]
	if !ok || !isPresentJSON(segment) {
		return raw, nil
	}
	var fields map[string]json.RawMessage
	if err := common.Unmarshal(segment, &fields); err != nil || fields == nil {
		if err == nil {
			err = errors.New("segment is not an object")
		}
		return nil, err
	}
	position, ok := fields["partIndex"]
	if !ok || !isPresentJSON(position) {
		return raw, nil
	}
	var index int
	if err := common.Unmarshal(position, &index); err != nil {
		return nil, err
	}
	if index < 0 || index >= len(positions) || positions[index] < 0 {
		return raw, nil
	}
	encoded, err := common.Marshal(positions[index])
	if err != nil {
		return nil, err
	}
	fields["partIndex"] = encoded
	if support["segment"], err = common.Marshal(fields); err != nil {
		return nil, err
	}
	return common.Marshal(support)
}

func invalidFrame(member string, err error) error {
	return fmt.Errorf("antigravity channel: invalid frame member %s: %w", member, err)
}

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

// sseMaxBytes bounds the bytes one stream frame may occupy. The look-ahead uses
// it as both its line size and its total, and the scanner that reads the stream
// after a successful look-ahead uses it as its line size, so a frame one of them
// accepts is one the other accepts too.
const sseMaxBytes = 8 * 1024 * 1024

// streamFirstError reads the first event of a stream ahead of the handler and
// returns the error of an {"error":…} envelope there, or nil. The bytes read
// are played back, so the handler still reads the whole stream. Only the first
// event is examined: an error that replaces the whole answer is the one case
// the non-stream lane answers with an error and no content, and this keeps the
// two lanes on the same result. An error that arrives after frames is recorded
// by unwrapReader and reported once the handler has delivered them.
//
// The wait for that first event is bounded by constant.StreamingTimeout, the
// idle limit the scanner behind it enforces, and every read that returns bytes
// pushes it back, the way the scanner resets its own ticker per line. A stream
// that keeps writing is never ended by it, however far it is from a line end;
// only one that stops for the whole limit is, and that case ends as a read
// failure.
func streamFirstError(resp *http.Response) error {
	body := &closeOnceBody{ReadCloser: resp.Body}
	lookAhead, reader, err := readFirstEvent(body, time.Duration(constant.StreamingTimeout)*time.Second)
	resp.Body = &restoredStreamBody{
		read: strings.NewReader(lookAhead),
		rest: reader,
		body: body,
	}
	if err != nil {
		// The wait ended without a first event: the body was released by the
		// deadline, so there is no stream left to hand the handler.
		return err
	}
	payload, ok := firstEventData(lookAhead)
	if !ok {
		// The look-ahead ended without one data frame: the upstream accepted the
		// request and closed, or wrote nothing but framing. The shared handler
		// closes any stream it is given with a stop and its final chunk, so
		// handing this one over would deliver a fabricated answer that settles
		// as a successful empty completion. Nothing was written yet, so this is
		// the 502 the non-stream lane reports for a body with no frame. A stream
		// whose only data frame is [DONE] is not this case: the upstream stated
		// an empty completion itself, and it stays a 200 with its single
		// terminal marker.
		return errNoUpstreamFrame
	}
	if payload == "[DONE]" {
		return nil
	}
	// The first event is either a frame this lane can deliver or the failure that
	// replaced the answer. A frame that cannot be read is the latter: the handler
	// would start the stream on nothing and close it with a fabricated stop, so
	// the failure is reported here, before any byte of the answer is written.
	if _, err := unwrapFrame([]byte(payload)); err != nil {
		return err
	}
	return nil
}

// readFirstEvent reads up to the first line a decision can be made from and
// returns those bytes with a reader positioned after them. A data line carrying
// a payload is what decides, so a stream framed with a single newline per event
// is read the same way one framed with the conventional blank line is, and a
// blank line is only an event boundary once a payload line came before it. The
// idle deadline is pushed back by every read that returns bytes, so it only ever
// measures silence, and a stream that ends without any payload ends the read.
func readFirstEvent(body io.ReadCloser, idle time.Duration) (string, *bufio.Reader, error) {
	// The deadline ends the wait for a stream that went silent. Closing the body
	// is what releases a blocked read, and the window is measured from the last
	// byte rather than from when the timer was armed: a byte that arrived after
	// that pushes the end out instead of closing the stream under an active
	// read. Both sides take the same lock, which is what decides the winner, and
	// the handshake at the end keeps a close from landing after the first event
	// already arrived.
	var (
		guard    sync.Mutex
		finished bool
		expired  bool
		lastRead = time.Now()
	)
	var timer *time.Timer
	timer = time.AfterFunc(idle, func() {
		guard.Lock()
		defer guard.Unlock()
		if finished {
			return
		}
		if quiet := time.Since(lastRead); quiet < idle {
			timer.Reset(idle - quiet)
			return
		}
		expired = true
		_ = body.Close()
	})
	reader := bufio.NewReader(&idleReader{reader: body, read: func() {
		guard.Lock()
		lastRead = time.Now()
		guard.Unlock()
	}})

	var lookAhead strings.Builder
	var readErr error
	for {
		line, err := reader.ReadSlice('\n')
		lookAhead.Write(line)
		if lookAhead.Len() >= sseMaxBytes {
			// Whatever this stream is, it is not a whole-answer error worth
			// holding in memory. Hand the bytes read so far to the handler.
			break
		}
		if err == nil {
			// Only a data line that states something decides. A blank line and
			// a comment carry nothing, so an event made of them is empty and the
			// event behind it is the one that answers: ending here would leave a
			// whole-answer error unexamined and the handler would close the
			// stream with a fabricated stop.
			if _, ok := eventDataPayload(string(line)); ok {
				break
			}
			continue
		}
		// A line longer than the reader's buffer is still part of this event.
		if err == bufio.ErrBufferFull {
			continue
		}
		readErr = err
		break
	}

	// Claiming the end under the same lock the deadline takes is what decides
	// which of the two wins: either the deadline already closed the body, and
	// the read below has seen it, or it never will.
	guard.Lock()
	finished = true
	expiredAtRead := expired
	guard.Unlock()
	timer.Stop()

	// The deadline closed the body, so whatever arrived before that is not a
	// stream this handler can keep reading.
	if expiredAtRead {
		return lookAhead.String(), reader, errors.New("antigravity channel: upstream stream wrote nothing within the streaming timeout")
	}
	if readErr != nil && readErr != io.EOF {
		return lookAhead.String(), reader, fmt.Errorf("antigravity channel: reading the first stream event: %w", readErr)
	}
	return lookAhead.String(), reader, nil
}

// firstEventData returns the payload of the first data line that carries one. A
// data line with nothing after the colon states nothing and is skipped, the way
// the inline read this replaced skipped it.
func firstEventData(event string) (string, bool) {
	for line := range strings.SplitSeq(event, "\n") {
		if payload, ok := eventDataPayload(line); ok {
			return payload, true
		}
	}
	return "", false
}

// eventDataPayload returns what a data line carries, and whether it carries
// anything. A blank line and a line that is not a data line both answer false.
func eventDataPayload(line string) (string, bool) {
	data, ok := strings.CutPrefix(strings.TrimSpace(line), "data:")
	if !ok {
		return "", false
	}
	payload := strings.TrimSpace(data)
	return payload, payload != ""
}

// idleReader reports every read that returned bytes, so a deadline over it
// measures silence rather than the distance to the next line end.
type idleReader struct {
	reader io.Reader
	read   func()
}

func (r *idleReader) Read(p []byte) (int, error) {
	n, err := r.reader.Read(p)
	if n > 0 {
		r.read()
	}
	return n, err
}

// closeOnceBody closes its body at most once, so a stream released by both the
// look-ahead deadline and the handler that reports its failure is still closed
// exactly once.
type closeOnceBody struct {
	io.ReadCloser
	once sync.Once
}

func (b *closeOnceBody) Close() error {
	var err error
	b.once.Do(func() { err = b.ReadCloser.Close() })
	return err
}

// restoredStreamBody serves the bytes a look-ahead took before the stream they
// were taken from.
type restoredStreamBody struct {
	read io.Reader
	rest io.Reader
	body io.ReadCloser
}

func (b *restoredStreamBody) Read(p []byte) (int, error) {
	if n, err := b.read.Read(p); n > 0 || err != io.EOF {
		return n, err
	}
	return b.rest.Read(p)
}

func (b *restoredStreamBody) Close() error {
	return b.body.Close()
}

// unwrapReader 逐行处理上游 SSE，把 {"response":{...}} 拆成裸的 Gemini 帧。
type unwrapReader struct {
	scanner *bufio.Scanner
	closer  io.Closer
	out     bytes.Buffer
	done    bool
	// frames counts the Gemini frames Read handed to the consumer. DoResponse
	// reads it to tell a stream that broke after part of the answer was readable
	// from one that broke before anything arrived.
	frames int
	// concluded records that a frame carrying a candidate's conclusion was
	// already handed to the consumer. It is the reader's own fact, set when the
	// frame is written to out, so it never depends on whether the handler has
	// written anything yet: the frame is still queued when the reader meets the
	// break that follows it.
	concluded bool
	// info is the request the stream belongs to. The reader records a failure
	// that arrives before the conclusion on it, so the shared Gemini handler
	// reads the verdict before it closes the stream and skips the closing
	// frames a broken answer must not get. It holds the request rather than the
	// status because the stream scanner installs a fresh StreamStatus once it
	// starts, after this reader was built.
	info *relaycommon.RelayInfo
	// errMu guards err and the failure record on info. The reader is read on
	// the scanner goroutine while the handler that owns info runs on another,
	// so the field cannot be read without the lock.
	errMu sync.Mutex
	// marked records that the failure was already written to info, so a second
	// refused frame does not add a second entry to the same stream.
	marked bool
	// err is the upstream error an {"error":…} envelope carried, or the
	// corruption the merge refuses. It is recorded rather than returned at the
	// spot: a Read error there would cut the frames the provider wrote after it,
	// while the non-stream lane returns the same failure as a 502 after reading
	// the whole body. A failure that arrives before the answer concluded ends
	// the scan with this error, whether the upstream wrote [DONE] or closed the
	// stream, so the handler never closes a broken answer as a complete one.
	// DoResponse reports it once as the only error frame the client reads, and
	// marks the stream failed before the request settles. A failure that
	// arrives after the reader forwarded the frame concluding the answer ends
	// the scan as io.EOF instead, and stays with concludedFailure for the log.
	err error
	// errAfterConclusion records that err arrived after the reader forwarded the
	// frame that concludes the answer. Such a failure cannot change what the
	// client reads, so DoResponse reports no error frame for it and the request
	// settles for the answer that was delivered.
	errAfterConclusion bool
}

func newUnwrapReader(source io.ReadCloser, info *relaycommon.RelayInfo) *unwrapReader {
	scanner := bufio.NewScanner(source)
	scanner.Buffer(make([]byte, 0, 64*1024), sseMaxBytes)
	return &unwrapReader{scanner: scanner, closer: source, info: info}
}

// parsedFrames counts the frames this reader made readable.
func (r *unwrapReader) parsedFrames() int {
	return r.frames
}

// failure reports the failure the client still owes a frame for, or nil. A
// failure that arrived after the reader forwarded the frame concluding the
// answer is not one of them: the client reads that conclusion, so nothing may
// follow it, and DoResponse settles the request for what was delivered. Read
// consults this to decide whether a [DONE] or a clean end still closes the
// answer, and DoResponse to decide whether it writes an error frame.
func (r *unwrapReader) failure() error {
	r.errMu.Lock()
	defer r.errMu.Unlock()
	if r.errAfterConclusion {
		return nil
	}
	return r.err
}

// concludedFailure reports the failure kept after the answer had already
// concluded, or nil. It exists for the log: the failure explains why the
// connection ended, even though it changes nothing the client reads.
func (r *unwrapReader) concludedFailure() error {
	r.errMu.Lock()
	defer r.errMu.Unlock()
	if !r.errAfterConclusion {
		return nil
	}
	return r.err
}

// recordFailure keeps the first failure this reader saw and, when it arrives
// before the answer concluded, marks the request stream failed in the same
// breath. The shared Gemini handler reads the marked status before it writes the
// closing frames of the client's format, so the mark must happen here: one
// written after the handler returned would be too late for the frames it already
// wrote. A later corruption does not replace the reason the stream broke, and a
// stream that refused two frames records one failure.
//
// A failure that arrives after the reader forwarded the frame carrying the
// answer's conclusion is kept for DoResponse alone: it cannot change what the
// client reads, so it records no error entry and no outcome here. Marking the
// status would turn an answer the handler is about to complete into a failed
// one, because the handler marks completion after this reader, when the frame
// leaves the queue. The same split covers a refused frame and a broken
// transport. DoResponse makes the final call after every goroutine joined.
func (r *unwrapReader) recordFailure(err error) {
	r.errMu.Lock()
	defer r.errMu.Unlock()
	if r.err != nil {
		return
	}
	r.err = err
	if r.concluded {
		r.errAfterConclusion = true
		return
	}
	if r.marked || r.info == nil || r.info.StreamStatus == nil {
		return
	}
	r.marked = true
	apiError := types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusBadGateway)
	r.info.StreamStatus.RecordError(err.Error())
	// MarkProtocolFailure never overwrites a terminal another path already
	// recorded, unlike MarkFailed. A refusal that reaches a status already
	// completed therefore leaves the completion in place.
	r.info.StreamStatus.MarkProtocolFailure(string(apiError.GetErrorCode()), string(apiError.GetErrorType()), apiError.StatusCode)
}

func (r *unwrapReader) Read(p []byte) (int, error) {
	for r.out.Len() == 0 {
		if r.done {
			return 0, io.EOF
		}
		if !r.scanner.Scan() {
			r.done = true
			if err := r.scanner.Err(); err != nil {
				// A transport break is a failure of this answer unless the reader
				// already forwarded the frame that ends it: a stream whose
				// conclusion the client will read is complete, and recording the
				// break would rewrite that outcome. recordFailure keeps the error
				// either way and decides where it may still mark the status;
				// DoResponse settles whether the client still owes a frame for
				// it. Read must end the scan the same way that decision ended it:
				// the break reaches the caller as io.EOF once failure reports
				// nothing owed, or the scanner outside this reader would record
				// `scanner_error` for a finished answer and the handler would skip
				// the closing frames of the client's format. The break stays with
				// concludedFailure for the log.
				r.recordFailure(err)
				if r.failure() == nil {
					return 0, io.EOF
				}
				return 0, err
			}
			// A stream that simply closed ends on the error it already recorded,
			// the way one that wrote [DONE] does. Dropping it here let a stream
			// that broke and then hung up end as a clean EOF, which read as the
			// end of a complete answer.
			if err := r.failure(); err != nil {
				return 0, err
			}
			continue
		}
		line := strings.TrimSpace(r.scanner.Text())
		if line == "" || !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "" {
			continue
		}
		if payload == "[DONE]" {
			// The upstream says the answer is complete, but a frame before it was
			// refused. Forwarding [DONE] here would tell the client the shortened
			// answer it read is the whole one, so the scan ends on the recorded
			// error instead. DoResponse reports the failure once, and the frames
			// already delivered are billed rather than refunded.
			if err := r.failure(); err != nil {
				r.done = true
				return 0, err
			}
			r.out.WriteString("data: [DONE]\n\n")
			continue
		}
		frame, err := unwrapFrame([]byte(payload))
		if err != nil {
			// Same corruption rule as the non-stream lane: a frame that cannot be
			// parsed, or one that states a failure, is refused instead of skipped.
			// The scan goes on so the frames after it still reach the client, and
			// DoResponse reports the recorded error once the readable frames are
			// delivered.
			r.recordFailure(err)
			continue
		}
		r.out.WriteString("data: ")
		r.out.Write(frame)
		r.out.WriteString("\n\n")
		r.frames++
		// The frame is the reader's own fact now, independent of the handler:
		// a conclusion that left the queue later is still a conclusion the
		// client reads, so a break or a refused frame after it describes a
		// finished answer rather than a cut one.
		if frameConcludes(frame) {
			r.concluded = true
		}
	}
	return r.out.Read(p)
}

// frameConcludes reports whether a Gemini frame carries a candidate's
// conclusion: a finishReason that states one rather than being absent, blank or
// the unspecified placeholder. The shared handler marks a stream completed on
// the same reason, so the reader and the handler agree on which frame ends the
// answer.
func frameConcludes(frame []byte) bool {
	var response map[string]json.RawMessage
	if err := common.Unmarshal(frame, &response); err != nil {
		return false
	}
	var candidates []map[string]json.RawMessage
	if err := common.Unmarshal(response["candidates"], &candidates); err != nil {
		return false
	}
	for _, candidate := range candidates {
		reason := strings.TrimSpace(finishReasonOf(candidate))
		if reason != "" && reason != "FINISH_REASON_UNSPECIFIED" {
			return true
		}
	}
	return false
}

func (r *unwrapReader) Close() error {
	return r.closer.Close()
}
