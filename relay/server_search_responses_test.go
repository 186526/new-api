package relay

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service/websearch"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"gorm.io/gorm"
)

// responsesSearchFixture drives a real POST /v1/responses through
// ResponsesHelper with a fake model upstream, a registered tools-search channel
// and a consume-log database. The model upstream speaks the channel's native
// format, so a bridged channel (Mistral) reads chat answers and a native one
// (Xinference) reads Responses answers.
type responsesSearchFixture struct {
	db           *gorm.DB
	channelType  int
	modelURL     string
	modelBodies  chan string
	modelPaths   chan string
	toolRequests chan string
	toolChannel  int
	searchReply  string
	// fetchReply is what the tools-fetch endpoint answers with; the tool upstream
	// serves both halves on one address, as a DeepSeek channel does.
	fetchReply string
	toolStatus int
	// modelStatus is the status the model upstream answers with; zero means 200.
	// A test that needs the loop's attempt to fail sets it, so the caller can
	// drive the next attempt over the same request the way the controller does.
	modelStatus int
}

func newResponsesSearchFixture(t *testing.T, channelType int, reply func(round int) string) *responsesSearchFixture {
	t.Helper()
	initLegacyWebsearchTest(t)
	db := setupRelayChannelDB(t)
	require.NoError(t, db.AutoMigrate(&model.Ability{}, &model.Log{}, &model.User{}))
	oldLogDB := model.LOG_DB
	model.LOG_DB = db
	common.LogConsumeEnabled = true
	t.Cleanup(func() { model.LOG_DB = oldLogDB })
	require.NoError(t, db.Create(&model.User{Id: 1, Username: "responses-search-test"}).Error)

	fixture := &responsesSearchFixture{
		db:           db,
		channelType:  channelType,
		modelBodies:  make(chan string, 8),
		modelPaths:   make(chan string, 8),
		toolRequests: make(chan string, 8),
		searchReply:  `{"results":[{"url":"https://weather.example/","title":"Forecast"}]}`,
		fetchReply:   `{"title":"Page","content":"Fetched page body."}`,
		toolStatus:   http.StatusOK,
	}
	toolUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		fixture.toolRequests <- r.URL.Path + ":" + r.Header.Get("Authorization") + ":" + string(body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(fixture.toolStatus)
		if r.URL.Path == "/v1/tools/fetch" {
			_, _ = io.WriteString(w, fixture.fetchReply)
			return
		}
		_, _ = io.WriteString(w, fixture.searchReply)
	}))
	t.Cleanup(toolUpstream.Close)
	toolChannel := &model.Channel{Id: 52, Type: constant.ChannelTypeDeepSeek, Status: common.ChannelStatusEnabled,
		Name: "responses search tool", BaseURL: &toolUpstream.URL, Key: "search-test-key", Group: "default",
		Models: constant.ToolsSearchModel + "," + constant.ToolsFetchModel}
	require.NoError(t, db.Create(toolChannel).Error)
	fixture.toolChannel = toolChannel.Id
	for _, toolModel := range []string{constant.ToolsSearchModel, constant.ToolsFetchModel} {
		require.NoError(t, db.Create(&model.Ability{Group: "default", Model: toolModel, ChannelId: toolChannel.Id, Enabled: true}).Error)
	}

	modelUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		round := len(fixture.modelBodies)
		fixture.modelBodies <- string(body)
		fixture.modelPaths <- r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		if fixture.modelStatus != 0 {
			w.WriteHeader(fixture.modelStatus)
			_, _ = io.WriteString(w, `{"error":{"message":"fixture refusal","type":"upstream_error"}}`)
			return
		}
		_, _ = io.WriteString(w, reply(round))
	}))
	t.Cleanup(modelUpstream.Close)
	fixture.modelURL = modelUpstream.URL
	return fixture
}

func (fixture *responsesSearchFixture) run(t *testing.T, body string, prepare func(*gin.Context)) (*httptest.ResponseRecorder, *relaycommon.RelayInfo, *types.NewAPIError) {
	t.Helper()
	client := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(client)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	t.Cleanup(func() { common.CleanupBodyStorage(c) })
	common.SetContextKey(c, constant.ContextKeyOriginalModel, gjson.Get(body, "model").String())
	common.SetContextKey(c, constant.ContextKeyUserId, 1)
	common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
	common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
	common.SetContextKey(c, constant.ContextKeyChannelType, fixture.channelType)
	common.SetContextKey(c, constant.ContextKeyChannelId, 900+fixture.channelType)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, fixture.modelURL)
	common.SetContextKey(c, constant.ContextKeyChannelKey, "responses-test-key")
	if prepare != nil {
		prepare(c)
	}
	request, err := helper.GetAndValidateRequest(c, types.RelayFormatOpenAIResponses)
	require.NoError(t, err)
	responsesRequest, ok := request.(*dto.OpenAIResponsesRequest)
	require.True(t, ok, "the Responses lane must parse the body into an OpenAIResponsesRequest")
	info := relaycommon.GenRelayInfoResponses(c, responsesRequest)
	info.PriceData.ModelRatio = 1
	info.PriceData.CompletionRatio = 1
	info.PriceData.GroupRatioInfo.GroupRatio = 1
	info.Billing = &recordedSettlement{}
	return client, info, ResponsesHelper(c, info)
}

func (fixture *responsesSearchFixture) consumeLogs(t *testing.T) []model.Log {
	t.Helper()
	var logs []model.Log
	require.NoError(t, fixture.db.Find(&logs).Error)
	return logs
}

// responsesSearchRequest is a Responses request whose client declared the hosted
// search tool beside one function of its own.
func responsesSearchRequest(stream bool, tools string) string {
	return fmt.Sprintf(`{"model":"fixture-model","stream":%t,"input":"What is the weather tomorrow?","tools":%s}`, stream, tools)
}

const (
	hostedResponsesSearchTool = `[{"type":"web_search"},{"type":"function","name":"lookup","parameters":{"type":"object","properties":{}}}]`
	// responsesSearchFunctionCall is a bridged round in which the model asked for
	// one search through the injected function tool, as a chat completion.
	responsesSearchFunctionCall = `{"id":"chatcmpl_1","object":"chat.completion","model":"fixture-model","choices":[{"index":0,` +
		`"message":{"role":"assistant","content":null,"tool_calls":[{"id":"call_1","type":"function",` +
		`"function":{"name":"__newapi_web_search","arguments":"{\"query\":\"weather tomorrow\"}"}}]},"finish_reason":"tool_calls"}],` +
		`"usage":{"prompt_tokens":11,"completion_tokens":7,"total_tokens":18}}`
	// responsesFetchFunctionCall is a bridged round in which the model read one
	// page through the injected fetch tool.
	responsesFetchFunctionCall = `{"id":"chatcmpl_3","object":"chat.completion","model":"fixture-model","choices":[{"index":0,` +
		`"message":{"role":"assistant","content":null,"tool_calls":[{"id":"call_2","type":"function",` +
		`"function":{"name":"__newapi_web_fetch","arguments":"{\"url\":\"https://example.test/page\"}"}}]},"finish_reason":"tool_calls"}],` +
		`"usage":{"prompt_tokens":11,"completion_tokens":7,"total_tokens":18}}`
	// responsesFetchFunctionCallAgain is the same page read again from a later
	// offset, which the loop must answer without charging the document twice.
	responsesFetchFunctionCallAgain = `{"id":"chatcmpl_4","object":"chat.completion","model":"fixture-model","choices":[{"index":0,` +
		`"message":{"role":"assistant","content":null,"tool_calls":[{"id":"call_3","type":"function",` +
		`"function":{"name":"__newapi_web_fetch","arguments":"{\"url\":\"https://example.test/page\",\"offset\":1000}"}}]},"finish_reason":"tool_calls"}],` +
		`"usage":{"prompt_tokens":11,"completion_tokens":7,"total_tokens":18}}`
	// responsesSearchAndFetchFunctionCalls is one round that asks for a search and
	// a fetch at once.
	responsesSearchAndFetchFunctionCalls = `{"id":"chatcmpl_5","object":"chat.completion","model":"fixture-model","choices":[{"index":0,` +
		`"message":{"role":"assistant","content":null,"tool_calls":[` +
		`{"id":"call_1","type":"function","function":{"name":"__newapi_web_search","arguments":"{\"query\":\"weather tomorrow\"}"}},` +
		`{"id":"call_2","type":"function","function":{"name":"__newapi_web_fetch","arguments":"{\"url\":\"https://example.test/page\"}"}}]},` +
		`"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":11,"completion_tokens":7,"total_tokens":18}}`
	// responsesSearchFinalAnswer is a bridged round that ran no search.
	responsesSearchFinalAnswer = `{"id":"chatcmpl_2","object":"chat.completion","model":"fixture-model","choices":[{"index":0,` +
		`"message":{"role":"assistant","content":"It will be sunny."},"finish_reason":"stop"}],` +
		`"usage":{"prompt_tokens":21,"completion_tokens":5,"total_tokens":26}}`
)

