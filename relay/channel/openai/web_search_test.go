package openai

import (
	"cmp"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/186526/new-api/constant"
	relaycommon "github.com/186526/new-api/relay/common"
	relayconstant "github.com/186526/new-api/relay/constant"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/relaykit/types"
	"github.com/186526/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSearchBillingAcrossTerminalSnapshots(t *testing.T) {
	const key = dto.BuildInToolWebSearch
	search := dto.ResponsesOutput{Type: dto.BuildInCallWebSearchCall, Status: "completed"}
	one, two, failed := search, search, search
	one.ID, two.ID, failed.Status = "ws_1", "ws_2", "failed"
	for _, tc := range []struct {
		name         string
		items, final []dto.ResponsesOutput
		raw          string
		want         int
	}{
		{"replayed index", []dto.ResponsesOutput{search, search}, nil, "", 1},
		{"index then id", []dto.ResponsesOutput{search, one}, nil, "", 1},
		{"id then index", []dto.ResponsesOutput{one, search}, nil, "", 1},
		{"replayed id", []dto.ResponsesOutput{one, one}, nil, "", 1},
		{"sparse final", []dto.ResponsesOutput{one, two}, []dto.ResponsesOutput{one}, "", 2},
		{"terminal anonymous failure", []dto.ResponsesOutput{one, two}, []dto.ResponsesOutput{one, failed}, "", 1},
		{"explicit zero", []dto.ResponsesOutput{one}, nil, `{"response":{"tool_usage":{"web_search":{"num_requests":0}}}}`, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, buffered := range []bool{true, false} {
				info := &relaycommon.RelayInfo{WebSearchBillingKey: key, VendorToolUsage: responsesWebSearchUsage(key), StreamStatus: relaycommon.NewStreamStatus()}
				acc := service.NewResponsesUsageAccumulator(info)
				collector := &ResponsesBillingCollector{}
				observe := acc.Observe
				if buffered {
					observe = collector.Observe
				}
				for i := range tc.items {
					index := i
					if tc.items[i].ID == "" || tc.items[i].ID == one.ID {
						index = 0
					}
					observe(&dto.ResponsesStreamResponse{Type: dto.ResponsesOutputTypeItemDone, Item: &tc.items[i], OutputIndex: &index}, nil)
				}
				terminal := &dto.ResponsesStreamResponse{Type: "response.canceled", Response: &dto.OpenAIResponsesResponse{Output: tc.final}}
				observe(terminal, []byte(tc.raw))
				observe(&dto.ResponsesStreamResponse{Type: "response.completed"}, []byte(`{"tool_usage":{"web_search":{"num_requests":9}}}`))
				if buffered {
					collector.Accumulate(info)
				} else {
					acc.Finish()
				}
				assert.Equal(t, tc.want, billedTools(info)[key], "buffered=%t", buffered)
			}
		})
	}
}

func TestSearchBillingUsesLastReportedStatus(t *testing.T) {
	const key = dto.BuildInToolWebSearch
	for _, statuses := range [][]string{{"completed", "failed"}, {"failed", "completed"}} {
		var usage relaycommon.ResponsesSearchUsage
		for index, status := range statuses {
			usage.Observe(&dto.ResponsesOutput{ID: "same", Status: status}, &index)
		}
		info := &relaycommon.RelayInfo{WebSearchBillingKey: key}
		usage.Commit(info, nil)
		assert.Equal(t, statuses[1] == "completed", billedTools(info)[key] == 1)
	}
}

