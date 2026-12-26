package relay

import (
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/gatewaypolicy"
	"github.com/stretchr/testify/require"
)

func TestGatewayBudgetPreparePaidChildren(t *testing.T) {
	previous := gatewaypolicy.Get()
	t.Cleanup(func() { gatewaypolicy.Publish(previous) })
	for _, tc := range []struct {
		name    string
		rule    gatewaypolicy.Limit
		request dto.Request
		status  int
	}{
		{"session required", gatewaypolicy.Limit{Group: "caller", Session: 100}, &dto.SystemOneRequest{Model: "jev", RawBody: []byte(`{"model":"jev","questions":{}}`)}, http.StatusBadRequest},
		{"round requires redis", gatewaypolicy.Limit{Group: "caller", Round: 100}, &dto.GeneralOpenAIRequest{Model: "summary", MaxTokens: common.GetPointer(uint(512))}, http.StatusServiceUnavailable},
		{"auto group", gatewaypolicy.Limit{Group: "selected", Round: 100}, &dto.GeneralOpenAIRequest{Model: "summary"}, http.StatusServiceUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gatewaypolicy.Publish(gatewaypolicy.Policy{Enabled: true, Limits: []gatewaypolicy.Limit{tc.rule}})
			c := refundTestContext()
			c.Set("group", "caller")
			c.Set(common.RequestIdKey, "root")
			service.CaptureGatewayBudget(c)
			child := c.Copy()
			child.Set("group", "internal")
			service.BeginGatewayBudgetChild(child)
			child.Set("auto_group", "selected")
			info := &relaycommon.RelayInfo{Request: tc.request, UsingGroup: "internal", RequestId: child.GetString(common.RequestIdKey)}
			refusal := PrepareRequestBilling(child, info)
			require.NotNil(t, refusal)
			require.Equal(t, tc.status, refusal.StatusCode)
			require.True(t, types.IsSkipRetryError(refusal))
			require.Nil(t, info.Billing)
		})
	}
}
