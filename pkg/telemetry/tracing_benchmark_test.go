package telemetry

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	sdk "go.opentelemetry.io/otel/sdk/trace"
)

func BenchmarkLocalTracing(bench *testing.B) {
	for _, mode := range []string{"disabled", "recording"} {
		bench.Run(mode, func(bench *testing.B) {
			server := gin.New()
			if mode == "recording" {
				provider := sdk.NewTracerProvider(sdk.WithSampler(sdk.AlwaysSample()))
				bench.Cleanup(func() {
					ctx, cancel := context.WithTimeout(context.Background(), time.Second)
					defer cancel()
					if err := provider.Shutdown(ctx); err != nil {
						bench.Error(err)
					}
				})
				server.Use(ingress(provider.Tracer("benchmark")))
			}
			server.POST("/v1/responses", func(ctx *gin.Context) {
				defer Step(ctx, "model.attempt")()
				Model(ctx, "synthetic", "local", 1)
				Usage(ctx, 128, 64)
				Finish(ctx, false, "stop", time.Millisecond)
				ctx.Status(http.StatusOK)
			})
			request := httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			bench.ReportAllocs()
			for bench.Loop() {
				server.ServeHTTP(httptest.NewRecorder(), request)
			}
		})
	}
}
