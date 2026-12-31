package router

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestDecisionDeploymentPricing(t *testing.T) {
	const public = "jev-latest"
	const deployment = "jev-1.13-free"
	for _, test := range []struct {
		name, pricing string
		published     bool
		charge        int
	}{
		{"internal deployment", `{"jev-latest":2}`, false, 22},
		{"deployment price wins", `{"jev-latest":2,"decisions/jev-1.13-free":3}`, false, 33},
		{"unpriced public target", `{"jev-latest":2}`, true, 0},
		{"missing price", `{}`, false, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			stack := newDecisionStack(t, test.pricing)
			hits := decisionStub{kind: constant.ChannelTypeOpenAI, name: public, handler: func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				assert.NoError(t, err)
				assert.Equal(t, deployment, gjson.GetBytes(body, "model").Str)
				_, _ = io.WriteString(w, decisionGood)
			}}.install(t)
			require.NoError(t, model.DB.Model(&model.Channel{}).Where("name = ?", public).Update("model_mapping", `{"jev-latest":"jev-1.13-free"}`).Error)
			if test.published {
				other := jevStub()
				other.name = deployment
				other.install(t)
			}
			result := serveSystemOneDecision(stack.engine, "/v1/decisions", stack.key, "", fmt.Sprintf(decisionOpenAI, public))
			if test.charge == 0 {
				require.Equal(t, 400, result.Code, result.Body.String())
				require.Zero(t, hits.Load())
				stack.checkCharges(t, 0, 0)
				return
			}
			require.Equal(t, 200, result.Code, result.Body.String())
			require.Equal(t, public, gjson.GetBytes(result.Body.Bytes(), "model").Str)
			require.EqualValues(t, 1, hits.Load())
			stack.checkCharges(t, test.charge, 1)
		})
	}
}

func TestDecisionLunaCacheBilling(t *testing.T) {
	stack := newDecisionStack(t, `{}`)
	require.NoError(t, model.DB.AutoMigrate(&model.PromptCacheEvent{}))
	const name = "gpt-6-luna"
	hits := decisionStub{kind: constant.ChannelTypeOpenAI, name: name, handler: func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/decisions", r.URL.Path)
		_, _ = io.WriteString(w, `{"answers":[{"type":"predicate","name":"urgent","probability":0.9}],
			"usage":{"input_tokens":12000,"output_tokens":0,"input_tokens_details":{
				"cached_tokens":4000,"cache_write_tokens":7000,
				"cache_write_tokens_details":{"ttl_30m_tokens":3000,"ttl_12h_tokens":4000}}}}`)
	}}.install(t)
	result := serveSystemOneDecision(stack.engine, "/v1/decisions", stack.key, "", fmt.Sprintf(decisionOpenAI, name))
	require.Equal(t, 200, result.Code, result.Body.String())
	require.EqualValues(t, 1, hits.Load())
	// One thousand regular input tokens, four thousand reads, three
	// thousand short writes and four thousand long writes cost 757.5 units.
	stack.checkCharges(t, 758, 1)
}

func TestDecisionWorkersAIEnvelope(t *testing.T) {
	stack := newDecisionStack(t, `{}`)
	const name = "@cf/cloudflare/clef-2"
	hits := decisionStub{kind: constant.ChannelCloudflare, name: name, handler: func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/client/v4/accounts/account/ai/run/"+name, r.URL.Path)
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.Equal(t, "clef-2", gjson.GetBytes(body, "model").Str)
		_, _ = io.WriteString(w, `{"success":true,"result":`+decisionGood+`}`)
	}}.install(t)
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("name = ?", name).Update("other", "account").Error)
	result := serveSystemOneDecision(stack.engine, "/v1/decisions", stack.key, "", fmt.Sprintf(decisionOpenAI, name))
	require.Equal(t, 200, result.Code, result.Body.String())
	require.Equal(t, 0.9, gjson.GetBytes(result.Body.Bytes(), "answers.0.probability").Float())
	require.EqualValues(t, 1, hits.Load())
	stack.checkCharges(t, 1, 1)
}

