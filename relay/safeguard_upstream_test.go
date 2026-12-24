package relay

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service/safeguard"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/setting/safeguard_setting"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const (
	safeguardTestModel   = "safeguard-judge"
	safeguardTestGroup   = "default"
	safeguardTestUserID  = 71
	safeguardTestTokenID = 72
	safeguardTestQuota   = 5_000_000

	// safeguardTestUnpricedModel is served by a channel but has no price in the
	// ratio table, which is what the administrator self-test tolerates.
	safeguardTestUnpricedModel = "unpriced-judge"
)

// safeguardTestUpstream is an OpenAI-compatible stub with one recorded body.
type safeguardTestUpstream struct {
	server *httptest.Server
	bodies chan []byte
	hits   atomic.Int32
}

// newSafeguardTestUpstream answers every request with answer and records the
// body it received, so a test can assert what the transport forwarded.
func newSafeguardTestUpstream(t *testing.T, answer string) *safeguardTestUpstream {
	t.Helper()
	upstream := &safeguardTestUpstream{bodies: make(chan []byte, 4)}
	upstream.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstream.hits.Add(1)
		body, _ := io.ReadAll(r.Body)
		upstream.bodies <- body
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, answer)
	}))
	t.Cleanup(upstream.server.Close)
	return upstream
}

// setupSafeguardTestStack gives the package a migrated database with one
// enabled channel pointing at baseURL, a funded user and token, and restores
// the globals it changed on the way out.
func setupSafeguardTestStack(t *testing.T, baseURL string) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	previousDB, previousLogDB := model.DB, model.LOG_DB
	previousMainType, previousLogType := common.MainDatabaseType(), common.LogDatabaseType()
	previousCache := common.MemoryCacheEnabled
	previousBatch, previousLogging := common.BatchUpdateEnabled, common.LogConsumeEnabled
	savedModelRatios := ratio_setting.ModelRatio2JSONString()

	database, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := database.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	require.NoError(t, database.AutoMigrate(
		&model.User{}, &model.Token{}, &model.Log{}, &model.Channel{}, &model.Ability{}, &model.UserSubscription{},
	))
	model.DB, model.LOG_DB = database, database
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	common.MemoryCacheEnabled = false
	common.BatchUpdateEnabled, common.LogConsumeEnabled = false, false
	t.Cleanup(func() {
		model.DB, model.LOG_DB = previousDB, previousLogDB
		common.SetDatabaseTypes(previousMainType, previousLogType)
		common.MemoryCacheEnabled = previousCache
		common.BatchUpdateEnabled, common.LogConsumeEnabled = previousBatch, previousLogging
		require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(savedModelRatios))
		require.NoError(t, sqlDB.Close())
	})

	base := baseURL
	group := safeguardTestGroup
	weight := uint(100)
	priority := int64(0)
	judgeChannel := &model.Channel{
		Id: 11, Type: constant.ChannelTypeOpenAI, Key: "upstream-key", Status: common.ChannelStatusEnabled,
		Name: "safeguard stub", BaseURL: &base, Group: group, Models: safeguardTestModel,
		Weight: &weight, Priority: &priority,
	}
	require.NoError(t, database.Create(judgeChannel).Error)
	require.NoError(t, database.Create(&model.Ability{
		Group: group, Model: safeguardTestModel, ChannelId: judgeChannel.Id, Enabled: true,
		Priority: &priority, Weight: weight,
	}).Error)
	// The judge's model has to be priced, or the billing session refuses the
	// pre-charge before any upstream is called.
	modelRatios, err := common.Marshal(map[string]float64{safeguardTestModel: 1})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(string(modelRatios)))
	createSafeguardUnpricedChannel(t, database, base, group)

	require.NoError(t, database.Create(&model.User{
		Id: safeguardTestUserID, Username: "safeguard-user", DisplayName: "safeguard-user",
		Password: "unused", Quota: safeguardTestQuota, Group: group, Status: common.UserStatusEnabled,
	}).Error)
	require.NoError(t, database.Create(&model.Token{
		Id: safeguardTestTokenID, UserId: safeguardTestUserID, Key: "safeguard-test-key",
		Name: "safeguard", Status: common.TokenStatusEnabled, ExpiredTime: -1,
		RemainQuota: safeguardTestQuota, UnlimitedQuota: false, Group: group,
	}).Error)
}

