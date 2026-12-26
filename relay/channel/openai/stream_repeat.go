package openai

import (
	"strings"
	"sync"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/operation_setting"
)

const (
	// streamRepeatWindow is the text one repeat check reads: a cycle only
	// repeats inside it, and the check runs once per answer.
	streamRepeatWindow = 16 << 10
	// streamRepeatMinCycle and streamRepeatMinCount bound a reported repeat.
	// Short fragments repeat in ordinary prose; a real stuck stream repeats a
	// longer run many times.
	streamRepeatMinCycle = 8
	streamRepeatMinCount = 4
)

// streamRepeatTail retains exactly the last window of bytes of one choice.
// Once full, incoming deltas replace the oldest bytes without copying the rest.
type streamRepeatTail struct {
	buffer []byte
	cursor int
}

func (tail *streamRepeatTail) write(text string) {
	if len(text) >= streamRepeatWindow {
		tail.buffer = append(tail.buffer[:0], text[len(text)-streamRepeatWindow:]...)
		tail.cursor = 0
		return
	}
	if free := streamRepeatWindow - len(tail.buffer); free > 0 {
		taken := min(free, len(text))
		if needed := len(tail.buffer) + taken; cap(tail.buffer) < needed {
			capacity := min(streamRepeatWindow, max(needed, 2*cap(tail.buffer)))
			grown := make([]byte, len(tail.buffer), capacity)
			copy(grown, tail.buffer)
			tail.buffer = grown
		}
		tail.buffer = append(tail.buffer, text[:taken]...)
		text = text[taken:]
	}
	if text == "" {
		return
	}
	written := copy(tail.buffer[tail.cursor:], text)
	copy(tail.buffer, text[written:])
	tail.cursor = (tail.cursor + len(text)) % streamRepeatWindow
}

func (tail *streamRepeatTail) answer() string {
	if tail.cursor == 0 {
		return string(tail.buffer)
	}
	var answer strings.Builder
	answer.Grow(len(tail.buffer))
	answer.Write(tail.buffer[tail.cursor:])
	answer.Write(tail.buffer[:tail.cursor])
	return answer.String()
}

type streamDeliveryLog struct {
	mu      sync.Mutex
	choices map[int]*streamRepeatTail
}

func newStreamDeliveryLog() *streamDeliveryLog {
	if !operation_setting.GetGeneralSetting().StreamRepeatDetection {
		return nil
	}
	return &streamDeliveryLog{choices: make(map[int]*streamRepeatTail)}
}

func (log *streamDeliveryLog) writeChunk(chunk *dto.ChatCompletionsStreamResponse) {
	if log == nil {
		return
	}
	log.mu.Lock()
	defer log.mu.Unlock()
	for _, choice := range chunk.Choices {
		text := choice.Delta.GetContentString()
		if text == "" {
			continue
		}
		tail := log.choices[choice.Index]
		if tail == nil {
			tail = &streamRepeatTail{}
			log.choices[choice.Index] = tail
		}
		tail.write(text)
	}
}

func (log *streamDeliveryLog) answers() []string {
	if log == nil {
		return nil
	}
	log.mu.Lock()
	defer log.mu.Unlock()
	answers := make([]string, 0, len(log.choices))
	for _, tail := range log.choices {
		answers = append(answers, tail.answer())
	}
	return answers
}

// observeStreamRepeat reports a text cycle repeated far more often than prose
// does. It only marks the stream: the answer is already delivered, so the
// report goes to the stream status and the log, never to the client.
func observeStreamRepeat(info *relaycommon.RelayInfo, delivered []string) {
	if info == nil {
		return
	}
	for _, answer := range delivered {
		reason := repeatedCycle(answer)
		if reason == "" {
			continue
		}
		if info.StreamStatus == nil {
			info.StreamStatus = relaycommon.NewStreamStatus()
		}
		info.StreamStatus.MarkIncomplete(reason)
		return
	}
}
