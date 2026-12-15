package controller

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relay"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/image_compression_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const imageLimitRelayChannelId = 4343

// imageLimitUpstream answers every attempt with a fixed chat completion and
// counts the attempts, so a test can tell that the request reached it.
type imageLimitUpstream struct {
	server   *httptest.Server
	attempts atomic.Int32
}

func newImageLimitUpstream(t *testing.T) *imageLimitUpstream {
	t.Helper()
	upstream := &imageLimitUpstream{}
	upstream.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstream.attempts.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"img-limit","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`)
	}))
	t.Cleanup(upstream.server.Close)
	return upstream
}

// TestRelayRefusesTheImagePastTheChannelLimit reproduces the production
// request: the distributor already selected the channel, so the relay path
// holds a stub without settings. A request with one image more than the
// channel allows must be refused locally instead of being sent upstream.
func TestRelayRefusesTheImagePastTheChannelLimit(t *testing.T) {
	cleanup := allowImageLimitRelayModel(t)
	defer cleanup()

	upstream := newImageLimitUpstream(t)
	gateway := imageLimitRelayGateway(t, upstream.server.URL, 20)
	defer gateway.Close()

	response, err := http.Post(gateway.URL+"/v1/chat/completions", "application/json", strings.NewReader(imageLimitRelayBody(t, 21)))
	require.NoError(t, err)
	defer response.Body.Close()

	assert.Equal(t, http.StatusBadRequest, response.StatusCode)
	var body struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	require.NoError(t, json.NewDecoder(response.Body).Decode(&body))
	assert.Equal(t, "image_count_exceeded", body.Error.Code)
	assert.Contains(t, body.Error.Message, "Total number of images (21) exceeds the maximum allowed of 20")
	assertImageCountWording(t, body.Error.Message)
	assert.Equal(t, int32(0), upstream.attempts.Load(), "the request never reaches the upstream")
}

// TestRelaySendsTheImagesWithinTheChannelLimit covers the allowing side of the
// same path: at exactly the limit the request goes out, so the client gets the
// upstream's own answer. A local refusal and an upstream error are told apart
// by the answer body, not only by the status. This test cannot tell the limit
// apart from a zero limit: both let the request out. The limit the check reads
// is asserted in TestRelayRefusesTheImagesPastALowerChannelLimit and in the
// relay package's unit tests.
func TestRelaySendsTheImagesWithinTheChannelLimit(t *testing.T) {
	cleanup := allowImageLimitRelayModel(t)
	defer cleanup()

	upstream := newImageLimitUpstream(t)
	gateway := imageLimitRelayGateway(t, upstream.server.URL, 20)
	defer gateway.Close()

	response, err := http.Post(gateway.URL+"/v1/chat/completions", "application/json", strings.NewReader(imageLimitRelayBody(t, 20)))
	require.NoError(t, err)
	defer response.Body.Close()

	payload, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, response.StatusCode, "response body: %s", payload)
	assert.Equal(t, int32(1), upstream.attempts.Load(), "20 images reach the upstream exactly once")
	var body struct {
		ID      string `json:"id"`
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	require.NoError(t, json.Unmarshal(payload, &body))
	assert.Equal(t, "img-limit", body.ID, "the client gets the upstream's answer")
	require.Len(t, body.Choices, 1)
	assert.Equal(t, "ok", body.Choices[0].Message.Content)
}

// TestRelayRefusesTheImagesPastALowerChannelLimit proves the configured value
// reaches the check on the real relay path: the same 20-image request is sent,
// the channel limit is 19, and the refusal names 19. The request would pass a
// zero limit and a limit of 20, so this is the case that tells the limit apart.
func TestRelayRefusesTheImagesPastALowerChannelLimit(t *testing.T) {
	cleanup := allowImageLimitRelayModel(t)
	defer cleanup()

	upstream := newImageLimitUpstream(t)
	gateway := imageLimitRelayGateway(t, upstream.server.URL, 19)
	defer gateway.Close()

	response, err := http.Post(gateway.URL+"/v1/chat/completions", "application/json", strings.NewReader(imageLimitRelayBody(t, 20)))
	require.NoError(t, err)
	defer response.Body.Close()

	payload, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	require.Equal(t, http.StatusBadRequest, response.StatusCode, "response body: %s", payload)
	var body struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(payload, &body))
	assert.Equal(t, "image_count_exceeded", body.Error.Code)
	assert.Contains(t, body.Error.Message, "Total number of images (20) exceeds the maximum allowed of 19")
	assertImageCountWording(t, body.Error.Message)
	assert.Equal(t, int32(0), upstream.attempts.Load(), "the request never reaches the upstream")
}

// TestRelayRefusesTheImagePastTheModelLimit covers the measured Mistral
// channel: one channel-wide limit of 20 serves two upstream models, one of
// them limiting a request to 8. The client asks for the alias and the channel
// maps it to the upstream name, so the per-model limit must be found through
// the mapping the distributor stored.
func TestRelayRefusesTheImagePastTheModelLimit(t *testing.T) {

	cleanup := allowImageLimitRelayModel(t)
	defer cleanup()

	upstream := newImageLimitUpstream(t)
	channel := imageLimitRelayChannel{Limit: 20, ModelLimits: map[string]int{imageLimitMappedUpstreamModel: 8}}
	gateway := imageLimitRelayGatewayWithModel(t, upstream.server.URL, channel, imageLimitMappedModelAlias, imageLimitModelMapping())
	defer gateway.Close()

	refused, err := http.Post(gateway.URL+"/v1/chat/completions", "application/json", strings.NewReader(imageLimitRelayBodyForModel(t, 9, imageLimitMappedModelAlias)))
	require.NoError(t, err)
	defer refused.Body.Close()

	payload, err := io.ReadAll(refused.Body)
	require.NoError(t, err)
	require.Equal(t, http.StatusBadRequest, refused.StatusCode, "response body: %s", payload)
	var body struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(payload, &body))
	assert.Equal(t, "image_count_exceeded", body.Error.Code)
	assert.Contains(t, body.Error.Message, "Total number of images (9) exceeds the maximum allowed of 8")
	assertImageCountWording(t, body.Error.Message)
	assert.Equal(t, int32(0), upstream.attempts.Load(), "the channel-wide 20 never lets the request out")

	// 21 images pass the model limit and the channel limit both, so the
	// channel-wide value is still read where no model limit applies.
	sent, err := http.Post(gateway.URL+"/v1/chat/completions", "application/json", strings.NewReader(imageLimitRelayBodyForModel(t, 21, "unlisted-model")))
	require.NoError(t, err)
	defer sent.Body.Close()
	payload, err = io.ReadAll(sent.Body)
	require.NoError(t, err)
	require.Equal(t, http.StatusBadRequest, sent.StatusCode, "response body: %s", payload)
	require.NoError(t, json.Unmarshal(payload, &body))
	assert.Contains(t, body.Error.Message, "Total number of images (21) exceeds the maximum allowed of 20")
	assertImageCountWording(t, body.Error.Message)
	assert.Equal(t, int32(0), upstream.attempts.Load())
}

// TestRelayRefusesARequestTheModelMappingCannotResolve covers a channel whose
// model_mapping forms a cycle. The relay would fail such a request with
// model_mapping_contains_cycle after its images passed the channel-wide 20, so
// the image check must refuse it first and never let it leave the gateway.
func TestRelayRefusesARequestTheModelMappingCannotResolve(t *testing.T) {
	cleanup := allowImageLimitRelayModel(t)
	defer cleanup()

	upstream := newImageLimitUpstream(t)
	channel := imageLimitRelayChannel{Limit: 20, ModelLimits: map[string]int{imageLimitMappedUpstreamModel: 8}}
	cycle := `{"` + imageLimitMappedModelAlias + `":"` + imageLimitMappedUpstreamModel + `","` + imageLimitMappedUpstreamModel + `":"` + imageLimitMappedModelAlias + `"}`
	gateway := imageLimitRelayGatewayWithModel(t, upstream.server.URL, channel, imageLimitMappedModelAlias, cycle)
	defer gateway.Close()

	response, err := http.Post(gateway.URL+"/v1/chat/completions", "application/json", strings.NewReader(imageLimitRelayBodyForModel(t, 9, imageLimitMappedModelAlias)))
	require.NoError(t, err)
	defer response.Body.Close()

	payload, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	require.Equal(t, http.StatusBadRequest, response.StatusCode, "response body: %s", payload)
	assert.Contains(t, string(payload), "model_mapping_contains_cycle")
	assert.Equal(t, int32(0), upstream.attempts.Load(), "the request never reaches the upstream")
}

