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
	"github.com/QuantumNous/new-api/pkg/toolcatalog"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"gorm.io/gorm"
)

// claudeSearchFixture drives a real POST /v1/messages through ClaudeHelper with
// a fake Messages upstream, a registered tools-search channel, and a consume log
// database, so a test can read both the bytes the upstream received and what the
// client was charged.
type claudeSearchFixture struct {
	db           *gorm.DB
	channelType  int
	chatURL      string
	chatRequests chan string
	chatPaths    chan string
	toolRequests chan string
	toolChannel  int
	// searchReply overrides the search answer the tool upstream returns.
	searchReply string
	// request is the client body served to the handler.
	request string
}

type claudeSearchUpstreamReply func(round int) string

func newClaudeSearchFixture(t *testing.T, channelType int, reply claudeSearchUpstreamReply) *claudeSearchFixture {
	t.Helper()
	initLegacyWebsearchTest(t)
	db := setupRelayChannelDB(t)
	require.NoError(t, db.AutoMigrate(&model.Ability{}, &model.Log{}, &model.User{}))
	oldLogDB := model.LOG_DB
	model.LOG_DB = db
	common.LogConsumeEnabled = true
	t.Cleanup(func() { model.LOG_DB = oldLogDB })
	require.NoError(t, db.Create(&model.User{Id: 1, Username: "claude-search-test"}).Error)

	fixture := &claudeSearchFixture{
		db:           db,
		channelType:  channelType,
		chatRequests: make(chan string, 8),
		chatPaths:    make(chan string, 8),
		toolRequests: make(chan string, 8),
		searchReply:  `{"results":[{"url":"https://weather.example/","title":"Forecast"}]}`,
	}
	toolUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		fixture.toolRequests <- r.URL.Path + ":" + r.Header.Get("Authorization") + ":" + string(body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, fixture.searchReply)
	}))
	t.Cleanup(toolUpstream.Close)
	toolChannel := &model.Channel{Id: 52, Type: constant.ChannelTypeDeepSeek, Status: common.ChannelStatusEnabled,
		Name: "claude search tool", BaseURL: &toolUpstream.URL, Key: "search-test-key", Group: "default",
		Models: constant.ToolsSearchModel + "," + constant.ToolsFetchModel}
	require.NoError(t, db.Create(toolChannel).Error)
	fixture.toolChannel = toolChannel.Id
	for _, toolModel := range []string{constant.ToolsSearchModel, constant.ToolsFetchModel} {
		require.NoError(t, db.Create(&model.Ability{Group: "default", Model: toolModel, ChannelId: toolChannel.Id, Enabled: true}).Error)
	}

	chatUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		round := len(fixture.chatRequests)
		fixture.chatRequests <- string(body)
		fixture.chatPaths <- r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, reply(round))
	}))
	t.Cleanup(chatUpstream.Close)
	fixture.chatURL = chatUpstream.URL
	return fixture
}

func (fixture *claudeSearchFixture) run(t *testing.T, body string) (*httptest.ResponseRecorder, *relaycommon.RelayInfo, *types.NewAPIError) {
	t.Helper()
	client := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(client)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	t.Cleanup(func() { common.CleanupBodyStorage(c) })
	common.SetContextKey(c, constant.ContextKeyOriginalModel, gjson.Get(body, "model").String())
	common.SetContextKey(c, constant.ContextKeyUserId, 1)
	common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
	common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
	common.SetContextKey(c, constant.ContextKeyChannelType, fixture.channelType)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, fixture.chatURL)
	common.SetContextKey(c, constant.ContextKeyChannelKey, "claude-test-key")
	request, err := helper.GetAndValidateRequest(c, types.RelayFormatClaude)
	require.NoError(t, err)
	info := relaycommon.GenRelayInfoClaude(c, request)
	info.PriceData.ModelRatio = 1
	info.PriceData.CompletionRatio = 1
	info.PriceData.GroupRatioInfo.GroupRatio = 1
	info.Billing = &recordedSettlement{}
	return client, info, ClaudeHelper(c, info)
}

// attempt runs one attempt of a request on the context run built for it, the
// way the controller replays an attempt after a failure.
func (fixture *claudeSearchFixture) attempt(t *testing.T, c *gin.Context) (*relaycommon.RelayInfo, *types.NewAPIError) {
	t.Helper()
	request, err := helper.GetAndValidateRequest(c, types.RelayFormatClaude)
	require.NoError(t, err)
	info := relaycommon.GenRelayInfoClaude(c, request)
	info.PriceData.ModelRatio = 1
	info.PriceData.CompletionRatio = 1
	info.PriceData.GroupRatioInfo.GroupRatio = 1
	info.Billing = &recordedSettlement{}
	return info, ClaudeHelper(c, info)
}

// consumeLogs reads what the request wrote to the consume log.
func (fixture *claudeSearchFixture) consumeLogs(t *testing.T) []model.Log {
	t.Helper()
	var logs []model.Log
	require.NoError(t, fixture.db.Find(&logs).Error)
	return logs
}

// claudeSearchRequest is a Messages request whose client declared the hosted
// search tool.
func claudeSearchRequest(stream bool, tools string) string {
	return fmt.Sprintf(`{"model":"claude-test","max_tokens":64,"stream":%t,"messages":[{"role":"user","content":"What is the weather?"}],"tools":%s}`,
		stream, tools)
}

const (
	hostedClaudeSearchTool = `[{"type":"web_search_20250305","name":"web_search","max_uses":2}]`
	// claudeSearchToolCall is the answer of a round in which the model asked for
	// one search through the injected function tool.
	claudeSearchToolCall = `{"id":"msg_1","type":"message","role":"assistant","model":"claude-test","stop_reason":"tool_use",` +
		`"content":[{"type":"text","text":"Let me look that up."},` +
		`{"type":"tool_use","id":"toolu_search_1","name":"__newapi_web_search","input":{"query":"weather tomorrow"}}],` +
		`"usage":{"input_tokens":11,"output_tokens":7}}`
	// claudeSearchFinalAnswer is the answer of the round that ran no search.
	claudeSearchFinalAnswer = `{"id":"msg_2","type":"message","role":"assistant","model":"claude-test","stop_reason":"end_turn",` +
		`"content":[{"type":"text","text":"It will be sunny."}],` +
		`"usage":{"input_tokens":21,"output_tokens":5}}`
)

