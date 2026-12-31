package router

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/model"
	policy "github.com/186526/new-api/setting/decision_setting"
	"github.com/186526/new-api/setting/gatewaypolicy"
	"github.com/186526/new-api/setting/operation_setting"
	"github.com/186526/new-api/setting/ratio_setting"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const (
	decisionOpenAI = `{"model":"%s","input":"order","questions":[{"type":"predicate","name":"urgent","instructions":"urgent?"}]}`
	decisionJev    = `{"model":"%s","state":"order","questions":{"urgent":{"type":"noul","instructions":"urgent?"}}}`
	decisionGemini = `{"model":"%s","input":"order","questions":{"urgent":{"type":"noul","instructions":"urgent?"}}}`
	decisionGood   = `{"answers":{"urgent":{"type":"noul","noul":0.9}},"usage":{"input_tokens":11,"output_tokens":0}}`
	decisionAlias  = "decision-test-alias"
	decisionFirst  = "gemini-decision-example"
	decisionLast   = "jev-example"
	decisionQuota  = 100_000
)

type decisionStack struct {
	key    string
	userID int
	engine *gin.Engine
	logs   int64
}

func newDecisionStack(t *testing.T, ratios string) decisionStack {
	t.Helper()
	key, user := setupSystemOneTestToken(t)
	allowSystemOneRouterRelay(t)
	previousRetry, originalPolicy := common.RetryTimes, policy.Get()
	quota := operation_setting.GetQuotaSetting()
	previousTrust := quota.TrustQuotaUSD
	t.Cleanup(func() {
		common.RetryTimes = previousRetry
		policy.Publish(originalPolicy)
		quota.TrustQuotaUSD = previousTrust
	})
	quota.TrustQuotaUSD = 0
	common.RetryTimes = 2
	constant.CountToken = true
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(ratios))
	require.NoError(t, model.DB.AutoMigrate(&model.Channel{}, &model.UserSubscription{}, &model.Log{}))
	require.NoError(t, model.DB.Model(&user).Updates(map[string]any{"quota": decisionQuota, "aff_code": "dec01"}).Error)
	require.NoError(t, model.DB.Model(&model.Token{}).Where("user_id = ?", user.Id).Updates(map[string]any{"unlimited_quota": false, "remain_quota": decisionQuota}).Error)
	engine := newPlaygroundRelayEngine(t)
	SetSystemOneRouter(engine)
	return decisionStack{key: key, userID: user.Id, engine: engine, logs: model.ConsumeLogsRecorded()}
}

func (stack decisionStack) checkCharges(t *testing.T, cost, logs int) {
	t.Helper()
	_, ok := model.WaitDetachedQuotaWork(5 * time.Second)
	require.True(t, ok)
	var user model.User
	var token model.Token
	require.NoError(t, model.DB.First(&user, stack.userID).Error)
	require.NoError(t, model.DB.Where("user_id = ?", stack.userID).First(&token).Error)
	require.Equal(t, cost, decisionQuota-user.Quota, "user wallet")
	require.Equal(t, cost, decisionQuota-token.RemainQuota, "token balance")
	require.EqualValues(t, logs, model.ConsumeLogsRecorded()-stack.logs, "consume logs")
}

type decisionStub struct {
	kind     int
	name     string
	settings string
	handler  http.HandlerFunc
}

func (stub decisionStub) install(t *testing.T) *atomic.Int32 {
	t.Helper()
	hits := &atomic.Int32{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		stub.handler(w, r)
	}))
	t.Cleanup(server.Close)
	channel := model.Channel{Type: stub.kind, Name: stub.name, Models: stub.name, Status: common.ChannelStatusEnabled, Key: "test", Group: "default", BaseURL: &server.URL, Setting: &stub.settings}
	require.NoError(t, channel.Insert())
	return hits
}

