package abstract

import "github.com/QuantumNous/new-api/setting/websearch_setting"

// localParser fronts the in-process fetcher. There is no local search, and the
// fetcher already produces the Page it fetched, so this parser only has to hand
// the body back.
type localParser struct{}

func init() {
	RegisterParser(websearch_setting.ProviderLocal, localParser{})
}

// ParseSearch refuses the call because the in-process fetcher has no search
// half.
func (localParser) ParseSearch([]byte) ([]Result, error) {
	return nil, ErrUnsupportedChannel
}

// ParseFetch answers the body as content and no title. The body is markdown, so
// it holds no <title> element to read one from; the fetcher read the title from
// the page and reports it beside the body, and the caller adopts that title when
// this one is empty.
func (localParser) ParseFetch(body []byte) (Page, error) {
	return Page{Content: string(body)}, nil
}
