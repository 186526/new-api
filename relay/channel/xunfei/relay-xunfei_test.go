package xunfei

import (
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
)

// top_k and n are different knobs: n asks for several answers, top_k narrows
// the sampling pool of each one. Reading n into top_k both invented a TopK the
// client never sent and ignored the top_k it did send, so a request with n=1
// pinned the sampler to a single token candidate.
func TestRequestOpenAI2XunfeiReadsTopKFromTopK(t *testing.T) {
	topK := 4
	n := 3
	request := dto.GeneralOpenAIRequest{
		Model:    "generalv3.5",
		Messages: []dto.Message{{Role: "user", Content: "hi"}},
		TopK:     &topK,
		N:        &n,
	}

	converted := requestOpenAI2Xunfei(request, "app", "generalv3.5")

	assert.Equal(t, 4, converted.Parameter.Chat.TopK)
}

// A client that sends no top_k must not get one derived from n.
func TestRequestOpenAI2XunfeiLeavesTopKUnsetWhenClientSendsNone(t *testing.T) {
	n := 3
	request := dto.GeneralOpenAIRequest{
		Model:    "generalv3.5",
		Messages: []dto.Message{{Role: "user", Content: "hi"}},
		N:        &n,
	}

	converted := requestOpenAI2Xunfei(request, "app", "generalv3.5")

	assert.Zero(t, converted.Parameter.Chat.TopK)
}

// parameter.chat.top_k is documented as [1,6] on the Spark Web API, and the
// Claude-to-chat conversion copies Anthropic top_k, which is commonly 40,
// straight into the OpenAI request. The value is narrowed to the range before
// it is sent, so the upstream never receives one it does not document.
func TestRequestOpenAI2XunfeiNarrowsTopKToTheDocumentedRange(t *testing.T) {
	for _, tc := range []struct {
		name string
		topK int
		want int
	}{
		{name: "above the range", topK: 40, want: xunfeiTopKMax},
		{name: "below the range", topK: -3, want: xunfeiTopKMin},
		{name: "at the low edge", topK: 1, want: 1},
		{name: "at the high edge", topK: 6, want: 6},
		{name: "inside the range", topK: 3, want: 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			topK := tc.topK
			request := dto.GeneralOpenAIRequest{
				Model:    "generalv3.5",
				Messages: []dto.Message{{Role: "user", Content: "hi"}},
				TopK:     &topK,
			}

			converted := requestOpenAI2Xunfei(request, "app", "generalv3.5")

			assert.Equal(t, tc.want, converted.Parameter.Chat.TopK)
		})
	}
}
