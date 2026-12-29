package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestDubiasSessionRequiresInternalIdentity(t *testing.T) {
	engine := gin.New()
	engine.POST("/pg/chat/completions", DubiasSession, func(*gin.Context) {
		t.Fatal("dispatched without internal session")
	})
	writer := httptest.NewRecorder()
	engine.ServeHTTP(writer, httptest.NewRequest(http.MethodPost, "/pg/chat/completions", nil))
	require.Equal(t, http.StatusUnauthorized, writer.Code)
}

func TestDubiasModelPath(t *testing.T) {
	for _, name := range []string{"qwen3:32b", "google/gemini-2.5-pro:free"} {
		require.Equal(t, name, extractModelNameFromGeminiPath("/v1beta/models/"+name+":generateContent"))
	}
}
