package relay

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaychannel "github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/mistral"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ledgerAdaptor answers each DoRequest with the next status in the queue and
// records the body it was given, so a test can tell which ledger a request was
// written for and how many requests the handler sent. A status the queue does
// not name answers the last one, which keeps a test that expects no second
// request from depending on the queue's length.
type ledgerAdaptor struct {
	*countingAdaptor
	statuses     []int
	contentTypes []string
	bodies       []string
}

func newLedgerAdaptor(t *testing.T, statuses ...int) *ledgerAdaptor {
	t.Helper()
	adaptor := &ledgerAdaptor{countingAdaptor: newCountingAdaptor(t), statuses: statuses}
	previous := adaptorFor
	adaptorFor = func(int) relaychannel.Adaptor { return adaptor }
	t.Cleanup(func() { adaptorFor = previous })
	return adaptor
}

func (adaptor *ledgerAdaptor) DoRequest(_ *gin.Context, _ *relaycommon.RelayInfo, requestBody io.Reader) (any, error) {
	body := ""
	if requestBody != nil {
		raw, err := io.ReadAll(requestBody)
		if err != nil {
			return nil, err
		}
		body = string(raw)
	}
	index := len(adaptor.bodies)
	adaptor.bodies = append(adaptor.bodies, body)
	status := http.StatusOK
	if len(adaptor.statuses) > 0 {
		status = adaptor.statuses[len(adaptor.statuses)-1]
		if index < len(adaptor.statuses) {
			status = adaptor.statuses[index]
		}
	}
	contentType := "application/json"
	if index < len(adaptor.contentTypes) {
		contentType = adaptor.contentTypes[index]
	}
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": {contentType}},
		Body:       io.NopCloser(strings.NewReader(`{}`)),
	}, nil
}

// DoResponse answers an empty usage so the handler finishes without billing.
// The ledger question is about the requests the handler sent, not about the
// answer, and a billable usage would write to the database a test does not set
// up.
func (adaptor *ledgerAdaptor) DoResponse(*gin.Context, *http.Response, *relaycommon.RelayInfo) (any, *types.NewAPIError) {
	return &dto.Usage{}, nil
}

