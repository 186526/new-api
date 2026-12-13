package relay

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// sessionSettlement mirrors BillingSession for billing tests: a settled
// reservation stays settled, so a later Refund does nothing. That rule is what
// keeps a charge a failed write already made from being refunded afterwards.
type sessionSettlement struct {
	mu       sync.Mutex
	reserved int
	settled  []int
	refunded bool
}

func (s *sessionSettlement) Settle(quota int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.settled = append(s.settled, quota)
	return nil
}

func (s *sessionSettlement) Refund(*gin.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.settled) > 0 {
		return
	}
	s.refunded = true
}

func (*sessionSettlement) NeedsRefund() bool { return true }

func (s *sessionSettlement) GetPreConsumedQuota() int { return s.reserved }

func (*sessionSettlement) Reserve(int) error { return nil }

func (*sessionSettlement) ReserveBeforeSubmit(int) error { return nil }

// initSystemOneBillingTest prices jev-latest by token so the settled quota is
// derived from the usage counters the upstream reports, and keeps the
// post-charge bookkeeping in memory.
//
// common.QuotaRemindEnabled keeps its default: SettleBilling starts a notify
// goroutine (checkAndSendQuotaNotify) that reads the flag inside
// quotaReminderDue, so saving or restoring it here would race that goroutine
// after the test returned. The default still sends no reminder: the harness
// leaves the user quota at zero, so quotaReminderDue's before >= threshold
// comparison is false.
func initSystemOneBillingTest(t *testing.T) {
	t.Helper()
	service.InitHttpClient()
	gin.SetMode(gin.TestMode)
	previousBatch, previousLogConsume := common.BatchUpdateEnabled, common.LogConsumeEnabled
	previousPrices := ratio_setting.ModelPrice2JSONString()
	previousRatios := ratio_setting.ModelRatio2JSONString()
	previousCompletion := ratio_setting.CompletionRatio2JSONString()
	t.Cleanup(func() {
		common.BatchUpdateEnabled, common.LogConsumeEnabled = previousBatch, previousLogConsume
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(previousPrices))
		require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(previousRatios))
		require.NoError(t, ratio_setting.UpdateCompletionRatioByJSONString(previousCompletion))
	})
	common.BatchUpdateEnabled, common.LogConsumeEnabled = true, false
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{}`))
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"jev-latest":1}`))
	require.NoError(t, ratio_setting.UpdateCompletionRatioByJSONString(`{"jev-latest":3}`))
}

// prepareSystemOneBillingTest builds the relay info the distributor would have
// written for one decision request, with a reservation already taken.
func prepareSystemOneBillingTest(t *testing.T, upstreamURL string, requestCtx context.Context) (*gin.Context, *relaycommon.RelayInfo, *sessionSettlement) {
	t.Helper()
	const decision = `{"model":"jev-latest","state":"x","questions":{"q":{"type":"noul","instructions":"y"}}}`
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/systemone", strings.NewReader(decision))
	if requestCtx != nil {
		c.Request = c.Request.WithContext(requestCtx)
	}
	c.Request.Header.Set("Content-Type", "application/json")
	common.SetContextKey(c, constant.ContextKeyOriginalModel, "jev-latest")
	common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
	common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
	common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeOpenAI)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, upstreamURL)
	common.SetContextKey(c, constant.ContextKeyChannelKey, "sk-systemone-test")

	request := &dto.SystemOneRequest{Model: "jev-latest", RawBody: []byte(decision)}
	info, err := relaycommon.GenRelayInfo(c, types.RelayFormatSystemOne, request, nil)
	require.NoError(t, err)
	_, err = helper.ModelPriceHelper(c, info, 0, request.GetTokenCountMeta())
	require.NoError(t, err)

	settlement := &sessionSettlement{reserved: 120}
	info.Billing = settlement
	return c, info, settlement
}

