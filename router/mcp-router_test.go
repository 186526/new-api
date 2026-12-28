package router

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/middleware"
	"github.com/186526/new-api/model"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/service"
	"github.com/186526/new-api/service/mcp"
	"github.com/186526/new-api/setting/config"
	"github.com/186526/new-api/setting/operation_setting"
	"github.com/186526/new-api/setting/system_setting"
	"github.com/186526/new-api/setting/websearch_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestMCPRouter(t *testing.T) {
	setupRelayRouterTestDB(t)
	user := model.User{Username: "mcp-user", Status: common.UserStatusEnabled, Group: "default", Quota: 100}
	require.NoError(t, model.DB.Create(&user).Error)
	token := model.Token{UserId: user.Id, Key: "mcproutertestkey", Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true}
	require.NoError(t, model.DB.Create(&token).Error)

	engine := gin.New()
	SetRelayRouter(engine)
	SetMCPRouter(engine)

	for _, test := range []struct {
		name, method, key, origin string
		status                    int
	}{
		{"GET does not support SSE", http.MethodGet, token.Key, "", http.StatusMethodNotAllowed},
		{"POST requires authentication", http.MethodPost, "", "", http.StatusUnauthorized},
		{"POST rejects foreign origin", http.MethodPost, token.Key, "https://foreign.invalid", http.StatusForbidden},
		{"POST works without any tool channel", http.MethodPost, token.Key, "", http.StatusOK},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequest(test.method, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("Accept", "application/json, text/event-stream")
			if test.key != "" {
				request.Header.Set("Authorization", "Bearer "+test.key)
			}
			if test.origin != "" {
				request.Header.Set("Origin", test.origin)
			}
			response := httptest.NewRecorder()
			engine.ServeHTTP(response, request)
			require.Equal(t, test.status, response.Code, response.Body.String())
			if test.status == http.StatusMethodNotAllowed {
				assert.Equal(t, http.MethodPost, response.Header().Get("Allow"))
			}
		})
	}
}

const mcpTestQuota = 20000

type mcpUpstreamRequest struct {
	path string
	body string
}

// newMCPToolUpstream serves one tool contract and reports every call it sees.
func newMCPToolUpstream(t *testing.T) (*httptest.Server, chan mcpUpstreamRequest) {
	t.Helper()
	upstreamCalls := make(chan mcpUpstreamRequest, 10)
	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		body, _ := io.ReadAll(request.Body)
		upstreamCalls <- mcpUpstreamRequest{path: request.URL.Path, body: string(body)}
		writer.Header().Set("Content-Type", "application/json")
		switch request.URL.Path {
		case "/v1/tools/search":
			switch {
			case strings.Contains(string(body), "mcp-empty"):
				_, _ = io.WriteString(writer, `{"results":[]}`)
			case strings.Contains(string(body), "mcp-error"):
				writer.WriteHeader(http.StatusBadGateway)
				_, _ = io.WriteString(writer, `{"error":{"message":"fixture error"}}`)
			default:
				_, _ = io.WriteString(writer, `{"results":[{"title":"Result","url":"https://example.com/"}]}`)
			}
		case "/v1/tools/fetch":
			if strings.Contains(string(body), "untitled") {
				// A page whose provider named no title is still a page: the answer
				// carries its content and nothing else.
				_, _ = io.WriteString(writer, `{"title":"","content":"abc"}`)
				return
			}
			_, _ = io.WriteString(writer, `{"title":"Example","content":"# Example"}`)
		default:
			http.NotFound(writer, request)
		}
	}))
	t.Cleanup(upstream.Close)
	return upstream, upstreamCalls
}

func insertMCPToolChannel(t *testing.T, upstream *httptest.Server) {
	t.Helper()
	channel := model.Channel{
		Name: "mcp-upstream", Type: constant.ChannelTypeDeepSeek, Key: "fixturekey", BaseURL: &upstream.URL,
		Group: "default", Models: constant.ToolsSearchModel + "," + constant.ToolsFetchModel, Status: common.ChannelStatusEnabled,
	}
	require.NoError(t, channel.Insert())
}

