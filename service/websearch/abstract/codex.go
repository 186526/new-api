package abstract

import (
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/websearch_setting"
)

// codexParser reads the Codex alpha search document. The document carries only
// a title, a URL and a snippet per hit, so every field of KnownFields stays
// false: that struct says which of the richer fields the upstream published,
// and Codex publishes none of them.
type codexParser struct{}

func init() {
	RegisterParser(websearch_setting.ProviderCodex, codexParser{})
}

type codexSearchBody struct {
	Output          string           `json:"output"`
	EncryptedOutput string           `json:"encrypted_output"`
	Results         []codexSearchHit `json:"results"`
}

type codexSearchHit struct {
	Type    string `json:"type"`
	Title   string `json:"title"`
	URL     string `json:"url"`
	Snippet string `json:"snippet"`
}

func (parser codexParser) ParseSearch(body []byte) ([]Result, error) {
	answer, err := parser.parseSearchAnswer(body)
	return answer.Results, err
}

func (codexParser) parseSearchAnswer(body []byte) (Search, error) {
	var payload codexSearchBody
	if err := common.Unmarshal(body, &payload); err != nil {
		return Search{}, fmt.Errorf("websearch: decode codex search body: %w", err)
	}

	answer := Search{Output: payload.Output, EncryptedOutput: payload.EncryptedOutput}
	for _, hit := range payload.Results {
		if strings.TrimSpace(hit.URL) == "" {
			continue
		}
		answer.Results = append(answer.Results, Result{
			Title:     hit.Title,
			URL:       hit.URL,
			Snippet:   hit.Snippet,
			Authority: -1,
		})
	}
	if len(answer.Results) == 0 {
		return answer, ErrEmptyResults
	}
	return answer, nil
}

// ParseFetch refuses the call because Codex publishes a search document only;
// no fetch contract exists on that upstream.
func (codexParser) ParseFetch([]byte) (Page, error) {
	return Page{}, ErrUnsupportedContentType
}
