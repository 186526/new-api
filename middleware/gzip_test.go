package middleware

import (
	"bytes"
	"compress/gzip"
	"io"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strconv"
	"sync"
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

// gzipWithoutOutput builds a gzip stream that consumes input without producing
// any decoded byte: a valid header followed by empty stored blocks that never
// declare themselves final. Each block costs five bytes on the wire and decodes
// to nothing, so the decoded ceiling never fires and only the bound on the
// arriving bytes can stop a reader.
func gzipWithoutOutput(size int) []byte {
	body := make([]byte, 0, size+18)
	body = append(body, 0x1f, 0x8b, 0x08, 0x00, 0, 0, 0, 0, 0x00, 0xff) // gzip header
	for len(body)+5 < size {
		// BFINAL 0, BTYPE 00 (stored), LEN 0, NLEN 0xffff.
		body = append(body, 0x00, 0x00, 0x00, 0xff, 0xff)
	}
	return body
}

// TestDecompressRequestMiddlewareAppliesTheCeilingToAnArrivingBodyOnEveryRoute
// pins the compressed half outside the contract too: the middleware runs before
// authentication on every relay route, so a decoder must not pull more than the
// ceiling from any client, authenticated or not. The stream decodes to nothing,
// so only the bound on the arriving bytes can stop it.
func TestDecompressRequestMiddlewareAppliesTheCeilingToAnArrivingBodyOnEveryRoute(t *testing.T) {
	previous := constant.MaxRequestBodyMB
	constant.MaxRequestBodyMB = 1
	t.Cleanup(func() { constant.MaxRequestBodyMB = previous })

	compressed := gzipWithoutOutput(2 << 20)
	require.Greater(t, len(compressed), 1<<20)

	for _, path := range []string{"/v1/chat/completions", "/systemone/v1/systemone"} {
		t.Run(path, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			router := gin.New()
			router.Use(DecompressRequestMiddleware())
			var readErr error
			router.POST(path, func(c *gin.Context) {
				_, readErr = io.ReadAll(c.Request.Body)
			})

			counter := &countingReadCloser{reader: bytes.NewReader(compressed)}
			request := httptest.NewRequest(http.MethodPost, path, counter)
			request.Header.Set("Content-Encoding", "gzip")
			request.ContentLength = int64(len(compressed))
			router.ServeHTTP(httptest.NewRecorder(), request)

			require.Error(t, readErr)
			// MaxBytesReader hands out the ceiling and one byte more before it
			// refuses, so the bound is the ceiling plus that probe.
			assert.LessOrEqual(t, counter.bytesRead(), int64(1<<20)+1,
				"the decoder pulled more than the ceiling from the client")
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

// TestDecompressRequestMiddlewareRefusesAWideZstdWindowOnEveryRoute pins the
// 8 MiB window on every route. A frame declares its window in a few header
// bytes, so a small body would otherwise let the decoder reserve whatever the
// frame asks for; the relay routes are reachable without authentication.
func TestDecompressRequestMiddlewareRefusesAWideZstdWindowOnEveryRoute(t *testing.T) {
	payload := bytes.Repeat([]byte("a"), 20<<20)
	compressed := zstdBytesOf(t, payload, 16<<20)
	for _, path := range []string{"/systemone/v1/systemone", "/v1/chat/completions"} {
		t.Run(path, func(t *testing.T) {
			probe, recorder := probeDecompress(t, path, "zstd", compressed)
			assert.Equal(t, http.StatusOK, recorder.Code)
			require.Error(t, probe.err)
			assert.Contains(t, probe.err.Error(), "window")
			assert.Zero(t, probe.read, "a refused body reached the handler")
		})
	}
}

// zstdWideWindowFrame is a ten-byte zstd frame that declares a 64 MiB window and
// carries one raw byte. It is the shape a client sends to make the decoder
// reserve far more memory than the body weighs, and the default decoder accepts
// it and answers "a".
func zstdWideWindowFrame() []byte {
	return []byte{
		0x28, 0xb5, 0x2f, 0xfd, // magic
		0x00,             // frame header: no content size, not single segment, no checksum, no dictionary
		0x80,             // window descriptor: windowLog 26, a 64 MiB window
		0x09, 0x00, 0x00, // block header: last block, raw, one byte
		'a',
	}
}

// TestDecompressRequestMiddlewareRefusesACraftedWideWindowFrame pins that the
// ten-byte frame never reaches a handler on a relay route. Without the window
// limit the default decoder accepts it, so the request would be served after
// reserving 64 MiB.
func TestDecompressRequestMiddlewareRefusesACraftedWideWindowFrame(t *testing.T) {
	frame := zstdWideWindowFrame()
	require.Len(t, frame, 10)
	for _, path := range []string{"/v1/chat/completions", "/systemone/v1/systemone"} {
		t.Run(path, func(t *testing.T) {
			probe, recorder := probeDecompress(t, path, "zstd", frame)
			assert.Equal(t, http.StatusOK, recorder.Code)
			require.Error(t, probe.err)
			assert.Contains(t, probe.err.Error(), "window")
			assert.Zero(t, probe.read, "a refused frame reached the handler")
		})
	}
}

// TestDecompressRequestMiddlewareStopsTrustingTheCompressedLength pins that a
// decoded body no longer carries the length the client declared for the
// compressed one: that number describes bytes the handler will never see. The
// declaration is kept in the context for the checks that still need it.
func TestDecompressRequestMiddlewareStopsTrustingTheCompressedLength(t *testing.T) {
	payload := bytes.Repeat([]byte("a"), 2<<20)
	var brotliBuffer bytes.Buffer
	brotliWriter := brotli.NewWriter(&brotliBuffer)
	_, err := brotliWriter.Write(payload)
	require.NoError(t, err)
	require.NoError(t, brotliWriter.Close())

	cases := map[string][]byte{
		"gzip": gzipBytesOf(t, payload),
		"zstd": zstdBytesOf(t, payload, 1<<20),
		"br":   brotliBuffer.Bytes(),
	}
	for coding, compressed := range cases {
		t.Run(coding, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			router := gin.New()
			var observedLength int64
			var observedHeader string
			var observedDeclaration any
			router.Use(DecompressRequestMiddleware())
			router.POST("/v1/chat/completions", func(c *gin.Context) {
				observedLength = c.Request.ContentLength
				observedHeader = c.Request.Header.Get("Content-Length")
				observedDeclaration, _ = c.Get(keyDeclaredContentLength)
				_, _ = io.Copy(io.Discard, c.Request.Body)
			})
			request := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(compressed))
			request.Header.Set("Content-Encoding", coding)
			request.Header.Set("Content-Length", strconv.Itoa(len(compressed)))
			router.ServeHTTP(httptest.NewRecorder(), request)

			assert.EqualValues(t, -1, observedLength, "the compressed length still describes the body")
			assert.Empty(t, observedHeader, "the compressed length is still published as a header")
			assert.EqualValues(t, len(compressed), observedDeclaration)
		})
	}
}

// TestDecompressRequestMiddlewareKeepsTheLengthOfAPlainBody pins the other half:
// an uncompressed body still declares its own length, so nothing that reads it
// loses the declaration.
func TestDecompressRequestMiddlewareKeepsTheLengthOfAPlainBody(t *testing.T) {
	payload := []byte(`{"model":"jev-latest"}`)
	gin.SetMode(gin.TestMode)
	router := gin.New()
	var observedLength int64
	var observedHeader string
	router.Use(DecompressRequestMiddleware())
	router.POST("/v1/chat/completions", func(c *gin.Context) {
		observedLength = c.Request.ContentLength
		observedHeader = c.Request.Header.Get("Content-Length")
		_, _ = io.Copy(io.Discard, c.Request.Body)
	})
	request := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(payload))
	request.Header.Set("Content-Length", strconv.Itoa(len(payload)))
	router.ServeHTTP(httptest.NewRecorder(), request)

	assert.EqualValues(t, len(payload), observedLength)
	assert.Equal(t, strconv.Itoa(len(payload)), observedHeader)
}

// TestDecompressRequestMiddlewareSpillsADecodedBodyBeyondTheDiskThreshold is a
// regression guard, not a check on the length reset: it passes with and without
// the reset. This payload compresses to a few kilobytes, under the 1 MiB disk
// threshold, so without the reset CreateBodyStorageFromReader takes its io.ReadAll
// branch rather than the streaming branch at common/body_storage.go:316-319, and
// the decoded result is the same either way. It pins only that a body compressed
// to a few kilobytes that decodes past the disk threshold still ends up on disk.
// A compressed body at or above the threshold takes the streaming branch instead
// and is not covered here; that case is tracked separately.
func TestDecompressRequestMiddlewareSpillsADecodedBodyBeyondTheDiskThreshold(t *testing.T) {
	previous := common.GetDiskCacheConfig()
	t.Cleanup(func() { common.SetDiskCacheConfig(previous) })
	common.SetDiskCacheConfig(common.DiskCacheConfig{Enabled: true, ThresholdMB: 1, MaxSizeMB: 64, Path: t.TempDir()})

	payload := bytes.Repeat([]byte("a"), 3<<20)
	compressed := gzipBytesOf(t, payload)
	require.Less(t, len(compressed), 1<<20)

	gin.SetMode(gin.TestMode)
	router := gin.New()
	var stored common.BodyStorage
	var storageErr error
	router.Use(DecompressRequestMiddleware())
	router.POST("/v1/chat/completions", func(c *gin.Context) {
		stored, storageErr = common.GetBodyStorage(c)
	})
	request := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(compressed))
	request.Header.Set("Content-Encoding", "gzip")
	router.ServeHTTP(httptest.NewRecorder(), request)

	require.NoError(t, storageErr)
	defer stored.Close()
	assert.True(t, stored.IsDisk(), "a decoded body past the disk threshold was kept in the heap")
	assert.EqualValues(t, len(payload), stored.Size())
}

