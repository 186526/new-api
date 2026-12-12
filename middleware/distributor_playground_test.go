package middleware

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// playgroundGroupEngine echoes the resolved group so the test reads what a
// handler would see.
func playgroundGroupEngine() *gin.Engine {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(func(c *gin.Context) {
		common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
		c.Next()
	})
	engine.Use(func(c *gin.Context) {
		if status, resolved := ResolvePlaygroundGroup(c); !resolved {
			abortWithOpenAiMessage(c, status, "denied")
			return
		}
		c.Next()
	})
	engine.POST("/pg/chat/completions", func(c *gin.Context) { echoPlaygroundGroup(c) })
	engine.POST("/pg/tools/search", func(c *gin.Context) { echoPlaygroundGroup(c) })
	engine.POST("/pg/systemone/v1/systemone", func(c *gin.Context) { echoPlaygroundGroup(c) })
	return engine
}

func echoPlaygroundGroup(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{
		"group":       common.GetContextKeyString(c, constant.ContextKeyUsingGroup),
		"token_group": common.GetContextKeyString(c, constant.ContextKeyTokenGroup),
	})
}

func servePlaygroundGroup(engine *gin.Engine, path, body string, headers map[string]string) *httptest.ResponseRecorder {
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	for key, value := range headers {
		request.Header.Set(key, value)
	}
	engine.ServeHTTP(recorder, request)
	return recorder
}

func TestPlaygroundGroupReadsTheHeaderForEveryPath(t *testing.T) {
	engine := playgroundGroupEngine()
	for _, path := range []string{"/pg/chat/completions", "/pg/tools/search", "/pg/systemone/v1/systemone"} {
		recorder := servePlaygroundGroup(engine, path, `{"model":"jev-latest","group":"vip"}`, map[string]string{"X-Playground-Group": "vip"})
		require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
		assert.JSONEq(t, `{"group":"vip","token_group":"vip"}`, recorder.Body.String(), path)
	}
}

func TestPlaygroundGroupReadsTheQueryParameter(t *testing.T) {
	engine := playgroundGroupEngine()
	for _, path := range []string{"/pg/chat/completions", "/pg/tools/search"} {
		recorder := servePlaygroundGroup(engine, path+"?group=vip", `{"model":"x"}`, nil)
		require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
		assert.JSONEq(t, `{"group":"vip","token_group":"vip"}`, recorder.Body.String(), path)
	}
}

// The header wins over the query parameter, and both win over the body, so a
// console that names one group never relays under another.
func TestPlaygroundGroupPrefersTheHeaderOverTheQueryAndTheBody(t *testing.T) {
	engine := playgroundGroupEngine()
	recorder := servePlaygroundGroup(engine, "/pg/chat/completions?group=openai",
		`{"model":"x","group":"default"}`, map[string]string{"X-Playground-Group": "vip"})
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	assert.JSONEq(t, `{"group":"vip","token_group":"vip"}`, recorder.Body.String())
}

// A chat completion keeps reading the group out of its body, because the
// existing playground sends it there and must keep working unchanged.
func TestPlaygroundChatCompletionStillReadsTheBodyGroup(t *testing.T) {
	engine := playgroundGroupEngine()
	recorder := servePlaygroundGroup(engine, "/pg/chat/completions", `{"model":"x","group":"vip"}`, nil)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	assert.JSONEq(t, `{"group":"vip","token_group":"vip"}`, recorder.Body.String())
}

func TestPlaygroundGroupFallsBackToTheUserGroup(t *testing.T) {
	engine := playgroundGroupEngine()
	recorder := servePlaygroundGroup(engine, "/pg/tools/search", `{"query":"x"}`, nil)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	assert.JSONEq(t, `{"group":"default","token_group":"default"}`, recorder.Body.String())
}

func TestPlaygroundGroupRefusesAGroupTheUserCannotUse(t *testing.T) {
	engine := playgroundGroupEngine()
	for _, path := range []string{"/pg/chat/completions", "/pg/tools/search", "/pg/systemone/v1/systemone"} {
		recorder := servePlaygroundGroup(engine, path, `{"model":"x","group":"forbidden"}`, map[string]string{"X-Playground-Group": "forbidden"})
		require.Equal(t, http.StatusForbidden, recorder.Code, recorder.Body.String())
		assert.Contains(t, recorder.Body.String(), `"error"`, path)
	}
}

// The body is the document the handler forwards, so a tools or System One body
// that carries a group member still reaches its handler byte for byte.
func TestPlaygroundGroupLeavesTheToolAndSystemOneBodyAlone(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const body = `{"model":"jev-latest","group":"vip","state":"s","questions":{"q":{"type":"noul","instructions":"i"}}}`
	var forwarded string
	engine := gin.New()
	engine.Use(func(c *gin.Context) {
		common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
		c.Next()
	})
	engine.Use(func(c *gin.Context) {
		if status, resolved := ResolvePlaygroundGroup(c); !resolved {
			abortWithOpenAiMessage(c, status, "denied")
			return
		}
		c.Next()
	})
	engine.POST("/pg/systemone/v1/systemone", func(c *gin.Context) {
		payload, err := io.ReadAll(c.Request.Body)
		require.NoError(t, err)
		forwarded = string(payload)
		echoPlaygroundGroup(c)
	})

	recorder := servePlaygroundGroup(engine, "/pg/systemone/v1/systemone", body, map[string]string{"X-Playground-Group": "default"})
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	assert.Equal(t, body, forwarded)
	// The echoed group proves the header selected the group, not the body.
	assert.JSONEq(t, `{"group":"default","token_group":"default"}`, recorder.Body.String())
}

// The relay groups carry the same resolver in front of channel selection, where
// it must not touch an API request.
func TestResolvePlaygroundGroupPassesAPIPathsThrough(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", io.NopCloser(strings.NewReader(`{"model":"x","group":"vip"}`)))
	status, resolved := ResolvePlaygroundGroup(c)
	assert.True(t, resolved)
	assert.Zero(t, status)
	assert.Empty(t, common.GetContextKeyString(c, constant.ContextKeyUsingGroup))
}