func TestMCPToolCallsChargeAndRefundLikeToolsAPI(t *testing.T) {
	engine, user, token := setupMCPToolGateway(t)
	upstream, upstreamCalls := newMCPToolUpstream(t)
	insertMCPToolChannel(t, upstream)

	for _, test := range []struct {
		name, tool, arguments, path, response string
		charge                                int
		// reason is set for a failure that answers with the machine-readable
		// error document rather than an empty result, which is what 2025-06-18
		// added. An empty search still answers empty content.
		reason bool
	}{
		{"search", "web_search", `{"query":"mcp-search","count":2}`, "/v1/tools/search", `{"results":[{"title":"Result","url":"https://example.com/"}]}`, 5000, false},
		{"fetch", "web_fetch", `{"url":"https://example.com/"}`, "/v1/tools/fetch", `{"title":"Example","content":"# Example"}`, 1000, false},
		{"empty search", "web_search", `{"query":"mcp-empty"}`, "/v1/tools/search", "", 0, false},
		{"upstream failure", "web_search", `{"query":"mcp-error"}`, "/v1/tools/search", "", 0, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			before, err := model.GetUserQuota(user.Id, true)
			require.NoError(t, err)
			response := postMCPTool(engine, token.Key, test.tool, test.arguments)
			require.Equal(t, http.StatusOK, response.Code, response.Body.String())
			select {
			case request := <-upstreamCalls:
				assert.Equal(t, test.path, request.path)
				assert.JSONEq(t, test.arguments, request.body)
			default:
				t.Fatal("no request reached the upstream")
			}
			assert.Empty(t, upstreamCalls, "each MCP invocation may send only one upstream call")
			var payload struct {
				Result mcp.ToolResult `json:"result"`
			}
			require.NoError(t, json.Unmarshal(response.Body.Bytes(), &payload))
			switch {
			case test.response != "":
				assert.False(t, payload.Result.IsError)
				require.Len(t, payload.Result.Content, 1)
				assert.Equal(t, "text", payload.Result.Content[0].Type)
				assert.JSONEq(t, test.response, payload.Result.Content[0].Text)
			case test.reason:
				// A call that could not read its target answers with the code, the
				// message and the target's status, so a client reading results as data
				// tells a missing page from an unreachable host.
				assert.True(t, payload.Result.IsError)
				require.Len(t, payload.Result.Content, 1)
				reason := payload.Result.Content[0].Text
				assert.False(t, gjson.Get(reason, "ok").Bool())
				assert.NotEmpty(t, gjson.Get(reason, "error.code").String())
				assert.NotZero(t, gjson.Get(reason, "error.status_code").Int())
				// The message is the one a client shows its user, so the address the
				// request went to is masked out of it.
				assert.NotContains(t, gjson.Get(reason, "error.message").String(), upstream.URL)
				// The retry option this server sets on a target's own status is the
				// channel retry switch, which says nothing about a client's retry.
				assert.False(t, gjson.Get(reason, "retryable").Exists())
			default:
				assert.True(t, payload.Result.IsError)
				assert.NotNil(t, payload.Result.Content)
				assert.Empty(t, payload.Result.Content)
			}
			pending, finished := model.WaitDetachedQuotaWork(2 * time.Second)
			require.True(t, finished, "%d refunds are still pending", pending)
			quota, err := model.GetUserQuota(user.Id, true)
			require.NoError(t, err)
			assert.Equal(t, before-test.charge, quota)
			var storedToken model.Token
			require.NoError(t, model.DB.First(&storedToken, token.Id).Error)
			assert.Equal(t, quota, storedToken.RemainQuota)
		})
	}
	var consumeCount int64
	require.NoError(t, model.LOG_DB.Model(&model.Log{}).Where("type = ?", model.LogTypeConsume).Count(&consumeCount).Error)
	assert.EqualValues(t, 2, consumeCount, "a billable tools/call settles exactly one consume log")

	// The SQL quota ledger writer is off in this fork, so the refunds are
	// recorded on the tools observation log rather than in receipts.
	var observations []model.Log
	require.NoError(t, model.LOG_DB.Model(&model.Log{}).Where("type = ?", model.LogTypeError).Order("id").Find(&observations).Error)
	require.Len(t, observations, 2)
	for index, outcome := range []string{"empty", "upstream_error"} {
		assert.Equal(t, constant.ToolsSearchModel, observations[index].ModelName)
		assert.Contains(t, observations[index].Other, `"outcome":"`+outcome+`"`)
		assert.Contains(t, observations[index].Other, `"refund":"requested"`)
	}
}

