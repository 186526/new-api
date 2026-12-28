package telemetry

import (
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestLocalOTLP(t *testing.T) {
	t.Setenv("OTEL_TRACES_EXPORTER", "")
	handler, stop, err := Start()
	require.NoError(t, err)
	require.Nil(t, handler)
	stop()
	reports := make(chan string, 1)
	collector := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, req *http.Request) {
		body, err := io.ReadAll(req.Body)
		if err != nil {
			writer.WriteHeader(400)
			return
		}
		reports <- string(body)
		writer.Header().Set("Content-Type", "application/x-protobuf")
		writer.WriteHeader(200)
	}))
	defer collector.Close()
	t.Setenv("OTEL_TRACES_EXPORTER", "otlp")
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", collector.URL+"/v1/traces")
	t.Setenv("OTEL_SDK_DISABLED", "false")
	handler, stop, err = Start()
	require.NoError(t, err)
	server := gin.New()
	server.Use(handler)
	server.POST("/api/:id", func(ctx *gin.Context) {
		defer Step(ctx, "model.attempt")()
		Usage(ctx, 3, 4)
		ctx.String(200, "sensitive-text")
	})
	request := httptest.NewRequest(http.MethodPost, "/api/sensitive-id?prompt=sensitive-text", nil)
	request.Header.Set("Authorization", "sensitive-header")
	server.ServeHTTP(httptest.NewRecorder(), request)
	stop()
	select {
	case body := <-reports:
		require.Contains(t, body, "gen_ai.usage.input_tokens")
		require.NotContains(t, body, "sensitive-")
	default:
		t.Fatal("no trace exported")
	}
}