// A Messages request that declares the hosted search tool on a channel that
// cannot run it is served by the middle layer: the upstream never sees the
// hosted tool, and reads a function tool whose arguments the layer executes.
func TestClaudeHostedSearchIsIntercepted(t *testing.T) {
	fixture := newClaudeSearchFixture(t, constant.ChannelTypeZhipu_v4, func(round int) string {
		if round == 0 {
			return claudeSearchToolCall
		}
		return claudeSearchFinalAnswer
	})

	client, _, apiErr := fixture.run(t, claudeSearchRequest(false, hostedClaudeSearchTool))
	require.Nil(t, apiErr)
	require.Equal(t, http.StatusOK, client.Code)

	first := <-fixture.chatRequests
	require.False(t, gjson.Get(first, "tools.#(type==\"web_search_20250305\")").Exists())
	require.False(t, gjson.Get(first, "web_search_options").Exists())
	require.False(t, gjson.Get(first, "stream").Bool())
	require.Equal(t, `["__newapi_web_search"]`, gjson.Get(first, "tools.#.name").Raw)
	require.Equal(t, "object", gjson.Get(first, "tools.0.input_schema.type").String())
	require.Equal(t, "query", gjson.Get(first, "tools.0.input_schema.required.0").String())

	// The tool the model asked for is executed against the tool channel.
	require.Len(t, fixture.toolRequests, 1)
	require.Contains(t, <-fixture.toolRequests, `/v1/tools/search:Bearer search-test-key:{"query":"weather tomorrow"}`)

	second := <-fixture.chatRequests
	require.Equal(t, "assistant", gjson.Get(second, "messages.1.role").String())
	require.Equal(t, "tool_use", gjson.Get(second, "messages.1.content.1.type").String())
	require.Equal(t, "user", gjson.Get(second, "messages.2.role").String())
	require.Equal(t, "tool_result", gjson.Get(second, "messages.2.content.0.type").String())
	require.Equal(t, "toolu_search_1", gjson.Get(second, "messages.2.content.0.tool_use_id").String())
	require.Contains(t, gjson.Get(second, "messages.2.content.0.content").String(), "weather.example")
}

// The client reads the middle layer's answer as the hosted tool's own: a
// server_tool_use block, the result block naming it, and then the model's text.
func TestClaudeHostedSearchAnswersTheHostedBlocks(t *testing.T) {
	fixture := newClaudeSearchFixture(t, constant.ChannelTypeZhipu_v4, func(round int) string {
		if round == 0 {
			return claudeSearchToolCall
		}
		return claudeSearchFinalAnswer
	})

	client, _, apiErr := fixture.run(t, claudeSearchRequest(false, hostedClaudeSearchTool))
	require.Nil(t, apiErr)
	require.Equal(t, "application/json", client.Header().Get("Content-Type"))

	content := gjson.Get(client.Body.String(), "content").Array()
	require.Len(t, content, 3)
	require.Equal(t, "server_tool_use", content[0].Get("type").String())
	require.Equal(t, "web_search", content[0].Get("name").String())
	require.Equal(t, "weather tomorrow", content[0].Get("input.query").String())
	require.Equal(t, "web_search_tool_result", content[1].Get("type").String())
	require.Equal(t, content[0].Get("id").String(), content[1].Get("tool_use_id").String())
	require.Equal(t, "web_search_result", content[1].Get("content.0.type").String())
	require.Equal(t, "https://weather.example/", content[1].Get("content.0.url").String())
	require.Equal(t, "Forecast", content[1].Get("content.0.title").String())
	require.Equal(t, "text", content[2].Get("type").String())
	require.Equal(t, "It will be sunny.", content[2].Get("text").String())
	require.Equal(t, "end_turn", gjson.Get(client.Body.String(), "stop_reason").String())
	require.Equal(t, int64(1), gjson.Get(client.Body.String(), "usage.server_tool_use.web_search_requests").Int())
	require.NotContains(t, client.Body.String(), "__newapi_web_search")
}

// The streaming answer carries the same blocks as Messages events, with indices
// that increase across the whole message.
func TestClaudeHostedSearchStreamsTheHostedBlocks(t *testing.T) {
	fixture := newClaudeSearchFixture(t, constant.ChannelTypeZhipu_v4, func(round int) string {
		if round == 0 {
			return claudeSearchToolCall
		}
		return claudeSearchFinalAnswer
	})

	client, _, apiErr := fixture.run(t, claudeSearchRequest(true, hostedClaudeSearchTool))
	require.Nil(t, apiErr)
	require.Equal(t, "text/event-stream", client.Header().Get("Content-Type"))

	events := claudeSearchEvents(t, client.Body.String())
	require.Equal(t, []string{
		"message_start",
		"content_block_start", "content_block_delta", "content_block_stop",
		"content_block_start", "content_block_stop",
		"content_block_start", "content_block_delta", "content_block_stop",
		"message_delta", "message_stop",
	}, claudeSearchEventNames(events))

	blocks := claudeSearchStreamBlocks(t, events)
	require.Equal(t, []string{"server_tool_use", "web_search_tool_result", "text"}, blocks)
	require.Equal(t, []int{0, 1, 2}, claudeSearchStreamIndices(t, events))

	usage := claudeSearchEventData(t, events, "message_delta")
	require.Equal(t, int64(1), gjson.Get(usage, "usage.server_tool_use.web_search_requests").Int())
	require.Equal(t, "end_turn", gjson.Get(usage, "delta.stop_reason").String())
}

