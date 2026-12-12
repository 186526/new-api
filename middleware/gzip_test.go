package middleware

import (
	"bytes"
	"compress/gzip"
	"io"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"runtime"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/andybalholm/brotli"
	"github.com/gin-gonic/gin"
	"github.com/klauspost/compress/zstd"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func gzipBytes(t *testing.T, payload string) []byte {
	t.Helper()
	var buffer bytes.Buffer
	writer := gzip.NewWriter(&buffer)
	_, err := writer.Write([]byte(payload))
	require.NoError(t, err)
	require.NoError(t, writer.Close())
	return buffer.Bytes()
}

// runDecompress posts body with the given Content-Encoding and answers what the
// handler behind the middleware read, or the status the middleware settled on.
func runDecompress(t *testing.T, contentEncoding string, body []byte) (int, string) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	router := gin.New()
	readPayload := ""
	router.POST("/", DecompressRequestMiddleware(), func(c *gin.Context) {
		read, err := io.ReadAll(c.Request.Body)
		if err != nil {
			c.AbortWithStatus(http.StatusBadRequest)
			return
		}
		readPayload = string(read)
	})
	request := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	if contentEncoding != "" {
		request.Header.Set("Content-Encoding", contentEncoding)
	}
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)
	return recorder.Code, readPayload
}

func TestDecompressRequestMiddlewareAcceptsColumnAliases(t *testing.T) {
	payload := gzipBytes(t, `{"model":"jev-latest"}`)
	for _, spelling := range []string{"gzip", "GZIP", " x-gzip ", "X-GZip"} {
		t.Run(spelling, func(t *testing.T) {
			status, read := runDecompress(t, spelling, payload)
			assert.Equal(t, http.StatusOK, status)
			assert.Equal(t, `{"model":"jev-latest"}`, read)
		})
	}
}

func TestDecompressRequestMiddlewareRejectsUnknownCoding(t *testing.T) {
	status, _ := runDecompress(t, "snappy", []byte("payload"))
	assert.Equal(t, http.StatusUnsupportedMediaType, status)
}

func TestDecompressRequestMiddlewareRejectsStackedCodings(t *testing.T) {
	status, _ := runDecompress(t, "gzip, gzip", gzipBytes(t, "payload"))
	assert.Equal(t, http.StatusUnsupportedMediaType, status)
}

func TestDecompressRequestMiddlewareReadsIdentityAsPlain(t *testing.T) {
	status, read := runDecompress(t, "identity", []byte(`{"model":"jev-latest"}`))
	assert.Equal(t, http.StatusOK, status)
	assert.Equal(t, `{"model":"jev-latest"}`, read)
}

// systemOneCeiling is the body size the System One contract accepts, in bytes.
const systemOneCeiling = 32 << 20

func incompressibleBytes(t *testing.T, size int) []byte {
	t.Helper()
	payload := make([]byte, size)
	random := rand.New(rand.NewSource(7))
	_, err := random.Read(payload)
	require.NoError(t, err)
	return payload
}

func gzipBytesOf(t *testing.T, payload []byte) []byte {
	t.Helper()
	var buffer bytes.Buffer
	writer := gzip.NewWriter(&buffer)
	_, err := writer.Write(payload)
	require.NoError(t, err)
	require.NoError(t, writer.Close())
	return buffer.Bytes()
}

func zstdBytesOf(t *testing.T, payload []byte, window int) []byte {
	t.Helper()
	var buffer bytes.Buffer
	writer, err := zstd.NewWriter(&buffer, zstd.WithWindowSize(window))
	require.NoError(t, err)
	_, err = writer.Write(payload)
	require.NoError(t, err)
	require.NoError(t, writer.Close())
	return buffer.Bytes()
}

// decompressProbe is what the handler behind the middleware observed: the bytes
// it read and the error that stopped it.
type decompressProbe struct {
	read int64
	body string
	err  error
}

func probeDecompress(t *testing.T, path, contentEncoding string, body []byte) (decompressProbe, *httptest.ResponseRecorder) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(DecompressRequestMiddleware())
	var probe decompressProbe
	router.POST(path, func(c *gin.Context) {
		read, err := io.ReadAll(c.Request.Body)
		probe = decompressProbe{read: int64(len(read)), body: string(read), err: err}
	})
	request := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	if contentEncoding != "" {
		request.Header.Set("Content-Encoding", contentEncoding)
	}
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)
	return probe, recorder
}

