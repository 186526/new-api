package router

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/mcp"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/websearch_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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

func TestMCPToolCallsChargeAndRefundLikeToolsAPI(t *testing.T) {
	engine, user, token := setupMCPToolGateway(t)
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
			_, _ = io.WriteString(writer, `{"title":"Example","content":"# Example"}`)
		default:
			http.NotFound(writer, request)
		}
	}))
	t.Cleanup(upstream.Close)
	channel := model.Channel{
		Name: "mcp-upstream", Type: constant.ChannelTypeDeepSeek, Key: "fixturekey", BaseURL: &upstream.URL,
		Group: "default", Models: constant.ToolsSearchModel + "," + constant.ToolsFetchModel, Status: common.ChannelStatusEnabled,
	}
	require.NoError(t, channel.Insert())

	for _, test := range []struct {
		name, tool, arguments, path, response string
		charge                                int
	}{
		{"search", "web_search", `{"query":"mcp-search","count":2}`, "/v1/tools/search", `{"results":[{"title":"Result","url":"https://example.com/"}]}`, 5000},
		{"fetch", "web_fetch", `{"url":"https://example.com/"}`, "/v1/tools/fetch", `{"title":"Example","content":"# Example"}`, 1000},
		{"empty search", "web_search", `{"query":"mcp-empty"}`, "/v1/tools/search", "", 0},
		{"upstream failure", "web_search", `{"query":"mcp-error"}`, "/v1/tools/search", "", 0},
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
			if test.response != "" {
				assert.False(t, payload.Result.IsError)
				require.Len(t, payload.Result.Content, 1)
				assert.Equal(t, "text", payload.Result.Content[0].Type)
				assert.JSONEq(t, test.response, payload.Result.Content[0].Text)
			} else {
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
