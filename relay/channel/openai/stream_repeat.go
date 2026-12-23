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

// streamDeliveryLog keeps the answer text an answer delivered, bounded to the
// window the repeat check reads. Only delta content is kept: the SSE framing
// around it repeats by itself and would read as a cycle.
type streamDeliveryLog struct {
	mu     sync.Mutex
	buffer strings.Builder
}

func (log *streamDeliveryLog) write(data string) {
	log.mu.Lock()
	defer log.mu.Unlock()
	remaining := streamRepeatWindow - log.buffer.Len()
	if remaining <= 0 {
		return
	}
	if len(data) > remaining {
		data = data[:remaining]
	}
	log.buffer.WriteString(data)
}

func (log *streamDeliveryLog) bytes() string {
	log.mu.Lock()
	defer log.mu.Unlock()
	return log.buffer.String()
}

// writeChunk records the delta content of one Chat chunk; a frame that carries
// no text adds nothing.
func (log *streamDeliveryLog) writeChunk(data string) {
	var chunk dto.ChatCompletionsStreamResponse
	if common.UnmarshalJsonStr(data, &chunk) != nil {
		return
	}
	for index := range chunk.Choices {
		log.write(chunk.Choices[index].Delta.GetContentString())
	}
}

// observeStreamRepeat reports a text cycle repeated far more often than prose
// does. It only marks the stream: the answer is already delivered, so the
// report goes to the stream status and the log, never to the client.
func observeStreamRepeat(info *relaycommon.RelayInfo, delivered string) {
	if info == nil || delivered == "" || !operation_setting.GetGeneralSetting().StreamRepeatDetection {
		return
	}
	reason := repeatedCycle(delivered)
	if reason == "" {
		return
	}
	if info.StreamStatus == nil {
		info.StreamStatus = relaycommon.NewStreamStatus()
	}
	info.StreamStatus.MarkIncomplete(reason)
}