// A Responses request that declares the hosted search tool on a channel that
// cannot run it is served by the middle layer: the bridged upstream never sees
// the hosted tool, and reads a chat body whose function tool the layer executes.
func TestResponsesHostedSearchIsInterceptedOnABridgedChannel(t *testing.T) {
	fixture := newResponsesSearchFixture(t, constant.ChannelTypeMistral, func(round int) string {
		if round == 0 {
			return responsesSearchFunctionCall
		}
		return responsesSearchFinalAnswer
	})

	client, _, apiErr := fixture.run(t, responsesSearchRequest(false, hostedResponsesSearchTool), nil)
	require.Nil(t, apiErr)
	require.Equal(t, http.StatusOK, client.Code)

	first := <-fixture.modelBodies
	require.Equal(t, "/v1/chat/completions", <-fixture.modelPaths, "a Mistral channel is reached through its chat endpoint")
	require.NotContains(t, first, `"web_search"`, "the hosted tool must not reach an upstream that cannot run it")
	require.NotContains(t, first, `"web_search_options"`, "the encoder that omits the tool is not the path this request takes")
	require.Equal(t, `["lookup","__newapi_web_search"]`, gjson.Get(first, "tools.#.function.name").Raw,
		"the client's function tool stays and the injected one is added")
	require.False(t, gjson.Get(first, "stream").Bool(), "every round is read as one document")

	require.Len(t, fixture.toolRequests, 1)
	require.Contains(t, <-fixture.toolRequests, `/v1/tools/search:Bearer search-test-key:{"query":"weather tomorrow"}`)

	second := <-fixture.modelBodies
	require.Equal(t, "assistant", gjson.Get(second, "messages.1.role").String())
	require.Equal(t, "__newapi_web_search", gjson.Get(second, "messages.1.tool_calls.0.function.name").String())
	require.Equal(t, "tool", gjson.Get(second, "messages.2.role").String())
	require.Equal(t, gjson.Get(second, "messages.1.tool_calls.0.id").String(),
		gjson.Get(second, "messages.2.tool_call_id").String(),
		"the replayed result answers the call the model made, under the id the converter republished")
	require.Contains(t, gjson.Get(second, "messages.2.content").String(), "weather.example")
}

// The client reads the middle layer's answer as the Responses protocol it asked
// in: a completed web_search_call item, then the model's own message.
func TestResponsesHostedSearchAnswersTheWebSearchCallItems(t *testing.T) {
	fixture := newResponsesSearchFixture(t, constant.ChannelTypeMistral, func(round int) string {
		if round == 0 {
			return responsesSearchFunctionCall
		}
		return responsesSearchFinalAnswer
	})

	client, _, apiErr := fixture.run(t, responsesSearchRequest(false, hostedResponsesSearchTool), nil)
	require.Nil(t, apiErr)
	require.Equal(t, "application/json", client.Header().Get("Content-Type"))
	require.Equal(t, "response", gjson.Get(client.Body.String(), "object").String())

	output := gjson.Get(client.Body.String(), "output").Array()
	require.Len(t, output, 2, "one search item and the model's own message")
	require.Equal(t, "web_search_call", output[0].Get("type").String())
	require.Equal(t, "completed", output[0].Get("status").String())
	require.Equal(t, "ws_", output[0].Get("id").String()[:3], "the item id carries the prefix relaykit publishes")
	require.Equal(t, "search", output[0].Get("action.type").String())
	require.Equal(t, "weather tomorrow", output[0].Get("action.query").String())
	require.Equal(t, "message", output[1].Get("type").String())
	require.Equal(t, "It will be sunny.", output[1].Get("content.0.text").String())
	require.NotContains(t, client.Body.String(), "__newapi_web_search",
		"the client never declared the injected tool, so its name must not reach the answer")
}

// The same request on a channel that serves Responses natively is intercepted
// too, and its rounds are native Responses documents.
func TestResponsesHostedSearchIsInterceptedOnANativeChannel(t *testing.T) {
	fixture := newResponsesSearchFixture(t, stripChannel, func(round int) string {
		if round == 0 {
			return `{"id":"resp_1","object":"response","created_at":1700000000,"status":"completed","model":"fixture-model",` +
				`"output":[{"type":"function_call","id":"fc_1","call_id":"call_1","name":"__newapi_web_search",` +
				`"arguments":"{\"query\":\"weather tomorrow\"}","status":"completed"}],` +
				`"usage":{"input_tokens":11,"output_tokens":7,"total_tokens":18}}`
		}
		return `{"id":"resp_2","object":"response","created_at":1700000000,"status":"completed","model":"fixture-model",` +
			`"output":[{"type":"message","id":"msg_1","role":"assistant","status":"completed",` +
			`"content":[{"type":"output_text","text":"It will be sunny."}]}],` +
			`"usage":{"input_tokens":21,"output_tokens":5,"total_tokens":26}}`
	})

	client, info, apiErr := fixture.run(t, responsesSearchRequest(false, hostedResponsesSearchTool), nil)
	require.Nil(t, apiErr)
	require.Equal(t, "/v1/responses", <-fixture.modelPaths, "the native lane posts to the endpoint the client asked for")

	first := <-fixture.modelBodies
	require.NotContains(t, first, `"web_search"`, "the hosted tool belongs to the middle layer on this channel")
	require.Equal(t, `["lookup","__newapi_web_search"]`, gjson.Get(first, "tools.#.name").Raw)
	require.False(t, gjson.Get(first, "stream").Bool(), "every round is read as one document")
	require.Empty(t, diagnosticCodes(info), "the middle layer took the tool over, so nothing may be reported as dropped")

	second := <-fixture.modelBodies
	require.Equal(t, "function_call", gjson.Get(second, "input.1.type").String())
	require.Equal(t, "call_1", gjson.Get(second, "input.1.call_id").String())
	require.Equal(t, "function_call_output", gjson.Get(second, "input.2.type").String())
	require.Contains(t, gjson.Get(second, "input.2.output").String(), "weather.example")
	require.Equal(t, "message", gjson.Get(second, "input.0.type").String(),
		"an input sent as a string is wrapped into the item the loop appends to")

	output := gjson.Get(client.Body.String(), "output").Array()
	require.Len(t, output, 2, "the search item is published ahead of the model's own message")
	require.Equal(t, "web_search_call", output[0].Get("type").String())
	require.Equal(t, "weather tomorrow", output[0].Get("action.query").String())
	require.Equal(t, "message", output[1].Get("type").String())
	require.Equal(t, "It will be sunny.", output[1].Get("content.0.text").String())
}

// A streaming client reads the answer as the protocol's item events: the
// response is created, each item is added and done, and the response completes
// with both terminal items.
func TestResponsesHostedSearchStreamsTheItemEvents(t *testing.T) {
	fixture := newResponsesSearchFixture(t, constant.ChannelTypeMistral, func(round int) string {
		if round == 0 {
			return responsesSearchFunctionCall
		}
		return responsesSearchFinalAnswer
	})

	client, _, apiErr := fixture.run(t, responsesSearchRequest(true, hostedResponsesSearchTool), nil)
	require.Nil(t, apiErr)
	require.Equal(t, "text/event-stream", client.Header().Get("Content-Type"))

	events := responsesSearchEvents(t, client.Body.String())
	require.Equal(t, []string{
		"response.created",
		"response.output_item.added", "response.output_item.done",
		"response.output_item.added",
		"response.content_part.added", "response.output_text.delta",
		"response.output_text.done", "response.content_part.done",
		"response.output_item.done",
		"response.completed",
	}, responsesSearchEventNames(events))

	created := responsesSearchEventData(t, events, "response.created")
	require.Equal(t, "in_progress", gjson.Get(created, "response.status").String())
	require.Len(t, gjson.Get(created, "response.output").Array(), 0, "nothing is output when the response opens")

	completed := responsesSearchEventData(t, events, "response.completed")
	require.Equal(t, "completed", gjson.Get(completed, "response.status").String())
	require.Len(t, gjson.Get(completed, "response.output").Array(), 2)
	require.Equal(t, "web_search_call", gjson.Get(completed, "response.output.0.type").String())
	require.Equal(t, "message", gjson.Get(completed, "response.output.1.type").String())
	require.Equal(t, "It will be sunny.", gjson.Get(completed, "response.output.1.content.0.text").String())
	require.True(t, gjson.Get(completed, "response.usage").Exists(), "the terminal frame carries the round's usage")

	require.Equal(t, "It will be sunny.",
		gjson.Get(responsesSearchEventData(t, events, "response.output_text.delta"), "delta").String())
}