// allowImageLimitRelayModel takes the test off token counting, billing and
// consume logging: the model has a zero ratio, so the relay reaches the image
// check without a wallet pre-consume on a database user, quota settlement
// accumulates in memory (BatchUpdateEnabled) instead of writing to a database
// the test does not open, and no consume log is recorded, which would read the
// user setting through the user cache. Every setting is restored when the test
// ends.
func allowImageLimitRelayModel(t *testing.T) func() {
	t.Helper()
	previousCount := constant.CountToken
	previousRatios := ratio_setting.GetModelRatioCopy()
	previousBatchUpdate := common.BatchUpdateEnabled
	previousLogConsume := common.LogConsumeEnabled
	quotaSetting := operation_setting.GetQuotaSetting()
	previousFreeModelPreConsume := quotaSetting.EnableFreeModelPreConsume
	constant.CountToken = false
	common.BatchUpdateEnabled = true
	common.LogConsumeEnabled = false
	quotaSetting.EnableFreeModelPreConsume = false
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(
		`{"mistral-large-latest": 0, "`+imageLimitMappedModelAlias+`": 0, "unlisted-model": 0}`))
	return func() {
		constant.CountToken = previousCount
		common.BatchUpdateEnabled = previousBatchUpdate
		common.LogConsumeEnabled = previousLogConsume
		quotaSetting.EnableFreeModelPreConsume = previousFreeModelPreConsume
		ratios, err := json.Marshal(previousRatios)
		if err == nil {
			_ = ratio_setting.UpdateModelRatioByJSONString(string(ratios))
		}
	}
}

// imageLimitRelayGateway serves Relay on the context the distributor filled for
// a selected channel, which is the path whose channel object is a stub. The
// channel base URL points at the test upstream, so a request that passes the
// image check really leaves the gateway.
func imageLimitRelayGateway(t *testing.T, upstreamURL string, imageLimit int) *httptest.Server {
	t.Helper()
	engine := gin.New()
	engine.POST("/v1/chat/completions", func(c *gin.Context) {
		selectDistributorChannel(c, upstreamURL, imageLimit)
		Relay(c, types.RelayFormatOpenAI)
	})
	return httptest.NewServer(engine)
}

func selectDistributorChannel(c *gin.Context, upstreamURL string, imageLimit int) {
	selectDistributorChannelOfType(c, upstreamURL, imageLimit, constant.ChannelTypeMistral)
}

func selectDistributorChannelOfType(c *gin.Context, upstreamURL string, imageLimit int, channelType int) {
	common.SetContextKey(c, constant.ContextKeyOriginalModel, "mistral-large-latest")
	common.SetContextKey(c, constant.ContextKeyChannelId, imageLimitRelayChannelId)
	common.SetContextKey(c, constant.ContextKeyChannelName, "mistral")
	common.SetContextKey(c, constant.ContextKeyChannelType, channelType)
	common.SetContextKey(c, constant.ContextKeyChannelSetting, dto.ChannelSettings{MaxImagesPerRequest: imageLimit})
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, upstreamURL)
	common.SetContextKey(c, constant.ContextKeyChannelKey, "image-limit-test-key")
	common.SetContextKey(c, constant.ContextKeyChannelAutoBan, true)
	common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
	common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
}

const (
	imageLimitMappedModelAlias    = "glm-5.3-flash"
	imageLimitMappedUpstreamModel = "zai-glm-5-3-flash"
)

func imageLimitModelMapping() string {
	return `{"` + imageLimitMappedModelAlias + `":"` + imageLimitMappedUpstreamModel + `"}`
}

// imageLimitRelayChannel is the channel settings the distributor stores for
// the selected channel.
type imageLimitRelayChannel struct {
	Limit       int
	ModelLimits map[string]int
}

func imageLimitRelayGatewayWithModel(t *testing.T, upstreamURL string, channel imageLimitRelayChannel, firstModel string, modelMapping string) *httptest.Server {
	t.Helper()
	engine := gin.New()
	engine.POST("/v1/chat/completions", func(c *gin.Context) {
		model := firstModel
		if requested := parseBodyModel(c); requested != "" {
			model = requested
		}
		selectDistributorChannelWithModel(c, upstreamURL, channel, model, modelMapping)
		Relay(c, types.RelayFormatOpenAI)
	})
	return httptest.NewServer(engine)
}

