package controller

import (
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	appmodel "github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/QuantumNous/new-api/service/batchusage"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/stretchr/testify/assert"

	"github.com/gin-gonic/gin"
)

func upstreamBatchTestContext(method, path string) *gin.Context {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(method, path, nil)
	return c
}

func upstreamBatchHeader(models ...string) batchusage.InputHeader {
	return batchusage.InputHeader{Models: models, Endpoint: "chat/completions"}
}

func TestUpstreamObjectPathDropsTheChannelPrefix(t *testing.T) {
	assert.Equal(t, "/v1/files/abc/content", upstreamObjectPath("files", "file-7-abc", "content"))
}

func TestUpstreamObjectPathKeepsAnUnwrappedID(t *testing.T) {
	assert.Equal(t, "/v1/files/plain", upstreamObjectPath("files", "plain"))
	assert.Equal(t, "/v1/batches/b1", upstreamObjectPath("batches", "batch-3-b1"))
}

func TestAnswerBatchIDReadsTheWrappedID(t *testing.T) {
	assert.Equal(t, "batch-4-up-1", answerBatchID([]byte(`{"id":"batch-4-up-1","object":"batch"}`)))
	assert.Equal(t, "", answerBatchID([]byte(`not json`)))
}

func TestBatchCreatedOnlyTracksASubmission(t *testing.T) {
	assert.True(t, batchSubmission{}.batchCreated(upstreamBatchTestContext("POST", "/v1/batches"), []byte(`{}`)))
	assert.False(t, batchSubmission{}.batchCreated(upstreamBatchTestContext("GET", "/v1/batches"), []byte(`{}`)))
	assert.False(t, batchSubmission{}.batchCreated(upstreamBatchTestContext("POST", "/v1/files"), []byte(`{}`)))
}

func TestBatchReservationFallsBackToTheDefaultCharge(t *testing.T) {
	info := &common.RelayInfo{UsingGroup: "default", UserGroup: "default"}
	assert.GreaterOrEqual(t, batchReservationQuota(info, upstreamBatchHeader()), 0)
	assert.Equal(t, "gpt-4o", firstModel(upstreamBatchHeader("gpt-4o", "gpt-4o-mini")))
	assert.Equal(t, "", firstModel(upstreamBatchHeader()))
}

func TestBatchReservationPricesEachModelInIsolation(t *testing.T) {
	settings := config.GlobalConfig.Get("billing_setting").(*billing_setting.BillingSetting)
	saved := *settings
	t.Cleanup(func() { *settings = saved })
	*settings = billing_setting.BillingSetting{
		BillingMode: map[string]string{"batch-fixed": billing_setting.BillingModeTieredExpr},
		BillingExpr: map[string]string{"batch-fixed": `tier("request", fixed(0.01))`},
	}
	info := &common.RelayInfo{OriginModelName: "batch", UsingGroup: "default", UserGroup: "default"}
	header := upstreamBatchHeader("batch-fixed")
	header.RequestCount = 2
	assert.Equal(t, 10000, batchReservationQuota(info, header))
	assert.Equal(t, "batch", info.OriginModelName)
	assert.Nil(t, info.TieredBillingSnapshot)
}

func TestUpstreamProxyInfoNamesTheObjectChannel(t *testing.T) {
	channel := &appmodel.Channel{Id: 7, Type: constant.ChannelTypeOpenAI, Key: "sk-upstream"}
	channel.BaseURL = kitutil.GetPointer("https://upstream.example")
	info := upstreamProxyInfo(upstreamBatchTestContext("GET", "/v1/files/file-7-a"), channel, "/v1/files/a")
	assert.Equal(t, 7, info.ChannelId)
	assert.Equal(t, constant.ChannelTypeOpenAI, info.ChannelType)
	assert.Equal(t, "sk-upstream", info.ApiKey)
	assert.Equal(t, "https://upstream.example", info.ChannelBaseUrl)
	assert.Equal(t, constant.APITypeOpenAI, info.ApiType)
	assert.Equal(t, "/v1/files/a", info.RequestURLPath)
}
