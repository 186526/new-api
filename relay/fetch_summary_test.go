package relay

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/websearch/request"
	"github.com/QuantumNous/new-api/setting/gatewaypolicy"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestFetchSummaryOnlyBillsActualChat(t *testing.T) {
	service.InitHttpClient()
	var calls, fetches atomic.Int32
	chat := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		body, _ := io.ReadAll(r.Body)
		if r.URL.Path != "/v1/chat/completions" || gjson.GetBytes(body, "model").String() != safeguardTestModel || gjson.GetBytes(body, "messages.1.content").String() != "document body" || gjson.GetBytes(body, "tools").Exists() {
			t.Error("unexpected summary request")
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"id":"chatcmpl_test","model":"safeguard-judge","choices":[{"index":0,"message":{"role":"assistant","content":"- Important point"},"finish_reason":"stop"}],"usage":{"prompt_tokens":12,"completion_tokens":4,"total_tokens":16}}`)
	}))
	t.Cleanup(chat.Close)
	setupSafeguardTestStack(t, chat.URL)
	before := gatewaypolicy.Get()
	t.Cleanup(func() { gatewaypolicy.Publish(before) })
	policy := gatewaypolicy.Defaults()
	policy.SummaryModel = safeguardTestModel
	policy.SummaryGroup = safeguardTestGroup
	gatewaypolicy.Publish(policy)
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fetches.Add(1)
		body, _ := io.ReadAll(r.Body)
		if r.URL.Path != toolsFetchPath || gjson.GetBytes(body, "summary").Exists() {
			t.Error("provider received summary controls")
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"title":"<Test> & docs","content":"document body"}`)
	}))
	t.Cleanup(origin.Close)
	target := "https://docs.example/" + common.GetUUID()
	first := runSummaryFetch(t, origin.URL, target, true)
	require.Equal(t, "generated", gjson.Get(first, "summary").String(), first)
	require.Contains(t, gjson.Get(first, "content").String(), "[offset=0 max_chars=13]\n- Important point")
	require.Contains(t, first, `"title":"<Test> & docs"`)
	after := summaryBalances(t)
	require.Less(t, after[0], safeguardTestQuota)
	require.Equal(t, after[0], after[1])
	require.Equal(t, "cached", gjson.Get(runSummaryFetch(t, origin.URL, target, true), "summary").String())
	require.Equal(t, "fallback", gjson.Get(runSummaryFetch(t, origin.URL, target, false), "summary").String())
	policy.SummaryGroup = "not-authorized"
	gatewaypolicy.Publish(policy)
	require.Equal(t, "fallback", gjson.Get(runSummaryFetch(t, origin.URL, target, true), "summary").String())
	require.Equal(t, after, summaryBalances(t))
	require.Equal(t, int32(1), calls.Load())
	require.Equal(t, int32(1), fetches.Load())
	policy.SummaryGroup = safeguardTestGroup
	gatewaypolicy.Publish(policy)
	_, err := request.InvalidateWebSearchCache(t.Context(), request.CacheSelection{Scope: "forward", URL: target})
	require.NoError(t, err)
	require.Equal(t, "generated", gjson.Get(runSummaryFetch(t, origin.URL, target, true), "summary").String())
	require.Equal(t, int32(2), calls.Load())
	require.Equal(t, int32(2), fetches.Load())
}

func summaryBalances(t *testing.T) [2]int {
	t.Helper()
	var user model.User
	var token model.Token
	require.NoError(t, model.DB.First(&user, safeguardTestUserID).Error)
	require.NoError(t, model.DB.First(&token, safeguardTestTokenID).Error)
	return [2]int{user.Quota, token.RemainQuota}
}

func runSummaryFetch(t *testing.T, url, target string, allowed bool) string {
	t.Helper()
	caller := safeguardContext(t)
	recorder := httptest.NewRecorder()
	output, _ := gin.CreateTestContext(recorder)
	caller.Writer = output.Writer
	caller.Request = httptest.NewRequest(http.MethodPost, toolsFetchPath, strings.NewReader(`{"url":"`+target+`","summary":true}`))
	caller.Request.Header.Set("Content-Type", "application/json")
	common.SetContextKey(caller, constant.ContextKeyUserGroup, safeguardTestGroup)
	common.SetContextKey(caller, constant.ContextKeyOriginalModel, constant.ToolsFetchModel)
	common.SetContextKey(caller, constant.ContextKeyChannelType, constant.ChannelTypeDeepSeek)
	common.SetContextKey(caller, constant.ContextKeyChannelBaseUrl, url)
	common.SetContextKey(caller, constant.ContextKeyChannelKey, "test")
	common.SetContextKey(caller, constant.ContextKeyTokenModelLimitEnabled, true)
	common.SetContextKey(caller, constant.ContextKeyTokenModelLimit, map[string]bool{constant.ToolsFetchModel: true, safeguardTestModel: allowed})
	defer common.CleanupBodyStorage(caller)
	req, err := helper.GetAndValidateRequest(caller, types.RelayFormatDeepSeekTools)
	require.NoError(t, err)
	info, err := relaycommon.GenRelayInfo(caller, types.RelayFormatDeepSeekTools, req, nil)
	require.NoError(t, err)
	_, err = helper.ModelPriceHelper(caller, info, 0, req.GetTokenCountMeta())
	require.NoError(t, err)
	settlement := &recordedSettlement{}
	info.Billing = settlement
	require.Nil(t, DeepSeekToolsHelper(caller, info))
	require.Equal(t, []int{1000}, settlement.settled)
	require.Equal(t, constant.ToolsFetchModel, common.GetContextKeyString(caller, constant.ContextKeyOriginalModel))
	return recorder.Body.String()
}

func TestFetchSummaryFallbackAndInvalidRange(t *testing.T) {
	initLegacyWebsearchTest(t)
	recorder, _, _, sent, apiErr := runDeepSeekToolsHelper(t, toolsFetchPath, `{"url":"https://docs.example/no-model","summary":true}`, 200, toolsFetchPage(), constant.ChannelTypeDeepSeek)
	require.Nil(t, apiErr)
	require.JSONEq(t, `{"url":"https://docs.example/no-model"}`, sent)
	require.Equal(t, "fallback", gjson.Get(recorder.Body.String(), "summary").String())
	require.Contains(t, gjson.Get(recorder.Body.String(), "content").String(), "[TRUNCATED")
	_, settled, _, sent, apiErr := runDeepSeekToolsHelper(t, toolsFetchPath, `{"url":"https://docs.example/invalid","summary":true,"offset":0}`, 200, toolsFetchPage(), constant.ChannelTypeDeepSeek)
	require.NotNil(t, apiErr)
	require.Equal(t, 400, apiErr.StatusCode)
	require.Empty(t, sent)
	require.Empty(t, settled.settled)
}