func (adaptor *ledgerAdaptor) ConvertClaudeRequest(*gin.Context, *relaycommon.RelayInfo, *dto.ClaudeRequest) (any, error) {
	adaptor.conversions["claude"]++
	return []byte(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`), nil
}

// ConvertOpenAIRequest answers the body the adaptor under test would build, with
// the metadata written for the ledger the request draws from. The handler's
// failover asks the conversion to build the body again, so the ledger of each
// attempt is visible in the body it hands back.
func (adaptor *ledgerAdaptor) ConvertOpenAIRequest(_ *gin.Context, info *relaycommon.RelayInfo, _ *dto.GeneralOpenAIRequest) (any, error) {
	adaptor.conversions["openai"]++
	ledger := mistral.LedgerDrawnFrom(info)
	metadata := ""
	if ledger == dto.LedgerVibe {
		metadata = `,"metadata":{"call_source":"vibe_code","call_type":"main_call"}`
	}
	return []byte(`{"model":"m","messages":[{"role":"user","content":"hi"}]` + metadata + `}`), nil
}

var _ relaychannel.Adaptor = (*ledgerAdaptor)(nil)

// ledgerRequest is the context and relay info a request of this protocol
// reaches a text handler with, on a Mistral channel carrying the key.
func ledgerRequest(t *testing.T, protocol string, channelID int, settings dto.ChannelSettings, apiKey string) (*gin.Context, *relaycommon.RelayInfo) {
	t.Helper()
	mistral.ForgetBillingLedger(channelID)
	t.Cleanup(func() { mistral.ForgetBillingLedger(channelID) })
	// The handler bills a finished request. A test has no database, so the
	// charge is batched and the consume log is skipped, which is how the other
	// handler tests drive a real request without one.
	previousBatch, previousLog := common.BatchUpdateEnabled, common.LogConsumeEnabled
	common.BatchUpdateEnabled, common.LogConsumeEnabled = true, false
	t.Cleanup(func() { common.BatchUpdateEnabled, common.LogConsumeEnabled = previousBatch, previousLog })
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	c.Request.Header.Set("Content-Type", "application/json")
	c.Request.Header.Set("User-Agent", constant.MistralVibeUserAgent)
	common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeMistral)
	common.SetContextKey(c, constant.ContextKeyChannelId, channelID)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, "https://upstream.invalid")
	common.SetContextKey(c, constant.ContextKeyChannelKey, apiKey)
	common.SetContextKey(c, constant.ContextKeyOriginalModel, "mistral-large-latest")
	c.Set(string(constant.ContextKeyChannelSetting), settings)

	var request dto.Request
	var info *relaycommon.RelayInfo
	if protocol == "claude" {
		request = &dto.ClaudeRequest{
			Model:     "mistral-large-latest",
			MaxTokens: common.GetPointer(uint(64)),
			Messages:  []dto.ClaudeMessage{{Role: "user", Content: "hi"}},
		}
		info = relaycommon.GenRelayInfoClaude(c, request)
	} else {
		request = &dto.GeneralOpenAIRequest{
			Model:    "mistral-large-latest",
			Messages: []dto.Message{{Role: "user", Content: "hi"}},
		}
		info = relaycommon.GenRelayInfoOpenAI(c, request)
	}
	info.InitChannelMeta(c)
	info.ChannelMeta.ChannelSetting = settings
	info.RequestURLPath = c.Request.URL.Path
	return c, info
}

func TestMistralPinnedVibeRejectsUnidentifiedClientsBeforeSending(t *testing.T) {
	for _, agent := range []string{"", "third-party/1.0", "Mistral-Vibe/invalid", "Mistral-Vibe/3.2", "Mistral-Vibe/3.2.9garbage"} {
		t.Run(agent, func(t *testing.T) {
			ctx, info := ledgerRequest(t, "chat", 5197, dto.ChannelSettings{MistralBillingLedger: "vibe"}, "mstrl_test")
			ctx.Request.Header.Set("User-Agent", agent)
			upstream := newMistralBridgeUpstream(t)
			info.ChannelBaseUrl = upstream.server.URL
			_, apiErr := textRound{adaptor: &mistral.Adaptor{}}.run(ctx, info, info.Request.(*dto.GeneralOpenAIRequest))
			assert.Zero(t, upstream.calls)
			require.NotNil(t, apiErr)
			assert.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
			assert.True(t, types.IsSkipRetryError(apiErr))
		})
	}
}

func TestMistralRealRetryUsesOnlyClientMetadataOnAPI(t *testing.T) {
	ctx, info := ledgerRequest(t, "chat", 5199, dto.ChannelSettings{MistralBillingLedger: "auto"}, "mstrl_test")
	ctx.Request.Header.Set("x-affinity", "root")
	request := info.Request.(*dto.GeneralOpenAIRequest)
	request.Metadata = json.RawMessage(`{"trace":"keep","session_id":"child"}`)
	type sentRequest struct {
		Metadata map[string]string `json:"metadata"`
		CacheKey string            `json:"prompt_cache_key"`
		Affinity string            `json:"-"`
	}
	var sent []sentRequest
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, req *http.Request) {
		var current sentRequest
		if err := json.NewDecoder(req.Body).Decode(&current); err != nil {
			t.Error(err)
			writer.WriteHeader(400)
			return
		}
		current.Affinity = req.Header.Get("x-affinity")
		sent = append(sent, current)
		writer.Header().Set("Content-Type", "application/json")
		if len(sent) == 1 {
			writer.WriteHeader(http.StatusPaymentRequired)
			return
		}
		_, _ = io.WriteString(writer, mistralBridgeChatAnswer)
	}))
	defer server.Close()
	info.ChannelBaseUrl = server.URL
	_, apiErr := textRound{adaptor: &mistral.Adaptor{}}.run(ctx, info, request)
	require.Nil(t, apiErr)
	require.Len(t, sent, 2)
	assert.Equal(t, "vibe_code", sent[0].Metadata["call_source"])
	assert.Equal(t, map[string]string{"trace": "keep", "session_id": "child"}, sent[1].Metadata)
	assert.Equal(t, "root", sent[0].Affinity)
	assert.Equal(t, sent[0].Affinity, sent[1].Affinity)
	assert.Equal(t, "root", sent[0].CacheKey)
	assert.Equal(t, sent[0].CacheKey, sent[1].CacheKey)
	assert.JSONEq(t, `{"trace":"keep","session_id":"child"}`, string(request.Metadata))
}

func TestThirdPartyRefusalDoesNotSwitchTheVibeLedger(t *testing.T) {
	ctx, info := ledgerRequest(t, "chat", 5198, dto.ChannelSettings{MistralBillingLedger: "auto"}, "mstrl_plan_key")
	ctx.Request.Header.Set("User-Agent", "third-party/1.0")
	before := mistral.LedgerDrawnFrom(info)
	require.False(t, switchLedgerOnRefusal(ctx, info, &http.Response{StatusCode: http.StatusPaymentRequired}))
	require.Equal(t, before, mistral.LedgerDrawnFrom(info))
}

// An auto channel whose first ledger answers 402 is asked again on the other
// one, and the round finishes on the second answer. The second request must
// carry the API ledger's metadata and the round must not ask a third time. The
// round is driven directly rather than through TextHelper, because the handler
// bills a finished request and that reaches the database.
func TestTheChatRoundSwitchesTheLedgerOnceOnA402(t *testing.T) {
	adaptor := newLedgerAdaptor(t, http.StatusPaymentRequired, http.StatusOK)
	c, info := ledgerRequest(t, "chat", 5101, dto.ChannelSettings{MistralBillingLedger: "auto"}, "mstrl_plan_key")
	round := textRound{adaptor: adaptor}

	_, apiErr := round.run(c, info, info.Request.(*dto.GeneralOpenAIRequest))

	require.Nil(t, apiErr, "the second ledger answered successfully, want the request to finish")
	require.Len(t, adaptor.bodies, 2, "want exactly one retry on the other ledger")
	assert.True(t, strings.Contains(adaptor.bodies[0], "vibe_code"),
		"the first request draws from the Vibe allowance: %s", adaptor.bodies[0])
	assert.False(t, strings.Contains(adaptor.bodies[1], "vibe_code"),
		"the retry draws from the API allowance: %s", adaptor.bodies[1])
}

// A channel pinned to the Vibe allowance keeps it when it answers 402: the
// administrator chose the ledger, so the request is refused rather than billed
// to the other one.
func TestTheChatHandlerDoesNotSwitchAPinnedLedger(t *testing.T) {
	adaptor := newLedgerAdaptor(t, http.StatusPaymentRequired)
	c, info := ledgerRequest(t, "chat", 5102, dto.ChannelSettings{MistralBillingLedger: "vibe"}, "mstrl_plan_key")

	_, apiErr := textRound{adaptor: adaptor}.run(c, info, info.Request.(*dto.GeneralOpenAIRequest))

	require.NotNil(t, apiErr, "a pinned ledger's refusal must reach the client")
	assert.Equal(t, http.StatusPaymentRequired, apiErr.StatusCode)
	assert.Len(t, adaptor.bodies, 1, "a pinned channel must not be asked again on the other ledger")
}

// The window a failover wrote is read by the next request, so a channel that
// already moved is not probed again on the exhausted ledger. The ledger survives
// inside the cooldown without any 402 being sent a second time.
func TestTheChatHandlerKeepsTheSwitchedLedgerInsideTheWindow(t *testing.T) {
	adaptor := newLedgerAdaptor(t, http.StatusPaymentRequired, http.StatusOK, http.StatusOK)
	c, info := ledgerRequest(t, "chat", 5103, dto.ChannelSettings{MistralBillingLedger: "auto"}, "mstrl_plan_key")

	_, apiErr := textRound{adaptor: adaptor}.run(c, info, info.Request.(*dto.GeneralOpenAIRequest))
	require.Nil(t, apiErr)
	require.Len(t, adaptor.bodies, 2)

	// A second request on the same channel starts on the ledger the failover
	// chose, so it is answered by the first response it gets.
	adaptor.statuses = []int{http.StatusOK}
	adaptor.bodies = nil
	info2 := relaycommon.GenRelayInfoOpenAI(c, info.Request)
	info2.InitChannelMeta(c)
	info2.ChannelMeta.ChannelSetting = dto.ChannelSettings{MistralBillingLedger: "auto"}
	info2.RequestURLPath = c.Request.URL.Path
	_, apiErr = textRound{adaptor: adaptor}.run(c, info2, info2.Request.(*dto.GeneralOpenAIRequest))
	require.Nil(t, apiErr)
	require.Len(t, adaptor.bodies, 1, "a channel inside the window must not probe the exhausted ledger again")
	assert.False(t, strings.Contains(adaptor.bodies[0], "vibe_code"),
		"the request inside the window draws from the ledger the failover chose: %s", adaptor.bodies[0])
}

// The Claude handler reaches the same failover, so a /v1/messages request on an
// exhausted ledger is served from the other one.
func TestTheClaudeHandlerSwitchesTheLedgerOnceOnA402(t *testing.T) {
	adaptor := newLedgerAdaptor(t, http.StatusPaymentRequired, http.StatusOK)
	c, info := ledgerRequest(t, "claude", 5104, dto.ChannelSettings{MistralBillingLedger: "auto"}, "mstrl_plan_key")

	apiErr := ClaudeHelper(c, info)

	require.Nil(t, apiErr)
	require.Len(t, adaptor.bodies, 2, "want exactly one retry on the other ledger")
	assert.False(t, strings.Contains(adaptor.bodies[1], "vibe_code"),
		"the retry draws from the API allowance: %s", adaptor.bodies[1])
}

// A pass-through request is the client's own body, so the ledger switch has
// nothing it may rewrite and must not send a second request.
func TestAPassThroughRequestDoesNotSwitchTheLedger(t *testing.T) {
	adaptor := newLedgerAdaptor(t, http.StatusPaymentRequired)
	c, info := ledgerRequest(t, "chat", 5105, dto.ChannelSettings{
		MistralBillingLedger:   "auto",
		PassThroughBodyEnabled: true,
	}, "mstrl_plan_key")

	_, apiErr := textRound{adaptor: adaptor, passThrough: true}.run(c, info, info.Request.(*dto.GeneralOpenAIRequest))

	require.NotNil(t, apiErr)
	assert.Len(t, adaptor.bodies, 1, "a pass-through request must not be sent again with a rewritten body")
}

// The key's shape says nothing about the ledger: Vibe plan keys and API console
// keys carry the same mstrl_ prefix, and a key issued elsewhere draws from the
// same two allowances. The channel setting alone decides, so both key shapes are
// written with the Vibe tags first and switched to the API ledger on a 402.
// Adding a key-shape gate back to requestBodyLedger turns this red.
func TestEveryKeyShapeSwitchesTheLedgerTheSameWay(t *testing.T) {
	for name, apiKey := range map[string]string{
		"plan key":  "mstrl_plan_key",
		"other key": "sk_not_a_plan_key",
	} {
		t.Run(name, func(t *testing.T) {
			adaptor := newLedgerAdaptor(t, http.StatusPaymentRequired, http.StatusOK)
			c, info := ledgerRequest(t, "chat", 5106, dto.ChannelSettings{MistralBillingLedger: "auto"}, apiKey)

			_, apiErr := textRound{adaptor: adaptor}.run(c, info, info.Request.(*dto.GeneralOpenAIRequest))

			require.Nil(t, apiErr, "the second ledger answered successfully, want the request to finish")
			require.Len(t, adaptor.bodies, 2, "want exactly one retry on the other ledger")
			assert.True(t, strings.Contains(adaptor.bodies[0], "vibe_code"),
				"the first request draws from the Vibe allowance: %s", adaptor.bodies[0])
			assert.False(t, strings.Contains(adaptor.bodies[1], "vibe_code"),
				"the retry draws from the API allowance: %s", adaptor.bodies[1])
		})
	}
}

// A channel saved before mistral_billing_ledger existed keeps the older switch.
// Turned off, it stays on the API allowance, so the ledger writes nothing and
// the refusal is not retried on a body that would be identical.
func TestAChannelWithTheOlderSwitchOffDoesNotSwitchTheLedger(t *testing.T) {
	off := false
	adaptor := newLedgerAdaptor(t, http.StatusPaymentRequired)
	c, info := ledgerRequest(t, "chat", 5107, dto.ChannelSettings{MistralVibeAttribution: &off}, "mstrl_plan_key")

	_, apiErr := textRound{adaptor: adaptor}.run(c, info, info.Request.(*dto.GeneralOpenAIRequest))

	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusPaymentRequired, apiErr.StatusCode)
	assert.Len(t, adaptor.bodies, 1, "a channel with the older switch off must not be sent again")
}

// The retry's answer is read the way the first one is. An upstream that answers
// the second request with an event stream to a request that asked for JSON is
// read as a stream, exactly as it would have been on the first attempt.
func TestTheRetriedAnswerRaisesTheStreamFlag(t *testing.T) {
	adaptor := newLedgerAdaptor(t, http.StatusPaymentRequired, http.StatusOK)
	adaptor.contentTypes = []string{"application/json", "text/event-stream"}
	c, info := ledgerRequest(t, "chat", 5108, dto.ChannelSettings{MistralBillingLedger: "auto"}, "mstrl_plan_key")

	_, apiErr := textRound{adaptor: adaptor}.run(c, info, info.Request.(*dto.GeneralOpenAIRequest))

	require.Nil(t, apiErr)
	require.Len(t, adaptor.bodies, 2, "want the retry on the other ledger")
	assert.True(t, info.IsStream, "the retried answer is an event stream, want the stream flag raised")
}

// The flag follows the answer being handled, not the earlier one. A refusal
// written as an event stream does not decide how the answer that replaces it is
// read: a JSON retry is read as JSON, even though the refusal raised the flag.
func TestTheRetriedAnswerDropsTheFirstAnswersStreamFlag(t *testing.T) {
	adaptor := newLedgerAdaptor(t, http.StatusPaymentRequired, http.StatusOK)
	adaptor.contentTypes = []string{"text/event-stream", "application/json"}
	c, info := ledgerRequest(t, "chat", 5109, dto.ChannelSettings{MistralBillingLedger: "auto"}, "mstrl_plan_key")
	require.False(t, info.IsStream, "the client asked for one JSON body")

	_, apiErr := textRound{adaptor: adaptor}.run(c, info, info.Request.(*dto.GeneralOpenAIRequest))

	require.Nil(t, apiErr)
	require.Len(t, adaptor.bodies, 2, "want the retry on the other ledger")
	assert.False(t, info.IsStream,
		"the retried answer is application/json, so it must be read as JSON")
}