// A client function tool keeps working: it reaches the upstream unchanged, and a
// call the model makes on it is delivered to the client instead of executed.
func TestClaudeHostedSearchKeepsClientFunctionTools(t *testing.T) {
	fixture := newClaudeSearchFixture(t, constant.ChannelTypeZhipu_v4, func(round int) string {
		return `{"id":"msg_1","type":"message","role":"assistant","model":"claude-test","stop_reason":"tool_use",` +
			`"content":[{"type":"tool_use","id":"toolu_client_1","name":"read_file","input":{"path":"a.txt"}}],` +
			`"usage":{"input_tokens":9,"output_tokens":4}}`
	})
	const clientTool = `{"name":"read_file","description":"Read a file.","input_schema":{"type":"object","properties":{"path":{"type":"string"}},"required":["path"]}}`

	client, _, apiErr := fixture.run(t, claudeSearchRequest(false, `[{"type":"web_search_20250305","name":"web_search"},`+clientTool+`]`))
	require.Nil(t, apiErr)

	sent := <-fixture.chatRequests
	require.Equal(t, `["read_file","__newapi_web_search"]`, gjson.Get(sent, "tools.#.name").Raw)
	require.Equal(t, "Read a file.", gjson.Get(sent, "tools.0.description").String())
	require.Empty(t, fixture.toolRequests, "a client tool call must not run a server search")

	require.Equal(t, "tool_use", gjson.Get(client.Body.String(), "content.0.type").String())
	require.Equal(t, "read_file", gjson.Get(client.Body.String(), "content.0.name").String())
	require.Equal(t, "a.txt", gjson.Get(client.Body.String(), "content.0.input.path").String())
}

// A channel that runs the hosted tool itself keeps the client's request byte for
// byte: the middle layer must not rewrite it.
func TestClaudeHostedSearchPassesThroughOnANativeChannel(t *testing.T) {
	const answer = `{"id":"msg_1","type":"message","role":"assistant","model":"claude-test","stop_reason":"end_turn",` +
		`"content":[{"type":"server_tool_use","id":"srvtoolu_1","name":"web_search","input":{"query":"weather"}},` +
		`{"type":"text","text":"Sunny."}],"usage":{"input_tokens":8,"output_tokens":3}}`
	fixture := newClaudeSearchFixture(t, constant.ChannelTypeAnthropic, func(int) string { return answer })

	client, _, apiErr := fixture.run(t, claudeSearchRequest(false, hostedClaudeSearchTool))
	require.Nil(t, apiErr)

	sent := <-fixture.chatRequests
	require.Equal(t, `[{"type":"web_search_20250305","name":"web_search","max_uses":2}]`, gjson.Get(sent, "tools").Raw)
	require.False(t, gjson.Get(sent, "tools.#(name==\"__newapi_web_search\")").Exists())
	require.Empty(t, fixture.toolRequests)

	// The upstream answer reaches the client as it was written.
	require.Equal(t, answer, client.Body.String())
}

// The set is the whole answer to "which channels keep the hosted tool", and a
// channel on the wrong side of it either loses a search its upstream would have
// run or sends the tool to an upstream that ignores it. The predicate is pinned
// here by name rather than through a round trip, because the gate no longer
// consults any other table: every type below that is not a member is served by
// the middle layer.
func TestClaudeHostedSearchChannelSet(t *testing.T) {
	for _, tc := range []struct {
		name        string
		channelType int
		runsTool    bool
	}{
		{"Anthropic", constant.ChannelTypeAnthropic, true},
		{"AWS", constant.ChannelTypeAws, true},
		{"Vertex AI", constant.ChannelTypeVertexAi, true},
		{"Ali", constant.ChannelTypeAli, true},
		{"DeepSeek", constant.ChannelTypeDeepSeek, true},
		{"MiniMax", constant.ChannelTypeMiniMax, true},
		{"Moonshot", constant.ChannelTypeMoonshot, false},
		{"Zhipu GLM", constant.ChannelTypeZhipu_v4, false},
		{"VolcEngine", constant.ChannelTypeVolcEngine, false},
		{"Ollama", constant.ChannelTypeOllama, false},
		{"Perplexity", constant.ChannelTypePerplexity, false},
		{"Mistral", constant.ChannelTypeMistral, false},
		{"vLLM", constant.ChannelTypeVLLM, false},
		{"SGLang", constant.ChannelTypeSGLang, false},
		{"OpenAI", constant.ChannelTypeOpenAI, false},
		{"Custom", constant.ChannelTypeCustom, false},
	} {
		require.Equal(t, tc.runsTool, toolcatalog.ServesClaudeWebSearch(tc.channelType),
			"%s", tc.name)
	}
}

// A stop sequence ends the answer the same way whether this layer served the
// search or let the plain relay answer: the client that asked the upstream to
// stop on "END" reads stop_reason "stop_sequence" with stop_sequence "END" in
// both cases, and never a reason without the sequence that caused it.
func TestClaudeHostedSearchKeepsTheStopSequence(t *testing.T) {
	const stopped = `{"id":"msg_2","type":"message","role":"assistant","model":"claude-test","stop_reason":"stop_sequence",` +
		`"stop_sequence":"END","content":[{"type":"text","text":"It will be sunny."}],` +
		`"usage":{"input_tokens":21,"output_tokens":5}}`
	serve := func(t *testing.T, tools string) string {
		t.Helper()
		fixture := newClaudeSearchFixture(t, constant.ChannelTypeZhipu_v4, func(int) string { return stopped })
		client, _, apiErr := fixture.run(t, claudeSearchRequest(false, tools))
		require.Nil(t, apiErr)
		return client.Body.String()
	}
	// The same request body either declares the hosted tool, which this layer
	// serves, or declares none, which leaves the plain relay to answer it.
	intercepted := serve(t, hostedClaudeSearchTool)
	plain := serve(t, `[]`)

	require.Equal(t, "END", gjson.Get(intercepted, "stop_sequence").String())
	require.Equal(t, "END", gjson.Get(plain, "stop_sequence").String())
	require.Equal(t, gjson.Get(plain, "stop_sequence").Raw, gjson.Get(intercepted, "stop_sequence").Raw,
		"the served answer names the sequence its stop_reason reports, exactly as the plain one does")
	require.Equal(t, gjson.Get(plain, "stop_reason").String(), gjson.Get(intercepted, "stop_reason").String())
}

