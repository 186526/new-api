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
	"github.com/QuantumNous/new-api/relaykit/dto"
)

// sseEnvelope 是 Antigravity 每个 SSE 帧的外层结构。
type sseEnvelope struct {
	Response json.RawMessage `json:"response"`
	TraceID  string          `json:"traceId"`
	Error    json.RawMessage `json:"error"`
}

type upstreamErrorEnvelope struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Status  string `json:"status"`
}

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
// states. A frame that names a response which is not an object states that it
// carries no answer at all; treating it as a missing member silently merged the
// frames after it as if nothing had gone wrong.
func unwrapFrame(payload []byte) ([]byte, error) {
	var envelope sseEnvelope
	if err := common.Unmarshal(payload, &envelope); err != nil {
		return nil, fmt.Errorf("antigravity channel: invalid frame: %w", err)
	}
	if len(envelope.Error) > 0 {
		return nil, upstreamError(envelope.Error)
	}
	if len(envelope.Response) == 0 {
		return payload, nil
	}
	if !isPresentJSON(envelope.Response) {
		return nil, invalidFrame("response", errors.New("frame carries no response object"))
	}
	return envelope.Response, nil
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

func (c *candidateState) absorb(raw map[string]json.RawMessage) error {
	for key, value := range raw {
		switch key {
		case "content":
			var content map[string]json.RawMessage
			if err := common.Unmarshal(value, &content); err != nil {
				return invalidFrame(key, err)
			}
			if err := c.absorbContent(content); err != nil {
				return err
			}
		case "groundingMetadata":
			if !isPresentJSON(value) {
				continue
			}
			if c.grounding == nil {
				c.grounding = &groundingState{members: make(map[string]json.RawMessage)}
			}
			if err := c.grounding.absorb(value); err != nil {
				return err
			}
		case "finishReason":
			var reason string
			if err := common.Unmarshal(value, &reason); err != nil {
				return invalidFrame(key, err)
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

func (c *candidateState) absorbContent(content map[string]json.RawMessage) error {
	// The parts of one frame are positions in the candidate: the streaming lane
	// reads them that way, and grounding supports index them. Each part therefore
	// continues the part already at its position, or starts one of its own.
	for key, value := range content {
		switch key {
		case "parts":
			var parts []map[string]any
			if err := common.Unmarshal(value, &parts); err != nil {
				return invalidFrame(key, err)
			}
			for position, part := range parts {
				if part == nil {
					return invalidFrame(key, errors.New("part is not an object"))
				}
				c.parts = appendPart(c.parts, part, position)
			}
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

func (g *groundingState) absorb(raw json.RawMessage) error {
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
			g.supports, err = appendRawItems(g.supports, value)
		default:
			g.members[key] = value
		}
		if err != nil {
			return invalidFrame(key, err)
		}
	}
	return nil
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
	partCount := 0
	filteredCount := 0
	for _, index := range order {
		candidate := s.candidates[index]
		reason, err := candidate.conclusion()
		if err != nil {
			return nil, err
		}
		if len(candidate.parts) > 0 {
			partCount += len(candidate.parts)
		} else if isFilterTerminal(reason) {
			filteredCount++
		}
		candidates = append(candidates, candidate.render())
	}
	// A candidate with no parts that ended on a filter terminal is a refusal with
	// no text, which is a complete answer: the safety ratings and the usage are
	// what the client reads, and the converter maps the reason to content_filter.
	// Any other candidate without parts is an empty answer and stays an error.
	if partCount == 0 && filteredCount == 0 {
		return nil, errors.New("antigravity channel: upstream response has no content parts")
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
	reason := finishReasonOf(c.members)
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

// appendPart places one part of a frame at its position in the candidate. Parts
// are positional: the provider streams an answer as the part at index i of each
// frame, a grounding support names those indices, and the streaming lane reads
// them the same way. A text or thought part therefore continues the part already
// at its position, while anything else starts a part of its own. Joining text
// across positions instead moved every later part and left the citations
// pointing at text other than the one they quote.
func appendPart(target []map[string]any, part map[string]any, position int) []map[string]any {
	if position < len(target) {
		existing := target[position]
		if isThoughtPart(existing) && isThoughtPart(part) {
			existing["text"] = textOf(existing) + textOf(part)
			if signature, ok := thoughtSignatureOf(part); ok {
				existing["thoughtSignature"] = signature
			}
			return target
		}
		if isPlainText(existing) && isPlainText(part) {
			existing["text"] = textOf(existing) + textOf(part)
			return target
		}
	}
	copied := make(map[string]any, len(part))
	for key, value := range part {
		copied[key] = value
	}
	return append(target, copied)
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
	if !ok || payload == "[DONE]" {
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
	// err is the upstream error an {"error":…} envelope carried, or the
	// corruption the merge refuses. It is recorded rather than returned at the
	// spot: a Read error there would cut the frames the provider wrote after it,
	// while the non-stream lane returns the same failure as a 502 after reading
	// the whole body. Read keeps delivering what it can parse and then ends with
	// this error instead of a [DONE], so the handler never closes a broken answer
	// as a complete one; DoResponse reports it once. A frame that ended the
	// answer normally is followed by [DONE] and a clean EOF even when the error
	// was recorded, because the error concerns what came after that frame.
	err error
}

func newUnwrapReader(source io.ReadCloser) *unwrapReader {
	scanner := bufio.NewScanner(source)
	scanner.Buffer(make([]byte, 0, 64*1024), sseMaxBytes)
	return &unwrapReader{scanner: scanner, closer: source}
}

// parsedFrames counts the frames this reader made readable.
func (r *unwrapReader) parsedFrames() int {
	return r.frames
}

func (r *unwrapReader) Read(p []byte) (int, error) {
	for r.out.Len() == 0 {
		if r.done {
			return 0, io.EOF
		}
		if !r.scanner.Scan() {
			r.done = true
			if err := r.scanner.Err(); err != nil {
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
			// error instead. That ends the handler on ScannerErr: it writes no
			// fabricated terminal chunk, DoResponse reports the failure once, and
			// the frames already delivered are billed rather than refunded.
			if r.err != nil {
				err := r.err
				r.err = nil
				r.done = true
				return 0, err
			}
			r.out.WriteString("data: [DONE]\n\n")
			continue
		}
		frame, err := unwrapFrame([]byte(payload))
		if err != nil {
			// Same corruption rule as the non-stream lane: a frame that cannot be
			// parsed is refused instead of skipped. The scan goes on so the frames
			// after it still reach the client, and DoResponse reports the recorded
			// error once the readable frames are delivered.
			if r.err == nil {
				r.err = err
			}
			continue
		}
		r.out.WriteString("data: ")
		r.out.Write(frame)
		r.out.WriteString("\n\n")
		r.frames++
	}
	return r.out.Read(p)
}

func (r *unwrapReader) Close() error {
	return r.closer.Close()
}