// A streaming client reads a served fetch the same way: the fetch item and the
// model's message are each added and done, and the terminal frame carries the
// open_page action.
func TestResponsesHostedFetchStreamsTheItemEvents(t *testing.T) {
	fixture := newResponsesSearchFixture(t, constant.ChannelTypeMistral, func(round int) string {
		if round == 0 {
			return responsesFetchFunctionCall
		}
		return responsesSearchFinalAnswer
	})

	client, _, apiErr := fixture.run(t, responsesSearchRequest(true, `[{"type":"web_fetch"}]`), nil)
	require.Nil(t, apiErr)
	require.Equal(t, "text/event-stream", client.Header().Get("Content-Type"))

	events := responsesSearchEvents(t, client.Body.String())
	require.Equal(t, []string{
		"response.created",
		"response.output_item.added", "response.output_item.done",
		"response.output_item.added",
		"response.content_part.added", "response.output_text.delta",
		"response.output_text.done", "response.content_part.done",
		"response.output_item.done",
		"response.completed",
	}, responsesSearchEventNames(events))

	completed := responsesSearchEventData(t, events, "response.completed")
	require.Len(t, gjson.Get(completed, "response.output").Array(), 2)
	require.Equal(t, "open_page", gjson.Get(completed, "response.output.0.action.type").String())
	require.Equal(t, "https://example.test/page", gjson.Get(completed, "response.output.0.action.url").String())
	require.Equal(t, "message", gjson.Get(completed, "response.output.1.type").String())
}

// The stream writes the same terminal order, so a vendor item of an intermediate
// round appears as its own added/done pair ahead of the calls that followed it.
func TestResponsesHostedFetchStreamsAVendorItemFromAnIntermediateRound(t *testing.T) {
	fixture := newResponsesSearchFixture(t, constant.ChannelTypeDeepSeek, func(round int) string {
		if round == 0 {
			return `{"id":"resp_1","object":"response","created_at":1700000000,"status":"completed","model":"fixture-model",` +
				`"output":[{"type":"web_search_call","id":"ws_vendor","status":"completed",` +
				`"action":{"type":"search","query":"q-intermediate"}},` +
				`{"type":"function_call","id":"fc_1","call_id":"call_1","name":"__newapi_web_fetch",` +
				`"arguments":"{\"url\":\"https://example.test/page\"}","status":"completed"}],` +
				`"usage":{"input_tokens":11,"output_tokens":7,"total_tokens":18}}`
		}
		return `{"id":"resp_2","object":"response","created_at":1700000000,"status":"completed","model":"fixture-model",` +
			`"output":[{"type":"message","id":"msg_1","role":"assistant","status":"completed",` +
			`"content":[{"type":"output_text","text":"The page says so."}]}],` +
			`"usage":{"input_tokens":21,"output_tokens":5,"total_tokens":26}}`
	})

	client, _, apiErr := fixture.run(t, responsesSearchRequest(true,
		`[{"type":"web_search"},{"type":"web_fetch"}]`), nil)
	require.Nil(t, apiErr)

	completed := responsesSearchEventData(t, responsesSearchEvents(t, client.Body.String()), "response.completed")
	output := gjson.Get(completed, "response.output").Array()
	require.Len(t, output, 3, "the vendor item, the fetch item and the message")
	require.Equal(t, "q-intermediate", output[0].Get("action.query").String())
	require.Equal(t, "ws_vendor", output[0].Get("id").String())
	require.Equal(t, "open_page", output[1].Get("action.type").String())
	require.Equal(t, "message", output[2].Get("type").String())
}

// One request settles once: the two rounds and the one search each add their own
// charge, the whole loop writes a single consume log, and nothing is refunded.
func TestResponsesHostedSearchBillsOneRequestOnce(t *testing.T) {
	fixture := newResponsesSearchFixture(t, constant.ChannelTypeMistral, func(round int) string {
		if round == 0 {
			return responsesSearchFunctionCall
		}
		return responsesSearchFinalAnswer
	})

	_, info, apiErr := fixture.run(t, responsesSearchRequest(false, hostedResponsesSearchTool), nil)
	require.Nil(t, apiErr)
	require.Len(t, fixture.toolRequests, 1, "one search runs once")

	settlement := info.Billing.(*recordedSettlement)
	require.Len(t, settlement.settled, 1, "the request settles exactly once")
	require.False(t, settlement.refunded, "a delivered answer refunds nothing")

	logs := fixture.consumeLogs(t)
	require.Len(t, logs, 1, "the whole loop writes one consume log")
	require.Len(t, gjson.Get(logs[0].Other, "server_search_rounds").Array(), 2, "each model round is priced")
	charges := gjson.Get(logs[0].Other, "server_tool_charges").Array()
	require.Len(t, charges, 1, "one search bills one tool charge")
	require.Equal(t, constant.ToolsSearchModel, charges[0].Get("model").String())
	require.Equal(t, int64(fixture.toolChannel), charges[0].Get("channel_id").Int())
}

// A channel that runs the hosted tool itself keeps the client's request: the
// middle layer must not rewrite a request the upstream answers on its own.
func TestResponsesHostedSearchPassesThroughOnAChannelThatRunsIt(t *testing.T) {
	fixture := newResponsesSearchFixture(t, constant.ChannelTypeOpenAI, func(int) string {
		return `{"id":"resp_1","object":"response","status":"completed","model":"fixture-model","output":[],` +
			`"usage":{"input_tokens":3,"output_tokens":1,"total_tokens":4}}`
	})

	_, _, apiErr := fixture.run(t, responsesSearchRequest(false, hostedResponsesSearchTool), nil)
	require.Nil(t, apiErr)

	sent := <-fixture.modelBodies
	require.Contains(t, sent, `{"type":"web_search"}`, "OpenAI serves the hosted tool, so it must survive")
	require.Empty(t, fixture.toolRequests, "nothing may be executed on a channel that runs the tool")
}

// The other middle layer owns the request already, so this one declines even on
// a channel that cannot run the tool: a second loop must never drive the same
// tool calls.
func TestResponsesHostedSearchDeclinesWhenAnotherLoopOwnsTheRequest(t *testing.T) {
	fixture := newResponsesSearchFixture(t, constant.ChannelTypeMistral, func(int) string {
		return responsesSearchFinalAnswer
	})

	_, info, apiErr := fixture.run(t, responsesSearchRequest(false, hostedResponsesSearchTool), func(c *gin.Context) {
		c.Set(ginKeyServerSearchOwner, true)
	})
	require.Nil(t, apiErr)

	require.Empty(t, fixture.toolRequests, "the owning loop executes the searches, not this one")
	require.Contains(t, diagnosticCodes(info), "hosted_web_search_omitted",
		"the ordinary path answered the request and reported the tool it could not send")
}

// A hosted fetch is served by this loop the way the hosted search is: the round
// offers a fetch function tool, the call runs through the tools-fetch contract,
// and the client reads the document it read as an open_page web_search_call.
// publishedFetchSchema is the web_fetch parameter document the server tool
// definitions carry. The middle layer publishes that document as it stands, so a
// change to it is a change to what an upstream receives, and the two are pinned
// to one value here.
func publishedFetchSchema(t *testing.T) string {
	t.Helper()
	for _, tool := range websearch.ServerToolDefinitions() {
		if tool.Function.Name == websearch.ServerFetchTool {
			return string(tool.Function.Parameters)
		}
	}
	t.Fatal("web_fetch is not published")
	return ""
}

func TestResponsesHostedFetchIsServedByTheMiddleLayer(t *testing.T) {
	fixture := newResponsesSearchFixture(t, constant.ChannelTypeMistral, func(round int) string {
		if round == 0 {
			return responsesFetchFunctionCall
		}
		return responsesSearchFinalAnswer
	})
	const withFetch = `[{"type":"web_search"},{"type":"web_fetch"}]`

	client, info, apiErr := fixture.run(t, responsesSearchRequest(false, withFetch), nil)
	require.Nil(t, apiErr, "a hosted fetch is served here rather than refused")
	require.Equal(t, http.StatusOK, client.Code)

	first := <-fixture.modelBodies
	require.NotContains(t, first, `"web_fetch"`, "the hosted fetch must not reach an upstream that cannot run it")
	require.Equal(t, `["__newapi_web_search","__newapi_web_fetch"]`, gjson.Get(first, "tools.#.function.name").Raw,
		"both declared hosted tools are offered as function tools")
	require.Equal(t, publishedFetchSchema(t),
		gjson.Get(first, `tools.#(function.name=="__newapi_web_fetch").function.parameters`).Raw,
		"the fetch schema is the one the chat middle layer publishes, paging members included")

	require.Len(t, fixture.toolRequests, 1, "one fetch runs once")
	require.Contains(t, <-fixture.toolRequests,
		`/v1/tools/fetch:Bearer search-test-key:{"url":"https://example.test/page"}`,
		"the call runs through the tools-fetch contract")

	second := <-fixture.modelBodies
	require.Equal(t, "__newapi_web_fetch", gjson.Get(second, "messages.1.tool_calls.0.function.name").String(),
		"the call is replayed under the name the round offered")
	require.Equal(t, "tool", gjson.Get(second, "messages.2.role").String())
	require.Contains(t, gjson.Get(second, "messages.2.content").String(), "Fetched page body")

	output := gjson.Get(client.Body.String(), "output").Array()
	require.Len(t, output, 2, "the fetch item and the model's own message")
	require.Equal(t, "web_search_call", output[0].Get("type").String())
	require.Equal(t, "completed", output[0].Get("status").String())
	require.Equal(t, "open_page", output[0].Get("action.type").String(),
		"a fetch is the open_page action of the web_search tool")
	require.Equal(t, "https://example.test/page", output[0].Get("action.url").String())
	require.Equal(t, "message", output[1].Get("type").String())
	require.NotContains(t, client.Body.String(), "__newapi_web_fetch",
		"the client never declared the injected tool, so its name must not reach the answer")
	require.Empty(t, diagnosticCodes(info), "nothing was dropped, so nothing may be reported as dropped")
}