// parseBodyModel reads the model of the request the way the distributor's
// own model lookup sees it, which is what the client asked for.
func parseBodyModel(c *gin.Context) string {
	if c.Request == nil || c.Request.Body == nil {
		return ""
	}
	raw, err := io.ReadAll(c.Request.Body)
	if err != nil {
		return ""
	}
	c.Request.Body = io.NopCloser(bytes.NewReader(raw))
	var body struct {
		Model string `json:"model"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return ""
	}
	return body.Model
}

func selectDistributorChannelWithModel(c *gin.Context, upstreamURL string, channel imageLimitRelayChannel, model string, modelMapping string) {
	common.SetContextKey(c, constant.ContextKeyOriginalModel, model)
	common.SetContextKey(c, constant.ContextKeyChannelId, imageLimitRelayChannelId)
	common.SetContextKey(c, constant.ContextKeyChannelName, "mistral")
	common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeMistral)
	common.SetContextKey(c, constant.ContextKeyChannelSetting, dto.ChannelSettings{
		MaxImagesPerRequest: channel.Limit,
		MaxImagesPerModel:   channel.ModelLimits,
	})
	common.SetContextKey(c, constant.ContextKeyChannelModelMapping, modelMapping)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, upstreamURL)
	common.SetContextKey(c, constant.ContextKeyChannelKey, "image-limit-test-key")
	common.SetContextKey(c, constant.ContextKeyChannelAutoBan, true)
	common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
	common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
}

func imageLimitRelayBodyForModel(t *testing.T, images int, model string) string {
	t.Helper()
	return imageLimitRelayBodyWithModel(t, images, model)
}

func imageLimitRelayBody(t *testing.T, images int) string {
	t.Helper()
	parts := make([]map[string]any, 0, images+1)
	parts = append(parts, map[string]any{"type": "text", "text": "look"})
	for i := 0; i < images; i++ {
		parts = append(parts, map[string]any{
			"type":      "image_url",
			"image_url": map[string]any{"url": "data:image/png;base64," + strconv.Itoa(i)},
		})
	}
	return imageLimitRelayBodyWithModel(t, images, "mistral-large-latest")
}

func imageLimitRelayBodyWithModel(t *testing.T, images int, model string) string {
	t.Helper()
	parts := make([]map[string]any, 0, images+1)
	parts = append(parts, map[string]any{"type": "text", "text": "look"})
	for i := 0; i < images; i++ {
		parts = append(parts, map[string]any{
			"type":      "image_url",
			"image_url": map[string]any{"url": "data:image/png;base64," + strconv.Itoa(i)},
		})
	}
	body, err := json.Marshal(map[string]any{
		"model":    model,
		"messages": []map[string]any{{"role": "user", "content": parts}},
	})
	require.NoError(t, err)
	return string(body)
}

// imageCeilingReply is the 400 measured on api.mistral.ai for the ninth image
// of a model that allows 8.
const imageCeilingReply = `{"object":"error","message":"Total number of images exceeds the maximum allowed of 8.","type":"invalid_request_invalid_args","code":"3051"}`

// commandCodeTurnCeilingMessage is the message measured on Command Code, the
// model deepseek-v4.1-flash-dedicated behind channels 3 and 4, for a request
// whose current turn holds 20 images. The ceiling counts the images after the
// last assistant message, so it is per turn rather than per request.
const commandCodeTurnCeilingMessage = "This turn adds 20 images (the images after the last assistant message); " +
	"deepseek-v4.1-flash-dedicated takes at most 8 new images per turn. " +
	"Images earlier in the conversation do not count."

// commandCodeTurnCeilingReply is that refusal as the upstream sends it: a 400
// whose error object carries the message, the type, the code and the param.
const commandCodeTurnCeilingReply = `{"error":{"message":"This turn adds 20 images (the images after the last assistant message); deepseek-v4.1-flash-dedicated takes at most 8 new images per turn. Images earlier in the conversation do not count.","type":"invalid_request_error","code":"bad_request","param":"messages"}}`

// imageCeilingHint is the action every image refusal closes with when the
// wording names only the ceiling, as the measured api.mistral.ai reply does:
// the client is told to delete images, without a count.
const imageCeilingHint = "Delete images from the conversation and retry."

// imageCeilingHintPattern matches the closing action of a refusal, with or
// without the number of images to delete.
var imageCeilingHintPattern = regexp.MustCompile(`Delete (?:at least \d+ )?images? from the conversation and retry\.`)

// requireImageCeilingMessageToldOnce requires the message of a refusal to end
// with the action exactly once and to carry the upstream envelope nowhere: an
// adaptor and the retry loop both translate a refusal, and a translation that
// is not idempotent appends the action a second time.
func requireImageCeilingMessageToldOnce(t *testing.T, message string) {
	t.Helper()
	assert.Equal(t, 1, len(imageCeilingHintPattern.FindAllString(message, -1)), "the action is told once: %s", message)
	assert.Regexp(t, imageCeilingHintPattern.String()+`( \(request id: .*\))?$`, message, "the message closes with the action: %s", message)
	assert.NotContains(t, message, `"object":"error"`, "the upstream envelope stays out of the message: %s", message)
}

// imageCeilingWording is the phrase that makes a client read a 400 as a context
// overflow. Kimi Code 2.4.1 on Chat Completions matches its message against
// /context[ _-]?length/i and never reads error.code. Compacting never lowers the
// image count the upstream reads, so an image refusal must not carry it.
var imageCeilingWording = regexp.MustCompile(`(?i)context[ _-]?length`)

// assertImageCountWording checks the message a client reads asks for the
// images to be deleted and does not read as a context overflow.
func assertImageCountWording(t *testing.T, message string) {
	t.Helper()
	assert.NotRegexp(t, imageCeilingWording, message, "the client does not compact a conversation that keeps every image")
	assert.Regexp(t, imageCeilingHintPattern, message, "the client is told to delete images")
	assert.Equal(t, 1, len(imageCeilingHintPattern.FindAllString(message, -1)), "the action is told once: %s", message)
}

// imageCeilingUpstream answers every attempt with a fixed status and body and
// counts the attempts, so a test can tell how many times the upstream was
// called and whether a retry happened.
type imageCeilingUpstream struct {
	server   *httptest.Server
	attempts atomic.Int32
}

func newImageCeilingUpstream(t *testing.T, statusCode int, body string) *imageCeilingUpstream {
	t.Helper()
	upstream := &imageCeilingUpstream{}
	upstream.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstream.attempts.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(statusCode)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(upstream.server.Close)
	return upstream
}

// imageCeilingGateway serves Relay on the context the distributor filled for a
// selected channel, with the channel base URL pointing at the test upstream, so
// the request really leaves the gateway. The channel allows no local image
// limit, which is how a 400 for the image count reaches the client today.
func imageCeilingGateway(t *testing.T, upstreamURL string, relayFormat types.RelayFormat) *httptest.Server {
	t.Helper()
	path := "/v1/chat/completions"
	channelType := constant.ChannelTypeMistral
	if relayFormat == types.RelayFormatClaude {
		// The Mistral adaptor of this fork has no Claude request conversion, so
		// the Claude envelope is exercised on a channel that does.
		path, channelType = "/v1/messages", constant.ChannelTypeAnthropic
	}
	engine := gin.New()
	engine.POST(path, func(c *gin.Context) {
		selectDistributorChannel(c, upstreamURL, 0)
		common.SetContextKey(c, constant.ContextKeyChannelType, channelType)
		Relay(c, relayFormat)
	})
	return httptest.NewServer(engine)
}

// imageCeilingGatewayOnChannel is imageCeilingGateway on the given channel id,
// so a case that asserts on what the relay learned for a channel does not share
// that entry with the cases that use the default one.
func imageCeilingGatewayOnChannel(t *testing.T, upstreamURL string, relayFormat types.RelayFormat, channelId int) *httptest.Server {
	t.Helper()
	path := "/v1/chat/completions"
	if relayFormat == types.RelayFormatClaude {
		path = "/v1/messages"
	}
	engine := gin.New()
	engine.POST(path, func(c *gin.Context) {
		selectDistributorChannel(c, upstreamURL, 0)
		common.SetContextKey(c, constant.ContextKeyChannelId, channelId)
		Relay(c, relayFormat)
	})
	return httptest.NewServer(engine)
}

func postImageCeiling(t *testing.T, gatewayURL string, relayFormat types.RelayFormat, body string) (int, []byte) {
	t.Helper()
	path := "/v1/chat/completions"
	if relayFormat == types.RelayFormatClaude {
		path = "/v1/messages"
	}
	response, err := http.Post(gatewayURL+path, "application/json", strings.NewReader(body))
	require.NoError(t, err)
	defer response.Body.Close()
	payload, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	return response.StatusCode, payload
}

// imageCeilingClaudeBody asks for a Claude reply with the given number of
// image blocks, which is the request the relay counts for the image limit.
func imageCeilingClaudeBody(t *testing.T, images int) string {
	t.Helper()
	blocks := make([]map[string]any, 0, images+1)
	blocks = append(blocks, map[string]any{"type": "text", "text": "look"})
	for i := 0; i < images; i++ {
		blocks = append(blocks, map[string]any{
			"type":   "image",
			"source": map[string]any{"type": "base64", "media_type": "image/png", "data": "aGVsbG8="},
		})
	}
	body, err := json.Marshal(map[string]any{
		"model":      "mistral-large-latest",
		"max_tokens": 16,
		"messages":   []map[string]any{{"role": "user", "content": blocks}},
	})
	require.NoError(t, err)
	return string(body)
}

// allowImageCeilingRelay takes the test off token counting, billing and consume
// logging the same way allowImageLimitRelayModel does, and gives the relay a
// retry budget: common.RetryTimes defaults to zero, so without it a retry could
// never happen and the tests could not tell a translated error from a retried
// one. The channel health setting is the production one, so the disable
// decision is read as the relay makes it.
func allowImageCeilingRelay(t *testing.T) func() {
	t.Helper()
	cleanup := allowImageLimitRelayModel(t)
	previousRetryTimes := common.RetryTimes
	previousAutoDisable := common.AutomaticDisableChannelEnabled
	common.RetryTimes = 2
	common.AutomaticDisableChannelEnabled = true
	return func() {
		common.RetryTimes = previousRetryTimes
		common.AutomaticDisableChannelEnabled = previousAutoDisable
		cleanup()
	}
}

// TestRelayTranslatesAnUpstreamImageCeiling covers a channel whose local limit
// lets the request out and whose upstream refuses it for the image count. The
// client must read the response in the image count code with the images to
// delete named, the attempt must be counted once, the request must not be
// retried on another channel, and the channel must be judged by the translated
// error. The second case is the per-turn ceiling measured on Command Code
// behind channels 3 and 4.
func TestRelayTranslatesAnUpstreamImageCeiling(t *testing.T) {
	for _, tc := range []struct {
		name        string
		relayFormat types.RelayFormat
		reply       string
		ceiling     string
		body        func(t *testing.T) string
	}{
		{
			name: "openai", relayFormat: types.RelayFormatOpenAI, reply: imageCeilingReply,
			ceiling: "Total number of images exceeds the maximum allowed of 8.",
			body:    func(t *testing.T) string { return imageLimitRelayBody(t, 9) },
		},
		{
			name: "claude", relayFormat: types.RelayFormatClaude, reply: imageCeilingReply,
			ceiling: "Total number of images exceeds the maximum allowed of 8.",
			body:    func(t *testing.T) string { return imageCeilingClaudeBody(t, 9) },
		},
		{
			name: "command code per turn", relayFormat: types.RelayFormatOpenAI,
			reply: commandCodeTurnCeilingReply, ceiling: "takes at most 8 new images per turn",
			body: func(t *testing.T) string { return imageLimitRelayBodyForModel(t, 20, "deepseek-v4.1-flash-dedicated") },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cleanup := allowImageCeilingRelay(t)
			defer cleanup()

			upstream := newImageCeilingUpstream(t, http.StatusBadRequest, tc.reply)
			gateway := imageCeilingGateway(t, upstream.server.URL, tc.relayFormat)
			defer gateway.Close()

			statusCode, payload := postImageCeiling(t, gateway.URL, tc.relayFormat, tc.body(t))
			code, message := imageCeilingEnvelope(t, tc.relayFormat, statusCode, payload)

			assert.Equal(t, http.StatusBadRequest, statusCode, "response body: %s", payload)
			assert.Equal(t, "image_count_exceeded", code)
			assert.Contains(t, message, tc.ceiling, "the ceiling the upstream named reaches the client")
			assertImageCountWording(t, message)
			assert.Equal(t, int32(1), upstream.attempts.Load(), "the upstream is attempted once and never retried")
		})
	}
}

// claudeImageCeilingReply is the image ceiling as a Claude upstream writes it:
// the measured sentence inside the error envelope of the Anthropic Messages
// API. The Claude handler raises its own error from that envelope rather than
// from the status the upstream answered with, so the status is what decides
// whether the retry loop recognizes the refusal.
const claudeImageCeilingReply = `{"type":"error","error":{"type":"invalid_request_error","message":"Total number of images exceeds the maximum allowed of 8."}}`

// claudeImageCeilingStreamReply is the same envelope as an upstream writes it
// into a stream: an event named for the error, then the envelope on its data
// line.
const claudeImageCeilingStreamReply = "event: error\ndata: " + claudeImageCeilingReply + "\n\n"

// imageCeilingLearningChannelSequence hands each invocation of the
// learned-ceiling case a channel id no earlier invocation used. The learned
// ceiling is kept in a process-wide store keyed by channel and model, so a
// fixed id — and the case's own name, which repeats when the test binary runs it
// more than once — would hand a later invocation the value an earlier one
// stored. This case must start from nothing for its assertion on the second
// request to mean anything.
var imageCeilingLearningChannelSequence atomic.Int32

// imageCeilingLearningChannelId returns the channel id of this invocation.
func imageCeilingLearningChannelId() int {
	return int(imageCeilingLearningChannelSequence.Add(1)) + imageCeilingLearningChannelBase
}

const imageCeilingLearningChannelBase = 4344

// imageCeilingCountingUpstream answers with a chat completion and keeps the
// image count of every request body it receives, so a test can assert what the
// relay actually sent rather than what it meant to send. The body is the one
// the Mistral adaptor wrote, so the images are counted the way the upstream
// reads them.
type imageCeilingCountingUpstream struct {
	server *httptest.Server
	// images receives one count per attempt; it is buffered so the handler
	// never blocks when a case reads the count after the request returned.
	images chan int
}

func newImageCeilingCountingUpstream(t *testing.T) *imageCeilingCountingUpstream {
	t.Helper()
	upstream := &imageCeilingCountingUpstream{images: make(chan int, 4)}
	upstream.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		// The body is parsed the way the relay parses it, so an evicted image
		// counts once as the placeholder text that replaced it.
		var request dto.GeneralOpenAIRequest
		if err := common.Unmarshal(raw, &request); err != nil {
			t.Errorf("the upstream could not read the request body: %v", err)
			return
		}
		upstream.images <- relaycommon.RequestImageCount(types.RelayFormatOpenAI, &request)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"img-limit","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`)
	}))
	t.Cleanup(upstream.server.Close)
	return upstream
}