// TestMCPFetchCarriesThePagingFooter covers the line in the server tool's Execute
// that writes a paged answer back onto the result. Every package below the router
// passes with that line's assignment dropped, because the answer the provider sent
// is still a well-formed fetch page: a caller that names max_chars would read the
// whole page with no footer naming the rest, which is the failure paging exists to
// prevent. The MCP tool is the only caller that reaches AuthorizeServerTool and
// Execute, so the pin belongs here.
func TestMCPFetchCarriesThePagingFooter(t *testing.T) {
	engine, _, token := setupMCPToolGateway(t)
	upstream, upstreamCalls := newMCPToolUpstream(t)
	insertMCPToolChannel(t, upstream)

	response := postMCPTool(engine, token.Key, "web_fetch", `{"url":"https://example.com/","max_chars":5}`)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	select {
	case request := <-upstreamCalls:
		assert.Equal(t, "/v1/tools/fetch", request.path)
	default:
		t.Fatal("no request reached the upstream")
	}

	var payload struct {
		Result mcp.ToolResult `json:"result"`
	}
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &payload))
	require.False(t, payload.Result.IsError, "a paged fetch is not an error")
	require.Len(t, payload.Result.Content, 1)
	assert.Contains(t, payload.Result.Content[0].Text, "[TRUNCATED: showing chars 0..5 of ",
		"a paged MCP fetch carries no footer")
}

func TestMCPToolCallAuthorization(t *testing.T) {
	engine, _, token := setupMCPToolGateway(t)
	applyMCPGroupPolicies(t, `{"default":{"tools/search":{"mode":"disabled"}}}`)
	for _, test := range []struct {
		name, tool, args string
		status, code     int
		message          string
	}{
		{"disabled group", "web_search", `{"query":"blocked"}`, http.StatusForbidden, mcp.InvalidRequest, service.WebSearchGroupDisabledMessage},
		{"count exceeds schema", "web_search", `{"query":"blocked","count":21}`, http.StatusOK, mcp.InvalidParams, "Invalid tool name or arguments"},
		{"unknown tool", "missing", `{}`, http.StatusOK, mcp.InvalidParams, "Invalid tool name or arguments"},
	} {
		t.Run(test.name, func(t *testing.T) {
			response := postMCPTool(engine, token.Key, test.tool, test.args)
			require.Equal(t, test.status, response.Code, response.Body.String())
			var payload mcp.Response
			require.NoError(t, json.Unmarshal(response.Body.Bytes(), &payload))
			require.NotNil(t, payload.Error)
			assert.Equal(t, test.code, payload.Error.Code)
			assert.Equal(t, test.message, payload.Error.Message)
		})
	}
	require.NoError(t, model.DB.Model(&token).Updates(map[string]interface{}{
		"model_limits_enabled": true, "model_limits": constant.ToolsSearchModel,
	}).Error)
	response := postMCPTool(engine, token.Key, "web_fetch", `{"url":"https://example.com/"}`)
	assert.Equal(t, http.StatusForbidden, response.Code, response.Body.String())
	assert.Contains(t, response.Body.String(), "token cannot use this tool model")
}