// TestSystemOneHelperSettlesTheReservationWhenTheClientCancelsTheRead pins the
// billing of a decision whose 2xx body stops arriving because the client hung
// up. The upstream accepted the work, so the reservation is charged and the
// request is not refunded.
func TestSystemOneHelperSettlesTheReservationWhenTheClientCancelsTheRead(t *testing.T) {
	initSystemOneBillingTest(t)

	flushed := make(chan struct{})
	release := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		writer.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(writer, `{"model":"jev-upstream","ans`)
		writer.(http.Flusher).Flush()
		close(flushed)
		<-release
	}))
	t.Cleanup(func() {
		close(release)
		upstream.Close()
	})

	requestCtx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	c, info, settlement := prepareSystemOneBillingTest(t, upstream.URL, requestCtx)

	results := make(chan *types.NewAPIError, 1)
	go func() { results <- SystemOneHelper(c, info) }()
	select {
	case <-flushed:
	case <-time.After(10 * time.Second):
		t.Fatal("the upstream never flushed its headers")
	}
	// The cancel must land after the transport handed the headers to the
	// handler: a cancel during the request itself is already marked by the
	// channel layer, and would not exercise the read this test pins.
	time.Sleep(200 * time.Millisecond)
	cancel()

	apiErr := <-results
	require.NotNil(t, apiErr)
	require.False(t, info.UpstreamHeaderTime.IsZero(), "the request failed before the upstream headers arrived")
	require.True(t, info.ClientCanceledUpstream, "the canceled read was not recorded as a client cancellation")

	RefundFailedRequestBilling(c, info, apiErr)

	assert.Equal(t, []int{120}, settlement.settled, "the reservation was not charged")
	assert.False(t, settlement.refunded, "the reservation was refunded after the client canceled")
}

// TestSystemOneHelperSettlesTheReportedUsageWithoutReportingAFailure pins that
// a decision the upstream produced is billed from its own usage counters even
// when the bytes cannot be delivered to a client that disconnected, and that
// the request ends with no error: the headers were committed and the upstream
// was healthy, so the lost bytes belong to this client connection alone. The
// later refund path must find the request already settled.
func TestSystemOneHelperSettlesTheReportedUsageWithoutReportingAFailure(t *testing.T) {
	initSystemOneBillingTest(t)

	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(writer, `{"model":"jev-upstream","answers":{"q":{"type":"noul","noul":0.9}},`+
			`"usage":{"input_tokens":11,"output_tokens":2}}`)
	}))
	t.Cleanup(upstream.Close)

	c, info, settlement := prepareSystemOneBillingTest(t, upstream.URL, context.Background())
	c.Writer = &failingResponseWriter{ResponseRecorder: httptest.NewRecorder()}

	apiErr := SystemOneHelper(c, info)
	require.Nil(t, apiErr, "a decision that was produced and billed is not a failed request")

	// A nil error leaves the request settled, so the refund path finds nothing
	// to release; the call is kept to pin exactly that.
	require.Nil(t, RefundFailedRequestBilling(c, info, apiErr))

	expected := 11 + 2*3 // 11 prompt tokens at ratio 1 and 2 completion tokens at ratio 3
	assert.Equal(t, []int{expected}, settlement.settled, "the decision was not billed once from the reported usage")
	assert.False(t, settlement.refunded, "a billed decision was refunded because its bytes were not delivered")
}

// failingResponseWriter answers every write with io.ErrClosedPipe, the way a
// client that disconnected from a non-streaming response does.
type failingResponseWriter struct {
	*httptest.ResponseRecorder
}

func (*failingResponseWriter) Write([]byte) (int, error)       { return 0, io.ErrClosedPipe }
func (*failingResponseWriter) WriteString(string) (int, error) { return 0, io.ErrClosedPipe }
func (*failingResponseWriter) WriteHeaderNow()                 {}
func (w *failingResponseWriter) Status() int                   { return w.ResponseRecorder.Code }
func (w *failingResponseWriter) Size() int                     { return w.ResponseRecorder.Body.Len() }
func (w *failingResponseWriter) Written() bool                 { return w.ResponseRecorder.Code != 0 }
func (*failingResponseWriter) Flush()                          {}
func (*failingResponseWriter) CloseNotify() <-chan bool        { return make(chan bool) }
func (*failingResponseWriter) Pusher() http.Pusher             { return nil }
func (*failingResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return nil, nil, errors.New("hijacking is not supported")
}