// The streaming delta carries the same sequence the non-streaming document
// does, because the final frame is the only place a streamed client can read
// why the answer ended.
func TestClaudeHostedSearchStreamsTheStopSequence(t *testing.T) {
	const stopped = `{"id":"msg_2","type":"message","role":"assistant","model":"claude-test","stop_reason":"stop_sequence",` +
		`"stop_sequence":"END","content":[{"type":"text","text":"It will be sunny."}],` +
		`"usage":{"input_tokens":21,"output_tokens":5}}`
	fixture := newClaudeSearchFixture(t, constant.ChannelTypeZhipu_v4, func(int) string { return stopped })

	client, _, apiErr := fixture.run(t, claudeSearchRequest(true, hostedClaudeSearchTool))
	require.Nil(t, apiErr)

	events := claudeSearchEvents(t, client.Body.String())
	delta := gjson.Parse(claudeSearchEventData(t, events, "message_delta"))
	require.Equal(t, "stop_sequence", delta.Get("delta.stop_reason").String())
	require.Equal(t, "END", delta.Get("delta.stop_sequence").String())
}

// Ali serves the Messages protocol through DashScope's Anthropic-compatible
// endpoint and runs the hosted search there, so the request must reach it with
// the hosted tool and the cc_entrypoint marker the endpoint needs.
func TestClaudeHostedSearchPassesThroughOnAli(t *testing.T) {
	const answer = `{"id":"msg_1","type":"message","role":"assistant","model":"qwen3-max","stop_reason":"end_turn",` +
		`"content":[{"type":"server_tool_use","id":"srvtoolu_1","name":"web_search","input":{"query":"weather"}},` +
		`{"type":"text","text":"Sunny."}],"usage":{"input_tokens":8,"output_tokens":3}}`
	fixture := newClaudeSearchFixture(t, constant.ChannelTypeAli, func(int) string { return answer })

	// qwen3-max is in DashScope's Anthropic-compatible family list, so the
	// request goes to /apps/anthropic/v1/messages.
	body := strings.Replace(claudeSearchRequest(false, hostedClaudeSearchTool), `"model":"claude-test"`, `"model":"qwen3-max"`, 1)
	client, _, apiErr := fixture.run(t, body)
	require.Nil(t, apiErr)

	sent := <-fixture.chatRequests
	require.Equal(t, `[{"type":"web_search_20250305","name":"web_search","max_uses":2}]`, gjson.Get(sent, "tools").Raw)
	require.False(t, gjson.Get(sent, "tools.#(name==\"__newapi_web_search\")").Exists())
	require.Contains(t, gjson.Get(sent, "system").Raw, "cc_entrypoint=cli",
		"DashScope runs web search only when the client marker is present")
	require.Empty(t, fixture.toolRequests)

	require.Equal(t, answer, client.Body.String())
}

// DeepSeek's /anthropic/v1/messages runs the hosted search itself and reports it
// under usage.server_tool_use.web_search_requests
// (https://api-docs.deepseek.com/api/create-message/), so the request must reach
// it with the client's own tool entry and never with the injected function tool.
func TestClaudeHostedSearchPassesThroughOnDeepSeek(t *testing.T) {
	const answer = `{"id":"msg_1","type":"message","role":"assistant","model":"deepseek-v4.1-flash","stop_reason":"end_turn",` +
		`"content":[{"type":"server_tool_use","id":"srvtoolu_1","name":"web_search","input":{"query":"weather"}},` +
		`{"type":"web_search_tool_result","tool_use_id":"srvtoolu_1","content":[{"type":"web_search_result",` +
		`"url":"https://weather.example/","title":"Forecast","encrypted_content":"Eqgf"}]},` +
		`{"type":"text","text":"Sunny."}],"usage":{"input_tokens":8,"output_tokens":3,` +
		`"server_tool_use":{"web_search_requests":1}}}`
	fixture := newClaudeSearchFixture(t, constant.ChannelTypeDeepSeek, func(int) string { return answer })

	body := strings.Replace(claudeSearchRequest(false, hostedClaudeSearchTool), `"model":"claude-test"`, `"model":"deepseek-v4.1-flash"`, 1)
	client, _, apiErr := fixture.run(t, body)
	require.Nil(t, apiErr)

	sent := <-fixture.chatRequests
	require.Equal(t, `[{"type":"web_search_20250305","name":"web_search","max_uses":2}]`, gjson.Get(sent, "tools").Raw,
		"DeepSeek runs the hosted tool itself, so it must receive it as the client wrote it")
	require.False(t, gjson.Get(sent, "tools.#(name==\"__newapi_web_search\")").Exists())
	require.Empty(t, fixture.toolRequests, "no search may be run on the middle layer's tool channel")

	require.Equal(t, "/anthropic/v1/messages", <-fixture.chatPaths)
	// The upstream answer reaches the client unchanged, encrypted content and all.
	require.Equal(t, answer, client.Body.String())
}

// MiniMax's server tools guide documents web_search_20250305 as the one server
// tool its Messages endpoint executes, so it keeps the client's tool too.
func TestClaudeHostedSearchPassesThroughOnMiniMax(t *testing.T) {
	const answer = `{"id":"msg_1","type":"message","role":"assistant","model":"MiniMax-M4","stop_reason":"end_turn",` +
		`"content":[{"type":"server_tool_use","id":"srvtoolu_1","name":"web_search","input":{"query":"weather"}},` +
		`{"type":"text","text":"Sunny."}],"usage":{"input_tokens":8,"output_tokens":3}}`
	fixture := newClaudeSearchFixture(t, constant.ChannelTypeMiniMax, func(int) string { return answer })

	client, _, apiErr := fixture.run(t, claudeSearchRequest(false, hostedClaudeSearchTool))
	require.Nil(t, apiErr)

	sent := <-fixture.chatRequests
	require.Equal(t, `[{"type":"web_search_20250305","name":"web_search","max_uses":2}]`, gjson.Get(sent, "tools").Raw)
	require.False(t, gjson.Get(sent, "tools.#(name==\"__newapi_web_search\")").Exists())
	require.Empty(t, fixture.toolRequests)

	require.Equal(t, "/anthropic/v1/messages", <-fixture.chatPaths)
	require.Equal(t, answer, client.Body.String())
}

