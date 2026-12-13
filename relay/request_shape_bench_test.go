package relay

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
)

// responsesShapeBody builds a Responses request whose input carries roughly
// size bytes of text, the shape of a long conversation replayed on every turn.
func responsesShapeBody(size int) []byte {
	const head = `{"model":"gpt-4o","stream":true,"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"`
	const tail = `"}]}]}`
	if size < len(head)+len(tail) {
		size = len(head) + len(tail)
	}
	body := make([]byte, 0, size)
	body = append(body, head...)
	body = append(body, strings.Repeat("a", size-len(head)-len(tail))...)
	body = append(body, tail...)
	return body
}

func newShapeContext(tb testing.TB, body []byte) (*gin.Context, *dto.OpenAIResponsesRequest, *relaycommon.RelayInfo) {
	tb.Helper()
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(string(body)))
	c.Request.Header.Set("Content-Type", "application/json")
	tb.Cleanup(func() { common.CleanupBodyStorage(c) })
	common.SetContextKey(c, constant.ContextKeyOriginalModel, "gpt-4o")
	common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeOpenAI)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, "https://api.openai.com")
	var req dto.OpenAIResponsesRequest
	if err := common.Unmarshal(body, &req); err != nil {
		tb.Fatalf("unmarshal request: %v", err)
	}
	info := relaycommon.GenRelayInfoResponses(c, &req)
	return c, &req, info
}

func BenchmarkPrepareResponsesShape(b *testing.B) {
	for _, size := range []int{1 << 10, 128 << 10, 1 << 20} {
		body := responsesShapeBody(size)
		b.Run(byteSizeLabel(size), func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(len(body)))
			for i := 0; i < b.N; i++ {
				c, req, info := newShapeContext(b, body)
				_, replay, closer, apiErr := PrepareResponsesRequest(c, info, req)
				if apiErr != nil {
					b.Fatalf("prepare: %v", apiErr)
				}
				if _, err := io.Copy(io.Discard, replay); err != nil {
					b.Fatalf("read body: %v", err)
				}
				if err := closer.Close(); err != nil {
					b.Fatalf("close: %v", err)
				}
				common.CleanupBodyStorage(c)
			}
		})
	}
}

// responsesDisabledMemberBody is the same long body with one filtered member
// present, so the attempt takes the local rewrite instead of reusing the
// request untouched.
func responsesDisabledMemberBody(size int) []byte {
	const member = `"service_tier":"auto",`
	body := responsesShapeBody(size)
	insert := len(`{"model":"gpt-4o",`)
	out := make([]byte, 0, len(body)+len(member))
	out = append(out, body[:insert]...)
	out = append(out, member...)
	out = append(out, body[insert:]...)
	return out
}

// BenchmarkPrepareResponsesLocalRewrite measures the attempt that has to strip
// a disabled member. Before the local rewrite this decoded the serialized body
// into a map and re-encoded it; now it clears the member on the typed request.
func BenchmarkPrepareResponsesLocalRewrite(b *testing.B) {
	for _, size := range []int{1 << 10, 128 << 10, 1 << 20} {
		body := responsesDisabledMemberBody(size)
		b.Run(byteSizeLabel(size), func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(len(body)))
			for i := 0; i < b.N; i++ {
				c, req, info := newShapeContext(b, body)
				_, replay, closer, apiErr := PrepareResponsesRequest(c, info, req)
				if apiErr != nil {
					b.Fatalf("prepare: %v", apiErr)
				}
				if _, err := io.Copy(io.Discard, replay); err != nil {
					b.Fatalf("read body: %v", err)
				}
				if err := closer.Close(); err != nil {
					b.Fatalf("close: %v", err)
				}
				common.CleanupBodyStorage(c)
			}
		})
	}
}

func byteSizeLabel(size int) string {
	switch {
	case size >= 1<<20:
		return "1MiB"
	case size >= 128<<10:
		return "128KiB"
	default:
		return "1KiB"
	}
}