// publishEvictionForUpstreamCeiling turns eviction on and leaves evict_max_images
// at zero, which is the setting the upstream ceiling is learned under.
func publishEvictionForUpstreamCeiling(t *testing.T) {
	t.Helper()
	previous := image_compression_setting.Get()
	t.Cleanup(func() { image_compression_setting.Publish(previous) })
	settings := image_compression_setting.Defaults()
	settings.Enabled = false
	settings.EvictEnabled = true
	settings.EvictMaxImages = 0
	settings.EvictKeepNewest = 2
	settings.EvictLowWatermarkPercent = 60
	image_compression_setting.Publish(settings)
}

// TestRelayLearnsTheUpstreamImageCeiling drives the production wiring of the
// learned ceiling end to end: a channel with no image limit of its own, eviction
// on and evict_max_images at zero. The first request carries 22 images and the
// upstream refuses it naming 8, so the retry loop must record that ceiling. The
// second request of the same channel and model is then evicted locally towards
// the learned limit, which the upstream observes by the smaller count it
// receives.
//
// This covers controller/relay.go's RecordUpstreamImageCeiling call: without it
// the store stays empty for this channel and model, and the assertion on what
// was learned fails. The second request is kept because it also covers the
// read side of the same store end to end.
func TestRelayLearnsTheUpstreamImageCeiling(t *testing.T) {
	cleanup := allowImageCeilingRelay(t)
	defer cleanup()
	publishEvictionForUpstreamCeiling(t)
	channelID := imageCeilingLearningChannelId()
	require.Zero(t, relay.UpstreamImageCeiling(channelID, "mistral-large-latest"),
		"the case starts with nothing learned for its own channel")

	refusing := newImageCeilingUpstream(t, http.StatusBadRequest, imageCeilingReply)
	gateway := imageCeilingGatewayOnChannel(t, refusing.server.URL, types.RelayFormatOpenAI, channelID)
	defer gateway.Close()

	statusCode, payload := postImageCeiling(t, gateway.URL, types.RelayFormatOpenAI, imageLimitRelayBody(t, 22))
	require.Equal(t, http.StatusBadRequest, statusCode, "response body: %s", payload)
	require.Equal(t, int32(1), refusing.attempts.Load())
	require.Equal(t, 8, relay.UpstreamImageCeiling(channelID, "mistral-large-latest"),
		"the retry loop records the ceiling the upstream named")

	serving := newImageCeilingCountingUpstream(t)
	second := imageCeilingGatewayOnChannel(t, serving.server.URL, types.RelayFormatOpenAI, channelID)
	defer second.Close()

	statusCode, payload = postImageCeiling(t, second.URL, types.RelayFormatOpenAI, imageLimitRelayBody(t, 22))
	require.Equal(t, http.StatusOK, statusCode, "response body: %s", payload)
	select {
	case images := <-serving.images:
		require.Positive(t, images, "the request keeps images rather than being emptied")
		require.LessOrEqual(t, images, 8, "the request is evicted to the learned ceiling before it is sent")
	default:
		t.Fatal("the second request did not reach the upstream")
	}
}

// TestRelayTranslatesAClaudeEnvelopeImageCeiling covers a Claude client whose
// upstream answers the image ceiling inside the error envelope of the Messages
// API with a 400, on the non-streaming path and on the stream the upstream had
// already opened with a 2xx. The Claude handlers used to raise the envelope as
// a 500 whatever the status it arrived with, and the retry loop translates a
// refusal by the status only, so the client read a 500 it could not act on. The
// stream is the harder path: the keepalive has committed its headers, so the
// refusal is written as the one error event of the Claude format after
// everything the client already read.
func TestRelayTranslatesAClaudeEnvelopeImageCeiling(t *testing.T) {
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	defer func() { constant.StreamingTimeout = previousTimeout }()

	for _, tc := range []struct {
		name   string
		body   func(t *testing.T) string
		reply  string
		stream bool
	}{
		{name: "non-streaming", body: func(t *testing.T) string { return imageCeilingClaudeBody(t, 1) }, reply: claudeImageCeilingReply},
		{name: "streaming", body: func(t *testing.T) string { return imageCeilingClaudeStreamBody(t, 1) }, reply: claudeImageCeilingStreamReply, stream: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cleanup := allowImageCeilingRelay(t)
			defer cleanup()

			upstream := newImageCeilingUpstream(t, http.StatusBadRequest, tc.reply)
			defer upstream.server.Close()
			gateway := imageCeilingGateway(t, upstream.server.URL, types.RelayFormatClaude)
			defer gateway.Close()

			statusCode, payload := postImageCeiling(t, gateway.URL, types.RelayFormatClaude, tc.body(t))

			// The keepalive starts only for an accepted answer, and this
			// upstream refuses with a 400, so the response headers are still
			// uncommitted and the client reads the refusal with the status the
			// upstream refused it with on both paths.
			require.Equal(t, http.StatusBadRequest, statusCode, "response body: %s", payload)
			if tc.stream {
				assert.NotContains(t, string(payload), "event: error", "a refusal before the stream committed is answered as JSON, not as an event")
			}
			code, message := imageCeilingEnvelope(t, types.RelayFormatClaude, statusCode, payload)
			assert.Equal(t, "image_count_exceeded", code)
			assert.Contains(t, message, "Total number of images exceeds the maximum allowed of 8.")
			assertImageCountWording(t, message)
			requireImageCeilingMessageToldOnce(t, message)
			assert.Equal(t, int32(1), upstream.attempts.Load(), "the upstream is attempted once and never retried")
		})
	}
}

// TestRelayKeepsAClaudeEnvelopeErrorOfAnotherKind is the counter-case next to
// the ceiling: a Claude envelope that names no ceiling is read the way the relay
// read it before the envelope reader existed, on both paths. The status stays
// the 400 the upstream answered with and the message is the one the envelope
// carries.
//
// service.RelayErrorHandler decodes the envelope's `error` into
// types.OpenAIError, which keeps the type and the message of the document and
// finds no code in a body that names none; WithOpenAIError therefore writes the
// local bad_response_status_code onto the object rather than publishing a nil
// code. The Claude error is read from that same code, and claudeErrorTypeOf
// treats the local placeholder as no code at all, so the failure is classified
// from the 400 it is answered with and reaches a Messages client as
// invalid_request_error instead of the internal type new_api_error. An error of
// another kind is not translated, not retried and not disabled, so the upstream
// is attempted once.
func TestRelayKeepsAClaudeEnvelopeErrorOfAnotherKind(t *testing.T) {
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	defer func() { constant.StreamingTimeout = previousTimeout }()

	const envelope = `{"type":"error","error":{"type":"invalid_request_error","message":"max_tokens: field required"}}`
	for _, tc := range []struct {
		name string
		body func(t *testing.T) string
	}{
		{name: "non-streaming", body: func(t *testing.T) string { return imageCeilingClaudeBody(t, 1) }},
		{name: "streaming", body: func(t *testing.T) string { return imageCeilingClaudeStreamBody(t, 1) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// allowImageCeilingRelay turns channel auto-disable on, so the
			// decision below is the one the relay makes in production.
			cleanup := allowImageCeilingRelay(t)
			defer cleanup()

			upstream := newImageCeilingUpstream(t, http.StatusBadRequest, envelope)
			defer upstream.server.Close()
			gateway := imageCeilingGateway(t, upstream.server.URL, types.RelayFormatClaude)
			defer gateway.Close()

			statusCode, payload := postImageCeiling(t, gateway.URL, types.RelayFormatClaude, tc.body(t))

			code, message := imageCeilingEnvelope(t, types.RelayFormatClaude, statusCode, payload)
			assert.Equal(t, "invalid_request_error", code, "an envelope that names no ceiling is classified from the 400 it is answered with: %s", payload)
			assert.Equal(t, "max_tokens: field required (request id: )", message)
			assert.Equal(t, int32(1), upstream.attempts.Load(), "an envelope of another kind is never retried")

			// The relay writes its reply and returns the error it settled on
			// without exposing it, so the error the loop reached at the point
			// of the reader is rebuilt and settled the way the loop settles
			// it: the reader leaves this envelope to service.RelayErrorHandler,
			// which answers the same 400, the translation leaves it unchanged,
			// and the retry and health decisions are read on that error.
			httpResp := &http.Response{
				StatusCode: http.StatusBadRequest,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(envelope)),
			}
			engine, _ := gin.CreateTestContext(httptest.NewRecorder())
			engine.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
			settled := service.RelayErrorHandler(engine.Request.Context(), httpResp, false)
			require.Equal(t, http.StatusBadRequest, settled.StatusCode)
			settled = relay.TranslateUpstreamImageLimitError(settled)
			require.Equal(t, types.ErrorCode("bad_response_status_code"), settled.GetErrorCode(), "an envelope of another kind is not the ceiling, and WithOpenAIError wrote the local code onto the object that named none")
			require.False(t, types.IsSkipRetryError(settled), "the envelope carries no skip-retry flag, so the status decides the rest")
			assert.Equal(t, "stop", service.DecideRelayRetry(engine, settled, common.RetryTimes).Action, "an envelope of another kind is not retried")
			assert.False(t, service.ShouldDisableChannel(settled), "a 400 envelope of another kind disables no channel")
		})
	}
}

