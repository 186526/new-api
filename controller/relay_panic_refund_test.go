package controller

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/bytedance/gopkg/util/gopool"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const panicRefundModel = "panic-refund-model"

// writtenResponsePanic is the value the panicking writer raises. The outer
// recovery must hand exactly this value back, which is what distinguishes a
// re-raised panic from one swallowed by the refund path.
type writtenResponsePanic struct{ marker string }

// panickingResponseWriter raises writtenResponsePanic from the first body write
// and forwards everything else. A handler that has already received a complete
// upstream answer writes its body through here, so the panic happens with the
// request fully billed and pre-consumed — the state the refund must undo.
type panickingResponseWriter struct {
	gin.ResponseWriter
	value any
}

func (writer *panickingResponseWriter) Write([]byte) (int, error) {
	panic(writer.value)
}

// drainGoPool waits until the shared worker pool has no worker left. A worker
// only exits after it finds the queue empty, so a zero count means every task
// queued before this call has finished; waiting on it keeps that work out of
// the fixture's cleanup, which restores package globals those tasks read. The
// pool has no join, and this is the closest thing to one it exposes.
func drainGoPool(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for gopool.WorkerCount() > 0 {
		if time.Now().After(deadline) {
			t.Fatal("the shared worker pool did not drain")
		}
		time.Sleep(time.Millisecond)
	}
}

// TestRelayPanicRefundsAndRethrows covers a handler that panics after the
// pre-consumed quota was taken. The refund defer runs before the recovery defer
// because Go unwinds defers last-in first, so the refund path has to recover the
// panic itself to reach the refund, and re-raise it so the request still reports
// a panic. A panic that skipped either step would leave the quota held, or hide
// the failure from the recovery above.
func TestRelayPanicRefundsAndRethrows(t *testing.T) {
	gin.SetMode(gin.TestMode)
	user, token := setupResponsesWSRequestTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Channel{}, &model.Ability{}, &model.Log{}))

	const startQuota = 50000
	const modelPrice = 0.02 // $0.02 per call -> 10000 quota, well above zero
	require.NoError(t, model.DB.Model(user).Updates(map[string]any{
		"quota": startQuota, "setting": `{"billing_preference":"wallet_only"}`,
	}).Error)
	require.NoError(t, model.DB.Model(token).Update("remain_quota", startQuota).Error)

	previousPrices := ratio_setting.ModelPrice2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(previousPrices)) })
	price, err := common.Marshal(map[string]float64{panicRefundModel: modelPrice})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(string(price)))

	previousRetries := common.RetryTimes
	previousAutoDisable := common.AutomaticDisableChannelEnabled
	common.RetryTimes, common.AutomaticDisableChannelEnabled = 2, true
	t.Cleanup(func() {
		common.RetryTimes, common.AutomaticDisableChannelEnabled = previousRetries, previousAutoDisable
	})

	var attempts atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"chatcmpl_1","object":"chat.completion","model":"`+panicRefundModel+`","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}`)
	}))
	defer upstream.Close()

	channel := &model.Channel{
		Name: "panic-refund", Type: constant.ChannelTypeOpenAI, Key: "panic-refund-key",
		Status: common.ChannelStatusEnabled, Models: panicRefundModel, Group: "default",
		BaseURL: &upstream.URL,
	}
	require.NoError(t, model.DB.Create(channel).Error)
	require.NoError(t, model.DB.Create(&model.Ability{ChannelId: channel.Id, Model: panicRefundModel, Group: "default", Enabled: true}).Error)
	t.Cleanup(func() {
		require.NoError(t, model.DB.Where("channel_id = ?", channel.Id).Delete(&model.Ability{}).Error)
		require.NoError(t, model.DB.Unscoped().Delete(channel).Error)
	})

	var logOutput bytes.Buffer
	common.LogWriterMu.Lock()
	previousErrorWriter := gin.DefaultErrorWriter
	gin.DefaultErrorWriter = &logOutput
	common.LogWriterMu.Unlock()
	t.Cleanup(func() {
		common.LogWriterMu.Lock()
		gin.DefaultErrorWriter = previousErrorWriter
		common.LogWriterMu.Unlock()
	})

	panicValue := writtenResponsePanic{marker: "response body write panicked"}
	var recovered any
	engine := gin.New()
	engine.Use(middleware.BodyStorageCleanup())
	// Nothing above Relay recovers, so the panic value this middleware stores
	// travels the same path a production recovery would receive it by.
	engine.Use(func(c *gin.Context) {
		defer func() { recovered = recover() }()
		c.Next()
	})
	engine.POST("/v1/chat/completions", middleware.TokenAuth(), middleware.Distribute(), func(c *gin.Context) {
		c.Writer = &panickingResponseWriter{ResponseWriter: c.Writer, value: panicValue}
		Relay(c, types.RelayFormatOpenAI)
	})
	gateway := httptest.NewServer(engine)
	defer gateway.Close()

	request, err := http.NewRequest(http.MethodPost, gateway.URL+"/v1/chat/completions",
		strings.NewReader(`{"model":"`+panicRefundModel+`","messages":[{"role":"user","content":"hi"}]}`))
	require.NoError(t, err)
	request.Header.Set("Authorization", "Bearer sk-"+token.Key)
	request.Header.Set("Content-Type", "application/json")
	response, err := (&http.Client{Timeout: 5 * time.Second}).Do(request)
	require.NoError(t, err)
	_, _ = io.Copy(io.Discard, response.Body)
	require.NoError(t, response.Body.Close())

	assert.Equal(t, panicValue, recovered, "the refund path must re-raise the panic it recovered")
	assert.EqualValues(t, 1, attempts.Load(), "a panicking attempt is not retried")

	// The refund credits through the detached queue so a shutdown can wait for
	// it; the test waits the same way instead of sleeping.
	if _, finished := model.WaitDetachedQuotaWork(5 * time.Second); !finished {
		t.Fatal("the refund did not finish")
	}
	// Each credit then queues a cache write on the shared worker pool, which has
	// no join. Wait for the pool to empty so the fixture's cleanup cannot
	// restore a package global under a worker that is still reading it.
	drainGoPool(t)
	require.NoError(t, model.DB.First(user, user.Id).Error)
	require.NoError(t, model.DB.First(token, token.Id).Error)
	assert.Equal(t, startQuota, user.Quota, "a panicking request must cost nothing")
	assert.Zero(t, user.UsedQuota)
	assert.Equal(t, startQuota, token.RemainQuota)
	assert.Zero(t, token.UsedQuota)

	// The request never produced an answer, so nothing may be recorded as a
	// consumed or errored request, and the channel stays usable.
	var logs []model.Log
	require.NoError(t, model.LOG_DB.Where("user_id = ?", user.Id).Find(&logs).Error)
	assert.Empty(t, logs, "a panicking request writes no consume or error log")
	assert.NotContains(t, logOutput.String(), "relay error:", "the panic is not reported as a relay error")
	require.NoError(t, model.DB.First(channel, channel.Id).Error)
	assert.Equal(t, common.ChannelStatusEnabled, channel.Status, "a panicking write disables no channel")
}
