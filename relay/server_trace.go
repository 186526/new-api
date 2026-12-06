package relay

import (
	"github.com/QuantumNous/new-api/service/websearch"
	"github.com/tidwall/gjson"
)

const maxTraceResults = 8

// serverToolTraceEntry is one server tool call a Playground client can render.
// It travels to the browser as-is, so every member is named the way the
// playground's types read it.
type serverToolTraceEntry struct {
	Tool         string                  `json:"tool"`
	Query        string                  `json:"query,omitempty"`
	URL          string                  `json:"url,omitempty"`
	Status       string                  `json:"status"`
	ResultsCount int                     `json:"results_count,omitempty"`
	Results      []serverToolTraceResult `json:"results,omitempty"`
	Error        string                  `json:"error,omitempty"`
}

type serverToolTraceResult struct {
	Title string `json:"title"`
	URL   string `json:"url"`
}

// serverTrace collects the tool calls of one request in execution order. It is a
// plain value owned by runServerSearch: the calls it records happen in that
// function's loop, so no context plumbing is needed to reach them.
type serverTrace struct {
	entries []serverToolTraceEntry
}

func (trace *serverTrace) Add(entry serverToolTraceEntry) {
	trace.entries = append(trace.entries, entry)
}

// Entries returns a copy, and nil when nothing was recorded, so a caller can
// test for emptiness and write nothing at all.
func (trace *serverTrace) Entries() []serverToolTraceEntry {
	if len(trace.entries) == 0 {
		return nil
	}
	return append([]serverToolTraceEntry(nil), trace.entries...)
}

// serverTraceOutcome reads the tool result the model was given. A result that
// carries an error failed, whatever the tool was; anything else ran. The error
// text is already masked by serverToolErrorPayload.
func serverTraceOutcome(tool, body, targetURL string) (results []serverToolTraceResult, count int, errText string) {
	if message := gjson.Get(body, "error").String(); message != "" {
		return nil, 0, message
	}
	if tool == websearch.ServerFetchTool {
		// A fetch answer carries the page title only. The address the model asked
		// for is the address the card links to, so it comes from the call; one
		// fetched page is one result even when the page has no title.
		return []serverToolTraceResult{{Title: gjson.Get(body, "title").String(), URL: targetURL}}, 1, ""
	}
	hits := gjson.Get(body, "results").Array()
	count = len(hits)
	for _, hit := range hits {
		if len(results) >= maxTraceResults {
			break
		}
		results = append(results, serverToolTraceResult{
			Title: hit.Get("title").String(),
			URL:   hit.Get("url").String(),
		})
	}
	return results, count, ""
}