// TestDecompressRequestMiddlewareDecodesZstdInTheCallingGoroutine pins the
// concurrency limit on a relay route: a stream decoder left at its default runs
// background goroutines per body, and every route is reachable without
// authentication.
func TestDecompressRequestMiddlewareDecodesZstdInTheCallingGoroutine(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previousProcs := runtime.GOMAXPROCS(4)
	t.Cleanup(func() { runtime.GOMAXPROCS(previousProcs) })

	const requestCount = 4
	router := gin.New()
	router.Use(DecompressRequestMiddleware())
	arrived := make(chan struct{}, requestCount)
	release := make(chan struct{})
	router.POST("/v1/chat/completions", func(*gin.Context) {
		arrived <- struct{}{}
		<-release
	})

	compressed := zstdBytesOf(t, bytes.Repeat([]byte("a"), 1<<20), 1<<20)
	baseline := settleGoroutines()

	var requests sync.WaitGroup
	for attempt := 0; attempt < requestCount; attempt++ {
		requests.Add(1)
		go func() {
			defer requests.Done()
			request := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(compressed))
			request.Header.Set("Content-Encoding", "zstd")
			router.ServeHTTP(httptest.NewRecorder(), request)
		}()
	}
	for attempt := 0; attempt < requestCount; attempt++ {
		<-arrived
	}
	inFlight := runtime.NumGoroutine()
	close(release)
	requests.Wait()

	assert.LessOrEqual(t, inFlight-baseline, requestCount+2,
		"a zstd body started decoder goroutines of its own")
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
