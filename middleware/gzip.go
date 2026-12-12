package middleware

import (
	"compress/gzip"
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/systemone"
	"github.com/andybalholm/brotli"
	"github.com/gin-gonic/gin"
	"github.com/klauspost/compress/zstd"
)

type readCloser struct {
	io.Reader
	closeFn func() error
}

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
		limit := requestBodyCeiling(systemOne)

		origBody := c.Request.Body
		// The contract applies its ceiling to the arriving body as well as the
		// decoded one, so the bytes a decoder may pull are bounded too. A chunked
		// body is therefore cut off while it arrives; a declared length beyond the
		// field limit is settled by SystemOneBodyLimit after authentication.
		arrivingBody := origBody
		if systemOne {
			arrivingBody = http.MaxBytesReader(c.Writer, origBody, limit)
		}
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
			c.Request.Body = wrapMaxBytes(origBody)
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
			// The decoder's own default window is 512 MiB and would let a small
			// frame reserve that much, so the contract path bounds it. Its stream
			// decoder also runs one reader plus two decoder goroutines unless the
			// concurrency is one, and a contract body is small enough that
			// decoding it in the calling goroutine costs nothing measurable.
			options := []zstd.DOption{}
			if systemOne {
				options = append(options, zstd.WithDecoderMaxWindow(systemone.MaxZstdWindowBytes), zstd.WithDecoderConcurrency(1))
			}
			reader, err := zstd.NewReader(arrivingBody, options...)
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
	c.AbortWithStatus(status)
}

func firstCoding(codings []string) string {
	if len(codings) == 0 {
		return ""
	}
	return contentCodingName(codings[0])
}