// TestDecompressRequestMiddlewareAppliesTheSystemOneCeilingToTheArrivingBody
// pins the compressed half of the contract limit: a gzip body larger than 32 MiB
// is stopped while it is still being read, before the decoder sees all of it.
func TestDecompressRequestMiddlewareAppliesTheSystemOneCeilingToTheArrivingBody(t *testing.T) {
	payload := incompressibleBytes(t, systemOneCeiling+1)
	compressed := gzipBytesOf(t, payload)
	require.Greater(t, len(compressed), systemOneCeiling)
	for _, path := range []string{"/systemone/v1/systemone", "/v1/systemone", "/pg/systemone/v1/systemone"} {
		t.Run(path, func(t *testing.T) {
			probe, recorder := probeDecompress(t, path, "gzip", compressed)
			assert.Equal(t, http.StatusOK, recorder.Code)
			require.Error(t, probe.err)
			assert.LessOrEqual(t, probe.read, int64(systemOneCeiling))
		})
	}
}

// TestDecompressRequestMiddlewareAppliesTheSystemOneCeilingToDecodedBytes pins
// the decoded half: a small compressed body that expands past 32 MiB is refused.
func TestDecompressRequestMiddlewareAppliesTheSystemOneCeilingToDecodedBytes(t *testing.T) {
	payload := bytes.Repeat([]byte("a"), systemOneCeiling+1)
	compressed := gzipBytesOf(t, payload)
	require.Less(t, len(compressed), systemOneCeiling)
	for _, path := range []string{"/systemone/v1/systemone", "/v1/systemone", "/pg/systemone/v1/systemone"} {
		t.Run(path, func(t *testing.T) {
			probe, recorder := probeDecompress(t, path, "gzip", compressed)
			assert.Equal(t, http.StatusOK, recorder.Code)
			require.Error(t, probe.err)
			assert.LessOrEqual(t, probe.read, int64(systemOneCeiling))
		})
	}
}

// TestDecompressRequestMiddlewareKeepsTheSharedCeilingOutsideSystemOne pins that
// a body which System One refuses still reaches every other endpoint.
func TestDecompressRequestMiddlewareKeepsTheSharedCeilingOutsideSystemOne(t *testing.T) {
	previous := constant.MaxRequestBodyMB
	constant.MaxRequestBodyMB = 64
	t.Cleanup(func() { constant.MaxRequestBodyMB = previous })

	payload := incompressibleBytes(t, systemOneCeiling+1)
	probe, recorder := probeDecompress(t, "/v1/chat/completions", "", payload)
	assert.Equal(t, http.StatusOK, recorder.Code)
	require.NoError(t, probe.err)
	assert.Equal(t, int64(len(payload)), probe.read)

	probe, recorder = probeDecompress(t, "/systemone/v1/systemone", "", payload)
	assert.Equal(t, http.StatusOK, recorder.Code)
	require.Error(t, probe.err)
	assert.LessOrEqual(t, probe.read, int64(systemOneCeiling))
}

// TestDecompressRequestMiddlewareRefusesAWideZstdWindowOnSystemOne pins the
// contract's 8 MiB window. The same stream reaches another endpoint, whose
// decoder keeps its own default window.
func TestDecompressRequestMiddlewareRefusesAWideZstdWindowOnSystemOne(t *testing.T) {
	payload := bytes.Repeat([]byte("a"), 20<<20)
	compressed := zstdBytesOf(t, payload, 16<<20)
	probe, recorder := probeDecompress(t, "/systemone/v1/systemone", "zstd", compressed)
	assert.Equal(t, http.StatusOK, recorder.Code)
	require.Error(t, probe.err)
	assert.Contains(t, probe.err.Error(), "window")

	probe, recorder = probeDecompress(t, "/v1/chat/completions", "zstd", compressed)
	assert.Equal(t, http.StatusOK, recorder.Code)
	require.NoError(t, probe.err)
	assert.Equal(t, int64(len(payload)), probe.read)
}

// TestDecompressRequestMiddlewareKeepsASmallerSharedCeiling pins that
// MAX_REQUEST_BODY_MB may lower the contract's ceiling: the administrator's
// limit wins even for a System One request.
func TestDecompressRequestMiddlewareKeepsASmallerSharedCeiling(t *testing.T) {
	previous := constant.MaxRequestBodyMB
	constant.MaxRequestBodyMB = 1
	t.Cleanup(func() { constant.MaxRequestBodyMB = previous })

	payload := bytes.Repeat([]byte("a"), 2<<20)
	for _, path := range []string{"/systemone/v1/systemone", "/v1/chat/completions"} {
		t.Run(path, func(t *testing.T) {
			probe, recorder := probeDecompress(t, path, "", payload)
			assert.Equal(t, http.StatusOK, recorder.Code)
			require.Error(t, probe.err)
			assert.True(t, common.IsRequestBodyTooLargeError(probe.err), "%T %v", probe.err, probe.err)
		})
	}
}

