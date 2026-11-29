package cloudflare

import "github.com/QuantumNous/new-api/relaykit/dto"

type CfRequest struct {
	Messages    []dto.Message `json:"messages,omitempty"`
	Lora        string        `json:"lora,omitempty"`
	MaxTokens   uint          `json:"max_tokens,omitempty"`
	Prompt      string        `json:"prompt,omitempty"`
	Raw         bool          `json:"raw,omitempty"`
	Stream      bool          `json:"stream,omitempty"`
	Temperature *float64      `json:"temperature,omitempty"`
}

// CfTextGenerationResponse is the envelope the native /ai/run/<model> endpoint
// answers a text generation call with. Legacy completions have no
// OpenAI-compatible path on Workers AI, so the relay sends the prompt to this
// endpoint and reads the answer back from here.
type CfTextGenerationResponse struct {
	Result  CfTextGenerationResult `json:"result"`
	Success bool                   `json:"success"`
	Errors  []CfRunError           `json:"errors"`
}

type CfTextGenerationResult struct {
	Response string `json:"response"`
}

// CfTextGenerationStreamChunk is one frame of the run endpoint's event stream:
// each frame carries only the text added since the previous frame.
type CfTextGenerationStreamChunk struct {
	Response string `json:"response"`
}

type CfRunError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// CfTextCompletionResponse is the legacy OpenAI completions shape the relay
// answers the client with. The non-streaming body carries the whole text and
// its usage; each streaming frame carries the text added since the previous
// frame, and the last one carries the usage.
type CfTextCompletionResponse struct {
	Id      string                   `json:"id"`
	Object  string                   `json:"object"`
	Created int64                    `json:"created"`
	Model   string                   `json:"model"`
	Choices []CfTextCompletionChoice `json:"choices"`
	Usage   *dto.Usage               `json:"usage,omitempty"`
}

type CfTextCompletionChoice struct {
	Text         string  `json:"text"`
	Index        int     `json:"index"`
	Logprobs     any     `json:"logprobs"`
	FinishReason *string `json:"finish_reason"`
}

type CfAudioResponse struct {
	Result CfSTTResult `json:"result"`
}

type CfSTTResult struct {
	Text string `json:"text"`
}