// A request that declares both hosted web tools on a channel that runs the
// search itself is decided per tool: the search stays with the vendor, which
// executes it and publishes its own web_search_call item, while the fetch — which
// no OpenAI-family endpoint runs — is taken over here. A gate that answered the
// whole request one way would either strip the fetch or drop it as
// unsupported_hosted_tool.
func TestResponsesHostedFetchIsTakenOverOnASearchCapableChannel(t *testing.T) {
	fixture := newResponsesSearchFixture(t, constant.ChannelTypeDeepSeek, func(round int) string {
		if round == 0 {
			return `{"id":"resp_1","object":"response","created_at":1700000000,"status":"completed","model":"fixture-model",` +
				`"output":[{"type":"function_call","id":"fc_1","call_id":"call_1","name":"__newapi_web_fetch",` +
				`"arguments":"{\"url\":\"https://example.test/page\"}","status":"completed"}],` +
				`"usage":{"input_tokens":11,"output_tokens":7,"total_tokens":18}}`
		}
		return `{"id":"resp_2","object":"response","created_at":1700000000,"status":"completed","model":"fixture-model",` +
			`"output":[{"type":"message","id":"msg_1","role":"assistant","status":"completed",` +
			`"content":[{"type":"output_text","text":"The page says so."}]}],` +
			`"usage":{"input_tokens":21,"output_tokens":5,"total_tokens":26}}`
	})
	const bothHosted = `[{"type":"web_search"},{"type":"web_fetch"}]`

	client, info, apiErr := fixture.run(t, responsesSearchRequest(false, bothHosted), nil)
	require.Nil(t, apiErr)
	require.Equal(t, http.StatusOK, client.Code)
	require.Equal(t, "/responses", <-fixture.modelPaths, "a DeepSeek channel is reached through its native Responses endpoint")

	first := <-fixture.modelBodies
	require.Contains(t, first, `{"type":"web_search"}`,
		"the channel runs the hosted search itself, so the client's tool must survive")
	require.Contains(t, first, `"__newapi_web_fetch"`,
		"the fetch the channel cannot run is offered as the function tool this loop executes")
	require.NotContains(t, first, `"__newapi_web_search"`,
		"a search the vendor executes must not also be offered as a function tool")
	require.NotContains(t, first, `"web_fetch"`, "the hosted fetch must not reach an endpoint that cannot run it")
	require.Empty(t, diagnosticCodes(info), "every declared tool was served, so nothing may be reported as dropped")

	require.Len(t, fixture.toolRequests, 1, "only the taken-over fetch runs")
	require.Contains(t, <-fixture.toolRequests, `/v1/tools/fetch:Bearer search-test-key:{"url":"https://example.test/page"}`)

	output := gjson.Get(client.Body.String(), "output").Array()
	require.Len(t, output, 2, "the fetch item and the model's own message")
	require.Equal(t, "web_search_call", output[0].Get("type").String())
	require.Equal(t, "open_page", output[0].Get("action.type").String())
	require.Equal(t, "https://example.test/page", output[0].Get("action.url").String())
	require.Equal(t, "message", output[1].Get("type").String())
	require.Equal(t, "The page says so.", output[1].Get("content.0.text").String())
}

// The other half of the same rule: a request that declares the hosted search
// alone on a channel that runs it is not intercepted at all. The client's body
// reaches the upstream as written, and this loop executes nothing.
func TestResponsesHostedSearchAloneStaysWithASearchCapableChannel(t *testing.T) {
	fixture := newResponsesSearchFixture(t, constant.ChannelTypeDeepSeek, func(round int) string {
		return `{"id":"resp_1","object":"response","created_at":1700000000,"status":"completed","model":"fixture-model",` +
			`"output":[{"type":"web_search_call","id":"ws_1","status":"completed","action":{"type":"search","query":"weather tomorrow"}},` +
			`{"type":"message","id":"msg_1","role":"assistant","status":"completed",` +
			`"content":[{"type":"output_text","text":"It will be sunny."}]}],` +
			`"usage":{"input_tokens":11,"output_tokens":7,"total_tokens":18}}`
	})

	client, info, apiErr := fixture.run(t, responsesSearchRequest(false, hostedResponsesSearchTool), nil)
	require.Nil(t, apiErr)
	require.Equal(t, http.StatusOK, client.Code)

	require.Len(t, fixture.modelBodies, 1, "one round, sent by the ordinary path")
	sent := <-fixture.modelBodies
	require.Contains(t, sent, `{"type":"web_search"}`, "the channel runs the search, so the tool survives")
	require.NotContains(t, sent, `"__newapi_web_search"`, "nothing was injected")
	require.Empty(t, fixture.toolRequests, "this loop executed nothing")
	require.Empty(t, diagnosticCodes(info), "the vendor ran the tool, so nothing was dropped")

	output := gjson.Get(client.Body.String(), "output").Array()
	require.Len(t, output, 2, "the vendor's own items reach the client as the upstream wrote them")
	require.Equal(t, "ws_1", output[0].Get("id").String())
	require.Equal(t, "It will be sunny.", output[1].Get("content.0.text").String())
}

// A client may declare a function tool of the search's injected name on a
// channel that runs the hosted search, because this loop injects only the fetch
// there. The model's call under that name is the client's own: the loop does not
// execute it and its item reaches the client.
func TestResponsesHostedFetchLeavesAClientFunctionOfTheSearchNameAlone(t *testing.T) {
	fixture := newResponsesSearchFixture(t, constant.ChannelTypeDeepSeek, func(round int) string {
		return `{"id":"resp_1","object":"response","created_at":1700000000,"status":"completed","model":"fixture-model",` +
			`"output":[{"type":"function_call","id":"fc_1","call_id":"call_1","name":"__newapi_web_search",` +
			`"arguments":"{\"query\":\"weather\"}","status":"completed"}],` +
			`"usage":{"input_tokens":11,"output_tokens":7,"total_tokens":18}}`
	})
	const declared = `[{"type":"web_search"},{"type":"web_fetch"},` +
		`{"type":"function","name":"__newapi_web_search","parameters":{"type":"object","properties":{"query":{"type":"string"}}}}]`

	client, _, apiErr := fixture.run(t, responsesSearchRequest(false, declared), nil)
	require.Nil(t, apiErr, "the name is the client's here, so it is not refused")
	require.Len(t, fixture.modelBodies, 1, "a client call ends the loop, because the client runs it")
	require.Empty(t, fixture.toolRequests, "a call under the client's own name is not a web tool this loop runs")

	output := gjson.Get(client.Body.String(), "output").Array()
	require.Len(t, output, 1, "the client's call is handed back, not the middle layer's answer")
	require.Equal(t, "function_call", output[0].Get("type").String())
	require.Equal(t, "call_1", output[0].Get("call_id").String())
	require.Equal(t, "__newapi_web_search", output[0].Get("name").String(),
		"the name was injected by nobody this round, so the item must survive the strip")
}

