package response

import (
	"encoding/json"
	"strings"

	"github.com/QuantumNous/new-api/service/websearch/abstract"
)

var alphaSearchLineBreaks = strings.NewReplacer("\r\n", " ", "\r", " ", "\n", " ")

func init() {
	RegisterRenderer(alphaSearchRenderer{})
}

// alphaSearchRenderer writes the /v1/alpha/search document, the Codex search
// shape.
type alphaSearchRenderer struct{}

func (alphaSearchRenderer) Contract() abstract.Contract {
	return abstract.ContractAlphaSearch
}

func (alphaSearchRenderer) ContentType() string {
	return "application/json"
}

// alphaSearchResult fixes the member order and the type tag the client reads.
type alphaSearchResult struct {
	Type    string `json:"type"`
	Title   string `json:"title"`
	URL     string `json:"url"`
	Snippet string `json:"snippet"`
}

func (renderer alphaSearchRenderer) RenderSearch(answer abstract.Search) ([]byte, error) {
	if body, ok := forwardNativeAnswer(answer.Raw, answer.RawContract, renderer.Contract()); ok {
		return body, nil
	}

	results := make([]alphaSearchResult, 0, len(answer.Results))
	lines := make([]string, 0, len(answer.Results))
	for _, result := range answer.Results {
		results = append(results, alphaSearchResult{
			Type:    "text_result",
			Title:   result.Title,
			URL:     result.URL,
			Snippet: result.Snippet,
		})
		lines = append(lines, alphaSearchOutputLine(result))
	}

	return json.Marshal(struct {
		ID      string              `json:"id"`
		Output  string              `json:"output"`
		Results []alphaSearchResult `json:"results"`
	}{ID: answer.RequestID, Output: strings.Join(lines, "\n"), Results: results})
}

func alphaSearchOutputLine(result abstract.Result) string {
	snippet := result.Snippet
	if snippet == "" {
		snippet = result.Summary
	}
	return alphaSearchLineBreaks.Replace(result.Title) + " — " + alphaSearchLineBreaks.Replace(snippet) + "（" + result.URL + "）"
}

func (renderer alphaSearchRenderer) RenderFetch(abstract.Fetch) ([]byte, error) {
	return nil, wrongAnswerHalf(renderer.Contract(), "fetch")
}
