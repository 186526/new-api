package openai

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
)

func BenchmarkOpenAIChatStream(b *testing.B) {
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	b.Cleanup(func() { constant.StreamingTimeout = previousTimeout })
	settings := operation_setting.GetGeneralSetting()
	previousDetection := settings.StreamRepeatDetection
	b.Cleanup(func() { settings.StreamRepeatDetection = previousDetection })
	stream := strings.Repeat(openAITextChunk("abcdefghijklmnopqrstuvwxyz012345"), 1024) +
		openAIEvent(`{"choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":8192,"total_tokens":8202}}`) +
		openAIEvent("[DONE]")

	for _, detection := range []bool{false, true} {
		name := "disabled"
		if detection {
			name = "enabled"
		}
		b.Run(name, func(b *testing.B) {
			settings.StreamRepeatDetection = detection
			b.ReportAllocs()
			b.SetBytes(int64(len(stream)))
			for b.Loop() {
				ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
				ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
				info := &relaycommon.RelayInfo{
					RelayFormat: types.RelayFormatOpenAI,
					RelayMode:   relayconstant.RelayModeChatCompletions,
					IsStream:    true,
					DisablePing: true,
					ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "deepseek-v4.1-flash-dedicated"},
				}
				usage, apiErr := OaiStreamHandler(ctx, info, &http.Response{Body: io.NopCloser(strings.NewReader(stream))})
				if apiErr != nil || usage == nil || usage.CompletionTokens != 8192 {
					b.Fatalf("usage = %v, error = %v", usage, apiErr)
				}
			}
		})
	}
}
