package websearch

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/186526/new-api/relaykit/types"
	"github.com/186526/new-api/service/websearch/abstract"
	"github.com/186526/new-api/service/websearch/request"
	"github.com/186526/new-api/setting/websearch_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// The web_fetch schema publishes the paging members, so a model can ask for a
// range instead of a whole page.
func TestServerFetchSchemaPublishesPagingMembers(t *testing.T) {
	var definition json.RawMessage
	for _, tool := range ServerToolDefinitions() {
		if tool.Function.Name == ServerFetchTool {
			definition = tool.Function.Parameters
		}
	}
	if len(definition) == 0 {
		t.Fatalf("the web_fetch tool is not published")
	}
	var schema struct {
		Properties map[string]json.RawMessage `json:"properties"`
		Required   []string                   `json:"required"`
	}
	if err := json.Unmarshal(definition, &schema); err != nil {
		t.Fatalf("the schema is not JSON: %v", err)
	}
	for _, member := range []string{"url", "offset", "max_chars", "include_links"} {
		if _, ok := schema.Properties[member]; !ok {
			t.Errorf("the schema does not publish %q: %s", member, definition)
		}
	}
	var length struct {
		Maximum int `json:"maximum"`
	}
	if err := json.Unmarshal(schema.Properties["max_chars"], &length); err != nil {
		t.Fatalf("the max_chars member is not JSON: %v", err)
	}
	if length.Maximum != request.MaxPagingMaxChars {
		t.Errorf("the schema publishes max_chars up to %d, but a larger value is refused above %d", length.Maximum, request.MaxPagingMaxChars)
	}
	if len(schema.Required) != 1 || schema.Required[0] != "url" {
		t.Errorf("the schema requires more than the url: %v", schema.Required)
	}
}

// The description says what the fetch is and what to do with a long answer,
// because a model that reads a truncated page as a whole one never asks for the
// rest. It also has to say who truncates: the same text is published to the
// injected tool of a chat request, where relay.limitToolResult cuts a result over
// 64 KiB, and to the MCP tool, which delivers the body whole. A sentence that
// says the tool cuts would be false for an MCP client, so the two outcomes are
// named separately and both are pinned here.
func TestServerFetchDescriptionStatesTheLimitsAndTheOffsetContract(t *testing.T) {
	var description string
	for _, tool := range ServerToolDefinitions() {
		if tool.Function.Name == ServerFetchTool {
			description = tool.Function.Description
		}
	}
	for _, phrase := range []string{
		"static HTTP GET only", "offset", "max_chars", "truncation footer",
		"single-file viewer", "one same-site raw file", "shebang",
		"in a chat request a result over the tool result limit is cut", "with no footer in what remains",
		"an MCP client receives the page whole",
	} {
		if !contains(description, phrase) {
			t.Errorf("the description does not mention %q: %s", phrase, description)
		}
	}
	// The old wording stated the cut as a property of the tool, which no surface
	// with a 64 KiB limit could satisfy alone.
	if contains(description, "a page longer than one tool result is cut") {
		t.Errorf("the description still attributes the cut to the tool: %s", description)
	}
}