// TestMCPRefusedPreconsumeReportsError covers a wallet that cannot cover the
// tool price. The call never runs, so the client must see a JSON-RPC error
// rather than an empty result that reads as "the search found nothing".
func TestMCPRefusedPreconsumeReportsError(t *testing.T) {
	engine, user, token := setupMCPToolGateway(t)
	upstream, _ := newMCPToolUpstream(t)
	insertMCPToolChannel(t, upstream)
	require.NoError(t, model.DB.Model(&user).Update("quota", 1).Error)

	response := postMCPTool(engine, token.Key, "web_search", `{"query":"no funds"}`)
	assert.Equal(t, http.StatusForbidden, response.Code, response.Body.String())
	var payload mcp.Response
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &payload))
	require.NotNil(t, payload.Error, "a refused pre-consume must be an error, not an empty tool result")
	assert.Equal(t, mcp.InvalidRequest, payload.Error.Code)
	assert.Contains(t, payload.Error.Message, "quota")
	assert.Nil(t, payload.Result)

	var consumeCount int64
	require.NoError(t, model.LOG_DB.Model(&model.Log{}).Where("type = ?", model.LogTypeConsume).Count(&consumeCount).Error)
	assert.Zero(t, consumeCount, "a refused call must not settle")

	// /v1/tools/search writes nothing for the same refusal, because its refund
	// defer registers only after the pre-consume succeeds. The MCP path must
	// agree, or an empty wallet would be filed as a failed search.
	var errorRows int64
	require.NoError(t, model.LOG_DB.Model(&model.Log{}).Where("type = ?", model.LogTypeError).Count(&errorRows).Error)
	assert.Zero(t, errorRows, "a call that never ran must not record a tool execution")
}

// TestMCPToolCallWithoutChannelReportsError covers a deployment with no channel
// serving the tool models. The select error carries the reason, so it must
// reach the client instead of collapsing into an empty result.
func TestMCPToolCallWithoutChannelReportsError(t *testing.T) {
	engine, _, token := setupMCPToolGateway(t)

	response := postMCPTool(engine, token.Key, "web_search", `{"query":"no channel"}`)
	assert.Equal(t, http.StatusServiceUnavailable, response.Code, response.Body.String())
	var payload mcp.Response
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &payload))
	require.NotNil(t, payload.Error, "a missing channel must be an error, not an empty tool result")
	assert.Equal(t, mcp.InternalError, payload.Error.Code)
	assert.NotEmpty(t, payload.Error.Message)
	assert.NotEqual(t, "No available channel", payload.Error.Message, "the message must name the reason, not repeat a fixed phrase")
	assert.Nil(t, payload.Result)
}

// TestMCPOriginAcceptsOwnHost covers a browser client on the deployment's own
// host. ServerAddress is pinned to its default, which never names the test
// hosts, so the pass can only come from comparing against the request host.
func TestMCPOriginAcceptsOwnHost(t *testing.T) {
	t.Setenv("TRUSTED_PROXIES", "192.0.2.1")
	setupRelayRouterTestDB(t)
	previousAddress := system_setting.ServerAddress
	system_setting.ServerAddress = "http://localhost:3000"
	t.Cleanup(func() { system_setting.ServerAddress = previousAddress })
	user := model.User{Username: "mcp-origin-user", Status: common.UserStatusEnabled, Group: "default", Quota: 100}
	require.NoError(t, model.DB.Create(&user).Error)
	token := model.Token{UserId: user.Id, Key: "mcporigintestkey", Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true}
	require.NoError(t, model.DB.Create(&token).Error)
	engine := gin.New()
	SetRelayRouter(engine)
	SetMCPRouter(engine)

	for _, test := range []struct {
		name, target, origin, forwardedProto string
		origins                              []string
		status                               int
	}{
		{"plain request to the same host", "http://gateway.example.com/mcp", "http://gateway.example.com", "", nil, http.StatusOK},
		{"TLS request to the same host", "https://gateway.example.com/mcp", "https://gateway.example.com", "", nil, http.StatusOK},
		// Traefik terminates TLS in front of this deployment, so the process sees
		// plain HTTP while the page's origin is https.
		{"TLS terminated by the proxy", "http://llm.real186526.cn/mcp", "https://llm.real186526.cn", "https", nil, http.StatusOK},
		{"foreign origin", "https://gateway.example.com/mcp", "https://attacker.example.com", "", nil, http.StatusForbidden},
		{"foreign origin on another port", "https://gateway.example.com/mcp", "https://gateway.example.com:8443", "", nil, http.StatusForbidden},
		{"null origin", "https://gateway.example.com/mcp", "null", "", nil, http.StatusForbidden},
		{"comma-joined origin", "https://gateway.example.com/mcp", "https://gateway.example.com,https://attacker.example.com", "", nil, http.StatusForbidden},
		{"two Origin headers", "https://gateway.example.com/mcp", "", "", []string{"https://gateway.example.com", "https://attacker.example.com"}, http.StatusForbidden},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodPost, test.target, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("Authorization", "Bearer "+token.Key)
			if len(test.origins) > 0 {
				for _, origin := range test.origins {
					request.Header.Add("Origin", origin)
				}
			} else {
				request.Header.Set("Origin", test.origin)
			}
			if test.forwardedProto != "" {
				request.Header.Set("X-Forwarded-Proto", test.forwardedProto)
			}
			response := httptest.NewRecorder()
			engine.ServeHTTP(response, request)
			assert.Equal(t, test.status, response.Code, response.Body.String())
		})
	}
}

