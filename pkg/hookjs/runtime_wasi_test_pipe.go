//go:build hookjs_wasi

// The runtime ships without the WASI tag for a default build, so the console
// output cap is exercised in both builds.

package hookjs

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMemoryPipeCapsConsoleOutput(t *testing.T) {
	pipe := newMemoryPipe()
	line := make([]byte, 1024)
	for index := 0; index < 256; index++ {
		written, err := pipe.Write(line)
		require.NoError(t, err)
		require.Equal(t, len(line), written)
	}
	assert.LessOrEqual(t, len(pipe.Bytes()), memoryPipeLimit)
	assert.True(t, pipe.dropped)
	pipe.Reset()
	assert.Empty(t, pipe.Bytes())
	assert.False(t, pipe.dropped)
}
