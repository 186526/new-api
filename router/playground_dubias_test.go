package router

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/middleware"
	"github.com/186526/new-api/model"
	"github.com/186526/new-api/service"
	"github.com/186526/new-api/setting/ratio_setting"
	lmfpd "github.com/Ikaleio/dubias/sdk/go"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const (
	dubiasChallengesPath = "/pg/dubias/challenges"
	dubiasAnalyzePath    = "/pg/dubias/analyze"
)

func TestPlaygroundDubiasRequiresSessionAndAllowedGroup(t *testing.T) {
	setupRelayRouterTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.UserAccessToken{}, &model.Option{}, &model.AuditLog{}))
	bearer, user := newPlaygroundSession(t, "dubias-auth", "default")
	legacy, err := common.GenerateRandomCharsKey(32)
	require.NoError(t, err)
	require.NoError(t, model.DB.Model(&user).Update("access_token", legacy).Error)
	previous := model.LegacyAccessTokenRetireAt()
	require.NoError(t, model.EnsureLegacyAccessTokenRetireAt(time.Now().Unix()))
	t.Cleanup(func() {
		// A zero initial deadline and an expired one both reject legacy credentials.
		deadline := strconv.FormatInt(max(1, previous), 10)
		require.NoError(t, model.DB.Model(&model.Option{}).Where("key = ?", "LegacyAccessTokenRetireAt").Update("value", deadline).Error)
		require.NoError(t, model.EnsureLegacyAccessTokenRetireAt(time.Now().Unix()))
	})
	scoped := dashboardScopedToken(t, user, "profile:read")
	engine := newPlaygroundEngine(t)
	for _, path := range []string{dubiasChallengesPath, dubiasAnalyzePath, "/pg/dubias/estimate", "/pg/dubias/run"} {
		t.Run(path, func(t *testing.T) {
			anonymous := servePlayground(engine, httptest.NewRequest(http.MethodPost, path, nil))
			assert.Equal(t, http.StatusUnauthorized, anonymous.Code)
			for _, token := range []string{legacy, scoped} {
				response := servePlayground(engine, playgroundJSONRequest(t, path, token, "default", "{}"))
				assert.Equal(t, http.StatusForbidden, response.Code)
				assert.Contains(t, response.Body.String(), "AUTH_SESSION_REQUIRED")
			}
			forbidden := servePlayground(engine, playgroundJSONRequest(t, path, bearer, "forbidden", "{}"))
			assert.Equal(t, http.StatusForbidden, forbidden.Code)
		})
	}
}

func TestPlaygroundDubiasAnalyzeRejectsInvalidAndOversizedSamples(t *testing.T) {
	setupRelayRouterTestDB(t)
	bearer, _ := newPlaygroundSession(t, "dubias-limits", "default")
	engine := newPlaygroundRelayEngine(t)
	const output = `{"text":"2","expected_count":300}`
	for _, invalid := range []string{
		`{"outputs":[]}`,
		`{"outputs":[{"expected_count":300}]}`,
		`{"outputs":[{"expected_count":300,"text":null}]}`,
		`{"outputs":[` + output + `],"base_url":"https://external.invalid"}`,
		`{"outputs":[{"text":"2","expected_count":291}]}`,
		`{"outputs":[{"text":"2","expected_count":333}]}`,
		`{"outputs":[` + strings.Repeat(output+",", 3) + output + `]}`,
		`{"outputs":[{"text":"` + strings.Repeat("x", (16<<10)+1) + `","expected_count":300}]}`,
		`{"outputs":[` + output + `]}{}`,
	} {
		response := servePlayground(engine, playgroundJSONRequest(t, dubiasAnalyzePath, bearer, "", invalid))
		assert.Equal(t, http.StatusBadRequest, response.Code, response.Body.String())
		assert.NotEmpty(t, gjson.Get(response.Body.String(), "error.message").String())
	}
	request := playgroundJSONRequest(t, dubiasAnalyzePath, bearer, "", `{"outputs":[`+output+`]}`+strings.Repeat(" ", 64<<10))
	request.ContentLength = -1
	response := servePlayground(engine, request)
	assert.Equal(t, http.StatusRequestEntityTooLarge, response.Code, response.Body.String())
}

