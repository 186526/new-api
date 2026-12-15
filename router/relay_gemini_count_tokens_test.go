package router

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// setupGeminiCountTokensGateway registers the real relay router over a database
// that holds one enabled Gemini channel, and returns the engine together with a
// counter of every request that reached that channel's upstream.
func setupGeminiCountTokensGateway(t *testing.T) (*gin.Engine, model.Token, *atomic.Int32) {
	t.Helper()

	setupRelayRouterTestDB(t)
	require.NoError(t, i18n.Init())
	require.NoError(t, model.DB.AutoMigrate(&model.Channel{}, &model.UserSubscription{}, &model.SubscriptionPreConsumeRecord{}))

	// The fixture model is priced so that a request which escapes this endpoint
	// and enters the generation lane reaches the upstream below instead of
	// stopping on model_price_error: that is what makes the zero-hit assertion
	// in each test describe the route and not the pricing table.
	previousPrices := ratio_setting.ModelPrice2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(previousPrices)) })
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"gemini-3.6-flash":1}`))

	var upstreamHits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		upstreamHits.Add(1)
		writer.Header().Set("Content-Type", "application/json")
		_, err := io.WriteString(writer, `{"candidates":[{"content":{"parts":[{"text":"hi"}]}}],"usageMetadata":{"promptTokenCount":1,"candidatesTokenCount":1,"totalTokenCount":2}}`)
		assert.NoError(t, err)
	}))
	t.Cleanup(upstream.Close)

	// The quota is large enough that a request which escapes this endpoint and
	// enters the generation lane is admitted and reaches the upstream, so the
	// zero-hit assertion in each test describes the route rather than the
	// fixture's balance.
	user := model.User{
		Username: "gemini-count-tokens-user",
		Status:   common.UserStatusEnabled,
		Group:    "default",
		Quota:    10_000_000,
	}
	require.NoError(t, model.DB.Create(&user).Error)
	token := model.Token{
		UserId:         user.Id,
		Key:            "geminicounttokenskey",
		Status:         common.TokenStatusEnabled,
		ExpiredTime:    -1,
		UnlimitedQuota: true,
	}
	require.NoError(t, model.DB.Create(&token).Error)

	baseURL := upstream.URL
	channel := model.Channel{
		Name:    "gemini-count-tokens",
		Type:    constant.ChannelTypeGemini,
		Key:     "synthetic-key",
		BaseURL: &baseURL,
		Group:   "default",
		Models:  "gemini-3.6-flash,gemini-2.5-flash,deepseek-v4.1-flash",
		Status:  common.ChannelStatusEnabled,
	}
	require.NoError(t, channel.Insert())

	engine := gin.New()
	SetRelayRouter(engine)
	return engine, token, &upstreamHits
}

func postGeminiCountTokens(engine *gin.Engine, tokenKey string, modelName string, body string) *httptest.ResponseRecorder {
	return postGeminiCountTokensAt(engine, tokenKey, modelName, body, "")
}

// postGeminiCountTokensAt sends the request to query, which is how a Gemini
// client appends ?alt=sse.
func postGeminiCountTokensAt(engine *gin.Engine, tokenKey string, modelName string, body string, query string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodPost, "/v1beta/models/"+modelName+":countTokens?"+query, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("x-goog-api-key", tokenKey)
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, request)
	return recorder
}

// geminiCountTokensAnswer reads the totalTokens of a 200 answer.
func geminiCountTokensAnswer(t *testing.T, recorder *httptest.ResponseRecorder) int {
	t.Helper()

	var payload struct {
		TotalTokens *int `json:"totalTokens"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &payload))
	require.NotNil(t, payload.TotalTokens, "the answer must carry totalTokens")
	return *payload.TotalTokens
}

type geminiCountTokensErrorBody struct {
	Error struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Status  string `json:"status"`
	} `json:"error"`
}

// decodeGeminiCountTokensError reads the Gemini error envelope of a refusal.
func decodeGeminiCountTokensError(t *testing.T, recorder *httptest.ResponseRecorder) geminiCountTokensErrorBody {
	t.Helper()

	var payload geminiCountTokensErrorBody
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &payload))
	return payload
}