// TestRelayKeepsAClaudeNonEnvelopeStreamError covers a streaming request whose
// upstream refuses with a body that is no Claude envelope: the error object of
// another provider, which service.RelayErrorHandler reads and the translation
// then recognizes by its wording. The client reads the same image count refusal
// it read before this change, so the envelope reader leaves every answer it does
// not recognize where it was.
func TestRelayKeepsAClaudeNonEnvelopeStreamError(t *testing.T) {
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	defer func() { constant.StreamingTimeout = previousTimeout }()
	cleanup := allowImageCeilingRelay(t)
	defer cleanup()

	upstream := newImageCeilingUpstream(t, http.StatusBadRequest,
		`{"object":"error","message":"Total number of images exceeds the maximum allowed of 8.","type":"invalid_request_invalid_args","code":"3051"}`)
	defer upstream.server.Close()
	gateway := imageCeilingGateway(t, upstream.server.URL, types.RelayFormatClaude)
	defer gateway.Close()

	statusCode, payload := postImageCeiling(t, gateway.URL, types.RelayFormatClaude, imageCeilingClaudeStreamBody(t, 1))

	code, message := imageCeilingEnvelope(t, types.RelayFormatClaude, statusCode, payload)
	assert.Equal(t, "image_count_exceeded", code, "the reply is the one service.RelayErrorHandler produced and the translation read")
	assert.Equal(t, "Total number of images exceeds the maximum allowed of 8. "+imageCeilingHint,
		strings.TrimSuffix(message, " (request id: )"))
}

// imageCeilingResponsesGateway serves Relay on /v1/responses for a Claude
// channel, whose adaptor converts the request into the Messages API.
func imageCeilingResponsesGateway(t *testing.T, upstreamURL string) *httptest.Server {
	t.Helper()
	engine := gin.New()
	engine.POST("/v1/responses", func(c *gin.Context) {
		selectDistributorChannelOfType(c, upstreamURL, 0, constant.ChannelTypeAnthropic)
		Relay(c, types.RelayFormatOpenAIResponses)
	})
	return httptest.NewServer(engine)
}

// postResponsesImageCeiling sends a /v1/responses request carrying one text
// turn, streaming or not.
func postResponsesImageCeiling(t *testing.T, gatewayURL string, stream bool) (int, []byte) {
	t.Helper()
	body := `{"model":"mistral-large-latest","stream":` + strconv.FormatBool(stream) + `,"input":"look"}`
	response, err := http.Post(gatewayURL+"/v1/responses", "application/json", strings.NewReader(body))
	require.NoError(t, err)
	defer response.Body.Close()
	payload, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	return response.StatusCode, payload
}

// TestRelayTranslatesAClaudeEnvelopeImageCeilingForResponses covers a
// /v1/responses client on a Claude channel: the upstream answers the envelope of
// the Messages API with a 400, which ResponsesHelper used to hand to
// service.RelayErrorHandler, whose OpenAI envelope reads no type out of it and
// answered bad_response_status_code. The envelope is read with the upstream's
// status now, so the client reads the image count refusal it reads on the other
// routes, and the upstream is attempted once.
//
// The request carries a text turn, not images: dto.RequestImageCount answers
// zero for an OpenAI Responses request on a Claude channel, because the channel
// converts the body itself, so the ceiling reaches the relay as the upstream's
// own refusal, which is exactly the path this case covers.
func TestRelayTranslatesAClaudeEnvelopeImageCeilingForResponses(t *testing.T) {
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	defer func() { constant.StreamingTimeout = previousTimeout }()

	for _, stream := range []bool{false, true} {
		t.Run("stream="+strconv.FormatBool(stream), func(t *testing.T) {
			cleanup := allowImageCeilingRelay(t)
			defer cleanup()

			upstream := newImageCeilingUpstream(t, http.StatusBadRequest, claudeImageCeilingStreamReply)
			defer upstream.server.Close()
			gateway := imageCeilingResponsesGateway(t, upstream.server.URL)
			defer gateway.Close()

			statusCode, payload := postResponsesImageCeiling(t, gateway.URL, stream)

			var body struct {
				Error struct {
					Code    string `json:"code"`
					Message string `json:"message"`
				} `json:"error"`
			}
			require.Equal(t, http.StatusBadRequest, statusCode, "response body: %s", payload)
			require.NoError(t, json.Unmarshal(payload, &body), "a refusal before the stream started is a JSON error: %s", payload)
			assert.Equal(t, "image_count_exceeded", body.Error.Code)
			assertImageCountWording(t, body.Error.Message)
			requireImageCeilingMessageToldOnce(t, body.Error.Message)
			assert.Equal(t, int32(1), upstream.attempts.Load(), "the upstream is attempted once and never retried")
		})
	}
}

// imageCeilingGeminiChunk is the native Gemini event the upstream of the
// last case delivers before it refuses the request inside the same stream.
const imageCeilingGeminiChunk = `{"candidates":[{"content":{"role":"model","parts":[{"text":"look"}]}}]}`

// geminiImageCeilingPaths names the ways a native Gemini upstream can answer an
// image refusal: a JSON 400, and a 200 event stream that opens with the refusal
// or delivers one event before it. The last two commit the response headers
// before the refusal is readable, which is the case the stream cannot report a
// status code on.
var geminiImageCeilingPaths = []struct {
	name string
	path string
	// reply is how the upstream answers: a JSON body of the given status, an
	// event stream that opens with the refusal, or an event stream that
	// carries an event before it.
	reply geminiRefusalReply
}{
	{name: "generateContent", path: "/v1beta/models/gemini-ceiling-test:generateContent", reply: geminiRefusalJSON},
	{name: "streamGenerateContent refused before the first event", path: "/v1beta/models/gemini-ceiling-test:streamGenerateContent?alt=sse", reply: geminiRefusalAsFirstEvent},
	{name: "streamGenerateContent refused after an event", path: "/v1beta/models/gemini-ceiling-test:streamGenerateContent?alt=sse", reply: geminiRefusalAfterAnEvent},
}

// geminiRefusalReply is how a test upstream answers a Gemini request it
// refuses for the image count.
type geminiRefusalReply int

const (
	// geminiRefusalJSON is a 400 whose body is the refusal, the answer of an
	// upstream that refuses before the stream starts.
	geminiRefusalJSON geminiRefusalReply = iota
	// geminiRefusalAsFirstEvent is a 200 event stream whose first event is the
	// refusal.
	geminiRefusalAsFirstEvent
	// geminiRefusalAfterAnEvent is a 200 event stream that delivers one event
	// and then the refusal.
	geminiRefusalAfterAnEvent
)

// TestRelayTranslatesAnUpstreamImageCeilingForGemini covers a Gemini channel on
// every path an image refusal arrives on. The client reads the context
// overflow the other formats read, on the JSON 400 and on the refusal a stream
// carries before its first chunk and after it, and the upstream is attempted
// once on every path.
func TestRelayTranslatesAnUpstreamImageCeilingForGemini(t *testing.T) {
	for _, tc := range geminiImageCeilingPaths {
		t.Run(tc.name, func(t *testing.T) {
			cleanup := allowImageCeilingRelay(t)
			defer cleanup()
			previousTimeout := constant.StreamingTimeout
			constant.StreamingTimeout = 30
			defer func() { constant.StreamingTimeout = previousTimeout }()

			var upstream *imageCeilingUpstream
			switch tc.reply {
			case geminiRefusalAsFirstEvent:
				upstream = newGeminiStreamUpstream(t, func(w http.ResponseWriter, flush func()) {
					_, _ = io.WriteString(w, geminiStreamEvent(imageCeilingReply))
					flush()
				})
			case geminiRefusalAfterAnEvent:
				upstream = newStreamImageCeilingUpstream(t, imageCeilingReply)
			default:
				upstream = newImageCeilingUpstream(t, http.StatusBadRequest, imageCeilingReply)
			}
			defer upstream.server.Close()
			gateway := imageCeilingGeminiGateway(t, upstream.server.URL)
			defer gateway.Close()

			statusCode, payload := postGeminiImageCeiling(t, gateway.URL, tc.path)

			// A stream that already delivered an event keeps its 200: the
			// refusal follows that event as the error event of the relay. A
			// stream whose first event is the refusal never reached the client,
			// so the refusal keeps the 400 it was refused with.
			expectedStatus := http.StatusBadRequest
			if tc.reply == geminiRefusalAfterAnEvent {
				expectedStatus = http.StatusOK
			}
			require.Equal(t, expectedStatus, statusCode, "response body: %s", payload)
			code, message := geminiImageCeilingError(t, tc.reply, payload)
			assert.Equal(t, "image_count_exceeded", code)
			assert.Contains(t, message, "Total number of images exceeds the maximum allowed of 8.")
			assertImageCountWording(t, message)
			requireImageCeilingMessageToldOnce(t, message)
			assert.Equal(t, int32(1), upstream.attempts.Load(), "the upstream is attempted once and never retried")
		})
	}
}

