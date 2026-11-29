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
	topK := 40
	n := 3
	request := dto.GeneralOpenAIRequest{
		Model:    "generalv3.5",
		Messages: []dto.Message{{Role: "user", Content: "hi"}},
		TopK:     &topK,
		N:        &n,
	}

	converted := requestOpenAI2Xunfei(request, "app", "generalv3.5")

	assert.Equal(t, 40, converted.Parameter.Chat.TopK)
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