// TestGeminiCountTokensAnswersLocally pins the endpoint's contract: a Gemini
// shape carrying totalTokens, answered from the request alone. The upstream is
// counted so a regression that relays the path as generateContent fails here
// instead of silently billing a generation.
func TestGeminiCountTokensAnswersLocally(t *testing.T) {
	engine, token, upstreamHits := setupGeminiCountTokensGateway(t)

	recorder := postGeminiCountTokens(engine, token.Key, "gemini-3.6-flash",
		`{"contents":[{"role":"user","parts":[{"text":"Count this prompt."}]}]}`)

	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	assert.Zero(t, upstreamHits.Load(), "countTokens must not reach the upstream")
	// "Count this prompt." counts as four tokens under the Gemini family weights
	// and five under the unknown family, so this pins that the route's model name
	// reaches the counter.
	assert.Equal(t, 4, geminiCountTokensAnswer(t, recorder))
}

// TestGeminiCountTokensCountsSystemInstructionAlone pins that a prompt whose
// text lives only in systemInstruction is counted: contents carries an empty
// part list, so the whole answer comes from that field. Dropping the
// systemInstruction loop answers 0 here.
func TestGeminiCountTokensCountsSystemInstructionAlone(t *testing.T) {
	engine, token, upstreamHits := setupGeminiCountTokensGateway(t)

	recorder := postGeminiCountTokens(engine, token.Key, "gemini-3.6-flash",
		`{"systemInstruction":{"parts":[{"text":"You are terse."}]},"contents":[{"role":"user","parts":[]}]}`)

	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	// Pinned exactly: "You are terse." is four tokens under the Gemini family.
	assert.Equal(t, 4, geminiCountTokensAnswer(t, recorder))
	assert.Zero(t, upstreamHits.Load(), "countTokens must not reach the upstream")
}

// TestGeminiCountTokensCountsToolDeclarationsAlone pins that the tool schema
// reaches the counter on its own: contents is empty again, so the answer is the
// serialized declarations. Dropping the tools append answers 0 here.
func TestGeminiCountTokensCountsToolDeclarationsAlone(t *testing.T) {
	engine, token, upstreamHits := setupGeminiCountTokensGateway(t)

	recorder := postGeminiCountTokens(engine, token.Key, "gemini-3.6-flash",
		`{"contents":[{"role":"user","parts":[]}],"tools":[{"functionDeclarations":[{"name":"lookup","description":"Look up a value"}]}]}`)

	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	// Pinned exactly: the declarations serialize to 24 tokens under the Gemini
	// family. A weights change in tokenkit is expected to move this number.
	assert.Equal(t, 24, geminiCountTokensAnswer(t, recorder))
	assert.Zero(t, upstreamHits.Load(), "countTokens must not reach the upstream")
}

// TestGeminiCountTokensCountsAnImagePart pins how an image is priced: a
// non-streaming count does not read the image bytes, so the part is charged the
// 1024×1024 tile rule (1120) on top of the text. The comment on
// CountGeminiTokens states that bound; this keeps it measured.
func TestGeminiCountTokensCountsAnImagePart(t *testing.T) {
	engine, token, upstreamHits := setupGeminiCountTokensGateway(t)

	recorder := postGeminiCountTokens(engine, token.Key, "gemini-3.6-flash",
		`{"contents":[{"role":"user","parts":[{"text":"Hello, world!"},{"inlineData":{"mimeType":"image/png","data":"iVBORw0KGgo="}}]}]}`)

	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	assert.Equal(t, 1124, geminiCountTokensAnswer(t, recorder))
	assert.Zero(t, upstreamHits.Load(), "countTokens must not reach the upstream")
}

