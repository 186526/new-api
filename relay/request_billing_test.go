package relay

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"

	"github.com/gin-gonic/gin"
)

type recordingBillingSettler struct {
	quota    int
	settled  int
	refunded bool
}

func (s *recordingBillingSettler) Settle(actualQuota int) error {
	s.settled = actualQuota
	return nil
}

func (s *recordingBillingSettler) Refund(*gin.Context) { s.refunded = true }

func (s *recordingBillingSettler) NeedsRefund() bool { return true }

func (s *recordingBillingSettler) GetPreConsumedQuota() int { return s.quota }

func (s *recordingBillingSettler) Reserve(int) error { return nil }

func (s *recordingBillingSettler) ReserveBeforeSubmit(int) error { return nil }

func refundTestContext() *gin.Context {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	return c
}

func refundTestError() *types.NewAPIError {
	return types.NewError(errors.New("upstream request failed"), types.ErrorCodeDoRequestFailed)
}

func TestRefundFailedRequestBillingSettlesAClientCanceledRequest(t *testing.T) {
	settler := &recordingBillingSettler{quota: 120}
	info := &relaycommon.RelayInfo{
		Billing:                settler,
		ClientCanceledUpstream: true,
	}

	RefundFailedRequestBilling(refundTestContext(), info, refundTestError())

	if settler.settled != 120 {
		t.Errorf("settled = %d, want the reserved 120", settler.settled)
	}
	if settler.refunded {
		t.Error("the reservation was refunded after the client canceled")
	}
}

func TestRefundFailedRequestBillingRefundsAnOrdinaryFailure(t *testing.T) {
	settler := &recordingBillingSettler{quota: 120}
	info := &relaycommon.RelayInfo{Billing: settler}

	RefundFailedRequestBilling(refundTestContext(), info, refundTestError())

	if settler.refunded != true {
		t.Error("the reservation was not refunded for an ordinary failure")
	}
	if settler.settled != 0 {
		t.Errorf("settled = %d, want no settlement", settler.settled)
	}
}

func TestRefundFailedRequestBillingRefundsACancelWithoutReservation(t *testing.T) {
	settler := &recordingBillingSettler{quota: 0}
	info := &relaycommon.RelayInfo{
		Billing:                settler,
		ClientCanceledUpstream: true,
	}

	RefundFailedRequestBilling(refundTestContext(), info, refundTestError())

	if !settler.refunded {
		t.Error("a canceled request without a reservation was not refunded")
	}
	if settler.settled != 0 {
		t.Errorf("settled = %d, want no settlement", settler.settled)
	}
}

func TestSettleCanceledRequestBillingReportsSettleFailure(t *testing.T) {
	settler := new(failingBillingSettler)
	settler.quota = 10
	info := &relaycommon.RelayInfo{
		Billing:                settler,
		ClientCanceledUpstream: true,
	}

	if !settleCanceledRequestBilling(refundTestContext(), info) {
		t.Fatal("settleCanceledRequestBilling = false, want it to handle the reservation")
	}
	if settler.settled != 10 {
		t.Errorf("settled = %d, want the reserved 10", settler.settled)
	}
}

type failingBillingSettler struct {
	recordingBillingSettler
}

func (s *failingBillingSettler) Settle(int) error {
	s.settled = s.quota
	return fmt.Errorf("wallet write failed")
}