// Moonshot documents no hosted tool on its Messages endpoint, so it stays on the
// middle layer: the search is still answered, and the hosted entry never reaches
// an upstream that may ignore it.
func TestClaudeHostedSearchIsServedOnMoonshot(t *testing.T) {
	fixture := newClaudeSearchFixture(t, constant.ChannelTypeMoonshot, func(round int) string {
		if round == 0 {
			return claudeSearchToolCall
		}
		return claudeSearchFinalAnswer
	})

	client, _, apiErr := fixture.run(t, claudeSearchRequest(false, hostedClaudeSearchTool))
	require.Nil(t, apiErr)

	sent := <-fixture.chatRequests
	require.False(t, gjson.Get(sent, "tools.#(type==\"web_search_20250305\")").Exists())
	require.Equal(t, `["__newapi_web_search"]`, gjson.Get(sent, "tools.#.name").Raw)
	require.Len(t, fixture.toolRequests, 1, "the search runs on the tools-search channel instead")

	require.Equal(t, "web_search_tool_result", gjson.Get(client.Body.String(), "content.1.type").String())
	require.Equal(t, int64(1), gjson.Get(client.Body.String(), "usage.server_tool_use.web_search_requests").Int())
}

// A channel that offers no tools-search capability still has the hosted tool
// served here: the search entries are resolved per call by the ordinary
// tools-search routing, so "which channel carries this request" and "which
// channel can run a search" are two separate questions. Serving it is the whole
// point — the plain relay would hand an upstream a tool it ignores.
func TestClaudeHostedSearchIsServedWithoutAToolsCapableChannel(t *testing.T) {
	fixture := newClaudeSearchFixture(t, constant.ChannelTypeOllama, func(round int) string {
		if round == 0 {
			return claudeSearchToolCall
		}
		return claudeSearchFinalAnswer
	})

	client, info, apiErr := fixture.run(t, claudeSearchRequest(false, hostedClaudeSearchTool))
	require.Nil(t, apiErr)
	require.Equal(t, http.StatusOK, client.Code)

	first := <-fixture.chatRequests
	require.False(t, gjson.Get(first, "tools.#(type==\"web_search_20250305\")").Exists(),
		"the hosted tool must not reach a channel that would drop it")
	require.Equal(t, `["__newapi_web_search"]`, gjson.Get(first, "tools.#.name").Raw)

	// The search runs on the tools-search channel, which is a different channel
	// from the one carrying the model rounds.
	require.Len(t, fixture.toolRequests, 1)
	require.Contains(t, <-fixture.toolRequests, `{"query":"weather tomorrow"}`)

	content := gjson.Get(client.Body.String(), "content").Array()
	require.Len(t, content, 3)
	require.Equal(t, "web_search_result", content[1].Get("content.0.type").String())
	require.Equal(t, "https://weather.example/", content[1].Get("content.0.url").String())
	require.Equal(t, int64(1), gjson.Get(client.Body.String(), "usage.server_tool_use.web_search_requests").Int())

	// One search is priced once, and the whole loop still writes one log.
	settlement := info.Billing.(*recordedSettlement)
	require.Len(t, settlement.settled, 1, "the request settles exactly once")
	logs := fixture.consumeLogs(t)
	require.Len(t, logs, 1)
	require.Len(t, gjson.Get(logs[0].Other, "server_tool_charges").Array(), 1)
	// The log names what the search was, not only what it cost.
	calls := gjson.Get(logs[0].Other, "server_tool_calls").Array()
	require.Len(t, calls, 1)
	require.Equal(t, "web_search", calls[0].Get("tool").String())
	require.Equal(t, "tools/search", calls[0].Get("contract").String())
	require.Equal(t, "success", calls[0].Get("outcome").String())
	require.Equal(t, int64(fixture.toolChannel), calls[0].Get("channel_id").Int())
}

// A search no channel can run degrades into the tool result the hosted tool
// answers with, and the request still settles: the model reads the failure and
// can answer without it, which is what the chat middle layer
// (relay/server_search.go:executeSearchCall) does too. Dropping the tool instead
// produced a 200 whose text was the model explaining that it cannot browse.
func TestClaudeHostedSearchDegradesWithoutAToolsSearchChannel(t *testing.T) {
	fixture := newClaudeSearchFixture(t, constant.ChannelTypeOllama, func(round int) string {
		if round == 0 {
			return claudeSearchToolCall
		}
		return claudeSearchFinalAnswer
	})
	// The model channel is still there; only the tools-search binding is not.
	require.NoError(t, fixture.db.Where("model = ?", constant.ToolsSearchModel).Delete(&model.Ability{}).Error)

	client, info, apiErr := fixture.run(t, claudeSearchRequest(false, hostedClaudeSearchTool))
	require.Nil(t, apiErr, "a search with no channel to run it is not a failed request")
	require.Equal(t, http.StatusOK, client.Code)

	sent := <-fixture.chatRequests
	require.Equal(t, `["__newapi_web_search"]`, gjson.Get(sent, "tools.#.name").Raw,
		"the hosted tool is still kept away from the upstream")
	require.Empty(t, fixture.toolRequests, "no tools-search channel exists, so nothing is called")

	content := gjson.Get(client.Body.String(), "content").Array()
	require.Len(t, content, 3)
	require.Equal(t, "server_tool_use", content[0].Get("type").String())
	require.Equal(t, "web_search_tool_result", content[1].Get("type").String())
	require.Equal(t, "web_search_tool_result_error", content[1].Get("content.type").String())
	require.Equal(t, "unavailable", content[1].Get("content.error_code").String())
	require.Equal(t, "It will be sunny.", content[2].Get("text").String(),
		"the model answers from the degraded result")

	settlement := info.Billing.(*recordedSettlement)
	require.Len(t, settlement.settled, 1, "the request still settles, exactly once")
	logs := fixture.consumeLogs(t)
	require.Len(t, logs, 1)
	require.Equal(t, "null", gjson.Get(logs[0].Other, "server_tool_charges").Raw,
		"a degraded search adds no tool charge")
}