func jevStub() decisionStub {
	return decisionStub{kind: constant.ChannelTypeTypeSafe, name: decisionLast, handler: func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/systemone" {
			w.WriteHeader(404)
			return
		}
		raw, err := io.ReadAll(r.Body)
		if err != nil || gjson.GetBytes(raw, "model").Str != decisionLast || gjson.GetBytes(raw, "questions.urgent.type").Str != "noul" || gjson.GetBytes(raw, "state").Str != "order" {
			w.WriteHeader(400)
			return
		}
		_, _ = io.WriteString(w, decisionGood)
	}}
}

func TestDecisionProtocolRoutes(t *testing.T) {
	stack := newDecisionStack(t, `{"jev-example":1}`)
	hits := jevStub().install(t)
	bearer, _ := newPlaygroundSession(t, "decision-playground", "default")
	for _, item := range []struct{ path, pg, body, field string }{
		{"/v1/decisions", "/pg/decisions", decisionOpenAI, "answers.0.probability"},
		{"/v1beta/decisions", "/pg/v1beta/decisions", decisionGemini, "answers.urgent.confidence"},
		{"/v1/systemone", "/pg/systemone/v1/systemone", decisionJev, "answers.urgent.noul"},
	} {
		t.Run(item.path, func(t *testing.T) {
			raw := fmt.Sprintf(item.body, decisionLast)
			for _, pair := range []struct{ path, key string }{{item.path, stack.key}, {item.pg, bearer}} {
				denied := serveSystemOneDecision(stack.engine, pair.path, "", "", raw)
				require.Equal(t, 401, denied.Code, denied.Body.String())
				switch item.body {
				case decisionOpenAI:
					require.NotEmpty(t, gjson.GetBytes(denied.Body.Bytes(), "error.message").Str)
				case decisionJev:
					require.True(t, gjson.GetBytes(denied.Body.Bytes(), "detail").Exists())
				case decisionGemini:
					require.Equal(t, "UNAUTHENTICATED", gjson.GetBytes(denied.Body.Bytes(), "error.status").Str)
				}
				response := serveSystemOneDecision(stack.engine, pair.path, pair.key, "", raw)
				require.Equal(t, 200, response.Code, response.Body.String())
				require.Equal(t, 0.9, gjson.GetBytes(response.Body.Bytes(), item.field).Float())
			}
			wrongGroup := servePlayground(stack.engine, playgroundJSONRequest(t, item.pg, bearer, "not-authorized", raw))
			require.Equal(t, 403, wrongGroup.Code, wrongGroup.Body.String())
		})
	}
	require.EqualValues(t, 6, hits.Load())
	stack.checkCharges(t, 33, 6)
}

func installDecisionAlias(failover bool) {
	alias := policy.Alias{Name: decisionAlias, Failover: failover, Members: []policy.Member{{Model: decisionFirst, Provider: "gemini"}, {Model: decisionLast, Provider: "typesafe"}}}
	policy.Publish(&policy.Policy{Enabled: true, Aliases: map[string]policy.Alias{decisionAlias: alias}})
}

func TestDecisionAmbiguousUpstreamStopsFailover(t *testing.T) {
	for _, test := range []struct {
		name             string
		status           int
		body             string
		charge, response int
	}{
		{"service unavailable", 503, `{"error":{"status":"UNAVAILABLE"}}`, 0, 503},
		{"upstream disconnected", 0, "", 0, 502},
		{"malformed answer with usage", 200, `{"answers":{},"usage":{"total_input_tokens":9,"total_output_tokens":0}}`, 9, 502},
		{"rate limited with usage", 429, `{"error":{"status":"RESOURCE_EXHAUSTED"},"usage":{"total_input_tokens":9,"total_output_tokens":0}}`, 9, 429},
	} {
		t.Run(test.name, func(t *testing.T) {
			stack := newDecisionStack(t, `{"gemini-decision-example":1,"jev-example":1}`)
			installDecisionAlias(true)
			first := decisionStub{kind: constant.ChannelTypeGemini, name: decisionFirst, handler: func(w http.ResponseWriter, r *http.Request) {
				if test.status == 0 {
					panic(http.ErrAbortHandler)
				}
				w.WriteHeader(test.status)
				_, _ = io.WriteString(w, test.body)
			}}.install(t)
			last := jevStub().install(t)
			response := serveSystemOneDecision(stack.engine, "/v1/decisions", stack.key, "", fmt.Sprintf(decisionOpenAI, decisionAlias))
			require.Equal(t, test.response, response.Code, response.Body.String())
			require.True(t, gjson.GetBytes(response.Body.Bytes(), "error").IsObject())
			require.EqualValues(t, 1, first.Load())
			require.Zero(t, last.Load())
			logs := 0
			if test.charge > 0 {
				logs = 1
			}
			stack.checkCharges(t, test.charge, logs)
		})
	}
}