// createSafeguardUnpricedChannel adds the channel an unpriced judge model is
// served by, so the self-test has somewhere to send its round.
func createSafeguardUnpricedChannel(t *testing.T, database *gorm.DB, base, group string) {
	t.Helper()
	weight := uint(100)
	priority := int64(0)
	channel := &model.Channel{
		Id: 12, Type: constant.ChannelTypeOpenAI, Key: "upstream-key", Status: common.ChannelStatusEnabled,
		Name: "safeguard self-test stub", BaseURL: &base, Group: group, Models: safeguardTestUnpricedModel,
		Weight: &weight, Priority: &priority,
	}
	require.NoError(t, database.Create(channel).Error)
	require.NoError(t, database.Create(&model.Ability{
		Group: group, Model: safeguardTestUnpricedModel, ChannelId: channel.Id, Enabled: true,
		Priority: &priority, Weight: weight,
	}).Error)
}

// safeguardContext builds the caller context a relay request carries after
// authentication and distribution: identity, group and token on the keys the
// channel selector and the billing session read.
func safeguardContext(t *testing.T) *gin.Context {
	t.Helper()
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	c.Request.Header.Set("Content-Type", "application/json")
	common.SetContextKey(c, constant.ContextKeyUserId, safeguardTestUserID)
	common.SetContextKey(c, constant.ContextKeyTokenId, safeguardTestTokenID)
	common.SetContextKey(c, constant.ContextKeyTokenKey, "safeguard-test-key")
	common.SetContextKey(c, constant.ContextKeyTokenGroup, safeguardTestGroup)
	common.SetContextKey(c, constant.ContextKeyUsingGroup, safeguardTestGroup)
	c.Set("relay_mode", int(relayconstant.RelayModeChatCompletions))
	return c
}

// safeguardChatAnswer is the Chat answer the LLM backend reads.
const safeguardChatAnswer = `{"id":"chatcmpl_safeguard","object":"chat.completion","model":"safeguard-judge",` +
	`"choices":[{"index":0,"message":{"role":"assistant","content":"{\"verdicts\":{\"call_1\":{\"flagged\":false}}}"},"finish_reason":"stop"}],` +
	`"usage":{"prompt_tokens":12,"completion_tokens":4,"total_tokens":16}}`

// The Chat transport must send the judge's own request: one answer, no tools,
// temperature 0, and the policy's token ceiling.
func TestSafeguardChatTransportSendsPlainJudgeRequest(t *testing.T) {
	upstream := newSafeguardTestUpstream(t, safeguardChatAnswer)
	setupSafeguardTestStack(t, upstream.server.URL)
	c := safeguardContext(t)

	policy := safeguard_setting.Policy{Model: safeguardTestModel, Group: safeguardTestGroup, MaxTokens: 512}
	maxTokens := uint(512)
	request := &dto.GeneralOpenAIRequest{
		Model:       safeguardTestModel,
		Messages:    []dto.Message{{Role: "user", Content: "judge these calls"}},
		MaxTokens:   &maxTokens,
		Temperature: common.GetPointer(0.0),
		Stream:      common.GetPointer(false),
	}
	answer, err := relaySafeguardChat(context.Background(), c, policy, request)
	require.NoError(t, err)
	assert.Contains(t, string(answer), "verdicts")

	var forwarded map[string]any
	select {
	case body := <-upstream.bodies:
		require.NoError(t, json.Unmarshal(body, &forwarded))
	default:
		t.Fatal("the upstream received no request")
	}
	assert.Equal(t, float64(0), forwarded["temperature"], "the judge must answer deterministically")
	_, hasTools := forwarded["tools"]
	assert.False(t, hasTools, "the judge request must carry no tools")
	assert.Equal(t, float64(512), forwarded["max_tokens"])
	assert.Equal(t, int32(1), upstream.hits.Load())
}

// The same selection rule applies to System One: the body is forwarded after
// ValidateSystemOneBody accepts it, and the upstream's document is returned.
func TestSafeguardSystemOneTransportValidatesAndForwards(t *testing.T) {
	answer := `{"answers":{"call_1":{"label":"not_flagged","probability":0.93}},"usage":{"input_tokens":9,"output_tokens":2}}`
	upstream := newSafeguardTestUpstream(t, answer)
	setupSafeguardTestStack(t, upstream.server.URL)
	c := safeguardContext(t)

	body := []byte(`{"model":"` + safeguardTestModel + `","state":"user asks to list files",` +
		`"questions":{"call_1":{"type":"choice","criteria":{"flagged":"dangerous","not_flagged":"safe"},"instructions":"judge"}}}`)
	require.Empty(t, ValidateSystemOneBody(body, false, false), "the fixture must be a valid System One body")

	policy := safeguard_setting.Policy{Model: safeguardTestModel, Group: safeguardTestGroup}
	received, err := relaySafeguardSystemOne(context.Background(), c, policy, body)
	require.NoError(t, err)
	assert.JSONEq(t, answer, string(received))
	select {
	case forwarded := <-upstream.bodies:
		var document map[string]any
		require.NoError(t, json.Unmarshal(forwarded, &document))
		_, hasQuestions := document["questions"]
		assert.True(t, hasQuestions, "the validated body reaches the upstream")
	default:
		t.Fatal("the upstream received no request")
	}
}