// OpenAI Responses bills search actions only (#8507): an exact whole
// tool_usage.web_search.num_requests replaces the web_search_call items under
// the declared web search key, and without it only completed search actions
// count. Channels that bill every web_search_call item themselves (DeepSeek
// Search/Fetch, here with the key its Init sets) keep counting them all, also
// on a stream interrupted before the terminal frame.
func TestOpenAIResponsesWebSearchBilling(t *testing.T) {
	gin.SetMode(gin.TestMode)
	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() {
		constant.StreamingTimeout = oldTimeout
	})

	const (
		search     = `{"type":"web_search_call","status":"completed","action":{"type":"search","query":"go"}}`
		noAction   = `{"type":"web_search_call","status":"completed"}`
		openPage   = `{"type":"web_search_call","status":"completed","action":{"type":"open_page","url":"https://go.dev"}}`
		findInPage = `{"type":"web_search_call","status":"completed","action":{"type":"find_in_page","pattern":"go"}}`
		failed     = `{"type":"web_search_call","status":"failed","action":{"type":"search","query":"go"}}`
		openPageUp = `{"type":"web_search_call","status":"completed","action":{"type":" OPEN_PAGE ","url":"https://go.dev"}}`
		inProgress = `{"type":"web_search_call","status":"in_progress","action":{"type":"search","query":"go"}}`
		webSearch  = dto.BuildInToolWebSearch
		maxPlusOne = relaycommon.MaxBillableToolCallCount + 1
	)
	requests := func(n string) string { return `{"web_search":{"num_requests":` + n + `}}` }
	for _, tt := range []struct {
		name        string
		channel     int    // default OpenAI
		declared    string // default web_search
		billingKey  string // set by the channel's own Init instead of the OpenAI one
		interrupted bool   // stream ends before a terminal frame
		items       []string
		toolUsage   string
		want        map[string]int
	}{
		{name: "num_requests replaces items", items: []string{search, openPage, openPage}, toolUsage: requests("1"), want: map[string]int{webSearch: 1}},
		{name: "num_requests on preview key", declared: dto.BuildInToolWebSearchPreview, items: []string{search, search, openPage}, toolUsage: requests("1"), want: map[string]int{dto.BuildInToolWebSearchPreview: 1}},
		{name: "dated web_search bills standard key", declared: "web_search_2025_08_26", items: []string{search, openPage}, toolUsage: requests("1"), want: map[string]int{webSearch: 1}},
		{name: "dated web_search fallback", declared: "web_search_2025_08_26", items: []string{search, search, openPage}, want: map[string]int{webSearch: 2}},
		{name: "zero num_requests suppresses items", items: []string{search, search}, toolUsage: requests("0"), want: map[string]int{}},
		{name: "fallback counts completed search actions only", items: []string{search, noAction, openPage, openPageUp, findInPage, failed, inProgress}, want: map[string]int{webSearch: 2}},
		{name: "string num_requests falls back", items: []string{search, openPage}, toolUsage: requests(`"9"`), want: map[string]int{webSearch: 1}},
		{name: "fractional num_requests falls back", items: []string{search, openPage}, toolUsage: requests("2.5"), want: map[string]int{webSearch: 1}},
		{name: "near-integer num_requests falls back", items: []string{search, openPage}, toolUsage: requests("9999.9999999999999"), want: map[string]int{webSearch: 1}},
		{name: "underflowing num_requests falls back", items: []string{search, openPage}, toolUsage: requests("1e-400"), want: map[string]int{webSearch: 1}},
		{name: "negative underflowing num_requests falls back", items: []string{search, openPage}, toolUsage: requests("-1e-400"), want: map[string]int{webSearch: 1}},
		{name: "negative num_requests falls back", items: []string{search, openPage}, toolUsage: requests("-3"), want: map[string]int{webSearch: 1}},
		{name: "oversized num_requests reaches settlement clamp", items: []string{search}, toolUsage: requests("10001"), want: map[string]int{webSearch: maxPlusOne}},
		{name: "huge num_requests does not overflow", items: []string{search}, toolUsage: requests("1e30"), want: map[string]int{webSearch: maxPlusOne}},
		{name: "giant exponent saturates without expansion", items: []string{search}, toolUsage: requests("1e100000000"), want: map[string]int{webSearch: maxPlusOne}},
		{name: "int64-overflowing exponent saturates", items: []string{search}, toolUsage: requests("1e99999999999999999999"), want: map[string]int{webSearch: maxPlusOne}},
		{name: "giant negative exponent falls back", items: []string{search, openPage}, toolUsage: requests("1e-100000000"), want: map[string]int{webSearch: 1}},
		{name: "int64-overflowing negative exponent falls back", items: []string{search, openPage}, toolUsage: requests("1e-99999999999999999999"), want: map[string]int{webSearch: 1}},
		{name: "scientific whole num_requests", items: []string{search}, toolUsage: requests("1.5e1"), want: map[string]int{webSearch: 15}},
		{name: "zero with giant exponent suppresses items", items: []string{search, search}, toolUsage: requests("0e100000000"), want: map[string]int{}},
		{name: "azure bills bing_web_search", channel: constant.ChannelTypeAzure, items: []string{search, openPage}, toolUsage: requests("4"), want: map[string]int{"bing_web_search": 4}},
		{name: "azure keeps oversized count for settlement", channel: constant.ChannelTypeAzure, items: []string{search}, toolUsage: requests("10001"), want: map[string]int{"bing_web_search": maxPlusOne}},
		{name: "deepseek interrupted stream counts every item", channel: constant.ChannelTypeDeepSeek, billingKey: "deepseek_search", interrupted: true, items: []string{search, openPage}, want: map[string]int{"deepseek_search": 2}},
	} {
		for _, stream := range []bool{false, true} {
			if tt.interrupted && !stream {
				continue
			}
			t.Run(fmt.Sprintf("%s stream=%t", tt.name, stream), func(t *testing.T) {
				response := `{"id":"resp_1","object":"response","model":"gpt-5.1","status":"completed","output":[` + strings.Join(tt.items, ",") + `],"usage":{"input_tokens":10,"output_tokens":3,"total_tokens":13}`
				if tt.toolUsage != "" {
					response += `,"tool_usage":` + tt.toolUsage
				}
				response += "}"
				body, contentType := response, "application/json"
				if stream {
					var sse strings.Builder
					for i, item := range tt.items {
						fmt.Fprintf(&sse, "data: {\"type\":\"response.output_item.done\",\"output_index\":%d,\"item\":%s}\n\n", i, item)
					}
					if !tt.interrupted {
						sse.WriteString(`data: {"type":"response.completed","response":` + response + "}\n\ndata: [DONE]\n\n")
					}
					body, contentType = sse.String(), "text/event-stream"
				}
				declared := cmp.Or(tt.declared, webSearch)
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
				info := &relaycommon.RelayInfo{
					RelayMode:       relayconstant.RelayModeResponses,
					RelayFormat:     types.RelayFormatOpenAIResponses,
					OriginModelName: "gpt-5.1",
					IsStream:        stream,
					DisablePing:     true,
					ChannelMeta:     &relaycommon.ChannelMeta{ChannelType: cmp.Or(tt.channel, constant.ChannelTypeOpenAI), UpstreamModelName: "gpt-5.1"},
					ResponsesUsageInfo: &relaycommon.ResponsesUsageInfo{BuiltInTools: map[string]*relaycommon.BuildInToolInfo{
						declared: {ToolName: declared},
					}},
				}
				if tt.billingKey != "" {
					info.WebSearchBillingKey = tt.billingKey
				} else {
					(&Adaptor{}).Init(info)
				}
				resp := &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(body)),
					Header:     http.Header{"Content-Type": []string{contentType}},
				}
				var apiErr *types.NewAPIError
				if stream {
					_, apiErr = OaiResponsesStreamHandler(c, info, resp)
				} else {
					_, apiErr = OaiResponsesHandler(c, info, resp)
				}
				require.Nil(t, apiErr)
				billed := map[string]int{}
				for name, tool := range info.ResponsesUsageInfo.BuiltInTools {
					if tool.CallCount > 0 {
						billed[name] = tool.CallCount
					}
				}
				assert.Equal(t, tt.want, billed)
			})
		}
	}
}