// The paging members are read from the arguments, and an argument the schema
// does not publish is still a refused call rather than a silently ignored one.
func TestParseServerFetchReadsPagingArguments(t *testing.T) {
	query, _, _, err := parseServerTool(ServerFetchTool, json.RawMessage(`{"url":"https://example.test/page","offset":1200,"max_chars":300,"include_links":false}`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if query.Offset != 1200 || query.MaxChars != 300 {
		t.Errorf("the offset and length were not read: offset=%d max_chars=%d", query.Offset, query.MaxChars)
	}
	if query.IncludeLinks == nil || *query.IncludeLinks {
		t.Errorf("include_links=false was not read: %v", query.IncludeLinks)
	}
	// A native upstream reads Raw, so it carries only the member that upstream
	// publishes.
	var raw map[string]any
	if err := json.Unmarshal(query.Raw, &raw); err != nil {
		t.Fatalf("the forwarded body is not JSON: %v", err)
	}
	if len(raw) != 1 || raw["url"] != "https://example.test/page" {
		t.Errorf("the forwarded body carries members the upstream does not publish: %s", query.Raw)
	}

	if _, _, _, err := parseServerTool(ServerFetchTool, json.RawMessage(`{"url":"https://example.test/page","offest":10}`)); err == nil {
		t.Errorf("an unknown argument was accepted")
	}
	if _, _, _, err := parseServerTool(ServerFetchTool, json.RawMessage(`{"url":"https://example.test/page","offset":-1}`)); err == nil {
		t.Errorf("a negative offset was accepted")
	}
	if _, _, _, err := parseServerTool(ServerFetchTool, json.RawMessage(`{"url":"https://example.test/page","max_chars":0}`)); err == nil {
		t.Errorf("a zero max_chars was accepted")
	}
	// The schema publishes maximum = MaxPagingMaxChars and the documentation
	// promises a larger value is refused rather than silently shortened, so the
	// parser's own upper bound is what keeps that promise.
	if _, _, _, err := parseServerTool(ServerFetchTool, json.RawMessage(`{"url":"https://example.test/page","max_chars":400001}`)); err == nil {
		t.Errorf("a max_chars past %d was accepted", request.MaxPagingMaxChars)
	}
}

// A call with no paging argument is the call this tool always published: the
// whole page, with the link appendix, and a body a native upstream reads
// unchanged.
func TestParseServerFetchWithoutPagingKeepsTheOldCall(t *testing.T) {
	query, model, path, err := parseServerTool(ServerFetchTool, json.RawMessage(`{"url":"https://example.test/page"}`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if query.Offset != 0 || query.MaxChars != 0 || query.IncludeLinks != nil {
		t.Errorf("an absent argument was filled in: offset=%d max_chars=%d include_links=%v", query.Offset, query.MaxChars, query.IncludeLinks)
	}
	if query.WantsLinks() {
		t.Errorf("an absent include_links keeps the link appendix")
	}
	if model != "tools-fetch" || path != "/v1/tools/fetch" {
		t.Errorf("the call maps to %q on %q", model, path)
	}
	if query.Contract != abstract.ContractToolsFetch {
		t.Errorf("the call is not a fetch contract: %v", query.Contract)
	}
	if got, want := string(query.Raw), `{"url":"https://example.test/page"}`; got != want {
		t.Errorf("the forwarded body is %s, want %s", got, want)
	}
	if got := request.SlicePage("", "## A\n\nthe page", query.Offset, query.MaxChars).Content; got != "## A\n\nthe page" {
		t.Errorf("an unpaged call slices its answer: %q", got)
	}
}

// An offset with no length is a caller reading on from a page it started, so it
// receives one page-sized answer instead of an unbounded one.
func TestParseServerFetchDefaultsTheLengthOfAnOffset(t *testing.T) {
	query, _, _, err := parseServerTool(ServerFetchTool, json.RawMessage(`{"url":"https://example.test/page","offset":500}`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if query.MaxChars != request.DefaultPagingMaxChars {
		t.Errorf("an offset alone asks for %d characters, want %d", query.MaxChars, request.DefaultPagingMaxChars)
	}
	if string(query.Raw) != `{"url":"https://example.test/page"}` {
		t.Errorf("the default length reached the forwarded body: %s", query.Raw)
	}
}

func contains(text, phrase string) bool {
	return strings.Contains(text, phrase)
}

// A paged answer of a page whose text holds markup keeps those characters
// literal, exactly as an unpaged answer does: the renderer leaves them alone so a
// technical page does not spend the byte budget on escapes.
func TestPagedAnswerKeepsMarkupLiteral(t *testing.T) {
	content := strings.Repeat("Use <div class=\"a\"> & </div> in the page. ", 40)
	body := []byte(`{"title":"A page","content":` + fmt.Sprintf("%q", content) + `}`)
	paged := pageServerToolAnswer(body, "exa", request.Query{Contract: abstract.ContractToolsFetch, MaxChars: 200})

	if !strings.Contains(string(paged), `<div class=\"a\">`) {
		t.Errorf("the paged answer escaped the page's markup:\n%s", string(paged))
	}
	if strings.Contains(string(paged), `\u003c`) || strings.Contains(string(paged), `\u0026`) {
		t.Errorf("the paged answer carries JSON-escaped markup:\n%s", string(paged))
	}
	if !json.Valid(paged) {
		t.Errorf("the paged answer is not JSON")
	}
}

// An answer the local fetcher sliced is not cut a second time: a range of a
// range would start at the wrong place in the page.
func TestPagedAnswerLeavesTheLocalSliceAlone(t *testing.T) {
	page := "# The document\n\n## First\n\n" + strings.Repeat("The body of this section. ", 20) +
		"\n\n## Second\n\n" + strings.Repeat("The body of this section. ", 20) + "\n"
	alreadySliced := request.SlicePage("", page, 80, 60).Content
	body, err := json.Marshal(map[string]string{"title": "The document", "content": alreadySliced})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	answer := pageServerToolAnswer(body, websearch_setting.ProviderLocal, request.Query{
		Contract: abstract.ContractToolsFetch, Offset: 80, MaxChars: 60,
	})
	if string(answer) != string(body) {
		t.Errorf("the local answer was sliced again: the second cut starts 80 characters into the first")
	}
}

// A provider's page can write its own title, and a paged answer of it is written
// into the same document. The title is clamped, so a page that names itself in a
// paragraph cannot push the footer past the tool result limit.
func TestPagedAnswerClampsAProviderTitle(t *testing.T) {
	content := strings.Repeat("The body of the page. ", 2000)
	long := strings.Repeat("T", 30_000)
	body, err := json.Marshal(map[string]string{"title": long, "content": content})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	paged := pageServerToolAnswer(body, "exa", request.Query{
		Contract: abstract.ContractToolsFetch, MaxChars: request.DefaultPagingMaxChars,
	})
	var decoded struct {
		Title   string `json:"title"`
		Content string `json:"content"`
	}
	if err := json.Unmarshal(paged, &decoded); err != nil {
		t.Fatalf("the paged answer is not JSON: %v", err)
	}
	if len(decoded.Title) >= len(long) {
		t.Errorf("the paged answer kept a %d-character title whole", len(decoded.Title))
	}
	if decoded.Title == "" {
		t.Errorf("the paged answer dropped its title instead of shortening it")
	}
	if !strings.Contains(decoded.Content, "[TRUNCATED: showing chars 0..") {
		t.Errorf("the paged answer carries no footer under a long title:\n%s", decoded.Content[max(0, len(decoded.Content)-200):])
	}
	if len(paged) > 64<<10 {
		t.Errorf("a long provider title takes %d bytes, past the 64 KiB a tool result holds", len(paged))
	}
}

// A provider's answer is cut by the server tool layer, and the budget that cut
// spends is paid by the text and the footer together: a page whose outline is
// large gives the footer 8 KiB of it, so the document a model receives stays
// under the tool result limit with its footer intact. Measured here on the
// rendered answer rather than in the slice, because the limit is applied after
// this layer writes the document.
func TestPagedAnswerKeepsAHeavyFooterInsideTheLimit(t *testing.T) {
	var page strings.Builder
	// Forty headings, the most the outline lists, each clipped to the per-heading
	// bound: that is what fills the outline's 8 KiB with a footer.
	for index := 0; index < 40; index++ {
		page.WriteString("## 第")
		page.WriteString(fmt.Sprintf("%d", index))
		page.WriteString("部分 ")
		page.WriteString(strings.Repeat("认证与令牌的部署说明", 10))
		page.WriteString("\n\n")
		page.WriteString(strings.Repeat("这是一段用来测试翻页的中文正文，内容足够长以进入下一页。", 20))
		page.WriteString("\n\n")
	}
	body, err := json.Marshal(map[string]string{"title": "中文页面", "content": page.String()})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	paged := pageServerToolAnswer(body, "exa", request.Query{
		Contract: abstract.ContractToolsFetch, MaxChars: request.DefaultPagingMaxChars,
	})
	var decoded struct {
		Title   string `json:"title"`
		Content string `json:"content"`
	}
	if err := json.Unmarshal(paged, &decoded); err != nil {
		t.Fatalf("the paged answer is not JSON: %v", err)
	}
	if !strings.Contains(decoded.Content, "Heading outline (offset | heading):") {
		t.Fatalf("the heavy-footer answer carries no outline:\n%s", decoded.Content[max(0, len(decoded.Content)-200):])
	}
	// The request layer budgets 47 KiB for the text and the footer it writes; the
	// envelope adds a title and two keys. A content a whole footer longer than
	// that means the footer was not paid for out of the same budget, and on a
	// slightly larger page it would push the footer past the tool result limit.
	if len(decoded.Content) > 48<<10 {
		t.Errorf("the delivered content takes %d bytes, past the 48 KiB a paged answer may spend", len(decoded.Content))
	}
	if len(paged) > 64<<10 {
		t.Errorf("the answer takes %d bytes, past the %d a tool result holds: the footer was not paid for by the text", len(paged), 64<<10)
	}
}

// An answer from a provider that pages nothing is cut by the server tool layer,
// so paging works the same whichever provider answered.
func TestPagedAnswerSlicesAProviderBody(t *testing.T) {
	content := strings.Repeat("The body of the page. ", 40)
	body, err := json.Marshal(map[string]string{"title": "A page", "content": content})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	unpaged := pageServerToolAnswer(body, "exa", request.Query{Contract: abstract.ContractToolsFetch})
	if string(unpaged) != string(body) {
		t.Errorf("an unpaged query rewrote the answer")
	}

	paged := pageServerToolAnswer(body, "exa", request.Query{Contract: abstract.ContractToolsFetch, Offset: 20, MaxChars: 100})
	var decoded struct {
		Title   string `json:"title"`
		Content string `json:"content"`
	}
	if err := json.Unmarshal(paged, &decoded); err != nil {
		t.Fatalf("the paged answer is not JSON: %v", err)
	}
	if decoded.Title != "A page" {
		t.Errorf("the paged answer lost its title")
	}
	if !strings.HasPrefix(decoded.Content, string([]rune(content)[20:30])) {
		t.Errorf("the paged answer does not start at the offset it was asked for")
	}
	if !strings.Contains(decoded.Content, "[TRUNCATED: showing chars 20..120 of ") {
		t.Errorf("the paged answer carries no footer:\n%s", decoded.Content)
	}
}

// A caller may ask for the published maximum, and on a page of multibyte text
// that many characters is more than one answer holds. The range is trimmed and
// the footer names what it holds, so the published maximum never names a range a
// caller cannot page from, nor one whose footer the tool result limit removes.
func TestPagedAnswerTrimsAnOverlongRangeOfMultibyteText(t *testing.T) {
	var page strings.Builder
	for index := 0; index < 200; index++ {
		page.WriteString("## 第")
		page.WriteString(fmt.Sprintf("%d", index))
		page.WriteString("部分 认证与令牌\n\n")
		page.WriteString(strings.Repeat("这是一段用来测试翻页的中文正文，内容足够长。", 20))
		page.WriteString("\n\n")
	}
	content := page.String()
	body, err := json.Marshal(map[string]string{"title": "中文页面", "content": content})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	paged := pageServerToolAnswer(body, "exa", request.Query{
		Contract: abstract.ContractToolsFetch, MaxChars: request.MaxPagingMaxChars,
	})
	var decoded struct {
		Content string `json:"content"`
	}
	if err := json.Unmarshal(paged, &decoded); err != nil {
		t.Fatalf("the paged answer is not JSON: %v", err)
	}
	if shown := len([]rune(decoded.Content)); shown >= len([]rune(content)) {
		t.Errorf("the largest range answered the whole page: %d characters", shown)
	}
	if !strings.Contains(decoded.Content, "[TRUNCATED: showing chars 0..") {
		t.Errorf("the trimmed range carries no footer:\n%s", decoded.Content[max(0, len(decoded.Content)-200):])
	}
	if !strings.Contains(decoded.Content, "Heading outline (offset | heading):") {
		t.Errorf("the trimmed range carries no heading outline:\n%s", decoded.Content[max(0, len(decoded.Content)-500):])
	}
	if len(paged) > 64<<10 {
		t.Errorf("the trimmed answer takes %d bytes, past the 64 KiB a tool result holds", len(paged))
	}
}

// A failed fetch answers with the code, the message and the target's status, so a
// client that reads results as data can tell a missing page from an unreachable
// host without parsing prose.
func TestFailedFetchPayloadNamesTheFailure(t *testing.T) {
	apiErr := types.NewErrorWithStatusCode(errors.New("websearch: fetch https://a.example/missing answered 404"),
		types.ErrorCodeBadResponseStatusCode, http.StatusNotFound, types.ErrOptionWithSkipRetry())

	payload := FailedFetchPayload(apiErr, "websearch: fetch https://a.example/missing answered 404")
	require.NotEmpty(t, payload)
	assert.Equal(t, false, gjson.GetBytes(payload, "ok").Bool())
	assert.Equal(t, "bad_response_status_code", gjson.GetBytes(payload, "error.code").String())
	assert.Equal(t, int64(http.StatusNotFound), gjson.GetBytes(payload, "error.status_code").Int())
	assert.Contains(t, gjson.GetBytes(payload, "error.message").String(), "404")
	// The retry switch says nothing about whether the target is worth asking again,
	// so the payload never states one.
	assert.False(t, gjson.GetBytes(payload, "error.retryable").Exists())
}

// The output schemas are permissive: a page answered whole, one answered by a
// provider's own body and one answered before paging all read as the same
// document, and a schema that required a member would make them invalid.
func TestServerToolOutputSchemasPublishEveryMember(t *testing.T) {
	schemas := ServerToolOutputSchemas()
	fetch := schemas[ServerFetchTool]
	require.NotEmpty(t, fetch)
	for _, member := range []string{"final_url", "title", "truncated", "total_chars", "next_offset", "outline"} {
		assert.Contains(t, string(fetch), `"`+member+`"`)
	}
	assert.NotContains(t, string(fetch), `"required"`, "an output schema that requires a member rejects a page answered whole")
	search := schemas[ServerSearchTool]
	require.NotEmpty(t, search)
	assert.Contains(t, string(search), `"results"`)
}

// The footer tells each interface what a continuation costs there. Only the
// injected loop of a chat request reads a range of a document it already read
// without a tool call slot or a second charge; an MCP call is its own request.
func TestPagedFooterSpeaksForItsSurface(t *testing.T) {
	page := strings.Repeat("The body of this section, written long enough to page. ", 40)

	injected := request.SlicePageOn(request.SurfaceInjected, "A long page", page, 0, 60)
	assert.Contains(t, injected.Content, "takes no server tool call slot")

	mcp := request.SlicePageOn(request.SurfaceMCP, "A long page", page, 0, 60)
	assert.Contains(t, mcp.Content, "call web_fetch again with the same url and offset=60")
	assert.NotContains(t, mcp.Content, "not charged again",
		"an MCP call states a continuation is free, which it is not")

	http := request.SlicePageOn(request.SurfaceHTTP, "A long page", page, 0, 60)
	assert.Contains(t, http.Content, "call the fetch again with the same url and offset=60")
	assert.NotContains(t, http.Content, "not charged again")
}