// newStreamImageCeilingUpstream answers with a 200 event stream that delivers
// one event and then the refusal, which is how an upstream that already
// committed the stream refuses a request.
func newStreamImageCeilingUpstream(t *testing.T, refusal string) *imageCeilingUpstream {
	t.Helper()
	upstream := &imageCeilingUpstream{}
	upstream.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstream.attempts.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: "+imageCeilingGeminiChunk+"\n\n")
		_, _ = io.WriteString(w, "data: "+refusal+"\n\n")
	}))
	t.Cleanup(upstream.server.Close)
	return upstream
}

// imageCeilingGeminiGateway serves Relay on a Gemini channel whose base URL is
// the test upstream.
func imageCeilingGeminiGateway(t *testing.T, upstreamURL string) *httptest.Server {
	t.Helper()
	engine := gin.New()
	engine.POST("/v1beta/models/:model", func(c *gin.Context) {
		selectDistributorChannelOfType(c, upstreamURL, 0, constant.ChannelTypeGemini)
		Relay(c, types.RelayFormatGemini)
	})
	return httptest.NewServer(engine)
}

func postGeminiImageCeiling(t *testing.T, gatewayURL string, path string) (int, []byte) {
	t.Helper()
	response, err := http.Post(gatewayURL+path, "application/json", strings.NewReader(imageCeilingGeminiBody))
	require.NoError(t, err)
	defer response.Body.Close()
	payload, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	return response.StatusCode, payload
}

// TestRelayKeepsANonImageGeminiStreamError is the counter-case next to the
// image ceiling: a stream that fails for another reason keeps the error it was
// raised as, so the rewrite only reaches the refusal it recognizes.
func TestRelayKeepsANonImageGeminiStreamError(t *testing.T) {
	cleanup := allowImageCeilingRelay(t)
	defer cleanup()

	upstream := newImageCeilingUpstream(t, http.StatusBadRequest,
		`{"error":{"message":"Invalid model: gemini-unknown","type":"invalid_request_error","code":"1002"}}`)
	defer upstream.server.Close()
	gateway := imageCeilingGeminiGateway(t, upstream.server.URL)
	defer gateway.Close()

	statusCode, payload := postGeminiImageCeiling(t, gateway.URL,
		"/v1beta/models/gemini-ceiling-test:streamGenerateContent?alt=sse")

	code, message := imageCeilingEnvelope(t, types.RelayFormatOpenAI, statusCode, payload)
	assert.NotEqual(t, "image_count_exceeded", code, "an error of another kind keeps its own code: %s", payload)
	assert.Equal(t, "1002", code)
	assert.Equal(t, "Invalid model: gemini-unknown", message)
	assert.Equal(t, int32(1), upstream.attempts.Load(), "the upstream is attempted once and never retried")
}

// TestRelayKeepsAGeminiStreamThatOpensWithAChunk covers the stream the
// detection reads ahead of: an upstream that answers with events instead of a
// refusal is streamed as before, every event reaching the client.
func TestRelayKeepsAGeminiStreamThatOpensWithAChunk(t *testing.T) {
	cleanup := allowImageCeilingRelay(t)
	defer cleanup()
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	defer func() { constant.StreamingTimeout = previousTimeout }()

	upstream := newImageCeilingUpstream(t, http.StatusOK,
		"data: "+imageCeilingGeminiChunk+"\n\n"+
			"data: "+`{"candidates":[{"content":{"role":"model","parts":[{"text":" done"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":2,"totalTokenCount":5}}`+"\n\n")
	defer upstream.server.Close()
	gateway := imageCeilingGeminiGateway(t, upstream.server.URL)
	defer gateway.Close()

	statusCode, payload := postGeminiImageCeiling(t, gateway.URL,
		"/v1beta/models/gemini-ceiling-test:streamGenerateContent?alt=sse")

	require.Equal(t, http.StatusOK, statusCode, "response body: %s", payload)
	assert.NotContains(t, string(payload), `"error"`, "the events are streamed, not refused")
	assert.Contains(t, string(payload), `"look"`, "the event delivered before the detection still reaches the client")
	assert.Contains(t, string(payload), `" done"`)
}

// geminiStreamEvent is one native Gemini event as the upstream writes it.
func geminiStreamEvent(payload string) string {
	return "data: " + payload + "\n\n"
}

// geminiTextChunk is a native Gemini event carrying the given text.
func geminiTextChunk(text string) string {
	return `{"candidates":[{"content":{"role":"model","parts":[{"text":"` + text + `"}]}}]}`
}

// geminiStreamUpstream answers with an event stream written by handle and
// counts the attempts. handle receives a flusher, so a case can control when
// each event reaches the gateway.
func newGeminiStreamUpstream(t *testing.T, handle func(w http.ResponseWriter, flush func())) *imageCeilingUpstream {
	t.Helper()
	upstream := &imageCeilingUpstream{}
	upstream.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstream.attempts.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		flush := func() {
			if flusher, ok := w.(http.Flusher); ok {
				flusher.Flush()
			}
		}
		flush()
		handle(w, flush)
	}))
	t.Cleanup(upstream.server.Close)
	return upstream
}

// TestRelayStreamsGeminiEventsAsTheyArrive is the case the look-ahead must not
// break: an upstream that delivers its events one at a time, with a gap
// between them. The first event reaches the client before the upstream writes
// the second, so the look-ahead stops at the first complete event instead of
// waiting for the stream to end.
func TestRelayStreamsGeminiEventsAsTheyArrive(t *testing.T) {
	cleanup := allowImageCeilingRelay(t)
	defer cleanup()
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	defer func() { constant.StreamingTimeout = previousTimeout }()

	release := make(chan struct{})
	upstream := newGeminiStreamUpstream(t, func(w http.ResponseWriter, flush func()) {
		_, _ = io.WriteString(w, geminiStreamEvent(geminiTextChunk("first")))
		flush()
		<-release
		_, _ = io.WriteString(w, geminiStreamEvent(geminiTextChunk("second")))
		flush()
	})
	defer upstream.server.Close()
	gateway := imageCeilingGeminiGateway(t, upstream.server.URL)
	defer gateway.Close()
	defer close(release)

	client := &http.Client{Timeout: 10 * time.Second}
	response, err := client.Post(gateway.URL+"/v1beta/models/gemini-ceiling-test:streamGenerateContent?alt=sse",
		"application/json", strings.NewReader(imageCeilingGeminiBody))
	require.NoError(t, err)
	defer response.Body.Close()
	require.Equal(t, http.StatusOK, response.StatusCode)

	firstEvent := make(chan string, 1)
	go func() {
		buffer := make([]byte, 4096)
		n, _ := response.Body.Read(buffer)
		firstEvent <- string(buffer[:n])
	}()
	select {
	case event := <-firstEvent:
		assert.Contains(t, event, "first", "the first event reaches the client before the upstream writes the second")
		assert.NotContains(t, event, "second", "the look-ahead did not wait for the rest of the stream")
	case <-time.After(2 * time.Second):
		t.Fatal("the first event did not reach the client while the upstream held the stream open")
	}
}

// TestRelayKeepsTheGeminiEventBeforeAnImageCeiling covers the refusal a stream
// delivers after an event: the client keeps the event the upstream already
// delivered and then reads the refusal, so reading ahead does not drop what
// arrived before it.
func TestRelayKeepsTheGeminiEventBeforeAnImageCeiling(t *testing.T) {
	cleanup := allowImageCeilingRelay(t)
	defer cleanup()
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	defer func() { constant.StreamingTimeout = previousTimeout }()

	upstream := newGeminiStreamUpstream(t, func(w http.ResponseWriter, flush func()) {
		_, _ = io.WriteString(w, geminiStreamEvent(geminiTextChunk("before-the-ceiling")))
		flush()
		_, _ = io.WriteString(w, geminiStreamEvent(imageCeilingReply))
		flush()
	})
	defer upstream.server.Close()
	gateway := imageCeilingGeminiGateway(t, upstream.server.URL)
	defer gateway.Close()

	statusCode, payload := postGeminiImageCeiling(t, gateway.URL,
		"/v1beta/models/gemini-ceiling-test:streamGenerateContent?alt=sse")

	assert.Equal(t, http.StatusOK, statusCode, "the stream was committed before the refusal: %s", payload)
	assert.Contains(t, string(payload), "before-the-ceiling", "the event delivered before the refusal reaches the client")
	code, message := streamErrorEnvelope(t, payload)
	assert.Equal(t, "image_count_exceeded", code)
	assert.Contains(t, message, "Total number of images exceeds the maximum allowed of 8.")
	assertImageCountWording(t, message)
	requireImageCeilingMessageToldOnce(t, message)
	assert.Equal(t, int32(1), upstream.attempts.Load(), "the upstream is attempted once and never retried")
}