func TestMCPForwardedProtoRequiresTrustedProxy(t *testing.T) {
	for _, scenario := range []struct {
		name, proxies, remote, proto string
		status                       int
	}{
		{"direct", "none", "127.0.0.1:80", "https", http.StatusForbidden},
		{"trusted", "192.0.2.2", "192.0.2.2:80", "https", http.StatusUnauthorized},
		{"trusted IPv6", "2001:db8::/64", "[2001:db8::1]:80", "https", http.StatusUnauthorized},
		{"untrusted", "192.0.2.2", "192.0.2.3:80", "https", http.StatusForbidden},
		{"ambiguous", "192.0.2.2", "192.0.2.2:80", "https,http", http.StatusForbidden},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			t.Setenv("TRUSTED_PROXIES", scenario.proxies)
			engine := gin.New()
			SetMCPRouter(engine)
			request := httptest.NewRequest(http.MethodPost, "http://gateway.example.net/mcp", nil)
			request.RemoteAddr = scenario.remote
			request.Header.Set("Origin", "https://gateway.example.net")
			request.Header.Set("X-Forwarded-Proto", scenario.proto)
			recorder := httptest.NewRecorder()
			engine.ServeHTTP(recorder, request)
			// Accepted origins reach authentication and get 401 without a token.
			require.Equal(t, scenario.status, recorder.Code)
		})
	}
}

func setupMCPToolGateway(t *testing.T) (*gin.Engine, model.User, model.Token) {
	t.Helper()
	setupRelayRouterTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Channel{}, &model.Log{}, &model.QuotaRefundReceipt{}))
	oldBatch, oldLogging, oldCache := common.BatchUpdateEnabled, common.LogConsumeEnabled, common.MemoryCacheEnabled
	quotaSettings := operation_setting.GetQuotaSetting()
	oldTrust := quotaSettings.TrustQuotaUSD
	common.BatchUpdateEnabled, common.LogConsumeEnabled, common.MemoryCacheEnabled = false, true, false
	quotaSettings.TrustQuotaUSD = 0
	t.Cleanup(func() {
		model.WaitDetachedQuotaWork(2 * time.Second)
		common.BatchUpdateEnabled, common.LogConsumeEnabled, common.MemoryCacheEnabled = oldBatch, oldLogging, oldCache
		quotaSettings.TrustQuotaUSD = oldTrust
	})
	service.InitHttpClient()
	user := model.User{Username: "mcp-tool-user", Status: common.UserStatusEnabled, Group: "default", Quota: mcpTestQuota}
	user.SetSetting(dto.UserSetting{BillingPreference: "wallet_only"})
	require.NoError(t, model.DB.Create(&user).Error)
	token := model.Token{UserId: user.Id, Key: "mcptooltestkey", Status: common.TokenStatusEnabled, ExpiredTime: -1, RemainQuota: mcpTestQuota}
	require.NoError(t, model.DB.Create(&token).Error)
	engine := gin.New()
	engine.Use(middleware.RequestId())
	SetRelayRouter(engine)
	SetMCPRouter(engine)
	return engine, user, token
}

