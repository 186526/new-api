package mcp

import (
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relay"
	"github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/websearch"
	"github.com/QuantumNous/new-api/service/websearch/abstract"
	"github.com/QuantumNous/new-api/setting/websearch_setting"
	"github.com/gin-gonic/gin"
)

func Tools() []Tool {
	definitions := websearch.ServerToolDefinitions()
	tools := make([]Tool, 0, len(definitions))
	for _, definition := range definitions {
		function := definition.Function
		tools = append(tools, Tool{Name: function.Name, Description: function.Description, InputSchema: function.Parameters})
	}
	return tools
}

func ExecuteTool(c *gin.Context, call ToolCall) (ToolResult, *types.NewAPIError) {
	common.SetContextKey(c, constant.ContextKeyRequestStartTime, time.Now())
	tool, apiErr := websearch.AuthorizeServerTool(c, call.Name, call.Arguments)
	if apiErr != nil {
		return ToolResult{}, apiErr
	}
	return executeAuthorizedTool(tool)
}

func executeAuthorizedTool(tool *websearch.ServerToolExecution) (ToolResult, *types.NewAPIError) {
	ctx, info := tool.Context, tool.Info
	contract := abstract.ContractToolsFetch
	if info.OriginModelName == constant.ToolsSearchModel {
		contract = abstract.ContractToolsSearch
	}
	if apiErr := relay.PrepareRequestBilling(ctx, info); apiErr != nil {
		// A refused pre-consume leaves nothing to refund, and recording a tool
		// execution here would file a failed search for a call that never ran.
		if info.Billing != nil {
			service.RefundRequestBilling(ctx, info)
		}
		return ToolResult{}, apiErr
	}
	info.ToolExecution = &relaycommon.ToolExecutionMeta{Contract: string(contract), Outcome: "unavailable"}
	var adaptor channel.WebSearchAdaptor
	if info.ChannelId > 0 {
		adaptor, _ = relay.GetAdaptor(info.ApiType).(channel.WebSearchAdaptor)
	}
	answer, apiErr := tool.Execute(adaptor)
	info.ToolExecution.Provider = answer.Provider
	info.ToolExecution.CacheHit = answer.Cached
	if apiErr != nil {
		info.ToolExecution.Outcome = "upstream_error"
		relay.RefundFailedRequestBilling(ctx, info, apiErr)
		return FailedToolResult(), nil
	}
	if answer.Origin == abstract.OriginGlobalCredential || answer.Provider == websearch_setting.ProviderLocal {
		info.ChannelId = 0
		common.SetContextKey(ctx, constant.ContextKeyChannelId, 0)
		common.SetContextKey(ctx, constant.ContextKeyChannelName, "")
	}
	if !tool.Billable(answer) {
		info.ToolExecution.Outcome = "empty"
		service.RefundRequestBilling(ctx, info)
		return FailedToolResult(), nil
	}
	info.ToolExecution.Outcome = "success"
	service.PostTextConsumeQuota(ctx, info, &dto.Usage{}, nil)
	return ToolResult{Content: []TextContent{{Type: "text", Text: string(answer.Body)}}}, nil
}