func TestDecisionCompatibleEndpoints(t *testing.T) {
	for _, test := range []struct{ provider, path, header string }{
		{"subq", "/v1/systemone", "Authorization"},
		{"foundry", "/providers/microsoft/v1/systemone", "api-key"},
		{"inception", "/v1/decisions", "Authorization"},
		{"liquid", "/decisions/v1/systemone", "Authorization"},
	} {
		t.Run(test.provider, func(t *testing.T) {
			stack := newDecisionStack(t, `{"decision-private":1}`)
			settings := fmt.Sprintf(`{"decision":{"provider":"%s"}}`, test.provider)
			hits := decisionStub{kind: constant.ChannelTypeSystemOneCompatible, name: "decision-private", settings: settings, handler: func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, test.path, r.URL.Path)
				assert.NotEmpty(t, r.Header.Get(test.header))
				body, err := io.ReadAll(r.Body)
				assert.NoError(t, err)
				assert.Equal(t, "order", gjson.GetBytes(body, "state").Str)
				if test.provider == "subq" {
					assert.Equal(t, gjson.False, gjson.GetBytes(body, "store").Type)
				}
				_, _ = io.WriteString(w, decisionGood)
			}}.install(t)
			result := serveSystemOneDecision(stack.engine, "/v1/decisions", stack.key, "", fmt.Sprintf(decisionOpenAI, "decision-private"))
			require.Equal(t, 200, result.Code, result.Body.String())
			require.EqualValues(t, 1, hits.Load())
			stack.checkCharges(t, 11, 1)
		})
	}
}

func TestDecisionOpenRouterRequiresChannelRestriction(t *testing.T) {
	const name = "typesafe/jev-1.14"
	stack := newDecisionStack(t, `{"typesafe/jev-1.14":1}`)
	hits := decisionStub{kind: constant.ChannelTypeOpenRouter, name: name, settings: `{"decision":{"region":"us"}}`, handler: func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.JSONEq(t, `["approved"]`, gjson.GetBytes(body, "provider.only").Raw)
		assert.Equal(t, gjson.False, gjson.GetBytes(body, "provider.allow_fallbacks").Type)
		assert.Equal(t, "deny", gjson.GetBytes(body, "provider.data_collection").Str)
		_, _ = io.WriteString(w, decisionGood)
	}}.install(t)
	request := fmt.Sprintf(`{"model":"%s","state":"order","questions":{"urgent":{"type":"noul","instructions":"urgent?"}},"provider":{"only":["client"]}}`, name)
	denied := serveSystemOneDecision(stack.engine, "/v1/systemone", stack.key, "", request)
	require.Equal(t, 403, denied.Code, denied.Body.String())
	require.Zero(t, hits.Load())
	override := `{"provider":{"only":["approved"]}}`
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("name = ?", name).Update("param_override", override).Error)
	denied = serveSystemOneDecision(stack.engine, "/v1/systemone", stack.key, "", request)
	require.Equal(t, 403, denied.Code, denied.Body.String())
	require.Zero(t, hits.Load())
	response := serveSystemOneDecision(stack.engine, "/v1/systemone", stack.key, "", fmt.Sprintf(decisionJev, name))
	require.Equal(t, 200, response.Code, response.Body.String())
	override = `{"provider":{"only":["second","approved"]}}`
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("name = ?", name).Update("param_override", override).Error)
	request = strings.Replace(request, `["client"]`, `["client","approved"]`, 1)
	response = serveSystemOneDecision(stack.engine, "/v1/systemone", stack.key, "", request)
	require.Equal(t, 200, response.Code, response.Body.String())
	require.EqualValues(t, 2, hits.Load())
	stack.checkCharges(t, 22, 2)
}

func TestDecisionWebGroundingChargesOnlyAuthorizedTools(t *testing.T) {
	const name = "pplx-decider-latest"
	stack := newDecisionStack(t, `{}`)
	hits := decisionStub{kind: constant.ChannelTypePerplexity, name: name, settings: `{"decision":{"allow_web":true}}`, handler: func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/decisions", r.URL.Path)
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.Equal(t, "web_grounding", gjson.GetBytes(body, "mode").Str)
		_, _ = io.WriteString(w, `{"answers":{"urgent":{"type":"noul","noul":0.9}},
			"usage":{"input_tokens":1000,"output_tokens":0,
			"tool_calls_details":{"search_web":{"invocation":1},"fetch_url":{"invocation":1}}}}`)
	}}.install(t)
	request := fmt.Sprintf(`{"model":"%s","mode":"web_grounding","state":"order","questions":{"urgent":{"type":"noul","instructions":"urgent?"}}}`, name)
	grant := func(permissions string) {
		t.Helper()
		require.NoError(t, model.DB.Model(&model.Token{}).Where("user_id = ?", stack.userID).Updates(map[string]any{"model_limits_enabled": true, "model_limits": permissions}).Error)
	}
	grant(name + ",tools-search")
	denied := serveSystemOneDecision(stack.engine, "/v1/systemone", stack.key, "", request)
	require.Equal(t, 403, denied.Code, denied.Body.String())
	require.Zero(t, hits.Load())
	grant(name + ",tools-search,tools-fetch")
	response := serveSystemOneDecision(stack.engine, "/v1/systemone", stack.key, "", request)
	require.Equal(t, 200, response.Code, response.Body.String())
	require.EqualValues(t, 1, hits.Load())
	stack.checkCharges(t, 10+500+250, 1)
}
