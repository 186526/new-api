package texttools

import (
	"strings"
	"time"
)

const (
	// streamingLimit bounds the text held while waiting for a closing tag. Past
	// it the buffer is emitted as-is: one stray "<" must not lose the rest of
	// the answer to buffering.
	streamingLimit = 64 * 1024
	// streamingHold bounds how long a partial tag waits before it is emitted.
	streamingHold = 2 * time.Second
)

// StreamParser recovers tool calls from a streamed answer. Text from a possible
// opening tag stays buffered until its closing tag arrives, because a call
// split across deltas cannot be parsed twice: the first half would already be
// on the client's screen as prose. The hold is bounded in time and size.
//
// The parser owns no timer and no goroutine. The caller passes its clock to
// Push, so a response path that already tracks a deadline decides when the
// two-second hold expires and tests can drive it without sleeping.
type StreamParser struct {
	pending   string
	fence     bool
	lineStart bool
	heldSince time.Time
	disabled  bool
	// afterCall is set when a call ended at the end of a delta. The next delta
	// starts with the rest of that line: a newline is the call's terminator,
	// and anything else continues the line as prose.
	afterCall bool
}

// NewStreamParser builds a parser positioned at the start of a message.
func NewStreamParser() *StreamParser {
	return &StreamParser{lineStart: true}
}

// Push appends one delta and returns the text that may be sent now together
// with every tool call completed by this delta. A zero now reads time.Now().
func (parser *StreamParser) Push(delta string, now time.Time) (string, []Call) {
	if parser.disabled {
		return delta, nil
	}
	if now.IsZero() {
		now = time.Now()
	}
	buffer, lineStart := parser.absorb(delta)
	scan := lineScan{buffer: buffer, lineStart: lineStart, fence: parser.fence}
	scan.run()
	parser.fence = scan.fence
	parser.finish(buffer, scan, now)
	parser.releaseOverlongHold(&scan.out, now)
	parser.afterCall = scan.afterCall && !parser.disabled && parser.pending == ""
	return scan.out.String(), scan.calls
}

// absorb joins the pending text with the next delta. When the previous delta
// ended exactly at a call's closing tag, a leading newline belonged to that
// call and is dropped; any other byte continues the call's line as prose, which
// also keeps a later tag on that line from being parsed as a line start.
func (parser *StreamParser) absorb(delta string) (string, bool) {
	buffer := parser.pending + delta
	if !parser.afterCall || buffer == "" {
		return buffer, parser.lineStart
	}
	parser.afterCall = false
	if strings.HasPrefix(buffer, "\r\n") {
		return buffer[2:], true
	}
	if strings.HasPrefix(buffer, "\n") {
		return buffer[1:], true
	}
	return buffer, false
}

// finish keeps whatever the scan could not decide and records the hold clock.
func (parser *StreamParser) finish(buffer string, scan lineScan, now time.Time) {
	if scan.held {
		parser.pending = buffer[scan.cursor:]
		parser.lineStart = true
		if parser.pending != "" && parser.heldSince.IsZero() {
			parser.heldSince = now
		}
		return
	}
	parser.pending = ""
	parser.heldSince = time.Time{}
	parser.lineStart = scan.lineStart
}

// Flush ends the message. An unterminated tag is returned as text: dropping it
// would silently cut the answer. Complete calls already left through Push.
func (parser *StreamParser) Flush() (string, []Call) {
	rest := parser.pending
	parser.pending = ""
	parser.heldSince = time.Time{}
	parser.afterCall = false
	return rest, nil
}

// Disabled reports whether a hold limit fired. Once disabled, Push returns
// every later delta unchanged.
func (parser *StreamParser) Disabled() bool {
	return parser.disabled
}

// releaseOverlongHold gives up on a tag that never closes. The buffered text is
// emitted unchanged and parsing stops for the rest of the message.
func (parser *StreamParser) releaseOverlongHold(out *strings.Builder, now time.Time) {
	if parser.pending == "" {
		return
	}
	if len(parser.pending) <= streamingLimit && now.Sub(parser.heldSince) < streamingHold {
		return
	}
	out.WriteString(parser.pending)
	parser.pending = ""
	parser.heldSince = time.Time{}
	parser.disabled = true
}

// lineScan walks a buffer line by line, applying the same example-block and
// line-start rules as Parse while it collects the text to emit and the calls it
// recovered.
type lineScan struct {
	buffer    string
	lineStart bool
	fence     bool
	cursor    int
	emitted   int
	held      bool
	// afterCall reports a call that ended at the delta boundary, whose
	// trailing newline arrives with the next delta.
	afterCall bool
	calls     []Call
	out       strings.Builder
}