// geminiImageCeilingError reads the error the client receives for a Gemini
// image ceiling: the JSON 400 of a refusal the client reads before any stream
// byte, or the error event the relay writes into a stream it already started.
func geminiImageCeilingError(t *testing.T, reply geminiRefusalReply, payload []byte) (string, string) {
	t.Helper()
	if reply == geminiRefusalAfterAnEvent {
		return streamErrorEnvelope(t, payload)
	}
	return imageCeilingEnvelope(t, types.RelayFormatOpenAI, http.StatusBadRequest, payload)
}

// streamErrorEnvelope reads the error code and message of the last error event
// of a committed event stream.
func streamErrorEnvelope(t *testing.T, payload []byte) (string, string) {
	t.Helper()
	var code, message string
	for _, line := range strings.Split(string(payload), "\n") {
		data, ok := strings.CutPrefix(strings.TrimSpace(line), "data:")
		if !ok {
			continue
		}
		var event struct {
			Error *struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal([]byte(strings.TrimSpace(data)), &event) != nil || event.Error == nil {
			continue
		}
		code, message = event.Error.Code, event.Error.Message
	}
	require.NotEmpty(t, code, "the stream carries an error event: %s", payload)
	return code, message
}

// imageCeilingGeminiBody is a native Gemini request carrying a text turn.
const imageCeilingGeminiBody = `{"contents":[{"role":"user","parts":[{"text":"look"}]}]}`

// TestRelayKeepsAnUpstreamTurnImageCountWithoutACeiling is the counter-case
// next to the Command Code wording: a 400 that counts the images of the turn
// but names no ceiling keeps its own code, so only the sentence with the
// ceiling is rewritten.
func TestRelayKeepsAnUpstreamTurnImageCountWithoutACeiling(t *testing.T) {
	cleanup := allowImageCeilingRelay(t)
	defer cleanup()

	upstream := newImageCeilingUpstream(t, http.StatusBadRequest,
		`{"error":{"message":"This turn adds 20 images (the images after the last assistant message); split them.","type":"invalid_request_error","code":"bad_request","param":"messages"}}`)
	gateway := imageCeilingGateway(t, upstream.server.URL, types.RelayFormatOpenAI)
	defer gateway.Close()

	statusCode, payload := postImageCeiling(t, gateway.URL, types.RelayFormatOpenAI,
		imageLimitRelayBodyForModel(t, 20, "deepseek-v4.1-flash-dedicated"))

	code, message := imageCeilingEnvelope(t, types.RelayFormatOpenAI, statusCode, payload)
	assert.NotEqual(t, "image_count_exceeded", code, "a 400 naming no ceiling keeps the error it was raised as: %s", payload)
	assert.Equal(t, "This turn adds 20 images (the images after the last assistant message); split them.", message)
}

// TestRelayKeepsAnUpstreamImageCeilingTheTranslationMisses is the counter-case:
// an upstream 400 that does not name an image ceiling keeps its own code, so
// the translation only rewrites the refusal it recognizes.
func TestRelayKeepsAnUpstreamImageCeilingTheTranslationMisses(t *testing.T) {
	cleanup := allowImageCeilingRelay(t)
	defer cleanup()

	upstream := newImageCeilingUpstream(t, http.StatusBadRequest,
		`{"object":"error","message":"Invalid model: mistral-tiny-1","type":"invalid_request_invalid_args","code":"1002"}`)
	gateway := imageCeilingGateway(t, upstream.server.URL, types.RelayFormatOpenAI)
	defer gateway.Close()

	statusCode, payload := postImageCeiling(t, gateway.URL, types.RelayFormatOpenAI, imageLimitRelayBody(t, 9))

	code, message := imageCeilingEnvelope(t, types.RelayFormatOpenAI, statusCode, payload)
	assert.Equal(t, http.StatusBadRequest, statusCode, "response body: %s", payload)
	assert.NotEqual(t, "image_count_exceeded", code, "an unrelated 400 keeps the error it was raised as")
	assert.Equal(t, "Invalid model: mistral-tiny-1", message)
}

// imageCeilingEnvelope reads the error code and message from the reply of the
// relay format: the OpenAI envelope carries them under error, the Claude one
// under error.type and error.message.
func imageCeilingEnvelope(t *testing.T, relayFormat types.RelayFormat, statusCode int, payload []byte) (string, string) {
	t.Helper()
	require.Equal(t, http.StatusBadRequest, statusCode, "response body: %s", payload)
	if relayFormat == types.RelayFormatClaude {
		var body struct {
			Type  string `json:"type"`
			Error struct {
				Type    any    `json:"type"`
				Message string `json:"message"`
			} `json:"error"`
		}
		require.NoError(t, json.Unmarshal(payload, &body))
		require.Equal(t, "error", body.Type)
		return fmt.Sprint(body.Error.Type), body.Error.Message
	}
	var body struct {
		Error struct {
			Type    string `json:"type"`
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(payload, &body))
	return body.Error.Code, body.Error.Message
}

// TestUpstreamImageCeilingKeepsTheChannelEnabled reads the health decision on
// the error the relay lets through: the translated refusal names no channel
// fault, so a channel asked to disable on its errors keeps serving. The
// decision is read with the channel health setting on, which the relay's own
// path cannot make observable without a database. The Command Code per-turn
// wording is read next to the Mistral one.
func TestUpstreamImageCeilingKeepsTheChannelEnabled(t *testing.T) {
	previousAutoDisable := common.AutomaticDisableChannelEnabled
	common.AutomaticDisableChannelEnabled = true
	defer func() { common.AutomaticDisableChannelEnabled = previousAutoDisable }()

	for _, tc := range []struct {
		name    string
		message string
		code    string
	}{
		{name: "mistral wording", message: "Total number of images exceeds the maximum allowed of 8.", code: "3051"},
		{name: "command code per-turn wording", message: commandCodeTurnCeilingMessage, code: "bad_request"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstreamError := types.WithOpenAIError(types.OpenAIError{
				Message: tc.message,
				Type:    "invalid_request_error",
				Code:    tc.code,
			}, http.StatusBadRequest)

			translated := relay.TranslateUpstreamImageLimitError(upstreamError)
			require.NotSame(t, upstreamError, translated, "the reply is the image ceiling the translation recognizes")
			assert.False(t, types.IsChannelError(translated))
			assert.False(t, service.ShouldDisableChannel(translated), "an image count refusal keeps the channel enabled")
		})
	}
}

// committedStreamUpstream answers every attempt with a 200 event stream that
// delivers the frames in order and flushes each one, which is how an upstream
// commits a stream before it refuses the request inside it.
func committedStreamUpstream(t *testing.T, frames []string) *imageCeilingUpstream {
	t.Helper()
	upstream := &imageCeilingUpstream{}
	upstream.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstream.attempts.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		for _, frame := range frames {
			_, _ = io.WriteString(w, "data: "+frame+"\n\n")
			w.(http.Flusher).Flush()
		}
	}))
	t.Cleanup(upstream.server.Close)
	return upstream
}

// streamChunksBeforeTheCeiling are the chunks a committed stream delivers
// before it refuses the request. Two of them: the handler forwards each chunk
// one event late, so a single chunk says nothing about whether the chunk held
// back when the refusal arrives reaches the client.
var streamChunksBeforeTheCeiling = []string{
	`{"id":"chunk-1","object":"chat.completion.chunk","model":"mistral-large-latest","choices":[{"index":0,"delta":{"content":"chunk-one"}}]}`,
	`{"id":"chunk-1","object":"chat.completion.chunk","model":"mistral-large-latest","choices":[{"index":0,"delta":{"content":"chunk-two-before-ceiling"}}]}`,
}

// commitStreamBeforeTheCeiling is the stream a test upstream delivers when it
// refuses a request it already committed.
func commitStreamBeforeTheCeiling(refusal string) []string {
	return append(append([]string{}, streamChunksBeforeTheCeiling...), refusal)
}

// servedFrames reads the data payloads of a written event stream in the order
// the client read them, skipping heartbeats and the closing frames of the
// protocol that do not carry a JSON object.
func servedFrames(payload []byte) []string {
	var frames []string
	for _, line := range strings.Split(string(payload), "\n") {
		data, ok := strings.CutPrefix(strings.TrimSpace(line), "data:")
		if !ok {
			continue
		}
		data = strings.TrimSpace(data)
		if data == "" || data == "[DONE]" {
			continue
		}
		frames = append(frames, data)
	}
	return frames
}

