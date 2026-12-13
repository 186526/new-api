package middleware

import (
	"fmt"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/systemone"

	"github.com/gin-gonic/gin"
)

// requestBodyCeiling answers the largest body one request may carry, before and
// after decoding. The System One contract caps its own bodies at 32 MiB, but the
// administrator's ceiling stays in force underneath it: a configured
// MAX_REQUEST_BODY_MB below 32 MiB lowers the System One ceiling too.
func requestBodyCeiling(systemOne bool) int64 {
	maxMB := constant.MaxRequestBodyMB
	if maxMB <= 0 {
		maxMB = 32
	}
	limit := int64(maxMB) << 20
	if systemOne && limit > systemone.MaxRequestBodyBytes {
		limit = systemone.MaxRequestBodyBytes
	}
	return limit
}

// systemOneBodyTooLargeMessage names the ceiling a System One body actually has
// to pass. It is the contract's 32 MiB unless the administrator configured a
// lower MAX_REQUEST_BODY_MB, which then applies to every endpoint.
func systemOneBodyTooLargeMessage() string {
	return fmt.Sprintf("Request body is larger than the %d MiB this gateway accepts", requestBodyCeiling(true)>>20)
}

// SystemOneBodyLimit refuses a System One body larger than the upstream accepts.
// The shared MAX_REQUEST_BODY_MB ceiling is far higher than the contract's 32
// MiB, so without this check a caller transfers the whole body before learning
// that the upstream would reject it. Content-Length settles it before a byte is
// read; a chunked body is still cut off at the same ceiling.
//
// It runs on the relay group, where the legacy alias also lives, so it acts only
// on the paths of the contract and passes every other request through.
func SystemOneBodyLimit() gin.HandlerFunc {
	return func(c *gin.Context) {
		if !relayconstant.IsSystemOnePath(c.Request.URL.Path) {
			c.Next()
			return
		}
		limit := requestBodyCeiling(true)
		if declaredContentLength(c) > limit {
			common.WriteTypeSafeError(c, http.StatusRequestEntityTooLarge, systemOneBodyTooLargeMessage())
			c.Abort()
			return
		}
		if c.Request.Body != nil {
			c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, limit)
		}
		c.Next()
	}
}

// declaredContentLength answers the size the client declared for the body that
// arrives. DecompressRequestMiddleware resets ContentLength to -1 once it has
// decoded the body, because the declaration describes the compressed bytes, so
// the declaration it saved before decoding is the one that still answers this
// question. A body whose size was never declared has no declaration to read and
// keeps relying on the reader ceiling.
func declaredContentLength(c *gin.Context) int64 {
	if c.Request.ContentLength > 0 {
		return c.Request.ContentLength
	}
	if saved, exists := c.Get(keyDeclaredContentLength); exists {
		if declared, ok := saved.(int64); ok {
			return declared
		}
	}
	return 0
}
