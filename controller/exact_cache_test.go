package controller

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/internal/replaytest"
	"github.com/186526/new-api/middleware"
	"github.com/186526/new-api/model"
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/relaykit/types"
	"github.com/186526/new-api/service/redaction"
	"github.com/186526/new-api/service/replay"
	"github.com/186526/new-api/setting/gatewaypolicy"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const exactTestInput = `{"model":"claude-partial-test","messages":[{"role":"user","content":"hi"}],"temperature":0}`

func TestExactCacheKeyIsolation(t *testing.T) {
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	ctx.Set("channel_id", 1)
	ctx.Set("channel_type", constant.ChannelTypeOpenAI)
	info := &relaycommon.RelayInfo{UserId: 1, TokenId: 2, UsingGroup: "default", RelayFormat: types.RelayFormatOpenAI, OriginModelName: partialTestModel}
	key := func(version, body string) string { return exactKey(ctx, info, version, []byte(body)) }
	original := key("v1", exactTestInput)
	require.NotEmpty(t, original)
	require.Equal(t, original, key("v1", `{ "temperature":0,"model":"claude-partial-test","messages":[{"content":"hi","role":"user"}] }`))
	require.NotEqual(t, original, key("v2", exactTestInput))
	info.UserId++
	require.NotEqual(t, original, key("v1", exactTestInput))
	info.UserId--
	info.TokenId++
	require.NotEqual(t, original, key("v1", exactTestInput))
	info.TokenId--
	ctx.Set("channel_id", 2)
	require.NotEqual(t, original, key("v1", exactTestInput))
	ctx.Set("channel_id", 1)
	for _, field := range []string{`"tools":[]`, `"store":true`, `"stream":true`, `"previous_response_id":"resp"`, `"metadata":{}`, `"temperature":null`, `"temperature":1`, `"temperature":0`, `"Temperature":0`} {
		require.Empty(t, key("v1", strings.TrimSuffix(exactTestInput, "}")+","+field+"}"), field)
	}
	for _, replacement := range []string{`"temperature":null`, `"temperature":1`, `"temperature":"0"`, `"temperature":0.01`} {
		require.Empty(t, key("v1", strings.Replace(exactTestInput, `"temperature":0`, replacement, 1)))
	}
	require.Empty(t, key("v1", strings.Replace(exactTestInput, `"user"`, `"tool"`, 1)))
	require.Empty(t, key("v1", strings.Replace(exactTestInput, `"hi"`, `[{"type":"image_url"}]`, 1)))
	ctx.Set(string(constant.ContextKeyTokenHookScriptEnabled), true)
	require.Empty(t, key("v1", exactTestInput))
	ctx.Set(string(constant.ContextKeyTokenHookScriptEnabled), false)
	ctx.Request = ctx.Request.WithContext((&redaction.Session{}).ProtectedContext(t.Context()))
	require.Empty(t, key("v1", exactTestInput))
}

func startExactTestStorage(t *testing.T) *miniredis.Miniredis {
	t.Helper()
	instance := miniredis.RunT(t)
	replaytest.SetArchiveInfo(instance, "exact")
	t.Setenv("REPLAY_REDIS_CONN_STRING", "redis://"+instance.Addr())
	t.Cleanup(replay.StartStorage())
	require.True(t, replay.StorageAvailable())
	return instance
}

const exactResponsesInput = `{"model":"claude-partial-test","input":"hi","temperature":0,"store":false}`
const exactResponsesAnswer = `{"id":"resp_original","object":"response","model":"claude-partial-test","status":"completed","store":false,"output":[{"type":"message","role":"assistant","id":"msg_original","status":"completed","content":[{"type":"output_text","text":"ok","annotations":[]}]}],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}`

func TestExactCacheResponses(t *testing.T) {
	for _, body := range []string{
		strings.Replace(exactResponsesInput, `,"store":false`, "", 1),
		strings.Replace(exactResponsesInput, "false", "true", 1),
		strings.Replace(exactResponsesInput, "false", `false,"previous_response_id":"resp_x"`, 1),
		strings.Replace(exactResponsesInput, "false", `false,"tools":[]`, 1),
	} {
		require.False(t, exactTextInput(gjson.Parse(body), types.RelayFormatOpenAIResponses))
	}
	for _, body := range []string{
		strings.Replace(exactResponsesAnswer, "completed", "incomplete", 1),
		strings.Replace(exactResponsesAnswer, "false", "true", 1),
		strings.Replace(exactResponsesAnswer, "message", "function_call", 1),
		strings.Replace(exactResponsesAnswer, "output_text", "refusal", 1),
	} {
		require.False(t, exactCompleted([]byte(body), types.RelayFormatOpenAIResponses))
	}
}