// requireTheChunksThenTheRefusal requires the frames the client read to be the
// chunks of the answer in the order the upstream wrote them, then the refusal,
// and nothing after the refusal.
func requireTheChunksThenTheRefusal(t *testing.T, payload []byte, codeOf func(t *testing.T, frame string) string, refusalCode string) {
	t.Helper()
	frames := contentFrames(t, payload)
	require.Len(t, frames, 2, "the client reads both chunks and no chunk of the refusal: %s", payload)
	assert.Equal(t, "chunk-one", messageOfChunk(t, frames[0]), "the first chunk of the answer reaches the client")
	assert.Equal(t, "chunk-two-before-ceiling", messageOfChunk(t, frames[1]), "the last chunk, held back when the refusal was read, reaches the client")
	frames = servedFrames(payload)
	last := frames[len(frames)-1]
	assert.Equal(t, refusalCode, codeOf(t, last), "the refusal is the last frame the client reads: %s", payload)
}

// messageOfChunk reads the text a chunk of the answer carries: an OpenAI chunk
// holds it in its delta, a Claude event in its delta as well.
func messageOfChunk(t *testing.T, frame string) string {
	t.Helper()
	var chunk struct {
		Choices []struct {
			Delta struct {
				Content string `json:"content"`
			} `json:"delta"`
		} `json:"choices"`
		Delta struct {
			Text string `json:"text"`
		} `json:"delta"`
	}
	require.NoError(t, json.Unmarshal([]byte(frame), &chunk), "frame: %s", frame)
	if len(chunk.Choices) > 0 {
		return chunk.Choices[0].Delta.Content
	}
	return chunk.Delta.Text
}

// TestRelayKeepsTheChunksBeforeAStreamRefusalForClaude covers a Claude client
// on a channel that speaks Chat Completions: the upstream commits the stream,
// delivers two chunks and refuses the request for its image count inside it.
// The client reads both chunks in its own format and then one Claude error
// event, and the upstream is attempted once.
func TestRelayKeepsTheChunksBeforeAStreamRefusalForClaude(t *testing.T) {
	cleanup := allowImageCeilingRelay(t)
	defer cleanup()
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	defer func() { constant.StreamingTimeout = previousTimeout }()

	upstream := committedStreamUpstream(t, commitStreamBeforeTheCeiling(imageCeilingReply))
	gateway := imageCeilingGateway(t, upstream.server.URL, types.RelayFormatClaude)
	defer gateway.Close()

	statusCode, payload := postImageCeiling(t, gateway.URL, types.RelayFormatClaude, imageCeilingClaudeStreamBody(t, 1))
	require.Equal(t, http.StatusOK, statusCode, "a committed stream keeps its status: %s", payload)
	assert.NotContains(t, string(payload), "[DONE]", "a Claude stream ends on its error event")
	assert.Equal(t, 1, strings.Count(string(payload), "event: error"), "one refusal ends the stream: %s", payload)
	requireTheChunksThenTheRefusal(t, payload, func(t *testing.T, frame string) string {
		var event struct {
			Type  string `json:"type"`
			Error struct {
				Type    string `json:"type"`
				Message string `json:"message"`
			} `json:"error"`
		}
		require.NoError(t, json.Unmarshal([]byte(frame), &event), "frame: %s", frame)
		require.Equal(t, "error", event.Type)
		assert.Contains(t, event.Error.Message, "Total number of images exceeds the maximum allowed of 8.")
		assertImageCountWording(t, event.Error.Message)
		requireImageCeilingMessageToldOnce(t, event.Error.Message)
		return event.Error.Type
	}, "image_count_exceeded")
	assert.Equal(t, int32(1), upstream.attempts.Load(), "the upstream is attempted once and never retried")
}

// TestRelayKeepsTheChunksBeforeAStreamRefusalForOpenAI covers an OpenAI client
// on the same kind of channel: it reads both chunks, the frame that closes an
// OpenAI stream and then the one error frame, and the upstream is attempted
// once.
func TestRelayKeepsTheChunksBeforeAStreamRefusalForOpenAI(t *testing.T) {
	cleanup := allowImageCeilingRelay(t)
	defer cleanup()
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	defer func() { constant.StreamingTimeout = previousTimeout }()

	upstream := committedStreamUpstream(t, commitStreamBeforeTheCeiling(imageCeilingReply))
	gateway := imageCeilingGateway(t, upstream.server.URL, types.RelayFormatOpenAI)
	defer gateway.Close()

	statusCode, payload := postImageCeiling(t, gateway.URL, types.RelayFormatOpenAI, imageLimitRelayBody(t, 1))
	require.Equal(t, http.StatusOK, statusCode, "a committed stream keeps its status: %s", payload)
	assert.Equal(t, 1, strings.Count(string(payload), "image_count_exceeded"), "one refusal ends the stream: %s", payload)
	requireTheChunksThenTheRefusal(t, payload, func(t *testing.T, frame string) string {
		var body struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		require.NoError(t, json.Unmarshal([]byte(frame), &body), "frame: %s", frame)
		assert.Contains(t, body.Error.Message, "Total number of images exceeds the maximum allowed of 8.")
		assertImageCountWording(t, body.Error.Message)
		requireImageCeilingMessageToldOnce(t, body.Error.Message)
		return body.Error.Code
	}, "image_count_exceeded")
	assert.Equal(t, int32(1), upstream.attempts.Load(), "the upstream is attempted once and never retried")
}

// TestRelayKeepsTheChunksBeforeAStreamRefusalForGemini covers a native Gemini
// client on the same kind of channel: it reads both chunks as Gemini events,
// then the frame that ends a Gemini stream and the one error frame, and the
// upstream is attempted once.
func TestRelayKeepsTheChunksBeforeAStreamRefusalForGemini(t *testing.T) {
	cleanup := allowImageCeilingRelay(t)
	defer cleanup()
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	defer func() { constant.StreamingTimeout = previousTimeout }()

	upstream := committedStreamUpstream(t, commitStreamBeforeTheCeiling(imageCeilingReply))
	gateway := imageCeilingGeminiGateway(t, upstream.server.URL)
	defer gateway.Close()

	statusCode, payload := postGeminiImageCeiling(t, gateway.URL, "/v1beta/models/gemini-ceiling-test:streamGenerateContent?alt=sse")
	require.Equal(t, http.StatusOK, statusCode, "a committed stream keeps its status: %s", payload)
	assert.Equal(t, 1, strings.Count(string(payload), "image_count_exceeded"), "one refusal ends the stream: %s", payload)
	requireTheChunksThenTheRefusal(t, payload, func(t *testing.T, frame string) string {
		var body struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		require.NoError(t, json.Unmarshal([]byte(frame), &body), "frame: %s", frame)
		assert.Contains(t, body.Error.Message, "Total number of images exceeds the maximum allowed of 8.")
		assertImageCountWording(t, body.Error.Message)
		requireImageCeilingMessageToldOnce(t, body.Error.Message)
		return body.Error.Code
	}, "image_count_exceeded")
	assert.Equal(t, int32(1), upstream.attempts.Load(), "the upstream is attempted once and never retried")
}

// imageCeilingClaudeStreamBody asks a Claude channel for a streamed reply with
// the given number of image blocks.
func imageCeilingClaudeStreamBody(t *testing.T, images int) string {
	t.Helper()
	blocks := make([]map[string]any, 0, images+1)
	blocks = append(blocks, map[string]any{"type": "text", "text": "look"})
	for i := 0; i < images; i++ {
		blocks = append(blocks, map[string]any{
			"type":   "image",
			"source": map[string]any{"type": "base64", "media_type": "image/png", "data": "aGVsbG8="},
		})
	}
	body, err := json.Marshal(map[string]any{
		"model":      "mistral-large-latest",
		"max_tokens": 16,
		"stream":     true,
		"messages":   []map[string]any{{"role": "user", "content": blocks}},
	})
	require.NoError(t, err)
	return string(body)
}

// contentFrames are the frames of a written stream that carry text of the
// answer, in the order the client read them: a Claude event of that kind, or a
// frame of any format whose delta holds text.
func contentFrames(t *testing.T, payload []byte) []string {
	t.Helper()
	var frames []string
	for _, frame := range servedFrames(payload) {
		var chunk struct {
			Type    string `json:"type"`
			Object  string `json:"object"`
			Choices []struct {
				Delta struct {
					Content string `json:"content"`
				} `json:"delta"`
			} `json:"choices"`
			Delta struct {
				Text string `json:"text"`
			} `json:"delta"`
		}
		if json.Unmarshal([]byte(frame), &chunk) != nil {
			continue
		}
		switch {
		case chunk.Object == "error":
			continue
		case chunk.Type == "content_block_delta":
			frames = append(frames, frame)
		case len(chunk.Choices) > 0 && chunk.Choices[0].Delta.Content != "":
			frames = append(frames, frame)
		}
	}
	return frames
}
