package middleware

import (
	"compress/gzip"
	"io"
	"net/http"
	"strings"

	"github.com/186526/new-api/common"
	relayconstant "github.com/186526/new-api/relay/constant"
	"github.com/186526/new-api/relaykit/systemone"
	"github.com/andybalholm/brotli"
	"github.com/gin-gonic/gin"
	"github.com/klauspost/compress/zstd"
)

type readCloser struct {
	io.Reader
	closeFn func() error
}

// keyDeclaredContentLength holds the Content-Length the client sent, recorded
// before DecompressRequestMiddleware decodes the body and clears it.
const keyDeclaredContentLength = "key_declared_content_length"

func (rc *readCloser) Close() error {
	if rc.closeFn != nil {
		return rc.closeFn()
	}
	return nil
}

// normalizeContentCoding lower-cases the Content-Encoding value and drops the
// whitespace around each coding, so a client that writes "X-GZip" or
// " gzip " is read the same as "gzip". RFC 9110 makes the coding token
// case-insensitive, and the upstream that the relay forwards to accepts the
// x-gzip spelling as another name for gzip.
func normalizeContentCoding(value string) []string {
	return systemone.ContentCodings([]string{value})
}

// contentCodingName folds the spellings one coding is written in onto one name.
func contentCodingName(coding string) string {
	return systemone.CanonicalCoding(coding)
}

func DecompressRequestMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.Body == nil || c.Request.Method == http.MethodGet {
			c.Next()
			return
		}
		systemOne := relayconstant.IsSystemOnePath(c.Request.URL.Path)
		path := relayconstant.PlaygroundAPIPath(c.Request.URL.Path)
		if path == "/v1beta/decisions" {
			common.SetErrorShape(c, common.ErrorShapeGemini)
		}
		limit := requestBodyCeiling(systemOne || path == "/v1/decisions" || path == "/v1beta/decisions")
		// http.Request.ContentLength stops describing the request once the body is
		// decoded. The size the client declared is kept here, before anything
		// rewrites it, so the checks that still need it can read it.
		c.Set(keyDeclaredContentLength, c.Request.ContentLength)

		origBody := c.Request.Body
		// Every route bounds the bytes a decoder may pull as well as the bytes it
		// produces: the arriving body is cut at the same ceiling, so a chunked
		// body is stopped while it arrives and a decoder never reads past what the
		// decoded body is allowed to weigh. On the contract paths a declared length
		// beyond the ceiling is settled by SystemOneBodyLimit before a byte is
		// read; on every other route SystemOneBodyLimit passes the request through,
		// so the arriving-body ceiling below is what stops a body that declares
		// more than the ceiling, and it stops it as the bytes arrive.
		arrivingBody := http.MaxBytesReader(c.Writer, origBody, limit)
		wrapMaxBytes := func(body io.ReadCloser) io.ReadCloser {
			return http.MaxBytesReader(c.Writer, body, limit)
		}

		codings := normalizeContentCoding(strings.Join(c.Request.Header.Values("Content-Encoding"), ","))
		// "identity" names no compression, so a client that spells it out reads
		// as one that sent no header.
		if len(codings) == 1 && codings[0] == "identity" {
			codings = nil
		}
		// One compression layer is what the relay unpacks. A stacked body would
		// need every layer unwound in order, and no client of this gateway sends
		// one, so it is refused rather than misread as the outermost coding.
		if len(codings) > 1 {
			abortDecompressionWithStatus(c, systemOne, http.StatusUnsupportedMediaType, "Stacked Content-Encoding values are not supported")
			return
		}

		decompressed := false
		// release frees what the chosen coding decodes with. It runs when the
		// handler chain ends even if nobody read the body: zstd's stream decoder
		// keeps goroutines until it reaches the end of the stream or is closed,
		// and a request refused before its body is read (an unauthenticated 401,
		// a declared length above the ceiling) never reads it.
		var release func()
		switch firstCoding(codings) {
		case "":
			// Even for uncompressed bodies, enforce a max size to avoid huge request allocations.
			c.Request.Body = arrivingBody
		case "gzip":
			gzipReader, err := gzip.NewReader(arrivingBody)
			if err != nil {
				abortDecompressionWithStatus(c, systemOne, http.StatusBadRequest, "Invalid gzip request body")
				return
			}
			// Replace the request body with the decompressed data, and enforce a max size (post-decompression).
			c.Request.Body = wrapMaxBytes(&readCloser{
				Reader: gzipReader,
				closeFn: func() error {
					_ = gzipReader.Close()
					return origBody.Close()
				},
			})
			release = func() { _ = gzipReader.Close() }
			decompressed = true
		case "br":
			// The contract lists gzip, x-gzip and zstd as its codings and answers
			// every other one with 415; br is one the relay decodes elsewhere.
			if systemOne {
				abortDecompressionWithStatus(c, systemOne, http.StatusUnsupportedMediaType, "Unsupported Content-Encoding")
				return
			}
			reader := brotli.NewReader(arrivingBody)
			c.Request.Body = wrapMaxBytes(&readCloser{
				Reader: reader,
				closeFn: func() error {
					return origBody.Close()
				},
			})
			decompressed = true
		case "zstd":
			// A frame declares its window in a header of a few bytes, and the
			// decoder's own default lets it be 512 MiB, so one small body could
			// make the decoder reserve that much. The window is bounded on every
			// route for that reason, not only on the contract's. The decoder's
			// stream path also runs one reader plus two decoder goroutines unless
			// the concurrency is one; decoding in the calling goroutine keeps one
			// request at one reader, and a request body is small enough that the
			// lost parallelism costs nothing measurable.
			reader, err := zstd.NewReader(arrivingBody,
				zstd.WithDecoderMaxWindow(systemone.MaxZstdWindowBytes),
				zstd.WithDecoderConcurrency(1),
			)
			if err != nil {
				abortDecompressionWithStatus(c, systemOne, http.StatusBadRequest, "Invalid zstd request body")
				return
			}
			c.Request.Body = wrapMaxBytes(&readCloser{
				Reader: reader,
				closeFn: func() error {
					reader.Close()
					return origBody.Close()
				},
			})
			release = reader.Close
			decompressed = true
		default:
			_ = origBody.Close()
			if systemOne {
				common.WriteTypeSafeError(c, http.StatusUnsupportedMediaType, "Unsupported Content-Encoding")
				c.Abort()
				return
			}
			abortWithOpenAiMessage(c, http.StatusUnsupportedMediaType, common.LogText("unsupported Content-Encoding: %s", c.GetHeader("Content-Encoding")))
			return
		}

		if release != nil {
			defer release()
		}
		if decompressed {
			c.Request.Header.Del("Content-Encoding")
			// The declaration described the bytes that arrived, and the body is
			// no longer those bytes, so the request stops claiming that size. A
			// reader of ContentLength would otherwise reason about the compressed
			// length as if it were the payload's: common/gin.go passes it to
			// CreateBodyStorageFromReader as the storage hint, and
			// middleware/task_plugin_request.go:62 reads it to decide whether a
			// body exists. The declaration stays under keyDeclaredContentLength
			// for the checks that still need it.
			c.Request.ContentLength = -1
			c.Request.Header.Del("Content-Length")
		}

		// Continue processing the request
		c.Next()
	}
}

func abortDecompressionWithStatus(c *gin.Context, systemOne bool, status int, message string) {
	_ = c.Request.Body.Close()
	if systemOne {
		common.WriteTypeSafeError(c, status, message)
		c.Abort()
		return
	}
	switch relayconstant.PlaygroundAPIPath(c.Request.URL.Path) {
	case "/v1beta/decisions":
		common.WriteGeminiError(c, status, message)
		c.Abort()
	case "/v1/decisions":
		abortWithOpenAiMessage(c, status, message)
	default:
		c.AbortWithStatus(status)
	}
}

func firstCoding(codings []string) string {
	if len(codings) == 0 {
		return ""
	}
	return contentCodingName(codings[0])
}