// TestGeminiCountTokensIgnoresTheStreamingQuery pins that ?alt=sse, which every
// Gemini SDK appends, does not change the answer: the endpoint sizes a prompt
// and never streams. The media switch is turned on as it is in production, so a
// count that honoured the flag would measure the image below and answer 262
// instead of 1294.
func TestGeminiCountTokensIgnoresTheStreamingQuery(t *testing.T) {
	engine, token, upstreamHits := setupGeminiCountTokensGateway(t)
	restore := enableMediaMeasurement(t, false)

	body := `{"contents":[{"role":"user","parts":[{"text":"Hello, world!"},{"inlineData":{"mimeType":"image/png","data":"` + onePixelPNG + `"}}]}]}`

	plain := postGeminiCountTokens(engine, token.Key, "gemini-2.5-flash", body)
	withQuery := postGeminiCountTokensAt(engine, token.Key, "gemini-2.5-flash", body, "alt=sse")

	require.Equal(t, http.StatusOK, plain.Code, plain.Body.String())
	require.Equal(t, http.StatusOK, withQuery.Code, withQuery.Body.String())
	// Text 4 plus one 1024×1024 image priced as five 258-token tiles.
	assert.Equal(t, 1294, geminiCountTokensAnswer(t, plain))
	assert.Equal(t, 1294, geminiCountTokensAnswer(t, withQuery),
		"?alt=sse must not change the count")
	assert.Zero(t, upstreamHits.Load(), "countTokens must not reach the upstream")
	restore()
}

// TestGeminiCountTokensAnswersAnUndecodableImage pins that a body whose image
// bytes cannot be decoded is still a prompt: the count never reads the media,
// so it answers rather than failing on the decode. The operator switch that
// measures non-streaming images is turned on, which is the configuration in
// which the counter would otherwise try.
func TestGeminiCountTokensAnswersAnUndecodableImage(t *testing.T) {
	engine, token, upstreamHits := setupGeminiCountTokensGateway(t)
	restore := enableMediaMeasurement(t, true)

	recorder := postGeminiCountTokens(engine, token.Key, "gemini-2.5-flash",
		`{"contents":[{"role":"user","parts":[{"text":"Hello, world!"},{"inlineData":{"mimeType":"image/png","data":"iVBORw0KGgo="}}]}]}`)

	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	assert.Equal(t, 1294, geminiCountTokensAnswer(t, recorder))
	assert.Zero(t, upstreamHits.Load(), "countTokens must not reach the upstream")
	restore()
}

// enableMediaMeasurement turns on the switches a deployment runs with and
// returns a func that puts them back. measureNonStream mirrors
// GET_MEDIA_TOKEN_NOT_STREAM, the operator setting that makes a non-streaming
// request read its images.
func enableMediaMeasurement(t *testing.T, measureNonStream bool) func() {
	t.Helper()

	previousMedia, previousNonStream := constant.GetMediaToken, constant.GetMediaTokenNotStream
	constant.GetMediaToken, constant.GetMediaTokenNotStream = true, measureNonStream
	return func() {
		constant.GetMediaToken, constant.GetMediaTokenNotStream = previousMedia, previousNonStream
	}
}

// onePixelPNG is a valid 1×1 PNG: a counter that measures it answers 258 rather
// than the 1290 a 1024×1024 assumption yields.
const onePixelPNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="

// TestGeminiCountTokensEnforcesTokenModelLimit pins that the token's model
// grants are checked here as they are by Distribute: this route answers before
// Distribute runs, so a token restricted to one model must not count against
// another. Without the check the same request answers 200.
func TestGeminiCountTokensEnforcesTokenModelLimit(t *testing.T) {
	engine, token, upstreamHits := setupGeminiCountTokensGateway(t)
	require.NoError(t, model.DB.Model(&model.Token{}).Where("id = ?", token.Id).Updates(map[string]any{
		"model_limits_enabled": true,
		"model_limits":         "gpt-4o",
	}).Error)

	recorder := postGeminiCountTokens(engine, token.Key, "gemini-3.6-flash",
		`{"contents":[{"role":"user","parts":[{"text":"Count this prompt."}]}]}`)

	require.Equal(t, http.StatusForbidden, recorder.Code, recorder.Body.String())
	payload := decodeGeminiCountTokensError(t, recorder)
	assert.Equal(t, http.StatusForbidden, payload.Error.Code)
	assert.Equal(t, "PERMISSION_DENIED", payload.Error.Status)
	assert.Contains(t, payload.Error.Message, "gemini-3.6-flash",
		"the answer names the model the token may not use")
	assert.Zero(t, upstreamHits.Load(), "a refused request must not reach the upstream")
}