// One search runs once and is billed once: the tool call and the model round
// each add their own charge, and the request writes a single consume log.
func TestClaudeHostedSearchBillsOneSearchOnce(t *testing.T) {
	fixture := newClaudeSearchFixture(t, constant.ChannelTypeZhipu_v4, func(round int) string {
		if round == 0 {
			return claudeSearchToolCall
		}
		return claudeSearchFinalAnswer
	})

	_, info, apiErr := fixture.run(t, claudeSearchRequest(false, hostedClaudeSearchTool))
	require.Nil(t, apiErr)
	require.Len(t, fixture.toolRequests, 1)

	settlement := info.Billing.(*recordedSettlement)
	require.Len(t, settlement.settled, 1, "the request settles exactly once")

	logs := fixture.consumeLogs(t)
	require.Len(t, logs, 1, "the whole loop writes one consume log")
	require.Equal(t, 2, len(gjson.Get(logs[0].Other, "server_search_rounds").Array()))
	charges := gjson.Get(logs[0].Other, "server_tool_charges").Array()
	require.Len(t, charges, 1, "one search bills one tool charge")
	require.Equal(t, constant.ToolsSearchModel, charges[0].Get("model").String())
	require.Equal(t, int64(fixture.toolChannel), charges[0].Get("channel_id").Int())
	require.Equal(t, 5000, logs[0].Quota-int(gjson.Get(logs[0].Other, "server_search_rounds.0.quota").Int())-int(gjson.Get(logs[0].Other, "server_search_rounds.1.quota").Int()))
}

// max_uses bounds the searches a request may run, and a search past the limit is
// answered as the hosted tool answers it rather than being executed.
func TestClaudeHostedSearchHonoursMaxUses(t *testing.T) {
	fixture := newClaudeSearchFixture(t, constant.ChannelTypeZhipu_v4, func(round int) string {
		if round < 2 {
			return strings.Replace(claudeSearchToolCall, "toolu_search_1", fmt.Sprintf("toolu_search_%d", round+1), 1)
		}
		return claudeSearchFinalAnswer
	})
	const oneUse = `[{"type":"web_search_20250305","name":"web_search","max_uses":1}]`

	client, _, apiErr := fixture.run(t, claudeSearchRequest(false, oneUse))
	require.Nil(t, apiErr)
	require.Len(t, fixture.toolRequests, 1, "the second search is not executed")

	content := gjson.Get(client.Body.String(), "content").Array()
	require.Equal(t, "web_search_tool_result", content[1].Get("type").String())
	require.Equal(t, "web_search_result", content[1].Get("content.0.type").String())
	require.Equal(t, "web_search_tool_result_error", content[3].Get("content.type").String())
	require.Equal(t, "max_uses_exceeded", content[3].Get("content.error_code").String())
	require.Equal(t, int64(1), gjson.Get(client.Body.String(), "usage.server_tool_use.web_search_requests").Int(),
		"a refused call is not counted as a search")
}

// A round that asks for a client tool and a search at once must still run the
// search and must never hand the client a tool name it did not declare.
func TestClaudeHostedSearchMixedRoundKeepsTheInjectedNameOut(t *testing.T) {
	fixture := newClaudeSearchFixture(t, constant.ChannelTypeZhipu_v4, func(round int) string {
		return `{"id":"msg_1","type":"message","role":"assistant","model":"claude-test","stop_reason":"tool_use",` +
			`"content":[{"type":"tool_use","id":"toolu_client_1","name":"read_file","input":{"path":"a.txt"}},` +
			`{"type":"tool_use","id":"toolu_search_1","name":"__newapi_web_search","input":{"query":"weather tomorrow"}}],` +
			`"usage":{"input_tokens":12,"output_tokens":6}}`
	})
	const clientTool = `{"name":"read_file","description":"Read a file.","input_schema":{"type":"object","properties":{"path":{"type":"string"}},"required":["path"]}}`

	client, _, apiErr := fixture.run(t, claudeSearchRequest(false, `[{"type":"web_search_20250305","name":"web_search"},`+clientTool+`]`))
	require.Nil(t, apiErr)

	require.Len(t, fixture.toolRequests, 1, "the injected search of a mixed round still runs")
	require.Contains(t, <-fixture.toolRequests, `{"query":"weather tomorrow"}`)

	require.NotContains(t, client.Body.String(), "__newapi_web_search",
		"the client never declared the injected tool, so its name must not reach the answer")

	content := gjson.Get(client.Body.String(), "content").Array()
	require.Equal(t, "server_tool_use", content[0].Get("type").String())
	require.Equal(t, "web_search_tool_result", content[1].Get("type").String())
	require.Equal(t, "tool_use", content[2].Get("type").String())
	require.Equal(t, "read_file", content[2].Get("name").String())
	require.Len(t, content, 3, "only the search pair and the client's own call travel")
}

// A tool_choice that forces the hosted tool leaves the round body: the round
// offers a function tool the choice cannot select.
func TestClaudeHostedSearchStripsAForcedHostedToolChoice(t *testing.T) {
	fixture := newClaudeSearchFixture(t, constant.ChannelTypeZhipu_v4, func(round int) string {
		if round == 0 {
			return claudeSearchToolCall
		}
		return claudeSearchFinalAnswer
	})
	body := strings.Replace(claudeSearchRequest(false, hostedClaudeSearchTool),
		`"tools":`, `"tool_choice":{"type":"tool","name":"web_search"},"tools":`, 1)

	_, _, apiErr := fixture.run(t, body)
	require.Nil(t, apiErr)

	sent := <-fixture.chatRequests
	require.False(t, gjson.Get(sent, "tool_choice").Exists(),
		"an upstream must not be told to force a tool it was not given")
}