// A body ValidateSystemOneBody rejects never reaches an upstream.
func TestSafeguardSystemOneTransportRefusesInvalidBody(t *testing.T) {
	upstream := newSafeguardTestUpstream(t, `{}`)
	setupSafeguardTestStack(t, upstream.server.URL)
	c := safeguardContext(t)

	policy := safeguard_setting.Policy{Model: safeguardTestModel, Group: safeguardTestGroup}
	_, err := relaySafeguardSystemOne(context.Background(), c, policy, []byte(`{"model":"`+safeguardTestModel+`"}`))
	require.Error(t, err)
	assert.Zero(t, upstream.hits.Load(), "a rejected body is not forwarded")
}

// An administrator self-test still reaches the upstream but reserves nothing:
// it runs on an unpriced judge model and the pre-charge a billed round needs
// would refuse it before the upstream was called.
func TestSafeguardSelfTestSkipsBilling(t *testing.T) {
	upstream := newSafeguardTestUpstream(t, safeguardChatAnswer)
	setupSafeguardTestStack(t, upstream.server.URL)
	c := safeguardContext(t)
	policy := safeguard_setting.Policy{Model: safeguardTestUnpricedModel, Group: safeguardTestGroup, MaxTokens: 64}

	maxTokens := uint(64)
	request := &dto.GeneralOpenAIRequest{
		Model:       safeguardTestUnpricedModel,
		Messages:    []dto.Message{{Role: "user", Content: "self test"}},
		MaxTokens:   &maxTokens,
		Temperature: common.GetPointer(0.0),
	}
	before := model.ConsumeLogsRecorded()
	answer, err := relaySafeguardChat(safeguard.WithNoBilling(context.Background()), c, policy, request)
	require.NoError(t, err)
	assert.Contains(t, string(answer), "verdicts")
	assert.Equal(t, int32(1), upstream.hits.Load())
	assert.Equal(t, before, model.ConsumeLogsRecorded(), "a self-test round must not write a consume log")
}

// A malformed System One answer must come back as an error, so the classifier
// falls back rather than publishing a verdict it never read.
func TestSafeguardSystemOneTransportReportsMalformedAnswer(t *testing.T) {
	upstream := newSafeguardTestUpstream(t, `{"answers": not json`)
	setupSafeguardTestStack(t, upstream.server.URL)
	c := safeguardContext(t)

	body := []byte(`{"model":"` + safeguardTestModel + `","state":"x","questions":{"call_1":{"type":"choice","criteria":{"flagged":"a","not_flagged":"b"},"instructions":"judge"}}}`)
	policy := safeguard_setting.Policy{Model: safeguardTestModel, Group: safeguardTestGroup}
	_, err := relaySafeguardSystemOne(context.Background(), c, policy, body)
	require.Error(t, err)
	assert.Equal(t, int32(1), upstream.hits.Load(), "the upstream answered, and the answer was refused")
}

// The transports are installed from this package's init. Without that
// registration every judgement would answer unavailable, so the test pins the
// classifier's own end-to-end path: it reads a verdict from the stub upstream.
func TestSafeguardTransportsAreRegistered(t *testing.T) {
	upstream := newSafeguardTestUpstream(t, safeguardChatAnswer)
	setupSafeguardTestStack(t, upstream.server.URL)
	c := safeguardContext(t)

	policy := safeguard_setting.Policy{
		Enabled: true, Backend: safeguard_setting.BackendLLM, FallbackToLLM: false,
		Model: safeguardTestModel, Group: safeguardTestGroup, MaxTokens: 256, Timeout: 5, AutoTimeout: 5,
		TranscriptChars: 4000, EntryChars: 1000, ToolResultChars: 500, FlaggedAction: "annotate",
	}
	result, err := safeguard.ClassifyWithPolicy(context.Background(), policy, safeguard.ClassifyRequest{
		ToolCalls:  []dto.ToolCallRequest{{ID: "call_1", Type: "function", Function: dto.FunctionRequest{Name: "Bash", Arguments: "{}"}}},
		Transcript: []safeguard.Entry{{Role: "user", Text: "list the files"}},
		GinContext: c,
	})
	require.NoError(t, err)
	assert.Equal(t, safeguard.StatusOK, result.Status, "the registered chat transport answered")
	require.Len(t, result.Verdicts, 1)
	assert.False(t, result.Verdicts[0].Flagged)
}