func applyMCPGroupPolicies(t *testing.T, raw string) {
	t.Helper()
	key := websearch_setting.GroupPoliciesOptionKey
	previous := websearch_setting.Get().GroupPolicies
	t.Cleanup(func() {
		require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{key: previous}))
		require.NoError(t, websearch_setting.UpdateAndSync())
	})
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{key: raw}))
	require.NoError(t, websearch_setting.UpdateAndSync())
}

func postMCPTool(engine *gin.Engine, key, name, args string) *httptest.ResponseRecorder {
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + name + `","arguments":` + args + `}}`
	request := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
	request.Header.Set("Authorization", "Bearer "+key)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json, text/event-stream")
	request.Header.Set(mcp.ProtocolVersionHeader, "2025-06-18")
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, request)
	return response
}

// A successful MCP call answers with structured content from 2025-06-18 on: the
// hits of a search and the range of a fetched page, so a client that reads results
// as data does not parse the text. A client on an earlier version reads the text
// alone.
func TestMCPStructuredResultsFollowTheProtocolVersion(t *testing.T) {
	engine, _, token := setupMCPToolGateway(t)
	upstream, upstreamCalls := newMCPToolUpstream(t)
	insertMCPToolChannel(t, upstream)

	call := func(name, arguments, version string) mcp.ToolResult {
		body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + name + `","arguments":` + arguments + `}}`
		request := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
		request.Header.Set("Authorization", "Bearer "+token.Key)
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Accept", "application/json, text/event-stream")
		if version != "" {
			request.Header.Set(mcp.ProtocolVersionHeader, version)
		}
		response := httptest.NewRecorder()
		engine.ServeHTTP(response, request)
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		<-upstreamCalls
		var payload struct {
			Result mcp.ToolResult `json:"result"`
		}
		require.NoError(t, json.Unmarshal(response.Body.Bytes(), &payload))
		return payload.Result
	}

	structured := call("web_search", `{"query":"mcp-structured"}`, "2025-06-18")
	require.False(t, structured.IsError)
	require.NotEmpty(t, structured.StructuredContent)
	assert.Equal(t, "Result", gjson.GetBytes(structured.StructuredContent, "results.0.title").String())
	assert.Equal(t, "https://example.com/", gjson.GetBytes(structured.StructuredContent, "results.0.url").String())

	fetched := call("web_fetch", `{"url":"https://example.com/"}`, "2025-06-18")
	require.False(t, fetched.IsError)
	require.NotEmpty(t, fetched.StructuredContent)
	assert.Equal(t, "https://example.com/", gjson.GetBytes(fetched.StructuredContent, "url").String())
	assert.Equal(t, "Example", gjson.GetBytes(fetched.StructuredContent, "title").String())
	// The page the provider answered is nine characters long, and a caller that
	// reads the result as data needs that length to decide whether to page.
	assert.Equal(t, int64(9), gjson.GetBytes(fetched.StructuredContent, "total_chars").Int())

	older := call("web_search", `{"query":"mcp-structured-older"}`, "2025-03-26")
	require.False(t, older.IsError)
	assert.Empty(t, older.StructuredContent, "an older client receives structured content it did not ask for")

	// A page whose provider named no title is still a page. The schema declares
	// structured content on every success, so the answer carries the length it read
	// instead of leaving the result without one.
	untitled := call("web_fetch", `{"url":"https://example.com/untitled"}`, "2025-06-18")
	require.False(t, untitled.IsError)
	require.NotEmpty(t, untitled.StructuredContent, "a page with no title answered no structured content")
	assert.Equal(t, int64(3), gjson.GetBytes(untitled.StructuredContent, "total_chars").Int())

	// The version a client omits is the earliest this server speaks, so its
	// tools/call reads the same answer it always did.
	unversioned := call("web_search", `{"query":"mcp-structured-unversioned"}`, "")
	require.False(t, unversioned.IsError)
	assert.Empty(t, unversioned.StructuredContent, "a client that named no version received structured content")
}
