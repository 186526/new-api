package controller

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/186526/new-api/middleware"
	"github.com/186526/new-api/relaykit/types"
	"github.com/186526/new-api/service/mcp"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMCPInitialize(t *testing.T) {
	for _, test := range []struct{ requested, want string }{
		{"2025-06-18", "2025-06-18"},
		{"unsupported", "2025-11-25"},
	} {
		t.Run(test.requested, func(t *testing.T) {
			response := mcpPost(`{"jsonrpc":"2.0","id":"init","method":"initialize","params":{"protocolVersion":"`+test.requested+`","capabilities":{},"clientInfo":{"name":"test","version":"1.0"}}}`, "")
			require.Equal(t, http.StatusOK, response.Code, response.Body.String())
			assert.Contains(t, response.Header().Get("Content-Type"), "application/json")
			assert.Equal(t, test.want, response.Header().Get(mcp.ProtocolVersionHeader))
			assert.Empty(t, response.Header().Get("Mcp-Session-Id"))
			var payload struct {
				Version string `json:"jsonrpc"`
				ID      string `json:"id"`
				Result  struct {
					Version      string                         `json:"protocolVersion"`
					Capabilities map[string]json.RawMessage     `json:"capabilities"`
					ServerInfo   struct{ Name, Version string } `json:"serverInfo"`
				} `json:"result"`
			}
			require.NoError(t, json.Unmarshal(response.Body.Bytes(), &payload))
			assert.Equal(t, "2.0", payload.Version)
			assert.Equal(t, "init", payload.ID)
			assert.Equal(t, test.want, payload.Result.Version)
			assert.JSONEq(t, `{}`, string(payload.Result.Capabilities["tools"]))
			assert.NotEmpty(t, payload.Result.ServerInfo.Name)
			assert.NotEmpty(t, payload.Result.ServerInfo.Version)
		})
	}
}

