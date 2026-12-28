package controller

import (
	"encoding/json"
	"net/http"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/relaykit/types"
	"github.com/186526/new-api/service"
	"github.com/186526/new-api/service/mcp"
	"github.com/gin-gonic/gin"
)

type MCPHandler struct {
	Execute mcp.ToolExecutor
}

func (handler MCPHandler) Handle(c *gin.Context) {
	version := c.GetHeader(mcp.ProtocolVersionHeader)
	c.Header(mcp.ProtocolVersionHeader, mcp.DefaultProtocolVersion)
	if mcp.SupportsProtocolVersion(version) {
		c.Header(mcp.ProtocolVersionHeader, version)
	}
	request, rpcErr, status := readMCPRequest(c)
	if rpcErr != nil {
		c.JSON(status, request.Failure(rpcErr))
		return
	}
	if version != "" && !mcp.SupportsProtocolVersion(version) {
		c.JSON(http.StatusBadRequest, request.Failure(&mcp.Error{Code: mcp.InvalidRequest, Message: "Unsupported MCP protocol version"}))
		return
	}
	if len(request.ID) == 0 {
		c.Status(http.StatusAccepted)
		return
	}
	// The version the request is answered under decides whether a tool publishes
	// an output schema and a result carries structured content: both were added in
	// 2025-06-18, and a client that named an older version reads neither.
	version = mcp.NegotiatedVersion(version)
	status, response := handler.dispatch(c, request, version)
	c.JSON(status, response)
}

func readMCPRequest(c *gin.Context) (mcp.Request, *mcp.Error, int) {
	body, err := common.GetBodyStorage(c)
	if err == nil {
		var data []byte
		data, err = body.Bytes()
		if err == nil {
			request, rpcErr := mcp.ParseRequest(data)
			return request, rpcErr, http.StatusBadRequest
		}
	}
	if common.IsRequestBodyTooLargeError(err) {
		return mcp.Request{}, &mcp.Error{Code: mcp.InvalidRequest, Message: "Request body too large"}, http.StatusRequestEntityTooLarge
	}
	return mcp.Request{}, &mcp.Error{Code: mcp.InternalError, Message: "Cannot read request body"}, http.StatusInternalServerError
}

func (handler MCPHandler) dispatch(c *gin.Context, request mcp.Request, version string) (int, mcp.Response) {
	if len(request.Params) > 0 && request.Params[0] != '{' {
		return http.StatusOK, request.Failure(&mcp.Error{Code: mcp.InvalidParams, Message: "Params must be a JSON object"})
	}
	switch request.Method {
	case "initialize":
		return http.StatusOK, initializeMCP(c, request)
	case "notifications/initialized":
		return http.StatusBadRequest, request.Failure(&mcp.Error{Code: mcp.InvalidRequest, Message: "Initialized notification must not have an ID"})
	case "ping":
		return http.StatusOK, request.Success(struct{}{})
	case "tools/list":
		return http.StatusOK, request.Success(gin.H{"tools": mcp.Tools(version)})
	case "tools/call":
		return handler.callTool(c, request, version)
	default:
		return http.StatusOK, request.Failure(&mcp.Error{Code: mcp.MethodNotFound, Message: "Method not found"})
	}
}

func initializeMCP(c *gin.Context, request mcp.Request) mcp.Response {
	var params struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	if len(request.Params) != 0 && json.Unmarshal(request.Params, &params) != nil {
		return request.Failure(&mcp.Error{Code: mcp.InvalidParams, Message: "Invalid initialization parameters"})
	}
	version := mcp.ProtocolVersion(params.ProtocolVersion)
	c.Header(mcp.ProtocolVersionHeader, version)
	return request.Success(gin.H{
		"protocolVersion": version,
		"capabilities":    gin.H{"tools": struct{}{}},
		"serverInfo":      gin.H{"name": "New API Tools", "version": common.Version},
	})
}

func (handler MCPHandler) callTool(c *gin.Context, request mcp.Request, version string) (int, mcp.Response) {
	var call mcp.ToolCall
	if json.Unmarshal(request.Params, &call) != nil || call.Name == "" ||
		(len(call.Arguments) != 0 && call.Arguments[0] != '{') {
		return http.StatusOK, request.Failure(&mcp.Error{Code: mcp.InvalidParams, Message: "Invalid tool call parameters"})
	}
	c.Set(mcp.ProtocolVersionContextKey, version)
	service.CaptureSessionUsage(c)
	result, apiErr := handler.Execute(c, call)
	if apiErr != nil {
		return mcpToolError(request, apiErr)
	}
	return http.StatusOK, request.Success(result)
}

// mcpToolError reports a failed tool call as a JSON-RPC error. A tool that
// found nothing is a successful call with an empty result, so only a call that
// never ran — refused authorization, no channel, missing price — lands here.
func mcpToolError(request mcp.Request, apiErr *types.NewAPIError) (int, mcp.Response) {
	switch apiErr.StatusCode {
	case http.StatusForbidden, http.StatusUnauthorized:
		return apiErr.StatusCode, request.Failure(&mcp.Error{Code: mcp.InvalidRequest, Message: apiErr.Error()})
	case http.StatusBadRequest:
		switch apiErr.GetErrorCode() {
		case types.ErrorCodeInvalidRequest, types.ErrorCodeBadRequestBody:
			return http.StatusOK, request.Failure(&mcp.Error{Code: mcp.InvalidParams, Message: "Invalid tool name or arguments"})
		}
	}
	message := apiErr.Error()
	if apiErr.StatusCode == http.StatusInternalServerError {
		message = "Internal error"
	}
	return apiErr.StatusCode, request.Failure(&mcp.Error{Code: mcp.InternalError, Message: message})
}