// A conversation that declares both hosted web tools runs both: the round asks
// for a search and a fetch, each executes through its own contract, and the
// client reads one item per call in the order they ran.
func TestResponsesHostedSearchAndFetchRunInOneConversation(t *testing.T) {
	fixture := newResponsesSearchFixture(t, constant.ChannelTypeMistral, func(round int) string {
		if round == 0 {
			return responsesSearchAndFetchFunctionCalls
		}
		return responsesSearchFinalAnswer
	})
	const both = `[{"type":"web_search"},{"type":"web_fetch"}]`

	client, _, apiErr := fixture.run(t, responsesSearchRequest(false, both), nil)
	require.Nil(t, apiErr)
	require.Equal(t, http.StatusOK, client.Code)

	require.Len(t, fixture.toolRequests, 2, "both calls run")
	var paths []string
	for range 2 {
		requested := <-fixture.toolRequests
		paths = append(paths, strings.SplitN(requested, ":", 2)[0])
	}
	require.Equal(t, []string{"/v1/tools/search", "/v1/tools/fetch"}, paths)

	first := <-fixture.modelBodies
	require.Contains(t, first, "__newapi_web_search")
	require.Contains(t, first, "__newapi_web_fetch")

	second := <-fixture.modelBodies
	require.Len(t, gjson.Get(second, "messages.#(role==\"tool\")#").Array(), 2,
		"the model reads one result per call")

	output := gjson.Get(client.Body.String(), "output").Array()
	require.Len(t, output, 3, "one item per call and the model's message")
	require.Equal(t, "search", output[0].Get("action.type").String())
	require.Equal(t, "weather tomorrow", output[0].Get("action.query").String())
	require.Equal(t, "open_page", output[1].Get("action.type").String())
	require.Equal(t, "https://example.test/page", output[1].Get("action.url").String())
	require.Equal(t, "message", output[2].Get("type").String())
}

// M97's rule reaches the Responses lane too: a request pays a fetch once per
// document, so a model reading a second range of a page it already read is not
// charged a second time. Both ranges still run, and the second reads the copy
// the first stored.
func TestResponsesHostedFetchPagesOneDocumentOnce(t *testing.T) {
	fixture := newResponsesSearchFixture(t, constant.ChannelTypeMistral, func(round int) string {
		switch round {
		case 0:
			return responsesFetchFunctionCall
		case 1:
			return responsesFetchFunctionCallAgain
		}
		return responsesSearchFinalAnswer
	})
	fixture.fetchReply = `{"title":"Page","content":"` + strings.Repeat("The body of this page, long enough to page. ", 60) + `"}`
	const withFetch = `[{"type":"web_fetch"}]`

	_, _, apiErr := fixture.run(t, responsesSearchRequest(false, withFetch), nil)
	require.Nil(t, apiErr)

	require.Len(t, fixture.modelBodies, maxResponsesSearchRounds, "both ranges run before the answer")
	logs := fixture.consumeLogs(t)
	require.Len(t, logs, 1, "the request settles once")
	charges := gjson.Get(logs[0].Other, "server_tool_charges").Array()
	require.Len(t, charges, 1, "one document was priced once per range read")
	require.Equal(t, constant.ToolsFetchModel, charges[0].Get("model").String(),
		"the fetch is priced on its own contract")
}

// The injected tool name is a fixed literal, and an upstream rejects a duplicate
// tool name, so a client that declares it is told to rename it.
func TestResponsesHostedSearchRefusesAClientToolOfTheInjectedName(t *testing.T) {
	fixture := newResponsesSearchFixture(t, constant.ChannelTypeMistral, func(int) string {
		return responsesSearchFinalAnswer
	})
	const sameName = `[{"type":"web_search"},{"type":"function","name":"__newapi_web_search",` +
		`"parameters":{"type":"object","properties":{}}}]`

	_, _, apiErr := fixture.run(t, responsesSearchRequest(false, sameName), nil)

	require.NotNil(t, apiErr)
	require.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
	require.Contains(t, apiErr.Error(), "__newapi_web_search")
	require.Empty(t, fixture.modelBodies, "the request never reaches the upstream")
}

// A tool_choice that forces the hosted tool leaves the round body: the round
// offers a function tool the choice cannot select.
func TestResponsesHostedSearchStripsAForcedHostedToolChoice(t *testing.T) {
	fixture := newResponsesSearchFixture(t, constant.ChannelTypeMistral, func(round int) string {
		if round == 0 {
			return responsesSearchFunctionCall
		}
		return responsesSearchFinalAnswer
	})
	body := `{"model":"fixture-model","tool_choice":{"type":"web_search"},"input":"What is the weather tomorrow?","tools":[{"type":"web_search"}]}`

	_, _, apiErr := fixture.run(t, body, nil)
	require.Nil(t, apiErr)

	sent := <-fixture.modelBodies
	require.Equal(t, `["__newapi_web_search"]`, gjson.Get(sent, "tools.#.function.name").Raw,
		"the round is the middle layer's, so the forced choice has to leave its body")
	require.False(t, gjson.Get(sent, "tool_choice").Exists(),
		"an upstream must not be told to force a tool it was not given")
}

// A round on a search-capable channel is where a vendor search and the taken-over
// fetch meet: the channel runs the search itself, publishes its own
// web_search_call for it, and the model also asks for the fetch. The round's own
// answer prices that search (quota.AddRound counts its completed web_search_call
// items), so its item has to reach the client and the next round's input even
// though a later round ends the loop.
func TestResponsesHostedFetchCarriesAVendorSearchFromAnIntermediateRound(t *testing.T) {
	const vendorSearch = `{"type":"web_search_call","id":"ws_vendor","status":"completed",` +
		`"action":{"type":"search","query":"q-intermediate"}}`
	fixture := newResponsesSearchFixture(t, constant.ChannelTypeDeepSeek, func(round int) string {
		if round == 0 {
			return `{"id":"resp_1","object":"response","created_at":1700000000,"status":"completed","model":"fixture-model",` +
				`"output":[` + vendorSearch +
				`,{"type":"function_call","id":"fc_1","call_id":"call_1","name":"__newapi_web_fetch",` +
				`"arguments":"{\"url\":\"https://example.test/page\"}","status":"completed"}],` +
				`"usage":{"input_tokens":11,"output_tokens":7,"total_tokens":18}}`
		}
		return `{"id":"resp_2","object":"response","created_at":1700000000,"status":"completed","model":"fixture-model",` +
			`"output":[{"type":"message","id":"msg_1","role":"assistant","status":"completed",` +
			`"content":[{"type":"output_text","text":"The page says so."}]}],` +
			`"usage":{"input_tokens":21,"output_tokens":5,"total_tokens":26}}`
	})
	const bothHosted = `[{"type":"web_search"},{"type":"web_fetch"}]`

	client, _, apiErr := fixture.run(t, responsesSearchRequest(false, bothHosted), nil)
	require.Nil(t, apiErr)
	require.Equal(t, http.StatusOK, client.Code)

	first := <-fixture.modelBodies
	require.Contains(t, first, `{"type":"web_search"}`, "the channel runs the hosted search itself")
	require.NotContains(t, first, `"__newapi_web_search"`, "only the fetch is taken over")

	second := <-fixture.modelBodies
	replayed := gjson.Get(second, "input.#(type==\"web_search_call\")")
	require.True(t, replayed.Exists(), "the next round reads the vendor item back")
	require.Equal(t, "q-intermediate", replayed.Get("action.query").String())
	require.Equal(t, "ws_vendor", replayed.Get("id").String(), "the item is replayed as the vendor wrote it")

	output := gjson.Get(client.Body.String(), "output").Array()
	require.Len(t, output, 3, "the vendor item, the fetch item and the message")
	require.Equal(t, "web_search_call", output[0].Get("type").String())
	require.Equal(t, "q-intermediate", output[0].Get("action.query").String(),
		"the search the round billed is published to the client")
	require.Equal(t, "open_page", output[1].Get("action.type").String(),
		"the loop's own fetch follows it in run order")
	require.Equal(t, "message", output[2].Get("type").String())
	require.Equal(t, 1, strings.Count(client.Body.String(), "q-intermediate"),
		"the vendor item is published once, not once per round")

	logs := fixture.consumeLogs(t)
	require.Len(t, logs, 1, "the request settles once")
	surcharges := gjson.Get(logs[0].Other, "tool_surcharges").Array()
	require.Len(t, surcharges, 1, "the vendor search is the only per-call line")
	require.Equal(t, "deepseek_search", surcharges[0].Get("name").String())
	require.Equal(t, int64(1), surcharges[0].Get("count").Int())
	charges := gjson.Get(logs[0].Other, "server_tool_charges").Array()
	require.Len(t, charges, 1, "the fetch is priced once, as its own charge")
	require.Empty(t, gjson.Get(logs[0].Other, "tool_surcharges.#(name==\"__newapi_web_fetch\")").Raw,
		"the injected name is never priced per call")
}