// TestGeminiCountTokensAllowsTheGrantedModel pins the other side of the check:
// the same restricted token counts the model it was granted.
func TestGeminiCountTokensAllowsTheGrantedModel(t *testing.T) {
	engine, token, _ := setupGeminiCountTokensGateway(t)
	require.NoError(t, model.DB.Model(&model.Token{}).Where("id = ?", token.Id).Updates(map[string]any{
		"model_limits_enabled": true,
		"model_limits":         "gemini-3.6-flash",
	}).Error)

	recorder := postGeminiCountTokens(engine, token.Key, "gemini-3.6-flash",
		`{"contents":[{"role":"user","parts":[{"text":"Count this prompt."}]}]}`)

	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	assert.Equal(t, 4, geminiCountTokensAnswer(t, recorder))
}

// TestGeminiCountTokensRejectsUnknownModel pins that a name the gateway does
// not serve is refused instead of answered with a plausible number: a client
// sizing a prompt for a typo would otherwise plan against a count for nothing.
func TestGeminiCountTokensRejectsUnknownModel(t *testing.T) {
	engine, token, upstreamHits := setupGeminiCountTokensGateway(t)

	recorder := postGeminiCountTokens(engine, token.Key, "no-such-model",
		`{"contents":[{"role":"user","parts":[{"text":"Count this prompt."}]}]}`)

	require.Equal(t, http.StatusNotFound, recorder.Code, recorder.Body.String())
	payload := decodeGeminiCountTokensError(t, recorder)
	assert.Equal(t, "NOT_FOUND", payload.Error.Status)
	assert.Contains(t, payload.Error.Message, "no-such-model")
	assert.Zero(t, upstreamHits.Load(), "a refused request must not reach the upstream")
}

// TestGeminiCountTokensRejectsBatchRequests pins that a body of several
// prompts is refused rather than answered with a count of none of them: the
// counter reads contents only, so this shape would answer zero.
func TestGeminiCountTokensRejectsBatchRequests(t *testing.T) {
	engine, token, _ := setupGeminiCountTokensGateway(t)

	recorder := postGeminiCountTokens(engine, token.Key, "gemini-3.6-flash",
		`{"requests":[{"contents":[{"role":"user","parts":[{"text":"Count this prompt."}]}]}]}`)

	require.Equal(t, http.StatusBadRequest, recorder.Code, recorder.Body.String())
	payload := decodeGeminiCountTokensError(t, recorder)
	assert.Equal(t, "INVALID_ARGUMENT", payload.Error.Status)
	assert.Contains(t, payload.Error.Message, "batch")
}

// TestGeminiCountTokensRejectsFileData pins that a part addressing its media by
// URI is refused rather than counted: the count never reads a file, so the
// picture would contribute nothing and the answer would describe a prompt the
// caller did not send. TestGeminiCountTokensStillCountsInlineDataBesideTheRefusal
// pins the other side, that the same picture sent inline still answers 200.
func TestGeminiCountTokensRejectsFileData(t *testing.T) {
	engine, token, upstreamHits := setupGeminiCountTokensGateway(t)

	recorder := postGeminiCountTokens(engine, token.Key, "gemini-3.6-flash",
		`{"contents":[{"role":"user","parts":[{"fileData":{"mimeType":"image/png","fileUri":"https://example.com/a.png"}}]}]}`)

	require.Equal(t, http.StatusBadRequest, recorder.Code, recorder.Body.String())
	payload := decodeGeminiCountTokensError(t, recorder)
	assert.Equal(t, http.StatusBadRequest, payload.Error.Code)
	assert.Equal(t, "INVALID_ARGUMENT", payload.Error.Status)
	assert.Contains(t, payload.Error.Message, "fileData")
	assert.Zero(t, upstreamHits.Load(), "a refused request must not reach the upstream")
}

