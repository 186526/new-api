// Package toolsauth gates the server tools a key may call: the web tools that
// reach the search and fetch channels, and the safeguard judge.
package toolsauth

import (
	"slices"

	"github.com/QuantumNous/new-api/constant"
	"github.com/gin-gonic/gin"
)

// Allowed reports whether the API key behind c may call tool. A key that lists
// no server tool may call every tool; a key that lists some may call only the
// tools it names.
func Allowed(c *gin.Context, tool string) bool {
	limits, _ := c.Get(string(constant.ContextKeyServerToolAccess))
	listed, ok := limits.([]string)
	return !ok || slices.Contains(listed, tool)
}