func TestPlaygroundDubiasChallengesRejectExternalConfiguration(t *testing.T) {
	setupRelayRouterTestDB(t)
	bearer, _ := newPlaygroundSession(t, "dubias-config", "default")
	engine := newPlaygroundRelayEngine(t)
	for _, test := range []struct {
		body   string
		status int
	}{
		{`{"base_url":"https://external.invalid"}`, http.StatusBadRequest},
		{`{"api_key":"fixture"}`, http.StatusBadRequest},
		{`null`, http.StatusBadRequest},
		{`{}` + strings.Repeat(" ", 1024), http.StatusRequestEntityTooLarge},
	} {
		request := playgroundJSONRequest(t, dubiasChallengesPath, bearer, "", test.body)
		response := servePlayground(engine, request)
		assert.Equal(t, test.status, response.Code)
		assert.NotEmpty(t, gjson.Get(response.Body.String(), "error.message").String())
	}
}

func TestPlaygroundDubiasIncompleteSamplesGiveNoConfidence(t *testing.T) {
	setupRelayRouterTestDB(t)
	bearer, _ := newPlaygroundSession(t, "dubias-partial", "default")
	engine := newPlaygroundEngine(t)
	for _, scenario := range []struct {
		text, decision string
		ranked         bool
	}{
		{"not enough numbers", "unscorable", false},
		{"", "unscorable", false},
		{strings.Repeat("1 ", 292), "not_model", false},
		{strings.Repeat("51 273 107 326 ", 73), "partial", true},
	} {
		t.Run(scenario.decision, func(t *testing.T) {
			body := fmt.Sprintf(`{"outputs":[{"text":%q,"expected_count":292}]}`, scenario.text)
			response := servePlayground(engine, playgroundJSONRequest(t, dubiasAnalyzePath, bearer, "", body))
			require.Equal(t, http.StatusOK, response.Code, response.Body.String())
			result := gjson.ParseBytes(response.Body.Bytes())
			assert.Equal(t, "default", result.Get("group").String())
			assert.Equal(t, scenario.decision, result.Get("decision").String())
			assert.Equal(t, scenario.ranked, result.Get("results.0.model").Exists())
			assert.Equal(t, gjson.Null, result.Get("results.0.probability").Type)
			assert.False(t, result.Get("outputs").Exists())
			if scenario.text != "" {
				assert.NotContains(t, response.Body.String(), scenario.text)
			}
		})
	}
}