// TestGeminiCountTokensRejectsFileDataBesideText pins that a fileData part is
// refused even when the request also carries text that would count: answering
// four tokens here would look like a complete answer to a request whose image
// went uncounted.
func TestGeminiCountTokensRejectsFileDataBesideText(t *testing.T) {
	engine, token, upstreamHits := setupGeminiCountTokensGateway(t)

	recorder := postGeminiCountTokens(engine, token.Key, "gemini-3.6-flash",
		`{"contents":[{"role":"user","parts":[{"text":"Hello, world!"},{"fileData":{"mimeType":"image/png","fileUri":"https://example.com/a.png"}}]}]}`)

	require.Equal(t, http.StatusBadRequest, recorder.Code, recorder.Body.String())
	payload := decodeGeminiCountTokensError(t, recorder)
	assert.Equal(t, "INVALID_ARGUMENT", payload.Error.Status)
	assert.Zero(t, upstreamHits.Load(), "a refused request must not reach the upstream")
}

// TestGeminiCountTokensRejectsFileDataInAFunctionResponse pins the second part
// position the counter reads: GetTokenCountMeta expands the parts a function
// response replays into the same media list, so a fileData part nested there is
// refused too. A check that walked contents alone answers 200 here.
func TestGeminiCountTokensRejectsFileDataInAFunctionResponse(t *testing.T) {
	engine, token, upstreamHits := setupGeminiCountTokensGateway(t)

	recorder := postGeminiCountTokens(engine, token.Key, "gemini-3.6-flash",
		`{"contents":[{"role":"user","parts":[{"functionResponse":{"name":"screenshot","response":{},"parts":[{"fileData":{"mimeType":"image/png","fileUri":"https://example.com/a.png"}}]}}]}]}`)

	require.Equal(t, http.StatusBadRequest, recorder.Code, recorder.Body.String())
	payload := decodeGeminiCountTokensError(t, recorder)
	assert.Equal(t, "INVALID_ARGUMENT", payload.Error.Status)
	assert.Zero(t, upstreamHits.Load(), "a refused request must not reach the upstream")
}

// TestGeminiCountTokensStillCountsInlineDataBesideTheRefusal pins that the
// refusal does not catch inline media: the same picture sent as inlineData
// answers 200 and is priced, so the check reads fileData and not media in
// general. The nested position is covered as well, since a function response
// replaying an inline screenshot must keep counting.
func TestGeminiCountTokensStillCountsInlineDataBesideTheRefusal(t *testing.T) {
	engine, token, upstreamHits := setupGeminiCountTokensGateway(t)

	// The model without a media resolution prices the image by the 1024×1024
	// rule, so an image on its own answers five 258-token tiles.
	alone := postGeminiCountTokens(engine, token.Key, "gemini-2.5-flash",
		`{"contents":[{"role":"user","parts":[{"inlineData":{"mimeType":"image/png","data":"iVBORw0KGgo="}}]}]}`)
	require.Equal(t, http.StatusOK, alone.Code, alone.Body.String())
	assert.Equal(t, 1290, geminiCountTokensAnswer(t, alone))

	topLevel := postGeminiCountTokens(engine, token.Key, "gemini-3.6-flash",
		`{"contents":[{"role":"user","parts":[{"text":"Hello, world!"},{"inlineData":{"mimeType":"image/png","data":"iVBORw0KGgo="}}]}]}`)
	require.Equal(t, http.StatusOK, topLevel.Code, topLevel.Body.String())
	assert.Equal(t, 1124, geminiCountTokensAnswer(t, topLevel))

	replayed := postGeminiCountTokens(engine, token.Key, "gemini-3.6-flash",
		`{"contents":[{"role":"user","parts":[{"text":"Hello, world!"},{"functionResponse":{"name":"screenshot","response":{},"parts":[{"inlineData":{"mimeType":"image/png","data":"iVBORw0KGgo="}}]}}]}]}`)
	require.Equal(t, http.StatusOK, replayed.Code, replayed.Body.String())
	// Two more than the top-level case: the function response also contributes
	// its name and serialized response as text the model reads.
	assert.Equal(t, 1126, geminiCountTokensAnswer(t, replayed))

	// The same replay on the model without a media resolution answers one more
	// than its 1290, so a picture replayed in contents is still priced.
	replayedUnresolved := postGeminiCountTokens(engine, token.Key, "gemini-2.5-flash",
		`{"contents":[{"role":"user","parts":[{"functionResponse":{"name":"screenshot","response":{},"parts":[{"inlineData":{"mimeType":"image/png","data":"iVBORw0KGgo="}}]}}]}]}`)
	require.Equal(t, http.StatusOK, replayedUnresolved.Code, replayedUnresolved.Body.String())
	assert.Equal(t, 1291, geminiCountTokensAnswer(t, replayedUnresolved))

	assert.Zero(t, upstreamHits.Load(), "countTokens must not reach the upstream")
}

