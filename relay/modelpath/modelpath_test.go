package modelpath

import (
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModelPath(t *testing.T) {
	cases := []struct {
		name  string
		path  string
		model string
		ok    bool
	}{
		{name: "gemini generate", path: "/v1beta/models/gemini-3-flash:generateContent", model: "gemini-3-flash", ok: true},
		{name: "gemini stream", path: "/v1beta/models/gemini-3-flash:streamGenerateContent", model: "gemini-3-flash", ok: true},
		{name: "gemini cached contents", path: "/v1beta/models/gemini-3-flash:cachedContents", model: "gemini-3-flash", ok: true},
		{name: "gemini without action", path: "/v1beta/models/gemini-3-flash", model: "gemini-3-flash", ok: true},
		{name: "gemini compatible", path: "/v1/models/gemini-3-flash:streamGenerateContent", model: "gemini-3-flash", ok: true},
		{name: "gemini compatible verbose json", path: "/v1/models/gemini-3-flash:generateContent?alt=sse", model: "gemini-3-flash", ok: true},
		{name: "engines embeddings", path: "/v1/engines/text-embedding-004/embeddings", model: "text-embedding-004", ok: true},
		{name: "gemini openai compatible", path: "/v1beta/openai/chat/completions"},
		{name: "model listing", path: "/v1/models"},
		{name: "single model", path: "/v1/models/gemini-3-flash"},
		{name: "chat", path: "/v1/chat/completions"},
		{name: "engines without model", path: "/v1/engines/"},
		{name: "gemini without model", path: "/v1beta/models/:generateContent"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			model, start, end, ok := ModelPath(tc.path)
			assert.Equal(t, tc.ok, ok)
			assert.Equal(t, tc.model, model)
			if ok {
				assert.Equal(t, model, tc.path[start:end])
			}
		})
	}
}

func newRewriteContext(t *testing.T, path string) *gin.Context {
	t.Helper()
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest("POST", path, nil)
	c.Request.URL.RawPath = "/raw" + path
	return c
}

func TestApplyRewritesGeminiPath(t *testing.T) {
	c := newRewriteContext(t, "/v1beta/models/gemini-2.5-flash:generateContent")
	c.Params = gin.Params{{Key: "path", Value: "/gemini-2.5-flash:generateContent"}}
	common.SetContextKey(c, constant.ContextKeyOriginalModel, "gemini-3-pro")

	require.True(t, Apply(c))
	assert.Equal(t, "/v1beta/models/gemini-3-pro:generateContent", c.Request.URL.Path)
	assert.Empty(t, c.Request.URL.RawPath)
	path, found := c.Params.Get("path")
	require.True(t, found)
	assert.Equal(t, "/gemini-3-pro:generateContent", path)
}

func TestApplyKeepsUnchangedPaths(t *testing.T) {
	c := newRewriteContext(t, "/v1beta/models/gemini-2.5-flash:generateContent")
	common.SetContextKey(c, constant.ContextKeyOriginalModel, "gemini-2.5-flash")
	assert.False(t, Apply(c))

	c = newRewriteContext(t, "/v1/chat/completions")
	common.SetContextKey(c, constant.ContextKeyOriginalModel, "gpt")
	assert.False(t, Apply(c))
	assert.Equal(t, "/v1/chat/completions", c.Request.URL.Path)
}