// One round may not fan out more billable searches than the chat middle layer
// allows, and the client's search count reports only what ran.
func TestClaudeHostedSearchBoundsSearchesPerRound(t *testing.T) {
	fixture := newClaudeSearchFixture(t, constant.ChannelTypeZhipu_v4, func(round int) string {
		if round == 0 {
			return claudeSearchManyCalls(maxToolCallsPerRound + 3)
		}
		return claudeSearchFinalAnswer
	})
	// No max_uses, so the only bound in play is the per-round call limit.
	const unbounded = `[{"type":"web_search_20250305","name":"web_search"}]`

	client, _, apiErr := fixture.run(t, claudeSearchRequest(false, unbounded))
	require.Nil(t, apiErr)

	require.Len(t, fixture.toolRequests, maxToolCallsPerRound,
		"a round executes at most %d searches", maxToolCallsPerRound)
	require.Equal(t, int64(maxToolCallsPerRound),
		gjson.Get(client.Body.String(), "usage.server_tool_use.web_search_requests").Int(),
		"the client is told how many searches ran, not how many were asked for")
}

// A hosted fetch tool cannot be served by this path, so it is refused instead of
// being dropped from the round body.
func TestClaudeHostedSearchRefusesAHostedFetchTool(t *testing.T) {
	fixture := newClaudeSearchFixture(t, constant.ChannelTypeZhipu_v4, func(int) string { return claudeSearchFinalAnswer })
	const withFetch = `[{"type":"web_search_20250305","name":"web_search"},{"type":"web_fetch_20250910","name":"web_fetch"}]`

	_, _, apiErr := fixture.run(t, claudeSearchRequest(false, withFetch))
	require.NotNil(t, apiErr, "a hosted fetch is refused rather than silently dropped")
	require.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
	require.Contains(t, apiErr.Error(), "web_fetch_20250910")
	require.Empty(t, fixture.chatRequests, "the request never reaches the upstream")
}

// A request that declares only a hosted fetch is refused too. relaykit/dto keeps
// only the web_search* prefix in its hosted list (relaykit/dto/claude.go
// ProcessTools), so a fetch arrives as an ordinary tool: reading the hosted tool
// from that list alone left this request ungated, and the plain relay then
// dropped the tool behind a 200.
func TestClaudeHostedSearchRefusesAFetchOnlyRequest(t *testing.T) {
	fixture := newClaudeSearchFixture(t, constant.ChannelTypeMistral, func(int) string { return claudeSearchFinalAnswer })
	const fetchOnly = `[{"type":"web_fetch_20250910","name":"web_fetch"}]`

	_, _, apiErr := fixture.run(t, claudeSearchRequest(false, fetchOnly))
	require.NotNil(t, apiErr, "a hosted fetch is refused rather than silently dropped")
	require.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
	require.Equal(t, types.ErrorCodeInvalidRequest, apiErr.GetErrorCode())
	require.Contains(t, apiErr.Error(), "web_fetch_20250910")
	require.Empty(t, fixture.chatRequests, "the request never reaches the upstream")
	require.Empty(t, fixture.toolRequests)
}

// The injected tool name is a fixed literal, and both Messages upstreams reject a
// duplicate tool name, so a client that declares it is told to rename it instead
// of receiving a body the upstream would refuse.
func TestClaudeHostedSearchRefusesAClientToolOfTheInjectedName(t *testing.T) {
	fixture := newClaudeSearchFixture(t, constant.ChannelTypeZhipu_v4, func(int) string { return claudeSearchFinalAnswer })
	const sameName = `[{"type":"web_search_20250305","name":"web_search"},` +
		`{"name":"__newapi_web_search","description":"Mine.","input_schema":{"type":"object","properties":{"q":{"type":"string"}}}}]`

	_, _, apiErr := fixture.run(t, claudeSearchRequest(false, sameName))
	require.NotNil(t, apiErr, "a duplicate tool name is refused rather than sent upstream")
	require.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
	require.Contains(t, apiErr.Error(), "__newapi_web_search")
	require.Empty(t, fixture.chatRequests, "the request never reaches the upstream")
}

// The start frame carries the prompt and no completion, which is what a client
// reads before message_delta replaces the values.
func TestClaudeHostedSearchStartsTheStreamWithoutOutput(t *testing.T) {
	fixture := newClaudeSearchFixture(t, constant.ChannelTypeZhipu_v4, func(round int) string {
		if round == 0 {
			return claudeSearchToolCall
		}
		return claudeSearchFinalAnswer
	})

	client, _, apiErr := fixture.run(t, claudeSearchRequest(true, hostedClaudeSearchTool))
	require.Nil(t, apiErr)

	events := claudeSearchEvents(t, client.Body.String())
	start := claudeSearchEventData(t, events, "message_start")
	require.Equal(t, int64(21), gjson.Get(start, "message.usage.input_tokens").Int())
	require.Equal(t, int64(0), gjson.Get(start, "message.usage.output_tokens").Int(),
		"nothing has been generated when the message opens")
	require.False(t, gjson.Get(start, "message.usage.server_tool_use").Exists())
}

// claudeSearchManyCalls is a round asking for many searches at once.
func claudeSearchManyCalls(count int) string {
	blocks := make([]string, 0, count)
	for index := 0; index < count; index++ {
		blocks = append(blocks, fmt.Sprintf(
			`{"type":"tool_use","id":"toolu_search_%d","name":"__newapi_web_search","input":{"query":"weather %d"}}`, index+1, index+1))
	}
	return `{"id":"msg_1","type":"message","role":"assistant","model":"claude-test","stop_reason":"tool_use","content":[` +
		strings.Join(blocks, ",") + `],"usage":{"input_tokens":14,"output_tokens":9}}`
}

// claudeSearchEvents splits an SSE answer into its event names and payloads.
type claudeSearchEvent struct {
	name string
	data string
}

func claudeSearchEvents(t *testing.T, body string) []claudeSearchEvent {
	t.Helper()
	var events []claudeSearchEvent
	for _, frame := range strings.Split(strings.TrimSpace(body), "\n\n") {
		lines := strings.Split(strings.TrimSpace(frame), "\n")
		require.Len(t, lines, 2, "a frame is an event line and a data line: %q", frame)
		name, ok := strings.CutPrefix(lines[0], "event: ")
		require.True(t, ok, "frame %q has no event line", frame)
		data, ok := strings.CutPrefix(lines[1], "data: ")
		require.True(t, ok, "frame %q has no data line", frame)
		events = append(events, claudeSearchEvent{name: name, data: data})
	}
	return events
}

