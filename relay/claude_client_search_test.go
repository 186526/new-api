package relay

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// clientSearchRequest is a Messages request from an agent that runs its own web
// search tool: the model asked, the client answered, and the result is the one
// Claude Code writes.
func clientSearchRequest(stream bool, result string) string {
	return `{"model":"claude-test","max_tokens":64,"stream":` + boolText(stream) + `,"messages":[` +
		`{"role":"user","content":"Search the web for the Go release notes."},` +
		`{"role":"assistant","content":[{"type":"text","text":"I will search."},` +
		`{"type":"tool_use","id":"toolu_client_1","name":"WebSearch","input":{"query":"go release notes"}}]},` +
		`{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_client_1","content":` + result + `}]}],` +
		`"tools":[{"name":"WebSearch","description":"Search the web","input_schema":{"type":"object","properties":{"query":{"type":"string"}},"required":["query"]}}]}`
}

func boolText(value bool) string {
	if value {
		return "true"
	}
	return "false"
}

func stringResult(text string) string {
	return `"` + text + `"`
}

// emptySearchResult is the result Claude Code's tool writes when the search it
// ran found no link.
const emptySearchResult = `Web search results for query: \"go release notes\"\n\nLinks: []\n\nREMINDER: You MUST include the sources above in your response.`

// A client that answered its own search tool with no link leaves the upstream
// model nothing to read, so the model asks again and the client answers with
// nothing once more. The result is filled in from a search this gateway runs,
// and the request reaches the upstream with the tools and stream it came with.
func TestClaudeClientSearchEmptyResultIsBackfilled(t *testing.T) {
	fixture := newClaudeSearchFixture(t, constant.ChannelTypeZhipu_v4, func(int) string {
		return claudeSearchFinalAnswer
	})

	client, info, apiErr := fixture.run(t, clientSearchRequest(false, stringResult(emptySearchResult)))
	require.Nil(t, apiErr)
	require.Equal(t, http.StatusOK, client.Code)

	// The search runs on the tools-search channel, with the query the client
	// tool was asked and the exported name the injected loops use.
	require.Len(t, fixture.toolRequests, 1)
	require.Contains(t, <-fixture.toolRequests, `{"query":"go release notes"}`)

	// The upstream reads the client's own tool and the filled result, and
	// nothing of the middle layer's tool protocol.
	sent := <-fixture.chatRequests
	require.Equal(t, `["WebSearch"]`, gjson.Get(sent, "tools.#.name").Raw)
	last := gjson.Get(sent, "messages.#").Int() - 1
	resultText := gjson.Get(sent, "messages."+strconv.FormatInt(last, 10)+".content.0.content").String()
	require.Contains(t, resultText, `Web search results for query: "go release notes"`)
	require.Contains(t, resultText, `"url":"https://weather.example/"`)

	// The client reads the model's answer, and the search is priced in the same
	// log line as the request it was run for.
	require.Contains(t, client.Body.String(), "It will be sunny.")
	settlement := info.Billing.(*recordedSettlement)
	require.Len(t, settlement.settled, 1)
	logs := fixture.consumeLogs(t)
	require.Len(t, logs, 1)
	calls := gjson.Get(logs[0].Other, "server_tool_calls").Array()
	require.Len(t, calls, 1)
	require.Equal(t, "web_search", calls[0].Get("tool").String())
	require.Equal(t, "tools/search", calls[0].Get("contract").String())
	require.Equal(t, "success", calls[0].Get("outcome").String())
	require.Equal(t, gjson.Get(logs[0].Other, "server_tool_charges.0.quota").Int(), calls[0].Get("quota").Int())
	require.Equal(t, "tools/search", gjson.Get(logs[0].Other, "tool_execution.contract").String())
	require.Equal(t, "success", gjson.Get(logs[0].Other, "tool_execution.outcome").String())
}

// A result that names a link is the client's own answer and is left alone: the
// gateway neither searches again nor spends anything on it.
func TestClaudeClientSearchWithLinksIsLeftAlone(t *testing.T) {
	fixture := newClaudeSearchFixture(t, constant.ChannelTypeZhipu_v4, func(int) string {
		return claudeSearchFinalAnswer
	})

	withLink := `Web search results for query: \"go release notes\"\n\nLinks: [{\"title\":\"Go\",\"url\":\"https://go.dev/doc/go1.27\"}]`
	_, _, apiErr := fixture.run(t, clientSearchRequest(false, stringResult(withLink)))
	require.Nil(t, apiErr)
	require.Empty(t, fixture.toolRequests)

	sent := <-fixture.chatRequests
	require.Equal(t, stringResult(withLink), gjson.Get(sent, "messages.2.content.0.content").Raw)
	require.Empty(t, gjson.Get(fixture.consumeLogs(t)[0].Other, "server_tool_calls").Array())
}

// A search that finds nothing and one that cannot run leave the client's result
// as it was written, so the upstream reads exactly what the client sent.
func TestClaudeClientSearchKeepsTheResultWhenTheSearchFails(t *testing.T) {
	fixture := newClaudeSearchFixture(t, constant.ChannelTypeZhipu_v4, func(int) string {
		return claudeSearchFinalAnswer
	})
	fixture.searchReply = `{"results":[]}`

	_, _, apiErr := fixture.run(t, clientSearchRequest(false, stringResult(emptySearchResult)))
	require.Nil(t, apiErr)

	sent := <-fixture.chatRequests
	require.Contains(t, gjson.Get(sent, "messages.2.content.0.content").String(), "Links: []")
	calls := gjson.Get(fixture.consumeLogs(t)[0].Other, "server_tool_calls").Array()
	require.Len(t, calls, 1)
	require.Equal(t, "empty", calls[0].Get("outcome").String())
}

// A retried attempt starts from the client's own body, so the result the first
// attempt filled in is written again, from what that attempt paid for: the
// search runs once and both attempts reach the upstream with the filled result.
func TestClaudeClientSearchIsWrittenAgainOnRetry(t *testing.T) {
	fixture := newClaudeSearchFixture(t, constant.ChannelTypeZhipu_v4, func(int) string {
		return claudeSearchFinalAnswer
	})
	client := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(client)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(clientSearchRequest(false, stringResult(emptySearchResult))))
	c.Request.Header.Set("Content-Type", "application/json")
	t.Cleanup(func() { common.CleanupBodyStorage(c) })
	common.SetContextKey(c, constant.ContextKeyOriginalModel, "claude-test")
	common.SetContextKey(c, constant.ContextKeyUserId, 1)
	common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
	common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
	common.SetContextKey(c, constant.ContextKeyChannelType, fixture.channelType)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, fixture.chatURL)
	common.SetContextKey(c, constant.ContextKeyChannelKey, "claude-test-key")

	_, apiErr := fixture.attempt(t, c)
	require.Nil(t, apiErr)
	require.Len(t, fixture.toolRequests, 1)
	<-fixture.toolRequests
	sent := <-fixture.chatRequests
	require.Contains(t, gjson.Get(sent, "messages.2.content.0.content").String(), "https://weather.example/")

	// The controller replays the request it parsed for the first attempt, which
	// the backfill left as the client wrote it.
	_, apiErr = fixture.attempt(t, c)
	require.Nil(t, apiErr)
	sent = <-fixture.chatRequests
	require.Contains(t, gjson.Get(sent, "messages.2.content.0.content").String(), "https://weather.example/")
	require.Empty(t, fixture.toolRequests, "the search is not run again")
}