// TestDecompressRequestMiddlewareAnswersTheSystemOneShapeOnEveryContractPath
// pins the console path as a contract path too.
func TestDecompressRequestMiddlewareAnswersTheSystemOneShapeOnEveryContractPath(t *testing.T) {
	for _, path := range []string{"/systemone/v1/systemone", "/v1/systemone", "/pg/systemone/v1/systemone"} {
		t.Run(path, func(t *testing.T) {
			_, recorder := probeDecompress(t, path, "snappy", []byte("{}"))
			assert.Equal(t, http.StatusUnsupportedMediaType, recorder.Code)
			assert.Contains(t, recorder.Body.String(), `"detail"`)
		})
	}
	_, recorder := probeDecompress(t, "/v1/chat/completions", "snappy", []byte("{}"))
	assert.Equal(t, http.StatusUnsupportedMediaType, recorder.Code)
	assert.Contains(t, recorder.Body.String(), `"error"`)
}

// TestDecompressRequestMiddlewareReportsATruncatedGzipStreamToTheReader keeps
// the damaged-body report with the reader, which answers 400 once the body is
// read.
func TestDecompressRequestMiddlewareReportsATruncatedGzipStreamToTheReader(t *testing.T) {
	payload := bytes.Repeat([]byte("a"), 1<<20)
	compressed := gzipBytesOf(t, payload)[:1024]
	probe, recorder := probeDecompress(t, "/systemone/v1/systemone", "gzip", compressed)
	assert.Equal(t, http.StatusOK, recorder.Code)
	require.Error(t, probe.err)
}

// settleGoroutines waits until released decoders have dropped out of the live
// count. The zstd stream decoder starts three goroutines per body, so a request
// that leaks one shows up here as a rise no settle removes.
func settleGoroutines() int {
	for attempt := 0; attempt < 10; attempt++ {
		runtime.GC()
		time.Sleep(20 * time.Millisecond)
	}
	return runtime.NumGoroutine()
}

// TestDecompressRequestMiddlewareAnswersABrotliBodyForTheContractCodingSet pins
// that the contract paths refuse br, which the contract's coding list does not
// name, while the other relay paths still decode it. The body is a valid brotli
// stream in both cases, so a refusal is the coding list's doing.
func TestDecompressRequestMiddlewareAnswersABrotliBodyForTheContractCodingSet(t *testing.T) {
	var buffer bytes.Buffer
	writer := brotli.NewWriter(&buffer)
	_, err := io.WriteString(writer, `{"model":"jev-latest"}`)
	require.NoError(t, err)
	require.NoError(t, writer.Close())

	for _, path := range []string{"/systemone/v1/systemone", "/v1/systemone", "/pg/systemone/v1/systemone"} {
		t.Run(path, func(t *testing.T) {
			probe, recorder := probeDecompress(t, path, "br", buffer.Bytes())
			assert.Equal(t, http.StatusUnsupportedMediaType, recorder.Code)
			assert.Contains(t, recorder.Body.String(), `"detail"`)
			assert.Zero(t, probe.read, "a refused body reached the handler")
		})
	}

	probe, recorder := probeDecompress(t, "/v1/chat/completions", "br", buffer.Bytes())
	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.NoError(t, probe.err)
	assert.Equal(t, `{"model":"jev-latest"}`, string(probe.body))
}

// TestDecompressRequestMiddlewareReleasesAnUnreadZstdBody pins that the decoder
// of a body nobody reads does not outlive the request. Each handler here ends
// without reading c.Request.Body, which is what an unauthenticated 401 and a
// declared length above the ceiling both do; the zstd stream decoder would
// otherwise keep three goroutines per request.
func TestDecompressRequestMiddlewareReleasesAnUnreadZstdBody(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previousProcs := runtime.GOMAXPROCS(4)
	t.Cleanup(func() { runtime.GOMAXPROCS(previousProcs) })

	router := gin.New()
	router.Use(DecompressRequestMiddleware())
	router.POST("/systemone/v1/systemone", func(*gin.Context) {})

	payload := bytes.Repeat([]byte("a"), 1<<20)
	compressed := zstdBytesOf(t, payload, 1<<20)

	post := func(t *testing.T, contentLength int64) {
		t.Helper()
		request := httptest.NewRequest(http.MethodPost, "/systemone/v1/systemone", bytes.NewReader(compressed))
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Content-Encoding", "zstd")
		if contentLength > 0 {
			request.ContentLength = contentLength
		}
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, request)
		assert.Equal(t, http.StatusOK, recorder.Code)
	}

	before := settleGoroutines()
	for attempt := 0; attempt < 3; attempt++ {
		post(t, 0)
	}
	for attempt := 0; attempt < 3; attempt++ {
		post(t, (32<<20)+1)
	}
	after := settleGoroutines()
	assert.LessOrEqual(t, after, before, "an unread zstd body left its decoder goroutines behind")
}
