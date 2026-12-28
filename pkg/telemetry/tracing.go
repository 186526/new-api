// Package telemetry exports allowlisted operational attributes only.
package telemetry

import (
	"context"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/186526/new-api/common"
	"github.com/gin-gonic/gin"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/sdk/resource"
	sdk "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

func Start() (gin.HandlerFunc, func(), error) {
	if !strings.EqualFold(os.Getenv("OTEL_TRACES_EXPORTER"), "otlp") || common.GetEnvOrDefaultBool("OTEL_SDK_DISABLED", false) {
		return nil, func() {}, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	exporter, err := otlptracehttp.New(ctx, otlptracehttp.WithTimeout(2*time.Second))
	if err != nil {
		return nil, func() {}, err
	}
	provider := sdk.NewTracerProvider(sdk.WithResource(resource.NewWithAttributes("",
		attribute.String("service.name", common.GetEnvOrDefaultString("OTEL_SERVICE_NAME", "new-api")))),
		sdk.WithBatcher(exporter, sdk.WithMaxQueueSize(1024), sdk.WithMaxExportBatchSize(128), sdk.WithBatchTimeout(time.Second)))
	return ingress(provider.Tracer("new-api")), func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := provider.Shutdown(ctx); err != nil {
			common.SysError(common.LogText("trace export shutdown failed"))
		}
	}, nil
}

func ingress(tracer trace.Tracer) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		route := ctx.FullPath()
		if route == "" || route == "/healthz" {
			ctx.Next()
			return
		}
		name := "gateway.request"
		if route == "/mcp" {
			name = "mcp.request"
		}
		parent, span := tracer.Start(ctx.Request.Context(), name, trace.WithSpanKind(trace.SpanKindServer),
			trace.WithAttributes(attribute.String("http.route", route), attribute.String("http.request.method", ctx.Request.Method),
				attribute.String("newapi.request_id", ctx.GetString(common.RequestIdKey))))
		ctx.Request = ctx.Request.WithContext(parent)
		defer span.End()
		ctx.Next()
		status := ctx.Writer.Status()
		span.SetAttributes(attribute.Int("http.response.status_code", status))
		if status >= http.StatusInternalServerError {
			span.SetStatus(codes.Error, "request failed")
		}
	}
}

// Child spans inherit the request's cancellation. They never log a body or an error string.
func Step(ctx *gin.Context, name string) func() {
	if ctx == nil || ctx.Request == nil {
		return noop
	}
	parent := ctx.Request.Context()
	active := trace.SpanFromContext(parent)
	if !active.IsRecording() {
		return noop
	}
	child, span := active.TracerProvider().Tracer("new-api").Start(parent, name)
	ctx.Request = ctx.Request.WithContext(child)
	return func() {
		span.End()
		ctx.Request = ctx.Request.WithContext(trace.ContextWithSpan(ctx.Request.Context(), active))
	}
}
func noop() {}
func Model(ctx *gin.Context, name, provider string, attempt int) {
	if ctx == nil || ctx.Request == nil {
		return
	}
	span := trace.SpanFromContext(ctx.Request.Context())
	if !span.IsRecording() {
		return
	}
	span.SetAttributes(attribute.String("gen_ai.request.model", name), attribute.String("gen_ai.provider.name", provider), attribute.Int("newapi.attempt", attempt))
}
func Finish(ctx *gin.Context, failed bool, reason string, latency time.Duration) {
	span := trace.SpanFromContext(ctx.Request.Context())
	if !span.IsRecording() {
		return
	}
	if failed {
		span.SetStatus(codes.Error, "upstream failed")
	}
	if reason != "" {
		span.SetAttributes(attribute.StringSlice("gen_ai.response.finish_reasons", []string{reason}))
	}
	if latency > 0 {
		span.SetAttributes(attribute.Float64("gen_ai.response.time_to_first_chunk", latency.Seconds()))
	}
}
func Usage(ctx *gin.Context, input, output int) {
	if ctx == nil || ctx.Request == nil {
		return
	}
	span := trace.SpanFromContext(ctx.Request.Context())
	if !span.IsRecording() {
		return
	}
	span.SetAttributes(attribute.Int("gen_ai.usage.input_tokens", input), attribute.Int("gen_ai.usage.output_tokens", output))
}
