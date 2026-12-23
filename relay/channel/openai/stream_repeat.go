package openai

import (
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/common"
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

// streamDeliveryLog keeps the tail of each answer's text, bounded to the
// window the repeat check reads. Only delta content is kept: the SSE framing
// around it repeats by itself and would read as a cycle. A stuck model repeats
// at the end of its answer, so the window slides forward and the beginning is
// dropped once it is full.
type streamDeliveryLog struct {
	mu      sync.Mutex
	choices map[int]*strings.Builder
}

func (log *streamDeliveryLog) writeChoice(index int, text string) {
	if text == "" {
		return
	}
	log.mu.Lock()
	defer log.mu.Unlock()
	if log.choices == nil {
		log.choices = make(map[int]*strings.Builder)
	}
	buffer, found := log.choices[index]
	if !found {
		buffer = &strings.Builder{}
		log.choices[index] = buffer
	}
	buffer.WriteString(text)
	if excess := buffer.Len() - streamRepeatWindow; excess > 0 {
		kept := buffer.String()[excess:]
		buffer.Reset()
		buffer.WriteString(kept)
	}
}

// writeChunk records the delta content of one Chat chunk; a frame that carries
// no text adds nothing.
func (log *streamDeliveryLog) writeChunk(data string) {
	var chunk dto.ChatCompletionsStreamResponse
	if common.UnmarshalJsonStr(data, &chunk) != nil {
		return
	}
	for index := range chunk.Choices {
		log.writeChoice(chunk.Choices[index].Index, chunk.Choices[index].Delta.GetContentString())
	}
}

// answers answers the text each choice delivered. The repeat check only asks
// whether some answer got stuck, so the order of the choices does not matter.
func (log *streamDeliveryLog) answers() []string {
	log.mu.Lock()
	defer log.mu.Unlock()
	answers := make([]string, 0, len(log.choices))
	for _, buffer := range log.choices {
		answers = append(answers, buffer.String())
	}
	return answers
}

// observeStreamRepeat reports a text cycle repeated far more often than prose
// does. It only marks the stream: the answer is already delivered, so the
// report goes to the stream status and the log, never to the client.
func observeStreamRepeat(info *relaycommon.RelayInfo, delivered []string) {
	if info == nil || !operation_setting.GetGeneralSetting().StreamRepeatDetection {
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