func TestDecisionAliasPermissionsAndOverrides(t *testing.T) {
	for _, test := range []struct {
		grants, prices string
		status, charge int
	}{
		{decisionAlias, `{"jev-example":1}`, 403, 0},
		{decisionLast, `{"jev-example":1}`, 403, 0},
		{decisionAlias + "," + decisionLast, `{}`, 400, 0},
		{decisionAlias + "," + decisionLast, `{"jev-example":1,"decisions/jev-example":2}`, 200, 22},
		{decisionAlias + "," + decisionLast, `{"jev-example":1,"decisions/jev-example":2,"decision-test-alias":3}`, 200, 33},
	} {
		t.Run(test.grants+test.prices, func(t *testing.T) {
			stack := newDecisionStack(t, test.prices)
			installDecisionAlias(true)
			require.NoError(t, model.DB.Model(&model.Token{}).Where("user_id = ?", stack.userID).Updates(map[string]any{"model_limits_enabled": true, "model_limits": test.grants}).Error)
			hits := jevStub().install(t)
			response := serveSystemOneDecision(stack.engine, "/v1/decisions", stack.key, "", fmt.Sprintf(decisionOpenAI, decisionAlias))
			require.Equal(t, test.status, response.Code, response.Body.String())
			if test.charge > 0 {
				require.EqualValues(t, 1, hits.Load())
				stack.checkCharges(t, test.charge, 1)
				return
			}
			require.Zero(t, hits.Load())
			stack.checkCharges(t, 0, 0)
		})
	}
}

func TestDecisionRefusalBilledOnce(t *testing.T) {
	stack := newDecisionStack(t, `{"gpt-6-luna-test":2}`)
	hits := decisionStub{kind: constant.ChannelTypeOpenAI, name: "gpt-6-luna-test", handler: func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/decisions", r.URL.Path)
		_, _ = io.WriteString(w, `{"answers":[{"type":"refusal","name":"urgent"}],"usage":{"input_tokens":10,"output_tokens":0}}`)
	}}.install(t)
	response := serveSystemOneDecision(stack.engine, "/v1/systemone", stack.key, "", fmt.Sprintf(decisionJev, "gpt-6-luna-test"))
	require.Equal(t, 422, response.Code, response.Body.String())
	require.Equal(t, "content_refusal", gjson.GetBytes(response.Body.Bytes(), "detail.error_type").Str, response.Body.String())
	require.EqualValues(t, 1, hits.Load())
	stack.checkCharges(t, 20, 1)
}