func TestExactCacheRelayChargesOnlyMiss(t *testing.T) {
	t.Run("chat", func(t *testing.T) { testExactRelay(t, types.RelayFormatOpenAI) })
	t.Run("responses", func(t *testing.T) { testExactRelay(t, types.RelayFormatOpenAIResponses) })
}

func TestExactCacheRequiresRoot(t *testing.T) {
	startExactTestStorage(t)
	for _, action := range []gin.HandlerFunc{ExactCacheStats, ClearExactCache} {
		for _, role := range []int{common.RoleAdminUser, common.RoleRootUser} {
			recorder := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(recorder)
			ctx.Request = httptest.NewRequest(http.MethodGet, "/api/option/exact_cache", nil)
			ctx.Set("role", role)
			action(ctx)
			if role == common.RoleRootUser {
				require.Equal(t, 200, recorder.Code)
				require.True(t, gjson.Get(recorder.Body.String(), "success").Bool())
				continue
			}
			require.Equal(t, 403, recorder.Code)
		}
	}
}

func testExactRelay(t *testing.T, format types.RelayFormat) {
	fixture := preparePartialBilling(t)
	disableRelayRetryPerfMetrics(t)
	instance := startExactTestStorage(t)
	previous := gatewaypolicy.Get()
	t.Cleanup(func() { gatewaypolicy.Publish(previous) })
	policy := gatewaypolicy.Defaults()
	policy.ExactCache = &gatewaypolicy.ExactCachePolicy{Version: "test", Models: []string{partialTestModel}}
	gatewaypolicy.Publish(policy)
	path, body, content := "/v1/chat/completions", exactTestInput, "choices.0.message.content"
	if format == types.RelayFormatOpenAIResponses {
		path, body, content = "/v1/responses", exactResponsesInput, "output.0.content.0.text"
	}
	upstream := newRelayRetryUpstream(t, func(_ int32, writer http.ResponseWriter, _ *http.Request) {
		if format == types.RelayFormatOpenAIResponses {
			writer.Header().Set("Content-Type", "application/json")
			_, _ = writer.Write([]byte(exactResponsesAnswer))
			return
		}
		relayRetryAnswer(writer)
	})
	channel := &model.Channel{Name: "exact", Type: constant.ChannelTypeOpenAI, Key: "test", Status: common.ChannelStatusEnabled, Group: "default", Models: partialTestModel, BaseURL: &upstream.server.URL}
	require.NoError(t, model.DB.Create(channel).Error)
	require.NoError(t, model.DB.Create(&model.Ability{ChannelId: channel.Id, Group: "default", Model: partialTestModel, Enabled: true}).Error)
	t.Cleanup(func() {
		require.NoError(t, model.DB.Where("channel_id=?", channel.Id).Delete(&model.Ability{}).Error)
		require.NoError(t, model.DB.Unscoped().Delete(channel).Error)
	})
	engine := gin.New()
	engine.POST(path, middleware.BodyStorageCleanup(), middleware.TokenAuth(), middleware.Distribute(), func(ctx *gin.Context) {
		ctx.Set(common.RequestIdKey, common.GetUUID())
		Relay(ctx, format)
	})
	post := func(auth bool) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		if auth {
			request.Header.Set("Authorization", fmt.Sprintf("Bearer sk-%s", fixture.token.Key))
		}
		reply := httptest.NewRecorder()
		engine.ServeHTTP(reply, request)
		return reply
	}
	t.Cleanup(func() { drainGoPool(t) })
	first := post(true)
	require.Equal(t, 200, first.Code, first.Body.String())
	require.Equal(t, 401, post(false).Code)
	hit := post(true)
	require.Equal(t, 200, hit.Code, hit.Body.String())
	require.EqualValues(t, 1, upstream.attempts.Load())
	require.NotEqual(t, gjson.Get(first.Body.String(), "id").String(), gjson.Get(hit.Body.String(), "id").String())
	require.Equal(t, "ok", gjson.Get(hit.Body.String(), content).String())
	if format == types.RelayFormatOpenAIResponses {
		require.NotContains(t, hit.Body.String(), "msg_original")
		require.NotContains(t, hit.Body.String(), "resp_original")
	}
	require.NoError(t, model.DB.First(fixture.user, fixture.user.Id).Error)
	require.NoError(t, model.DB.First(fixture.token, fixture.token.Id).Error)
	require.EqualValues(t, 99000, fixture.user.Quota)
	require.EqualValues(t, 2000, fixture.token.RemainQuota)
	stats, err := replay.ExactStats(t.Context())
	require.NoError(t, err)
	require.EqualValues(t, 1, stats.Hits)
	require.EqualValues(t, 1000, stats.SavedQuota)
	instance.Close()
	require.Equal(t, 200, post(true).Code)
	require.EqualValues(t, 2, upstream.attempts.Load())
}
