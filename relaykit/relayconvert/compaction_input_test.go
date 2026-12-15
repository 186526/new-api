package relayconvert

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const compactionFixtureSummary = "目标：修复登录超时。已改 relay/login.go:42。"

// TestCompactionFixturesAreEncodedWithThePinnedSecret guards the pin TestMain
// sets. The digest fixtures record bytes, so a blob encoded under any other
// CRYPTO_SECRET (an exported variable, a renamed one) would change them; this
// fails loudly instead of leaving a digest test that only passes on one machine.
func TestCompactionFixturesAreEncodedWithThePinnedSecret(t *testing.T) {
	assert.True(t, strings.HasPrefix(compactionFixtureBlob(), dto.CompactionContentPrefix),
		"the compaction fixtures must be encrypted, which needs TestMain's CRYPTO_SECRET pin")
}

func compactionFixtureBlob() string {
	return dto.EncodeCompactionContent(compactionFixtureSummary)
}

func compactionFixtureInput(t *testing.T) []byte {
	t.Helper()
	return []byte(`[{"role":"user","content":"继续"},{"type":"compaction","id":"cmp_1","encrypted_content":"` +
		dto.EncodeCompactionContent(compactionFixtureSummary) + `"}]`)
}

// A converter that receives a body which did not pass the HTTP validators (an
// Advanced Custom route, a hosted-tool history append) must still see the
// summary as text rather than dropping the item.
func TestResponsesCompactionInputReachesChatMessages(t *testing.T) {
	got, err := ResponsesRequestToChatCompletionsRequest(&dto.OpenAIResponsesRequest{
		Model: "mistral-large-latest",
		Input: compactionFixtureInput(t),
	})
	require.NoError(t, err)

	require.Len(t, got.Messages, 2)
	assert.Equal(t, "继续", got.Messages[0].StringContent())
	assert.Equal(t, compactionFixtureSummary, got.Messages[1].StringContent())
}

func TestResponsesCompactionInputReachesClaudeMessages(t *testing.T) {
	maxTokens := uint(512)
	got, err := OpenAIResponsesRequestToClaudeMessages(context.Background(), &convmeta.Values{}, &dto.OpenAIResponsesRequest{
		Model:           "claude-test",
		Input:           compactionFixtureInput(t),
		MaxOutputTokens: &maxTokens,
	})
	require.NoError(t, err)

	require.Len(t, got.Messages, 2)
	encoded, err := json.Marshal(got.Messages)
	require.NoError(t, err)
	assert.Contains(t, string(encoded), compactionFixtureSummary,
		"the summary must reach Claude as text")
}

func TestResponsesCompactionInputReachesGeminiContents(t *testing.T) {
	got, err := OpenAIResponsesRequestToGeminiChat(context.Background(), &dto.OpenAIResponsesRequest{
		Model: "gemini-test",
		Input: compactionFixtureInput(t),
	}, &convmeta.Values{})
	require.NoError(t, err)

	require.Len(t, got.Contents, 2)
	require.Len(t, got.Contents[1].Parts, 1)
	assert.Equal(t, compactionFixtureSummary, got.Contents[1].Parts[0].Text)
}