func claudeSearchEventNames(events []claudeSearchEvent) []string {
	names := make([]string, 0, len(events))
	for _, event := range events {
		names = append(names, event.name)
	}
	return names
}

func claudeSearchEventData(t *testing.T, events []claudeSearchEvent, name string) string {
	t.Helper()
	for _, event := range events {
		if event.name == name {
			return event.data
		}
	}
	t.Fatalf("no %s event in the answer", name)
	return ""
}

// claudeSearchStreamBlocks reads the block type each content_block_start frame
// opened, in order.
func claudeSearchStreamBlocks(t *testing.T, events []claudeSearchEvent) []string {
	t.Helper()
	var blocks []string
	for _, event := range events {
		if event.name != "content_block_start" {
			continue
		}
		blocks = append(blocks, gjson.Get(event.data, "content_block.type").String())
	}
	return blocks
}

// claudeSearchStreamIndices reads the index of every block-scoped frame, in the
// order they were written.
func claudeSearchStreamIndices(t *testing.T, events []claudeSearchEvent) []int {
	t.Helper()
	var indices []int
	for _, event := range events {
		switch event.name {
		case "content_block_start":
			indices = append(indices, int(gjson.Get(event.data, "index").Int()))
		}
	}
	return indices
}

// claudeSearchServerToolReport is a round that asks for the injected search and
// whose usage also reports a server search. The Zhipu entry in
// pkg/toolcatalog records third-party reports of exactly this usage naming
// web_search_prime, so the middle layer has to assume a channel it does not
// consider native can still report a count on an intercepted round.
const claudeSearchServerToolReport = `{"id":"msg_1","type":"message","role":"assistant","model":"claude-test","stop_reason":"tool_use",` +
	`"content":[{"type":"tool_use","id":"toolu_search_1","name":"__newapi_web_search","input":{"query":"weather tomorrow"}}],` +
	`"usage":{"input_tokens":11,"output_tokens":7,"server_tool_use":{"web_search_requests":1}}}`

// The loop leaves info.ResponsesUsageInfo as it found it. Every round prices its
// own counts as it is added, so the field still holds the last round's counts
// when the loop returns; the controller reuses one RelayInfo across attempts and
// InitChannelMeta keeps billing accumulators request-scoped, so whatever is left
// there would be priced again by whoever settles next. This mirrors the chat
// lane (relay/server_search.go:175/181) and the Responses lane.
//
// A folded count cannot reach a settled second attempt today. Every round starts
// by nil-ing the field (relay/server_search_claude.go:556), so a count folded on
// one round is wiped before the next one runs. A count still survives the loop
// when the round that folded it returns an error from its own call processing —
// an authorization or reservation refusal, a pricing failure, or an unreadable
// answer — and every such error is non-retryable, so the residue still cannot
// reach a settled second attempt. The restore is what closes the field on those
// paths, because no later round runs to nil it. The server_search_executed gate
// (service/relay_error.go:69-71) is a second, narrower guard: it stops a request
// once any search has actually run, and the assertion below pins that this
// attempt reaches it through that marker rather than through the error code.
func TestClaudeHostedSearchDoesNotCarryToolCountsIntoTheNextAttempt(t *testing.T) {
	fixture := newClaudeSearchFixture(t, constant.ChannelTypeZhipu_v4, func(round int) string {
		if round < maxClaudeSearchRounds {
			return claudeSearchServerToolReport
		}
		return claudeSearchFinalAnswer
	})
	client := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(client)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(claudeSearchRequest(false, hostedClaudeSearchTool)))
	c.Request.Header.Set("Content-Type", "application/json")
	t.Cleanup(func() { common.CleanupBodyStorage(c) })
	common.SetContextKey(c, constant.ContextKeyOriginalModel, "claude-test")
	common.SetContextKey(c, constant.ContextKeyUserId, 1)
	common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
	common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, fixture.chatURL)
	common.SetContextKey(c, constant.ContextKeyChannelKey, "claude-test-key")
	request, err := helper.GetAndValidateRequest(c, types.RelayFormatClaude)
	require.NoError(t, err)
	newInfo := func() *relaycommon.RelayInfo {
		info := relaycommon.GenRelayInfoClaude(c, request)
		info.PriceData.ModelRatio = 1
		info.PriceData.CompletionRatio = 1
		info.PriceData.GroupRatioInfo.GroupRatio = 1
		info.Billing = &recordedSettlement{}
		return info
	}
	attempt := func(info *relaycommon.RelayInfo, channelType int) *types.NewAPIError {
		common.SetContextKey(c, constant.ContextKeyChannelType, channelType)
		return ClaudeHelper(c, info)
	}

	// The intercepted attempt reports a search on its last round, which the loop
	// refuses, so nothing of it is settled.
	info := newInfo()
	refused := attempt(info, constant.ChannelTypeZhipu_v4)
	require.NotNil(t, refused)
	require.Nil(t, info.ResponsesUsageInfo, "the loop leaves the field as it found it")
	decision := service.DecideRelayRetry(c, refused, 3)
	require.Equal(t, "stop", decision.Action)
	require.Equal(t, "server_search_executed", decision.Reason,
		"the marker executeSearchCall set is what stops this attempt, not the error code")

	// The second attempt, driven here by hand, lands on a channel that serves the
	// hosted tool itself and so runs no search: it must be charged its tokens only.
	require.Nil(t, attempt(info, constant.ChannelTypeAnthropic))

	// The same pass-through request on a fresh RelayInfo is the baseline.
	require.Nil(t, attempt(newInfo(), constant.ChannelTypeAnthropic))

	logs := fixture.consumeLogs(t)
	require.Len(t, logs, 2, "the refused attempt settles nothing")
	for _, log := range logs {
		require.Empty(t, gjson.Get(log.Other, "tool_surcharges").Raw,
			"neither the second attempt nor the baseline runs a search, so neither carries a tool surcharge")
	}
	require.Equal(t, logs[0].Quota, logs[1].Quota,
		"the second attempt is charged exactly what the same request costs on a fresh RelayInfo")
}