// The other half of the same rule: a vendor item of the round that ends the loop
// is published once, from the final answer itself, not a second time from the
// history.
func TestResponsesHostedFetchDoesNotRepeatAVendorItemOfTheFinalRound(t *testing.T) {
	fixture := newResponsesSearchFixture(t, constant.ChannelTypeDeepSeek, func(round int) string {
		if round == 0 {
			return `{"id":"resp_1","object":"response","created_at":1700000000,"status":"completed","model":"fixture-model",` +
				`"output":[{"type":"function_call","id":"fc_1","call_id":"call_1","name":"__newapi_web_fetch",` +
				`"arguments":"{\"url\":\"https://example.test/page\"}","status":"completed"}],` +
				`"usage":{"input_tokens":11,"output_tokens":7,"total_tokens":18}}`
		}
		return `{"id":"resp_2","object":"response","created_at":1700000000,"status":"completed","model":"fixture-model",` +
			`"output":[{"type":"web_search_call","id":"ws_final","status":"completed",` +
			`"action":{"type":"search","query":"q-final"}},` +
			`{"type":"message","id":"msg_1","role":"assistant","status":"completed",` +
			`"content":[{"type":"output_text","text":"It will be sunny."}]}],` +
			`"usage":{"input_tokens":21,"output_tokens":5,"total_tokens":26}}`
	})

	client, _, apiErr := fixture.run(t, responsesSearchRequest(false,
		`[{"type":"web_search"},{"type":"web_fetch"}]`), nil)
	require.Nil(t, apiErr)

	output := gjson.Get(client.Body.String(), "output").Array()
	require.Len(t, output, 3, "the fetch, the final round's vendor item and the message")
	require.Equal(t, "open_page", output[0].Get("action.type").String())
	require.Equal(t, "q-final", output[1].Get("action.query").String())
	require.Equal(t, 1, strings.Count(client.Body.String(), "q-final"))
	require.Equal(t, "message", output[2].Get("type").String())
}

// The same vendor item on a converted lane. The round's answer is converted back
// from the channel's protocol, so the item the loop reads is a Responses
// web_search_call either way, and the round that read it is billed for it. It must
// reach the client here too — but it must not be replayed into the next round,
// because that round's history is handed to a converter that cannot represent the
// item. Under the channel opt-in `tool_loss_policy: safe` that refusal becomes the
// request's answer, which would fail a request the fetch already ran for.
func TestResponsesHostedFetchCarriesAVendorItemOnAConvertedLaneUnderASafeToolLossPolicy(t *testing.T) {
	fixture := newResponsesSearchFixture(t, constant.ChannelTypeAnthropic, func(round int) string {
		if round == 0 {
			return `{"id":"msg_1","type":"message","role":"assistant","model":"claude-sonnet-4-5","stop_reason":"tool_use",` +
				`"content":[{"type":"server_tool_use","id":"srvtoolu_1","name":"web_search","input":{"query":"q-intermediate"}},` +
				`{"type":"web_search_tool_result","tool_use_id":"srvtoolu_1","content":[` +
				`{"type":"web_search_result","url":"https://weather.example/","title":"Forecast"}]},` +
				`{"type":"tool_use","id":"toolu_fetch","name":"` + responsesFetchToolName + `",` +
				`"input":{"url":"https://example.test/page"}}],"usage":{"input_tokens":11,"output_tokens":7}}`
		}
		return `{"id":"msg_2","type":"message","role":"assistant","model":"claude-sonnet-4-5","stop_reason":"end_turn",` +
			`"content":[{"type":"text","text":"The page says so."}],"usage":{"input_tokens":21,"output_tokens":5}}`
	})
	safePolicy := func(c *gin.Context) {
		common.SetContextKey(c, constant.ContextKeyChannelOtherSetting, dto.ChannelOtherSettings{
			ToolLossPolicy: string(types.ConversionLossPolicySafe),
		})
	}

	client, _, apiErr := fixture.run(t, responsesSearchRequest(false,
		`[{"type":"web_search"},{"type":"web_fetch"}]`), safePolicy)
	require.Nil(t, apiErr, "a round the converter cannot replay the item into must not refuse the whole request")
	require.Equal(t, http.StatusOK, client.Code)
	require.Equal(t, "/v1/messages", <-fixture.modelPaths, "an Anthropic channel is reached as a Messages request")

	require.Len(t, fixture.toolRequests, 1, "only the taken-over fetch runs")
	require.Contains(t, <-fixture.toolRequests, `/v1/tools/fetch:`)

	output := gjson.Get(client.Body.String(), "output").Array()
	require.Len(t, output, 3, "the vendor item, the fetch item and the message")
	require.Equal(t, "web_search_call", output[0].Get("type").String())
	require.Equal(t, "q-intermediate", output[0].Get("action.query").String(),
		"the search the round billed is published to the client on every lane")
	require.Equal(t, "open_page", output[1].Get("action.type").String())
	require.Equal(t, "message", output[2].Get("type").String())
	require.Equal(t, 1, strings.Count(client.Body.String(), "q-intermediate"),
		"the vendor item is published once")
}

// The rest of that boundary, on the same converter and the same policy: a request
// whose round publishes no vendor item at all, one that only reads a page, and one
// whose vendor item is in the round that ends the loop. None of them may be
// refused, which pins the scope of the rule above to the one shape that needed it.
func TestResponsesHostedFetchOnAConvertedLaneUnderASafeToolLossPolicy(t *testing.T) {
	const fetchCall = `{"type":"tool_use","id":"toolu_fetch","name":"` + responsesFetchToolName + `",` +
		`"input":{"url":"https://example.test/page"}}`
	const vendorSearch = `{"type":"server_tool_use","id":"srvtoolu_1","name":"web_search","input":{"query":"q-final"}},` +
		`{"type":"web_search_tool_result","tool_use_id":"srvtoolu_1","content":[` +
		`{"type":"web_search_result","url":"https://weather.example/","title":"Forecast"}]}`
	claudeRound := func(stopReason, content string) string {
		return `{"id":"msg_1","type":"message","role":"assistant","model":"claude-sonnet-4-5","stop_reason":"` + stopReason +
			`","content":[` + content + `],"usage":{"input_tokens":11,"output_tokens":7}}`
	}
	finalText := claudeRound("end_turn", `{"type":"text","text":"The page says so."}`)
	cases := []struct {
		name  string
		tools string
		reply func(round int) string
	}{
		{"fetch only", `[{"type":"web_fetch"}]`, func(round int) string {
			if round == 0 {
				return claudeRound("tool_use", fetchCall)
			}
			return finalText
		}},
		{"both tools without a vendor item", `[{"type":"web_search"},{"type":"web_fetch"}]`, func(round int) string {
			if round == 0 {
				return claudeRound("tool_use", fetchCall)
			}
			return finalText
		}},
		{"vendor item in the final round", `[{"type":"web_search"},{"type":"web_fetch"}]`, func(round int) string {
			if round == 0 {
				return claudeRound("tool_use", fetchCall)
			}
			return claudeRound("end_turn", vendorSearch+`,{"type":"text","text":"It will be sunny."}`)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newResponsesSearchFixture(t, constant.ChannelTypeAnthropic, tc.reply)
			client, _, apiErr := fixture.run(t, responsesSearchRequest(false, tc.tools), func(c *gin.Context) {
				common.SetContextKey(c, constant.ContextKeyChannelOtherSetting, dto.ChannelOtherSettings{
					ToolLossPolicy: string(types.ConversionLossPolicySafe),
				})
			})
			require.Nil(t, apiErr, "a shape the converter can carry must not be refused under safe")
			require.Equal(t, http.StatusOK, client.Code)
			require.Len(t, fixture.toolRequests, 1, "the taken-over fetch runs once")
			output := gjson.Get(client.Body.String(), "output").Array()
			require.NotEmpty(t, output, "the client reads an answer")
			require.Equal(t, "message", output[len(output)-1].Get("type").String(),
				"the model's own message ends the answer")
		})
	}
}

