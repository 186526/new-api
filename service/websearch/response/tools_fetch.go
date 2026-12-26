package response

import (
	"bytes"
	"encoding/json"

	"github.com/QuantumNous/new-api/service/websearch/abstract"
)

func init() {
	RegisterRenderer(toolsFetchRenderer{})
}

// toolsFetchRenderer writes the /v1/tools/fetch document.
type toolsFetchRenderer struct{}

func (toolsFetchRenderer) Contract() abstract.Contract {
	return abstract.ContractToolsFetch
}

func (toolsFetchRenderer) ContentType() string {
	return "application/json"
}

// Title and content are always written, including on an empty result.
// Only a client that opted into a summary receives its generation status.
type toolsFetchPage struct {
	Title   string `json:"title"`
	Content string `json:"content"`
	Summary string `json:"summary,omitempty"`
}

func MarshalFetchSummary(title, content, state string) ([]byte, error) {
	return marshalFetchPage(toolsFetchPage{Title: title, Content: content, Summary: state})
}

func (renderer toolsFetchRenderer) RenderSearch(abstract.Search) ([]byte, error) {
	return nil, wrongAnswerHalf(renderer.Contract(), "search")
}

func (renderer toolsFetchRenderer) RenderFetch(answer abstract.Fetch) ([]byte, error) {
	if body, ok := forwardNativeAnswer(answer.Raw, answer.RawContract, renderer.Contract()); ok {
		return body, nil
	}
	return marshalFetchPage(toolsFetchPage{
		Title:   answer.Page.Title,
		Content: answer.Page.Content,
	})
}

// marshalFetchPage writes the page as a JSON document that leaves "<", ">" and
// "&" as themselves. encoding/json escapes those three by default, which turns
// every tag in a technical page into six bytes and spends the server tool
// result's byte budget on the escapes instead of on the page. Nothing else
// changes: quotes, backslashes and control characters are still written the way
// JSON requires, so the body stays a document a client can decode.
func marshalFetchPage(page toolsFetchPage) ([]byte, error) {
	var body bytes.Buffer
	encoder := json.NewEncoder(&body)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(page); err != nil {
		return nil, err
	}
	// Encode terminates the document with a newline the answer must not carry.
	return bytes.TrimSuffix(body.Bytes(), []byte("\n")), nil
}
