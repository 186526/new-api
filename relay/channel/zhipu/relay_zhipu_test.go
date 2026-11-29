package zhipu

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// The upstream returns choices[].content as a plain JSON string, which the
// decoder has already unescaped. Trimming quotes from it mangled every answer
// that legitimately started or ended with one, and a quoted answer such as
// `""` lost all of its content.
func TestResponseZhipu2OpenAIKeepsQuotesInContent(t *testing.T) {
	response := &ZhipuResponse{}
	response.Data.Choices = []ZhipuMessage{
		{Role: "assistant", Content: `he said "hi"`},
		{Role: "assistant", Content: `""`},
	}

	converted := responseZhipu2OpenAI(response)

	assert.Equal(t, `he said "hi"`, converted.Choices[0].Message.Content)
	assert.Equal(t, `""`, converted.Choices[1].Message.Content)
}

// A malformed key must not reach the log: the log is shipped off the host and
// read by operators who have no business seeing a channel credential.
func TestInvalidZhipuKeyIsNotLogged(t *testing.T) {
	const malformedKey = "zhipu-secret-without-a-dot-marker"

	output := captureSysLog(t)
	assert.Empty(t, getZhipuToken(malformedKey), "a key without the id.secret shape cannot sign a token")
	assert.NotContains(t, output.String(), malformedKey)
}
