package middleware

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// countingReadCloser records how many bytes a handler chain pulled from the
// client, so a test can tell a refusal that happened before the transfer from
// one that only came after the body was read.
type countingReadCloser struct {
	reader io.Reader
	mu     sync.Mutex
	read   int64
	closed bool
}

func (c *countingReadCloser) Read(p []byte) (int, error) {
	n, err := c.reader.Read(p)
	c.mu.Lock()
	c.read += int64(n)
	c.mu.Unlock()
	return n, err
}

func (c *countingReadCloser) Close() error {
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()
	return nil
}

func (c *countingReadCloser) bytesRead() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.read
}

// declaredLengthProbe posts body to a System One path through the two
// middlewares in the order the router registers them: DecompressRequestMiddleware
// on the engine, SystemOneBodyLimit on the relay group. It answers the status,
// whether the handler was reached, and how much of the body was read.
type declaredLengthProbe struct {
	status   int
	reached  bool
	body     string
	response string
	readErr  error
	observed int64
}

func runDeclaredLengthProbe(t *testing.T, path, contentEncoding string, body []byte, declared int64) declaredLengthProbe {
	t.Helper()
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(DecompressRequestMiddleware())
	var probe declaredLengthProbe
	engine.POST(path, SystemOneBodyLimit(), func(c *gin.Context) {
		probe.reached = true
		read, err := io.ReadAll(c.Request.Body)
		probe.body, probe.readErr = string(read), err
	})

	counter := &countingReadCloser{reader: bytes.NewReader(body)}
	request := httptest.NewRequest(http.MethodPost, path, counter)
	request.Header.Set("Content-Type", "application/json")
	if contentEncoding != "" {
		request.Header.Set("Content-Encoding", contentEncoding)
	}
	request.ContentLength = declared
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, request)

	probe.status, probe.observed = recorder.Code, counter.bytesRead()
	probe.response = recorder.Body.String()
	return probe
}

// TestSystemOneBodyLimitRefusesACompressedBodyByItsDeclaredLength pins that the
// cheap pre-read check still fires once DecompressRequestMiddleware has cleared
// Content-Length. The declaration is the one the client sent, saved before the
// body was decoded, and the body is refused before the transfer completes.
func TestSystemOneBodyLimitRefusesACompressedBodyByItsDeclaredLength(t *testing.T) {
	payload := incompressibleBytes(t, systemOneCeiling+1)
	compressed := gzipBytesOf(t, payload)
	require.Greater(t, len(compressed), systemOneCeiling)

	probe := runDeclaredLengthProbe(t, "/systemone/v1/systemone", "gzip", compressed, int64(len(compressed)))

	require.Equal(t, http.StatusRequestEntityTooLarge, probe.status)
	assert.False(t, probe.reached, "a body above the ceiling reached the handler")
	var document map[string]any
	require.NoError(t, json.Unmarshal([]byte(probe.response), &document))
	assert.Contains(t, document, "detail")
	assert.LessOrEqual(t, probe.observed, int64(len(compressed)), "the refusal must not require reading the body twice")
}

// TestSystemOneBodyLimitKeepsThePreReadCheckOnTheLegacyAlias pins the same fast
// path on the alias, which the relay group also carries.
func TestSystemOneBodyLimitKeepsThePreReadCheckOnTheLegacyAlias(t *testing.T) {
	payload := incompressibleBytes(t, systemOneCeiling+1)
	compressed := gzipBytesOf(t, payload)
	require.Greater(t, len(compressed), systemOneCeiling)

	probe := runDeclaredLengthProbe(t, "/v1/systemone", "gzip", compressed, int64(len(compressed)))

	require.Equal(t, http.StatusRequestEntityTooLarge, probe.status)
	assert.False(t, probe.reached)
}

// TestSystemOneBodyLimitRefusesADecodedBodyBeyondTheCeiling pins the other half:
// a body that declares a small compressed length passes the pre-read check, so
// the ceiling has to stop it while it decodes.
func TestSystemOneBodyLimitRefusesADecodedBodyBeyondTheCeiling(t *testing.T) {
	payload := bytes.Repeat([]byte("a"), systemOneCeiling+1)
	compressed := gzipBytesOf(t, payload)
	require.Less(t, len(compressed), systemOneCeiling)

	probe := runDeclaredLengthProbe(t, "/systemone/v1/systemone", "gzip", compressed, int64(len(compressed)))

	require.Equal(t, http.StatusOK, probe.status)
	require.True(t, probe.reached, "the pre-read check refused a body under the ceiling")
	require.Error(t, probe.readErr)
	assert.LessOrEqual(t, int64(len(probe.body)), int64(systemOneCeiling))
}

// TestSystemOneBodyLimitReadsTheDeclarationOnlyWhenTheLengthWasCleared pins that
// an uncompressed body keeps its own length, so the helper never prefers a stale
// declaration over the current one.
func TestSystemOneBodyLimitReadsTheDeclarationOnlyWhenTheLengthWasCleared(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	var limit int64
	engine.Use(DecompressRequestMiddleware())
	engine.POST("/systemone/v1/systemone", func(c *gin.Context) {
		limit = declaredContentLength(c)
	})
	body := []byte(`{"model":"jev-latest"}`)
	request := httptest.NewRequest(http.MethodPost, "/systemone/v1/systemone", bytes.NewReader(body))
	request.ContentLength = int64(len(body))
	engine.ServeHTTP(httptest.NewRecorder(), request)

	assert.EqualValues(t, len(body), limit)
}
