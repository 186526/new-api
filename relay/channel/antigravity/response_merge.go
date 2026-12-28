package antigravity

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/relaykit/dto"
)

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