// deepNestedContentsBody builds a contents body whose function responses nest
// depth deep, with a padded text part at every level so the body grows with depth
// the way a long tool transcript does. The innermost part is leaf when given.
func deepNestedContentsBody(depth, pad int, leaf string) string {
	inner := leaf
	for i := 0; i < depth; i++ {
		inner = `{"functionResponse":{"name":"n","response":{},"parts":[{"text":"` +
			strings.Repeat("a", pad) + `"},` + inner + `]}}`
	}
	return `{"contents":[{"role":"user","parts":[` + inner + `]}]}`
}

// TestGeminiCountTokensWalksOneFunctionResponseLevel pins that the refusal walk
// expands a function response once and not further. Parts are raw JSON, so their
// depth is the caller's to choose, and decoding the rest of the tree once per
// level made this endpoint a CPU amplifier any registered user could aim at it: a
// 1 MB body at depth 2000 took 2.08 s that way and 9 ms with a single expansion.
//
// The body nests a fileData part two thousand levels down. An expansion that
// stopped at one level never reaches it and answers 200, which is where the
// counter and the generation lane stop too; a walk that recursed finds it and
// answers 400. That refusal is the failure this pins, so the test needs no
// duration assertion to tell the two apart, and the deadline below only fails a
// walk slow enough to reintroduce the amplifier.
func TestGeminiCountTokensWalksOneFunctionResponseLevel(t *testing.T) {
	engine, token, upstreamHits := setupGeminiCountTokensGateway(t)

	body := deepNestedContentsBody(2000, 420, `{"fileData":{"mimeType":"image/png","fileUri":"https://example.com/deep.png"}}`)
	require.Greater(t, len(body), 900_000, "the body must be about a megabyte for the cost to show")

	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- postGeminiCountTokens(engine, token.Key, "gemini-3.6-flash", body) }()

	var recorder *httptest.ResponseRecorder
	select {
	case recorder = <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("a 1 MB body at depth 2000 took over 30s: the walk decodes the tree once per level again")
	}
	require.Equal(t, http.StatusOK, recorder.Code,
		"a part deeper than one functionResponse is left alone, as the counter leaves it: %s", recorder.Body.String())
	assert.Zero(t, upstreamHits.Load(), "countTokens must not reach the upstream")
}

// TestGeminiCountTokensRejectsFileDataInSystemInstruction pins the third part
// position the counter reads: the systemInstruction loop collects text alone, so
// a fileData part there would answer 200 while the picture went uncounted.
func TestGeminiCountTokensRejectsFileDataInSystemInstruction(t *testing.T) {
	engine, token, upstreamHits := setupGeminiCountTokensGateway(t)

	recorder := postGeminiCountTokens(engine, token.Key, "gemini-3.6-flash",
		`{"systemInstruction":{"parts":[{"text":"You are terse."},{"fileData":{"mimeType":"image/png","fileUri":"https://example.com/a.png"}}]},"contents":[{"role":"user","parts":[]}]}`)

	require.Equal(t, http.StatusBadRequest, recorder.Code, recorder.Body.String())
	payload := decodeGeminiCountTokensError(t, recorder)
	assert.Equal(t, "INVALID_ARGUMENT", payload.Error.Status)
	assert.Zero(t, upstreamHits.Load(), "a refused request must not reach the upstream")
}