func TestMCPToolsList(t *testing.T) {
	response := mcpPost(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`, "2025-06-18")
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	assert.Equal(t, "2025-06-18", response.Header().Get(mcp.ProtocolVersionHeader))
	var payload struct {
		Result struct {
			Tools []mcp.Tool `json:"tools"`
		} `json:"result"`
	}
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &payload))
	require.Len(t, payload.Result.Tools, 3)
	assert.Equal(t, "web_search", payload.Result.Tools[0].Name)
	assert.JSONEq(t, `{"type":"object","properties":{"query":{"type":"string"},"count":{"type":"integer","minimum":1,"maximum":20}},"required":["query"],"additionalProperties":false}`, string(payload.Result.Tools[0].InputSchema))
	assert.Equal(t, "web_fetch", payload.Result.Tools[1].Name)
	// The schema is the server tool definitions' own document, and the defaults
	// live in the descriptions: the same schema is published to chat upstreams, and
	// a JSON Schema keyword one of them does not know can make it refuse the tool.
	fetchSchema := string(payload.Result.Tools[1].InputSchema)
	assert.Contains(t, fetchSchema, `"include_links":{"type":"boolean","description":"Keep the page's appendix of links. Defaults to false."}`)
	assert.Contains(t, fetchSchema, `"max_chars":{"type":"integer","minimum":1,"maximum":400000,"description":"How many characters the answer holds.`)
	assert.NotContains(t, fetchSchema, `"default"`)
	// 2025-06-18 added output schemas, and a tool that declares one must answer
	// with a value of that shape, so each tool publishes the schema it keeps.
	require.NotEmpty(t, payload.Result.Tools[0].OutputSchema)
	require.NotEmpty(t, payload.Result.Tools[1].OutputSchema)
	assert.Contains(t, string(payload.Result.Tools[1].OutputSchema), `"final_url"`)
}

// A client that named no version, or an older one, reads the tool list it always
// did: an output schema is a 2025-06-18 addition.
func TestMCPToolsListOmitsOutputSchemasBeforeStructuredResults(t *testing.T) {
	response := mcpPost(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`, "")
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	assert.Equal(t, mcp.DefaultProtocolVersion, response.Header().Get(mcp.ProtocolVersionHeader))
	var payload struct {
		Result struct {
			Tools []mcp.Tool `json:"tools"`
		} `json:"result"`
	}
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &payload))
	require.Len(t, payload.Result.Tools, 3)
	for _, tool := range payload.Result.Tools {
		assert.Empty(t, tool.OutputSchema, "%s publishes an output schema to a client on an older version", tool.Name)
	}
}

func TestMCPPingAndNotifications(t *testing.T) {
	ping := mcpPost(`{"jsonrpc":"2.0","id":9007199254740993,"method":"ping"}`, "2025-11-25")
	require.Equal(t, http.StatusOK, ping.Code, ping.Body.String())
	assert.Contains(t, ping.Body.String(), `"id":9007199254740993`)
	assert.Contains(t, ping.Body.String(), `"result":{}`)
	notification := mcpPost(`{"jsonrpc":"2.0","method":"notifications/initialized"}`, "2025-11-25")
	assert.Equal(t, http.StatusAccepted, notification.Code)
	assert.Empty(t, notification.Body.String())
	assert.Equal(t, "2025-11-25", notification.Header().Get(mcp.ProtocolVersionHeader))
}

func TestMCPRequestErrors(t *testing.T) {
	for _, test := range []struct {
		name, body, version string
		status, code        int
	}{
		{"parse error", `{"jsonrpc":`, "", http.StatusBadRequest, mcp.ParseError},
		{"batch not supported", `[{"jsonrpc":"2.0","id":1,"method":"ping"}]`, "", http.StatusBadRequest, mcp.InvalidRequest},
		{"null request ID", `{"jsonrpc":"2.0","id":null,"method":"ping"}`, "", http.StatusBadRequest, mcp.InvalidRequest},
		{"fractional request ID", `{"jsonrpc":"2.0","id":1.5,"method":"ping"}`, "", http.StatusBadRequest, mcp.InvalidRequest},
		{"unknown method", `{"jsonrpc":"2.0","id":1,"method":"unknown"}`, "", http.StatusOK, mcp.MethodNotFound},
		{"unsupported protocol header", `{"jsonrpc":"2.0","id":1,"method":"ping"}`, "unsupported", http.StatusBadRequest, mcp.InvalidRequest},
		{"response and method mixed", `{"jsonrpc":"2.0","id":1,"method":"ping","result":{}}`, "", http.StatusBadRequest, mcp.InvalidRequest},
		{"wrong field case", `{"jsonrpc":"2.0","id":1,"Method":"ping"}`, "", http.StatusBadRequest, mcp.InvalidRequest},
		{"invalid argument type", `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"safeguard_classifier","arguments":[]}}`, "", http.StatusOK, mcp.InvalidParams},
		{"invalid params", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":[]}`, "", http.StatusOK, mcp.InvalidParams},
		{"missing tool name", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"arguments":{}}}`, "", http.StatusOK, mcp.InvalidParams},
	} {
		t.Run(test.name, func(t *testing.T) {
			response := mcpPost(test.body, test.version)
			require.Equal(t, test.status, response.Code, response.Body.String())
			var payload mcp.Response
			require.NoError(t, json.Unmarshal(response.Body.Bytes(), &payload))
			require.NotNil(t, payload.Error)
			assert.Equal(t, test.code, payload.Error.Code)
			assert.Nil(t, payload.Result)
		})
	}
}

func TestMCPToolExecutionResponses(t *testing.T) {
	for _, test := range []struct {
		name          string
		executorError *types.NewAPIError
		status        int
		response      string
	}{
		{"execution failed", nil, http.StatusOK, `{"jsonrpc":"2.0","id":3,"result":{"content":[],"isError":true}}`},
		{"authorization refused", types.NewErrorWithStatusCode(errors.New("denied"), types.ErrorCodeInvalidRequest, http.StatusForbidden), http.StatusForbidden, `{"jsonrpc":"2.0","id":3,"error":{"code":-32600,"message":"denied"}}`},
		{"bad argument body", types.NewErrorWithStatusCode(errors.New("bad"), types.ErrorCodeBadRequestBody, http.StatusBadRequest), http.StatusOK, `{"jsonrpc":"2.0","id":3,"error":{"code":-32602,"message":"Invalid tool name or arguments"}}`},
		{"internal tool failure", types.NewError(errors.New("private implementation detail"), types.ErrorCodeQueryDataError), http.StatusInternalServerError, `{"jsonrpc":"2.0","id":3,"error":{"code":-32603,"message":"Internal error"}}`},
		{"invalid arguments", types.NewErrorWithStatusCode(errors.New("invalid"), types.ErrorCodeInvalidRequest, http.StatusBadRequest), http.StatusOK, `{"jsonrpc":"2.0","id":3,"error":{"code":-32602,"message":"Invalid tool name or arguments"}}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			called := 0
			executor := func(_ *gin.Context, call mcp.ToolCall) (mcp.ToolResult, *types.NewAPIError) {
				called++
				assert.Equal(t, "web_fetch", call.Name)
				assert.JSONEq(t, `{"url":"https://example.com/"}`, string(call.Arguments))
				return mcp.FailedToolResult(), test.executorError
			}
			response := mcpPostWithExecutor(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"web_fetch","arguments":{"url":"https://example.com/"}}}`, "2025-11-25", executor)
			assert.Equal(t, 1, called)
			assert.Equal(t, test.status, response.Code)
			assert.Equal(t, "2025-11-25", response.Header().Get(mcp.ProtocolVersionHeader))
			assert.JSONEq(t, test.response, response.Body.String())
		})
	}
}

func mcpPost(body, version string) *httptest.ResponseRecorder {
	return mcpPostWithExecutor(body, version, mcp.ExecuteTool)
}

func mcpPostWithExecutor(body, version string, executor mcp.ToolExecutor) *httptest.ResponseRecorder {
	engine := gin.New()
	handler := MCPHandler{Execute: executor}
	engine.POST("/mcp", middleware.BodyStorageCleanup(), handler.Handle)
	request := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json, text/event-stream")
	if version != "" {
		request.Header.Set(mcp.ProtocolVersionHeader, version)
	}
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, request)
	return response
}
