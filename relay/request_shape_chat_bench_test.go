package relay

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
)

// chatShapeBody builds a long Chat conversation whose text is roughly size
// bytes, the shape a client replays on every turn of a Chat request an OpenAI
// channel upgrades to Responses.
func chatShapeBody(size int) string {
	const head = `{"model":"gpt-4o","messages":[{"role":"user","content":"`
	const tail = `"}]}`
	if size < len(head)+len(tail) {
		size = len(head) + len(tail)
	}
	var builder strings.Builder
	builder.Grow(size)
	builder.WriteString(head)
	builder.WriteString(strings.Repeat("a", size-len(head)-len(tail)))
	builder.WriteString(tail)
	return builder.String()
}

// BenchmarkPrepareChatViaResponses measures the step that turns an as-parsed
// Chat request into the typed Responses request. Before the shortcut every
// attempt serialized the request, ran the disabled-member filter over the
// bytes and decoded it again; now only a request carrying a parameter
// override or the in-process reasoning state does.
func BenchmarkPrepareChatViaResponses(b *testing.B) {
	for _, size := range []int{1 << 10, 128 << 10, 1 << 20} {
		body := chatShapeBody(size)
		b.Run(byteSizeLabel(size), func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(len(body)))
			for i := 0; i < b.N; i++ {
				c, info := chatResponsesContext(b, body, dto.ChannelSettings{}, dto.ChannelOtherSettings{}, "https://api.openai.com")
				request := info.Request.(*dto.GeneralOpenAIRequest)
				if _, _, apiErr := prepareResponsesRequestBody(c, info, request); apiErr != nil {
					b.Fatalf("prepare: %v", apiErr)
				}
			}
		})
	}
}

// BenchmarkPrepareChatViaResponsesRoundTrip is the same step with a channel
// parameter override, the case that keeps the round trip.
func BenchmarkPrepareChatViaResponsesRoundTrip(b *testing.B) {
	for _, size := range []int{1 << 10, 128 << 10, 1 << 20} {
		body := chatShapeBody(size)
		b.Run(byteSizeLabel(size), func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(len(body)))
			for i := 0; i < b.N; i++ {
				c, info := chatResponsesContext(b, body, dto.ChannelSettings{}, dto.ChannelOtherSettings{}, "https://api.openai.com")
				info.ParamOverride = map[string]any{"temperature": 0.2}
				request := info.Request.(*dto.GeneralOpenAIRequest)
				if _, applied, apiErr := prepareResponsesRequestBody(c, info, request); apiErr != nil {
					b.Fatalf("prepare: %v", apiErr)
				} else if !applied {
					b.Fatal("the parameter override did not take the round trip")
				}
			}
		})
	}
}
