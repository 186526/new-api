// Package decision converts structured decisions without making network calls.
package decision

import (
	"encoding/json"
	"errors"

	"github.com/186526/new-api/relaykit/types"
)

const (
	OpenAI    = types.RelayFormatOpenAIDecisions
	Gemini    = types.RelayFormatGeminiDecisions
	SystemOne = types.RelayFormatSystemOne
)

var ErrRefusal = errors.New("content_refusal")

type DecisionRequest struct {
	Model, Protocol string
	Input           DecisionInput
	Questions       []DecisionQuestion
	Raw             json.RawMessage
}
type DecisionInput struct{ Value json.RawMessage }
type DecisionQuestion struct {
	Index        int
	Name         *string
	Kind         string
	Instructions json.RawMessage
	Choices      []Choice
	Levels       []json.RawMessage
	Criteria     json.RawMessage
	Raw          json.RawMessage
}
type Choice struct {
	Value       any
	Description json.RawMessage
}
type DecisionAnswer struct {
	Kind          string
	Probability   *float64
	Confidence    *float64
	Score         *float64
	Choice        any
	Probabilities []float64
}
type DecisionUsage struct {
	Input, Output, Cached, CacheWrite, Reasoning, Image, Audio, Video, Searches, Fetches int
	CacheWrite12h                                                                        int
}
type DecisionCapabilities struct {
	Protocol, Provider, Model        string
	Loss, QuestionTypes, Media       []string
	MaxQuestions, MaxImages, Context int
	AllowWeb, Store                  bool
}
type DecisionDiagnostics struct {
	Code     string `json:"code"`
	Source   string `json:"source"`
	Target   string `json:"target"`
	Path     string `json:"path"`
	Policy   string `json:"policy"`
	Severity string `json:"severity"`
}
type Conversion struct {
	Request     *DecisionRequest
	Target      DecisionCapabilities
	Body        []byte
	Names       []string
	Diagnostics []DecisionDiagnostics
}