func setupDubiasChat(t *testing.T) *gin.Engine {
	t.Helper()
	setupRelayRouterTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Channel{}, &model.UserSubscription{}, &model.Log{}, &model.QuotaRefundReceipt{}))
	oldCount, oldLog := constant.CountToken, common.LogConsumeEnabled
	oldBatch, oldCache := common.BatchUpdateEnabled, common.MemoryCacheEnabled
	oldRatio := ratio_setting.ModelRatio2JSONString()
	t.Cleanup(func() {
		model.WaitDetachedQuotaWork(2 * time.Second)
		constant.CountToken, common.LogConsumeEnabled = oldCount, oldLog
		common.BatchUpdateEnabled, common.MemoryCacheEnabled = oldBatch, oldCache
		require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(oldRatio))
	})
	constant.CountToken, common.LogConsumeEnabled = false, true
	common.BatchUpdateEnabled, common.MemoryCacheEnabled = false, false
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"fixture-dubias":1}`))
	service.InitHttpClient()
	engine := gin.New()
	engine.Use(middleware.RequestId())
	SetRelayRouter(engine)
	SetPlaygroundRouter(engine)
	return engine
}

func serveDubiasChat(t *testing.T, challenges []lmfpd.Challenge) *atomic.Int32 {
	t.Helper()
	var hits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		index := int(hits.Add(1)) - 1
		if !assert.Less(t, index, len(challenges)) {
			http.Error(writer, "unexpected probe", http.StatusBadRequest)
			return
		}
		payload, err := io.ReadAll(request.Body)
		assert.NoError(t, err)
		body := gjson.ParseBytes(payload)
		assert.Equal(t, "/v1/chat/completions", request.URL.Path)
		assert.Equal(t, "fixture-dubias", body.Get("model").String())
		assert.False(t, body.Get("group").Exists())
		assert.Len(t, body.Get("messages").Array(), 1)
		assert.Equal(t, challenges[index].Prompt, body.Get("messages.0.content").String())
		numbers := make([]string, challenges[index].ExpectedCount)
		for position := range numbers {
			numbers[position] = strconv.Itoa(1 + (19*index+137*position)%355)
		}
		writer.Header().Set("Content-Type", "application/json")
		_, err = fmt.Fprintf(writer, `{"id":"fixture-%d","object":"chat.completion","model":"fixture-dubias","choices":[{"index":0,"message":{"role":"assistant","content":%q},"finish_reason":"stop"}],"usage":{"prompt_tokens":12,"completion_tokens":332,"total_tokens":344}}`, index, strings.Join(numbers, " "))
		assert.NoError(t, err)
	}))
	t.Cleanup(upstream.Close)
	channel := model.Channel{
		Name: "dubias-vip", BaseURL: &upstream.URL, Type: constant.ChannelTypeOpenAI, Key: "synthetic",
		Status: common.ChannelStatusEnabled, Models: "fixture-dubias", Group: "vip",
	}
	require.NoError(t, channel.Insert())
	return &hits
}

func TestPlaygroundDubiasRoundChargesOnlyThreeSelectedGroupChats(t *testing.T) {
	engine := setupDubiasChat(t)
	bearer, user := newPlaygroundSession(t, "dubias-round", "default")
	post := func(path string, body any) []byte {
		t.Helper()
		raw, err := json.Marshal(body)
		require.NoError(t, err)
		response := servePlayground(engine, playgroundJSONRequest(t, path, bearer, "vip", string(raw)))
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		if path != "/pg/chat/completions" {
			assert.Contains(t, response.Header().Get("Cache-Control"), "no-store")
		}
		return response.Body.Bytes()
	}
	var round struct {
		Group      string            `json:"group"`
		BuiltAt    string            `json:"built_at"`
		Challenges []lmfpd.Challenge `json:"challenges"`
	}
	require.NoError(t, json.Unmarshal(post(dubiasChallengesPath, gin.H{}), &round))
	require.Equal(t, "vip", round.Group)
	require.NotEmpty(t, round.BuiltAt)
	require.Len(t, round.Challenges, 3)
	hits := serveDubiasChat(t, round.Challenges)
	var outputs []lmfpd.Output
	for _, challenge := range round.Challenges {
		require.NotEmpty(t, challenge.Prompt)
		chat := post("/pg/chat/completions", gin.H{
			"model": "fixture-dubias", "stream": false,
			"messages": []gin.H{{"role": "user", "content": challenge.Prompt}},
		})
		text := gjson.GetBytes(chat, "choices.0.message.content").String()
		outputs = append(outputs, lmfpd.Output{Text: text, ExpectedCount: challenge.ExpectedCount})
	}
	result := gjson.ParseBytes(post(dubiasAnalyzePath, gin.H{"outputs": outputs}))
	require.EqualValues(t, 3, hits.Load())
	assert.Equal(t, round.Group, result.Get("group").String())
	assert.Equal(t, round.BuiltAt, result.Get("built_at").String())
	assert.Equal(t, "scored", result.Get("decision").String())
	assert.EqualValues(t, 3, result.Get("used_outputs").Int())
	assert.Len(t, result.Get("results").Array(), 3)
	assert.Equal(t, gjson.Number, result.Get("results.0.probability").Type)
	assertDubiasCharges(t, user)
}

func assertDubiasCharges(t *testing.T, user model.User) {
	t.Helper()
	var charges []model.Log
	require.NoError(t, model.LOG_DB.Where("user_id = ? AND type = ?", user.Id, model.LogTypeConsume).Find(&charges).Error)
	require.Len(t, charges, 3)
	for _, charge := range charges {
		assert.Equal(t, "vip", charge.Group)
		assert.Equal(t, "fixture-dubias", charge.ModelName)
		assert.Equal(t, 344, charge.Quota)
	}
	remaining, err := model.GetUserQuota(user.Id, true)
	require.NoError(t, err)
	assert.Equal(t, user.Quota-3*344, remaining)
	var tokenCount int64
	require.NoError(t, model.DB.Model(&model.Token{}).Where("user_id = ?", user.Id).Count(&tokenCount).Error)
	assert.Zero(t, tokenCount)
}