// TestGeminiCountTokensRejectsInlineDataInSystemInstruction pins the other half
// of the systemInstruction refusal: the counter's systemInstruction loop
// collects text alone, so an inline picture there would answer 200 with the
// picture left out, while the same picture in contents is priced. Media in
// systemInstruction is refused whichever way it is addressed.
func TestGeminiCountTokensRejectsInlineDataInSystemInstruction(t *testing.T) {
	engine, token, upstreamHits := setupGeminiCountTokensGateway(t)

	recorder := postGeminiCountTokens(engine, token.Key, "gemini-2.5-flash",
		`{"systemInstruction":{"parts":[{"inlineData":{"mimeType":"image/png","data":"`+onePixelPNG+`"}}]},"contents":[{"role":"user","parts":[{"text":"Hello, world!"}]}]}`)

	require.Equal(t, http.StatusBadRequest, recorder.Code, recorder.Body.String())
	payload := decodeGeminiCountTokensError(t, recorder)
	assert.Equal(t, http.StatusBadRequest, payload.Error.Code)
	assert.Equal(t, "INVALID_ARGUMENT", payload.Error.Status)
	assert.Contains(t, payload.Error.Message, "systemInstruction")
	assert.Zero(t, upstreamHits.Load(), "a refused request must not reach the upstream")
}

// TestGeminiCountTokensRejectsFileDataInANestedSystemInstructionPart pins the
// position r5 let through: the systemInstruction walk must expand a function
// response the way the contents walk does, so a fileData part one level down is
// refused there too. r5 answered 200 with the text's count, silently dropping
// the file.
func TestGeminiCountTokensRejectsFileDataInANestedSystemInstructionPart(t *testing.T) {
	engine, token, upstreamHits := setupGeminiCountTokensGateway(t)

	recorder := postGeminiCountTokens(engine, token.Key, "gemini-2.5-flash",
		`{"systemInstruction":{"parts":[{"functionResponse":{"name":"screenshot","response":{},"parts":[{"fileData":{"mimeType":"image/png","fileUri":"https://example.com/a.png"}}]}}]},"contents":[{"role":"user","parts":[{"text":"Hello, world!"}]}]}`)

	require.Equal(t, http.StatusBadRequest, recorder.Code, recorder.Body.String())
	payload := decodeGeminiCountTokensError(t, recorder)
	assert.Equal(t, http.StatusBadRequest, payload.Error.Code)
	assert.Equal(t, "INVALID_ARGUMENT", payload.Error.Status)
	assert.Contains(t, payload.Error.Message, "systemInstruction",
		"the answer names the field, because inline media there is refused too and fileData must move as inlineData")
	assert.Zero(t, upstreamHits.Load(), "a refused request must not reach the upstream")
}

// TestGeminiCountTokensRejectsInlineDataInANestedSystemInstructionPart pins the
// same position for inline media: systemInstruction is counted as text alone at
// every depth, so a picture replayed there is refused rather than answered with
// the text's count.
func TestGeminiCountTokensRejectsInlineDataInANestedSystemInstructionPart(t *testing.T) {
	engine, token, upstreamHits := setupGeminiCountTokensGateway(t)

	recorder := postGeminiCountTokens(engine, token.Key, "gemini-2.5-flash",
		`{"systemInstruction":{"parts":[{"functionResponse":{"name":"screenshot","response":{},"parts":[{"inlineData":{"mimeType":"image/png","data":"`+onePixelPNG+`"}}]}}]},"contents":[{"role":"user","parts":[{"text":"Hello, world!"}]}]}`)

	require.Equal(t, http.StatusBadRequest, recorder.Code, recorder.Body.String())
	payload := decodeGeminiCountTokensError(t, recorder)
	assert.Equal(t, http.StatusBadRequest, payload.Error.Code)
	assert.Equal(t, "INVALID_ARGUMENT", payload.Error.Status)
	assert.Contains(t, payload.Error.Message, "systemInstruction")
	assert.Zero(t, upstreamHits.Load(), "a refused request must not reach the upstream")
}

