package middleware

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
)

// Measure the authenticated, same-format path up to the transport, including
// body storage and routing. No upstream network latency hides local work.
func BenchmarkGatewayPassThrough(b *testing.B) {
	for _, size := range []int{4096, 1 << 20} {
		b.Run(fmt.Sprintf("body=%dB", size), func(b *testing.B) {
			body := routeBenchBody(size)
			base := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
			base.Header.Set("Content-Type", "application/json")
			base.ContentLength = int64(len(body))
			engine := gin.New()
			engine.POST(base.URL.Path, BodyStorageCleanup(), func(c *gin.Context) {
				c.Set("id", 7)
				c.Set("token_id", 42)
			}, GatewayHook(), func(c *gin.Context) {
				model, err := getModelFromRequest(c)
				if err != nil || model.Model != "gpt-4o" {
					b.Fatalf("model: %v, %v", model, err)
				}
				storage, err := common.GetBodyStorage(c)
				if err != nil {
					b.Fatal(err)
				}
				raw, err := storage.Bytes()
				if err != nil || !bytes.Equal(raw, body) {
					b.Fatal("request changed")
				}
				c.Status(http.StatusNoContent)
			})
			b.ReportAllocs()
			for b.Loop() {
				req := *base
				req.Body = io.NopCloser(bytes.NewReader(body))
				response := httptest.NewRecorder()
				engine.ServeHTTP(response, &req)
				if response.Code != http.StatusNoContent {
					b.Fatal(response.Code)
				}
			}
		})
	}
}
