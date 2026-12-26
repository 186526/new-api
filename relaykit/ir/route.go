// Package ir describes protocol-independent gateway operations. It owns no
// HTTP transport, channel selection or billing state.
package ir

type Family string

const (
	Conversation Family = "conversation"
	Image        Family = "image"
	Audio        Family = "audio"
	Embedding    Family = "embedding"
	Rerank       Family = "rerank"
	Moderation   Family = "moderation"
	Realtime     Family = "realtime"
	Task         Family = "task"
	Decision     Family = "decision"
	Tool         Family = "tool"
)

type Route struct {
	Family    Family `json:"family"`
	Operation string `json:"operation"`
	Protocol  string `json:"protocol"`
}
