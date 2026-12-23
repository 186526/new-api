package relayconvert

import (
	"time"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/internal/texttools"
)

// RecoverStreamToolCalls recovers the tool calls a streamed answer writes into
// its text. The parser holds the text of a possible tag until its closing tag
// arrives, so a call split across deltas is never half-sent as prose; the text
// it releases is what the client may read now.
//
// The recovery owns a parser per answer numbered from zero. A Chat stream may
// carry several choices at once, and a call that opened in one choice must only
// see that choice's later deltas; this vocabulary text contains no tag, so a
// plain answer never allocates a parser.
type RecoverStreamToolCalls struct {
	parsers map[int]*texttools.StreamParser
}

// NewRecoverStreamToolCalls builds a recovery for one streamed answer.
func NewRecoverStreamToolCalls() *RecoverStreamToolCalls {
	return &RecoverStreamToolCalls{}
}

// Push takes one text delta of choice index and answers the text to forward
// with it and the calls it completed. A zero now reads time.Now().
func (recovery *RecoverStreamToolCalls) Push(index int, delta string, now time.Time) (string, []dto.ToolCallResponse) {
	if recovery.parsers == nil {
		recovery.parsers = make(map[int]*texttools.StreamParser)
	}
	parser, found := recovery.parsers[index]
	if !found {
		parser = texttools.NewStreamParser()
		recovery.parsers[index] = parser
	}
	text, calls := parser.Push(delta, now)
	if len(calls) == 0 {
		return text, nil
	}
	return text, textToolCalls(calls)
}

// Flush ends the message. Text still held for an unterminated tag in each
// choice is returned as it is, because dropping it would silently cut the
// answer.
func (recovery *RecoverStreamToolCalls) Flush() map[int]string {
	held := make(map[int]string, len(recovery.parsers))
	for index, parser := range recovery.parsers {
		text, _ := parser.Flush()
		if text != "" {
			held[index] = text
		}
	}
	return held
}

// Disabled reports whether a hold limit fired in any choice. Once disabled, the
// parser of that choice sends every later delta unchanged and answers no
// further calls.
func (recovery *RecoverStreamToolCalls) Disabled() bool {
	for _, parser := range recovery.parsers {
		if parser.Disabled() {
			return true
		}
	}
	return false
}