// A client may state a forced tool as a hosted tool's own entry or as a function
// entry of its name, and both are the same request. The choice leaves the round
// body whenever this loop took the named tool over, and stays when the channel
// still runs it.
func TestResponsesHostedSearchStripsAForcedToolChoiceOfEitherShape(t *testing.T) {
	const bothHosted = `[{"type":"web_search"},{"type":"web_fetch"}]`
	finalAnswer := func(channelType int) func(int) string {
		if channelType == constant.ChannelTypeMistral {
			return func(int) string { return responsesSearchFinalAnswer }
		}
		return func(int) string {
			return `{"id":"resp_1","object":"response","created_at":1700000000,"status":"completed","model":"fixture-model",` +
				`"output":[{"type":"message","id":"msg_1","role":"assistant","status":"completed",` +
				`"content":[{"type":"output_text","text":"It will be sunny."}]}],` +
				`"usage":{"input_tokens":11,"output_tokens":7,"total_tokens":18}}`
		}
	}
	cases := []struct {
		name        string
		channelType int
		toolChoice  string
		kept        bool
	}{
		// Mistral runs neither hosted tool, so both are taken over.
		{"hosted search entry", constant.ChannelTypeMistral, `{"type":"web_search"}`, false},
		{"hosted fetch entry", constant.ChannelTypeMistral, `{"type":"web_fetch"}`, false},
		{"function-shaped search", constant.ChannelTypeMistral, `{"type":"function","name":"web_search"}`, false},
		{"function-shaped fetch", constant.ChannelTypeMistral, `{"type":"function","name":"web_fetch"}`, false},
		// DeepSeek runs the search itself and only the fetch is taken over.
		{"function-shaped search left with the channel", constant.ChannelTypeDeepSeek,
			`{"type":"function","name":"web_search"}`, true},
		{"function-shaped fetch taken over", constant.ChannelTypeDeepSeek,
			`{"type":"function","name":"web_fetch"}`, false},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			fixture := newResponsesSearchFixture(t, test.channelType, finalAnswer(test.channelType))
			body := `{"model":"fixture-model","tool_choice":` + test.toolChoice +
				`,"input":"What is the weather tomorrow?","tools":` + bothHosted + `}`

			_, _, apiErr := fixture.run(t, body, nil)
			require.Nil(t, apiErr)
			require.Len(t, fixture.modelBodies, 1, "one round answers the request")

			sent := <-fixture.modelBodies
			if test.kept {
				require.True(t, gjson.Get(sent, "tool_choice").Exists(),
					"the channel still runs the named tool, so the choice selects one it was given")
				return
			}
			require.False(t, gjson.Get(sent, "tool_choice").Exists(),
				"an upstream must not be told to force a tool it was not given")
		})
	}
}

// A search no channel can run degrades into the result the hosted tool answers
// with, and the request still settles: the model reads the failure and answers
// without it, which is what the chat middle layer does too.
func TestResponsesHostedSearchDegradesWithoutAToolsSearchChannel(t *testing.T) {
	fixture := newResponsesSearchFixture(t, constant.ChannelTypeMistral, func(round int) string {
		if round == 0 {
			return responsesSearchFunctionCall
		}
		return responsesSearchFinalAnswer
	})
	require.NoError(t, fixture.db.Where("model = ?", constant.ToolsSearchModel).Delete(&model.Ability{}).Error)

	client, info, apiErr := fixture.run(t, responsesSearchRequest(false, hostedResponsesSearchTool), nil)
	require.Nil(t, apiErr, "a search with no channel to run it is not a failed request")
	require.Equal(t, http.StatusOK, client.Code)
	require.Empty(t, fixture.toolRequests, "no tools-search channel exists, so nothing is called")

	output := gjson.Get(client.Body.String(), "output").Array()
	require.Len(t, output, 2)
	require.Equal(t, "web_search_call", output[0].Get("type").String())
	require.Equal(t, "It will be sunny.", output[1].Get("content.0.text").String(),
		"the model answers from the degraded result")

	logs := fixture.consumeLogs(t)
	require.Len(t, logs, 1)
	require.Equal(t, "null", gjson.Get(logs[0].Other, "server_tool_charges").Raw,
		"a degraded search adds no tool charge")
	require.Len(t, info.Billing.(*recordedSettlement).settled, 1)
}

// A model that asks for another search in every round is stopped at the bound,
// and the request fails rather than settling an answer it never produced.
func TestResponsesHostedSearchStopsAtTheRoundBound(t *testing.T) {
	fixture := newResponsesSearchFixture(t, constant.ChannelTypeMistral, func(int) string {
		return responsesSearchFunctionCall
	})

	_, _, apiErr := fixture.run(t, responsesSearchRequest(false, hostedResponsesSearchTool), nil)

	require.NotNil(t, apiErr)
	require.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
	require.Len(t, fixture.modelBodies, maxResponsesSearchRounds,
		"the loop sends the bound's worth of rounds and no more")
}

// A refused authorization is the one search failure that fails the request:
// the caller may not run the tool at all, so nothing is answered and nothing is
// settled.
func TestResponsesHostedSearchAbortsWhenTheToolIsRefused(t *testing.T) {
	fixture := newResponsesSearchFixture(t, constant.ChannelTypeMistral, func(round int) string {
		if round == 0 {
			return responsesSearchFunctionCall
		}
		return responsesSearchFinalAnswer
	})

	_, info, apiErr := fixture.run(t, responsesSearchRequest(false, hostedResponsesSearchTool), func(c *gin.Context) {
		common.SetContextKey(c, constant.ContextKeyTokenModelLimitEnabled, true)
		common.SetContextKey(c, constant.ContextKeyTokenModelLimit, map[string]bool{"some-other-model": true})
	})

	require.NotNil(t, apiErr, "a caller not allowed to run the tool must not read an answer built without it")
	require.Equal(t, http.StatusForbidden, apiErr.StatusCode)
	require.Empty(t, fixture.toolRequests, "the search is refused before it is sent")
	require.Len(t, fixture.modelBodies, 1, "the loop stops at the refused search instead of asking again")
	require.Empty(t, info.Billing.(*recordedSettlement).settled, "a failed request settles nothing")
	require.Empty(t, fixture.consumeLogs(t), "a failed request writes no consume log")
}

// A tools-search upstream that answers 429 degrades the result the model reads,
// and the request still settles: the search is one tool inside an answer, not
// the answer itself.
func TestResponsesHostedSearchDegradesARateLimitedSearch(t *testing.T) {
	fixture := newResponsesSearchFixture(t, constant.ChannelTypeMistral, func(round int) string {
		if round == 0 {
			return responsesSearchFunctionCall
		}
		return responsesSearchFinalAnswer
	})
	fixture.toolStatus = http.StatusTooManyRequests
	fixture.searchReply = `{"error":{"message":"rate limited"}}`

	client, info, apiErr := fixture.run(t, responsesSearchRequest(false, hostedResponsesSearchTool), nil)
	require.Nil(t, apiErr, "a rate-limited search is not a failed request")
	require.Equal(t, http.StatusOK, client.Code)
	require.Len(t, fixture.toolRequests, 1, "the search is sent once and not retried here")

	first := <-fixture.modelBodies
	require.NotContains(t, first, `"role":"tool"`, "the first round runs before any search result exists")
	second := <-fixture.modelBodies
	require.Equal(t, "tool", gjson.Get(second, "messages.2.role").String())
	require.Equal(t, int64(http.StatusTooManyRequests),
		gjson.Get(gjson.Get(second, "messages.2.content").String(), "status_code").Int(),
		"the model reads the failure the hosted tool reports")

	output := gjson.Get(client.Body.String(), "output").Array()
	require.Len(t, output, 2)
	require.Equal(t, "web_search_call", output[0].Get("type").String())
	require.Equal(t, "failed", output[0].Get("status").String(),
		"the item is published as the failure it was, not as a completed search")
	require.Equal(t, "It will be sunny.", output[1].Get("content.0.text").String())

	logs := fixture.consumeLogs(t)
	require.Len(t, logs, 1, "the request settles once")
	require.Equal(t, "null", gjson.Get(logs[0].Other, "server_tool_charges").Raw,
		"a search the upstream refused adds no tool charge")
	require.Len(t, info.Billing.(*recordedSettlement).settled, 1)
}

// responsesSearchEvent is one SSE frame of a Responses answer.
type responsesSearchEvent struct {
	name string
	data string
}

func responsesSearchEvents(t *testing.T, body string) []responsesSearchEvent {
	t.Helper()
	var events []responsesSearchEvent
	for _, frame := range strings.Split(strings.TrimSpace(body), "\n\n") {
		lines := strings.Split(strings.TrimSpace(frame), "\n")
		require.Len(t, lines, 2, "a frame is an event line and a data line: %q", frame)
		name, ok := strings.CutPrefix(lines[0], "event: ")
		require.True(t, ok, "frame %q has no event line", frame)
		data, ok := strings.CutPrefix(lines[1], "data: ")
		require.True(t, ok, "frame %q has no data line", frame)
		events = append(events, responsesSearchEvent{name: name, data: data})
	}
	return events
}

func responsesSearchEventNames(events []responsesSearchEvent) []string {
	names := make([]string, 0, len(events))
	for _, event := range events {
		names = append(names, event.name)
	}
	return names
}

func responsesSearchEventData(t *testing.T, events []responsesSearchEvent, name string) string {
	t.Helper()
	for _, event := range events {
		if event.name == name {
			return event.data
		}
	}
	t.Fatalf("no %s event in the answer", name)
	return ""
}