func (scan *lineScan) run() {
	for scan.cursor < len(scan.buffer) {
		line, next, complete := nextLine(scan.buffer, scan.cursor)
		if scan.skipLine(line, complete) {
			if scan.held {
				return
			}
			continue
		}
		call, end, state := scanTag(scan.buffer, scan.cursor, line, scan.lineStart, complete)
		if state == tagHold {
			scan.flushText()
			scan.held = true
			return
		}
		if state == tagCall {
			scan.emitCall(call, end)
			continue
		}
		if state == tagTrailing {
			// The line is a call followed by more text. Remove the tag, but
			// keep the remainder as prose and parse it as the same line.
			scan.emitCall(call, end)
			scan.lineStart = false
			continue
		}
		scan.advance(next, complete)
	}
	scan.flushText()
}

// emitCall writes the text before the call and records the call itself. A
// close tag that ends the buffer leaves the rest of its line to the next delta.
func (scan *lineScan) emitCall(call Call, end int) {
	scan.out.WriteString(scan.buffer[scan.emitted:scan.cursor])
	scan.calls = append(scan.calls, call)
	scan.afterCall = end == len(scan.buffer)
	scan.cursor = skipNewline(scan.buffer, end)
	scan.emitted = scan.cursor
	scan.lineStart = scan.cursor == 0 || scan.buffer[scan.cursor-1] == '\n'
}

// advance moves past a line that is not a call. An incomplete last line makes
// the next delta continue that line instead of starting a fresh one.
func (scan *lineScan) advance(next int, complete bool) {
	scan.cursor = next
	scan.lineStart = complete
	if !complete {
		scan.flushText()
	}
}

// flushText copies everything scanned so far into the output.
func (scan *lineScan) flushText() {
	scan.out.WriteString(scan.buffer[scan.emitted:scan.cursor])
	scan.emitted = scan.cursor
}

// skipLine handles the lines that are never parsed: the body of a fenced block
// and every line inside a quote block. It reports whether the line was skipped.
func (scan *lineScan) skipLine(line string, complete bool) bool {
	if !scan.lineStart {
		return false
	}
	trimmed := strings.TrimSpace(line)
	if scan.fence {
		if !complete && strings.HasPrefix(fenceMark, trimmed) {
			// The closing fence may still be arriving, so its first bytes must
			// stay buffered until the whole marker is known.
			return scan.hold()
		}
		if complete && strings.HasPrefix(trimmed, fenceMark) {
			scan.fence = false
		}
		scan.cursor, scan.lineStart = nextLineEnd(scan.buffer, scan.cursor), true
		return true
	}
	if strings.HasPrefix(trimmed, fenceMark) {
		if !complete {
			// A fence marker split across deltas must not be sent as prose
			// before the parser knows it opens an example block.
			return scan.hold()
		}
		scan.fence = true
		scan.cursor, scan.lineStart = nextLineEnd(scan.buffer, scan.cursor), true
		return true
	}
	if !complete && strings.HasPrefix(fenceMark, trimmed) {
		return scan.hold()
	}
	if strings.HasPrefix(trimmed, quoteMark) {
		if !complete {
			// The rest of the quoted line can still arrive with the next
			// delta; a line start inside it must not be parsed as a call.
			return scan.hold()
		}
		scan.cursor, scan.lineStart = nextLineEnd(scan.buffer, scan.cursor), true
		return true
	}
	return false
}

// hold stops the scan at the current line so the next delta can complete it.
func (scan *lineScan) hold() bool {
	scan.flushText()
	scan.held = true
	return true
}

type tagState int

const (
	tagNone tagState = iota
	tagHold
	tagCall
	// tagTrailing is a call whose closing tag is followed by the remainder of
	// its line. The tag text is removed and the remainder stays as text.
	tagTrailing
)

// scanTag inspects a line that begins at cursor. tagHold means the line starts
// a possible tag whose end has not arrived; tagCall means a complete call was
// parsed and end is the index just past its closing tag.
func scanTag(buffer string, cursor int, line string, lineStart, complete bool) (Call, int, tagState) {
	if !lineStart {
		return Call{}, cursor, tagNone
	}
	for _, spec := range specs {
		if strings.HasPrefix(line, spec.open) {
			rest := buffer[cursor+len(spec.open):]
			closeIndex := strings.Index(rest, spec.close)
			if closeIndex < 0 {
				return Call{}, cursor, tagHold
			}
			call, ok := parsePayload(rest[:closeIndex], spec.named)
			if !ok {
				return Call{}, cursor, tagNone
			}
			end := cursor + len(spec.open) + closeIndex + len(spec.close)
			if lineRemainder(buffer, end) != "" {
				return call, end, tagTrailing
			}
			return call, end, tagCall
		}
		if !complete && line != "" && strings.HasPrefix(spec.open, line) {
			return Call{}, cursor, tagHold
		}
	}
	return Call{}, cursor, tagNone
}