// TestGeminiCountTokensRejectsMissingContents pins the error envelope: a request
// the endpoint cannot count answers 400 with the Gemini error object, not a 500
// and not the OpenAI envelope.
func TestGeminiCountTokensRejectsMissingContents(t *testing.T) {
	engine, token, upstreamHits := setupGeminiCountTokensGateway(t)

	recorder := postGeminiCountTokens(engine, token.Key, "gemini-3.6-flash", `{}`)

	require.Equal(t, http.StatusBadRequest, recorder.Code, recorder.Body.String())
	var payload struct {
		Error struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
			Status  string `json:"status"`
		} `json:"error"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &payload))
	assert.Equal(t, http.StatusBadRequest, payload.Error.Code)
	assert.Equal(t, "INVALID_ARGUMENT", payload.Error.Status)
	assert.Contains(t, payload.Error.Message, "contents")
	assert.Zero(t, upstreamHits.Load(), "a rejected request must not reach the upstream")
}

// TestGeminiCountTokensRejectsMalformedBody pins that a body the decoder cannot
// read is a client error, not a 500.
func TestGeminiCountTokensRejectsMalformedBody(t *testing.T) {
	engine, token, upstreamHits := setupGeminiCountTokensGateway(t)

	recorder := postGeminiCountTokens(engine, token.Key, "gemini-3.6-flash", `{"contents":[`)

	require.Equal(t, http.StatusBadRequest, recorder.Code, recorder.Body.String())
	assert.Zero(t, upstreamHits.Load(), "a rejected request must not reach the upstream")
}

// TestGeminiCountTokensSelectsNoChannel pins that the endpoint relays nothing:
// the only channel serving the model is disabled, so a count answers while a
// generateContent on the same model has no enabled channel to use.
func TestGeminiCountTokensSelectsNoChannel(t *testing.T) {
	setupRelayRouterTestDB(t)
	require.NoError(t, i18n.Init())
	require.NoError(t, model.DB.AutoMigrate(&model.Channel{}))

	user := model.User{Username: "gemini-count-disabled-channel", Status: common.UserStatusEnabled, Group: "default", Quota: 100}
	require.NoError(t, model.DB.Create(&user).Error)
	token := model.Token{UserId: user.Id, Key: "gemincountdisabled", Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true}
	require.NoError(t, model.DB.Create(&token).Error)

	channel := model.Channel{
		Name:   "gemini-count-tokens-disabled",
		Type:   constant.ChannelTypeGemini,
		Key:    "synthetic-key",
		Group:  "default",
		Models: "gemini-3.6-flash",
		Status: common.ChannelStatusManuallyDisabled,
	}
	require.NoError(t, channel.Insert())

	engine := gin.New()
	SetRelayRouter(engine)

	recorder := postGeminiCountTokens(engine, token.Key, "gemini-3.6-flash",
		`{"contents":[{"role":"user","parts":[{"text":"Count this prompt."}]}]}`)

	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	assert.Equal(t, 4, geminiCountTokensAnswer(t, recorder))
}

// TestGeminiCountTokensDoesNotBillTheCaller pins the endpoint's billing
// semantics: a count is free, so a token with no remaining quota still answers.
func TestGeminiCountTokensDoesNotBillTheCaller(t *testing.T) {
	engine, token, upstreamHits := setupGeminiCountTokensGateway(t)
	require.NoError(t, model.DB.Model(&model.Token{}).Where("id = ?", token.Id).Updates(map[string]any{
		"unlimited_quota": false,
		"remain_quota":    100,
	}).Error)

	recorder := postGeminiCountTokens(engine, token.Key, "gemini-3.6-flash",
		`{"contents":[{"role":"user","parts":[{"text":"Hello, world!"}]}]}`)

	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	require.NoError(t, model.DB.First(&token, token.Id).Error)
	assert.EqualValues(t, 100, token.RemainQuota, "counting tokens must not spend the token quota")
	assert.Zero(t, upstreamHits.Load(), "countTokens must not reach the upstream")
}