// TestResponsesSearchRetryKeepsTheClientRequestUnchanged is the retry the loop
// would otherwise break. The controller parses one request and reuses it for
// every attempt of the request (controller/relay.go:100), so the middle layer
// must not write its rewritten tools and input onto that object: after a failed
// attempt the next channel would read a request whose hosted search had already
// been replaced by the injected function tool, its gate would find nothing to
// take over and nothing to forward, and the search would be dropped silently.
//
// Attempt 1 is a Mistral channel the loop takes over whose upstream refuses;
// attempt 2 is an Anthropic channel, which runs the hosted search itself. Both
// attempts share the request object the controller parsed once.
func TestResponsesSearchRetryKeepsTheClientRequestUnchanged(t *testing.T) {
	fixture := newResponsesSearchFixture(t, constant.ChannelTypeMistral, func(round int) string {
		return responsesSearchFinalAnswer
	})
	// The first attempt fails before an answer is read, which is what leaves the
	// controller to try the next channel.
	fixture.modelStatus = http.StatusInternalServerError

	anthropic := &responsesUpstreamCapture{reply: `{"id":"msg_1","type":"message","role":"assistant","model":"claude-sonnet-4-5","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`}
	anthropicUpstream := anthropic.server(t)
	t.Cleanup(anthropicUpstream.Close)

	payload := responsesSearchRequest(false, hostedResponsesSearchTool)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(payload))
	c.Request.Header.Set("Content-Type", "application/json")
	t.Cleanup(func() { common.CleanupBodyStorage(c) })
	common.SetContextKey(c, constant.ContextKeyOriginalModel, "fixture-model")
	common.SetContextKey(c, constant.ContextKeyUserId, 1)
	common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
	common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
	common.SetContextKey(c, constant.ContextKeyChannelType, fixture.channelType)
	common.SetContextKey(c, constant.ContextKeyChannelId, 900+fixture.channelType)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, fixture.modelURL)
	common.SetContextKey(c, constant.ContextKeyChannelKey, "responses-test-key")

	request, err := helper.GetAndValidateRequest(c, types.RelayFormatOpenAIResponses)
	require.NoError(t, err)
	responsesRequest, ok := request.(*dto.OpenAIResponsesRequest)
	require.True(t, ok, "the Responses lane must parse the body into an OpenAIResponsesRequest")
	info := relaycommon.GenRelayInfoResponses(c, responsesRequest)
	info.PriceData.ModelRatio = 1
	info.PriceData.CompletionRatio = 1
	info.PriceData.GroupRatioInfo.GroupRatio = 1
	info.Billing = &recordedSettlement{}

	firstErr := ResponsesHelper(c, info)
	require.NotNil(t, firstErr, "the first attempt is refused by its upstream")
	firstBody := <-fixture.modelBodies
	require.Contains(t, firstBody, responsesSearchToolName,
		"the first attempt is the middle layer's, so its body carries the injected tool")

	// The controller's retry: another channel, the same request object.
	common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeAnthropic)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, anthropicUpstream.URL)
	common.SetContextKey(c, constant.ContextKeyChannelKey, channelKeyFor(constant.ChannelTypeAnthropic))

	secondErr := ResponsesHelper(c, info)
	require.Nil(t, secondErr, "the retry must be served, not refused for a request the loop rewrote")

	require.Contains(t, anthropic.body, "web_search_20250305",
		"the retried channel writes the vendor's own hosted search")
	require.NotContains(t, anthropic.body, responsesSearchToolName,
		"the second attempt must not send the tool the first attempt injected")

	require.Contains(t, string(responsesRequest.Tools), `"web_search"`,
		"the caller's request still declares the hosted search the client wrote")
	require.NotContains(t, string(responsesRequest.Tools), responsesSearchToolName,
		"the injected tool belongs to the loop's copy, not to the caller's request")
	require.NotContains(t, string(responsesRequest.Input), `"function_call"`,
		"the loop's replayed rounds belong to the copy too")
}

// TestResponsesSearchRetryKeepsTheWebSearchBillingKey is the second thing the
// reused relay info carries across attempts. ResponsesUsageInfo is seeded once,
// when the relay info is built, from the hosted tools the client declared
// (relay/common/relay_info_constructors.go:70-81), and the controller reuses one
// RelayInfo for every attempt of a request (controller/relay.go:100). A round of
// the search loop clears the field so one round cannot read the previous round's
// counts (relay/server_search_responses.go:runResponsesSearchRound), so the loop
// has to put it back when the attempt ends.
//
// Without that, a refused attempt leaves the retry with no seeded key, the
// vendor's web_search_call items resolve to web_search_preview
// (relay/common/tool_usage.go:115-123), and the retry settles at the preview
// list price instead of the key the client asked for.
//
// Attempt 1 is a Mistral channel the loop takes over whose upstream refuses;
// attempt 2 is an OpenAI channel, which runs the hosted search itself and bills
// the web_search_call item its answer reports.
func TestResponsesSearchRetryKeepsTheWebSearchBillingKey(t *testing.T) {
	fixture := newResponsesSearchFixture(t, constant.ChannelTypeMistral, func(int) string {
		return responsesSearchFinalAnswer
	})
	fixture.modelStatus = http.StatusInternalServerError

	openai := &responsesUpstreamCapture{reply: `{"id":"resp_1","object":"response","status":"completed","model":"gpt-4o","output":[` +
		`{"type":"web_search_call","id":"ws_1","status":"completed","action":{"type":"search","query":"weather tomorrow"}},` +
		`{"type":"message","role":"assistant","content":[{"type":"output_text","text":"It will be sunny."}]}],` +
		`"usage":{"input_tokens":21,"output_tokens":5,"total_tokens":26}}`}
	openaiUpstream := openai.server(t)
	t.Cleanup(openaiUpstream.Close)

	// gpt-4o is the model whose preview key is separately priced
	// (setting/operation_setting/tools.go:49), so a fallback to it is visible in
	// the price the answer settles at.
	const payload = `{"model":"gpt-4o","input":"What is the weather tomorrow?","tools":` + hostedResponsesSearchTool + `}`
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(payload))
	c.Request.Header.Set("Content-Type", "application/json")
	t.Cleanup(func() { common.CleanupBodyStorage(c) })
	common.SetContextKey(c, constant.ContextKeyOriginalModel, "gpt-4o")
	common.SetContextKey(c, constant.ContextKeyUserId, 1)
	common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
	common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
	common.SetContextKey(c, constant.ContextKeyChannelType, fixture.channelType)
	common.SetContextKey(c, constant.ContextKeyChannelId, 900+fixture.channelType)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, fixture.modelURL)
	common.SetContextKey(c, constant.ContextKeyChannelKey, "responses-test-key")

	request, err := helper.GetAndValidateRequest(c, types.RelayFormatOpenAIResponses)
	require.NoError(t, err)
	responsesRequest, ok := request.(*dto.OpenAIResponsesRequest)
	require.True(t, ok, "the Responses lane must parse the body into an OpenAIResponsesRequest")
	info := relaycommon.GenRelayInfoResponses(c, responsesRequest)
	info.PriceData.ModelRatio = 1
	info.PriceData.CompletionRatio = 1
	info.PriceData.GroupRatioInfo.GroupRatio = 1
	info.Billing = &recordedSettlement{}
	require.Contains(t, info.ResponsesUsageInfo.BuiltInTools, dto.BuildInToolWebSearch,
		"the loop starts from the key the client declared")

	firstErr := ResponsesHelper(c, info)
	require.NotNil(t, firstErr, "the first attempt is refused by its upstream")
	require.Contains(t, <-fixture.modelBodies, responsesSearchToolName,
		"the first attempt is the middle layer's, so its body carries the injected tool")
	// assert rather than require: what a retry that lost the key costs is reported
	// by the billing assertion at the end, so the case names both failures.
	assert.NotNil(t, info.ResponsesUsageInfo, "a refused attempt puts the client's usage info back")
	if info.ResponsesUsageInfo != nil {
		assert.Contains(t, info.ResponsesUsageInfo.BuiltInTools, dto.BuildInToolWebSearch,
			"a refused attempt puts the client's key back for the retry")
	}

	// The controller's retry: another channel, the same relay info.
	common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeOpenAI)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, openaiUpstream.URL)
	common.SetContextKey(c, constant.ContextKeyChannelKey, channelKeyFor(constant.ChannelTypeOpenAI))

	secondErr := ResponsesHelper(c, info)
	require.Nil(t, secondErr, "the retry is served by a channel that runs the search itself")
	require.NotContains(t, openai.body, responsesSearchToolName,
		"the second attempt is the channel's own lane, not the loop's")

	logs := fixture.consumeLogs(t)
	require.Len(t, logs, 1, "only the attempt that delivered an answer settles")
	charges := gjson.Get(logs[0].Other, "tool_surcharges").Array()
	require.Len(t, charges, 1, "the search the vendor ran is billed once")
	require.Equal(t, dto.BuildInToolWebSearch, charges[0].Get("name").String(),
		"the client's web_search key prices the call, not the fallback preview key")
	require.Equal(t, int64(1), charges[0].Get("count").Int())
	require.Equal(t, 10.0, charges[0].Get("price").Float(),
		"web_search lists at $10 per 1k; web_search_preview:gpt-4o* lists at $25")
}