func TestDecisionFailoverPolicy(t *testing.T) {
	for _, test := range []struct {
		name   string
		enable bool
		next   string
	}{
		{"disabled", false, `{"decision":{"region":"eu"}}`},
		{"different data region", true, `{"decision":{"region":"us"}}`},
		{"retains requests", true, `{"decision":{"region":"eu","store":true}}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			stack := newDecisionStack(t, `{"gemini-decision-example":1,"jev-example":1}`)
			installDecisionAlias(test.enable)
			first := decisionStub{kind: constant.ChannelTypeGemini, name: decisionFirst, settings: `{"decision":{"region":"eu"}}`, handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(429)
				_, _ = io.WriteString(w, `{"error":{"status":"RESOURCE_EXHAUSTED"}}`)
			}}.install(t)
			stub := jevStub()
			stub.settings = test.next
			last := stub.install(t)
			response := serveSystemOneDecision(stack.engine, "/v1/decisions", stack.key, "", fmt.Sprintf(decisionOpenAI, decisionAlias))
			require.Equal(t, 429, response.Code, response.Body.String())
			require.EqualValues(t, 1, first.Load())
			require.Zero(t, last.Load())
			stack.checkCharges(t, 0, 0)
		})
	}
}

func TestDecisionFailoverBilling(t *testing.T) {
	for _, test := range []struct {
		name                           string
		previous, next, status, charge int
	}{
		{"free to paid", 0, 2, 200, 22},
		{"expensive to cheap", 50, 1, 200, 11},
		{"cheap to expensive", 1, 10, 200, 110},
		{"unaffordable supplement", 1, 100000, 403, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			stack := newDecisionStack(t, fmt.Sprintf(`{"gemini-decision-example":%d,"jev-example":%d}`, test.previous, test.next))
			installDecisionAlias(true)
			first := decisionStub{kind: constant.ChannelTypeGemini, name: decisionFirst, handler: func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, "/v1beta/decisions", r.URL.Path)
				assert.Equal(t, "test", r.Header.Get("x-goog-api-key"))
				w.WriteHeader(429)
				_, _ = io.WriteString(w, `{"error":{"status":"RESOURCE_EXHAUSTED"}}`)
			}}.install(t)
			last := jevStub().install(t)
			response := serveSystemOneDecision(stack.engine, "/v1/decisions", stack.key, "", fmt.Sprintf(decisionOpenAI, decisionAlias))
			require.Equal(t, test.status, response.Code, response.Body.String())
			require.EqualValues(t, 1, first.Load())
			if test.status == 200 {
				require.Equal(t, decisionAlias, gjson.GetBytes(response.Body.Bytes(), "model").Str)
				require.EqualValues(t, 1, last.Load())
				stack.checkCharges(t, test.charge, 1)
			} else {
				require.Zero(t, last.Load())
				stack.checkCharges(t, 0, 0)
			}
		})
	}
}

func TestDecisionSingleBudgetHoldAcrossFailover(t *testing.T) {
	stack := newDecisionStack(t, `{"gemini-decision-example":0,"jev-example":1}`)
	installDecisionAlias(true)
	server := miniredis.RunT(t)
	oldClient, enabled, oldPolicy := common.RDB, common.RedisEnabled, gatewaypolicy.Get()
	common.RDB = redis.NewClient(&redis.Options{Addr: server.Addr()})
	common.RedisEnabled = true
	gatewaypolicy.Publish(gatewaypolicy.Policy{Enabled: true, Limits: []gatewaypolicy.Limit{{Round: 100_000}}})
	t.Cleanup(func() {
		gatewaypolicy.Publish(oldPolicy)
		require.NoError(t, common.RDB.Close())
		common.RDB, common.RedisEnabled = oldClient, enabled
	})
	const bounded = `{"decision":{"context":1024}}`
	first := decisionStub{kind: constant.ChannelTypeGemini, name: decisionFirst, settings: bounded, handler: func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(429)
		_, _ = io.WriteString(w, `{"error":{"status":"RESOURCE_EXHAUSTED"}}`)
	}}.install(t)
	stub := jevStub()
	stub.settings = bounded
	last := stub.install(t)
	response := serveSystemOneDecision(stack.engine, "/v1/decisions", stack.key, "", fmt.Sprintf(decisionOpenAI, decisionAlias))
	require.Equal(t, 200, response.Code, response.Body.String())
	require.EqualValues(t, 1, first.Load())
	require.EqualValues(t, 1, last.Load())
	stack.checkCharges(t, 11, 1)
	keys, err := common.RDB.Keys(t.Context(), "gateway:budget:v1:*:round:*").Result()
	require.NoError(t, err)
	require.Len(t, keys, 1)
	balances, err := common.RDB.HGetAll(t.Context(), keys[0]).Result()
	require.NoError(t, err)
	require.Equal(t, "11", balances["total"])
	require.Equal(t, "0", balances["live"])
}
