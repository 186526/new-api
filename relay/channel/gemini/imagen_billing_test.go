package gemini_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/pkg/billingexpr"
	"github.com/186526/new-api/relay/channel"
	"github.com/186526/new-api/relay/channel/gemini"
	"github.com/186526/new-api/relay/channel/jimeng"
	relaycommon "github.com/186526/new-api/relay/common"
	relayconstant "github.com/186526/new-api/relay/constant"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConvertedImageBillingUsesDeliveredPayloads(t *testing.T) {
	const imagen = "imagen-4.0-generate-001"
	const jimengModel = "jimeng_high_aes_general_v21_L"
	oversized := strings.Repeat(`"YQ==",`, dto.MaxImageN) + `"Yg=="`
	for _, tc := range []struct {
		name                     string
		adapter                  channel.Adaptor
		model, response          string
		reserved, billed, tokens int
	}{
		{"Imagen filtered and empty", &gemini.Adaptor{}, imagen, `{"predictions":[{"bytesBase64Encoded":"YQ=="},{"raiFilteredReason":"filtered","bytesBase64Encoded":"Yg=="},{}]}`, 3, 1, 258},
		{"Imagen all filtered", &gemini.Adaptor{}, imagen, `{"predictions":[{"raiFilteredReason":"filtered"}]}`, 2, 2, 0},
		{"Jimeng fewer URLs", &jimeng.Adaptor{}, jimengModel, `{"code":10000,"data":{"image_urls":["https://example.invalid/1",""]}}`, 3, 1, 0},
		{"Jimeng extra images", &jimeng.Adaptor{}, jimengModel, `{"code":10000,"data":{"binary_data_base64":["YQ==","Yg=="]}}`, 1, 2, 0},
		{"Jimeng both representations", &jimeng.Adaptor{}, jimengModel, `{"code":10000,"data":{"image_urls":["https://example.invalid/1"],"binary_data_base64":["YQ==",""]}}`, 3, 1, 0},
		{"Jimeng split image", &jimeng.Adaptor{}, jimengModel, `{"code":10000,"data":{"image_urls":["https://example.invalid/1","https://example.invalid/2"],"binary_data_base64":["YQ=="]}}`, 3, 2, 0},
		{"Jimeng no payload", &jimeng.Adaptor{}, jimengModel, `{"code":10000,"data":{"image_urls":[""],"binary_data_base64":[""]}}`, 3, 3, 0},
		{"Jimeng out of range", &jimeng.Adaptor{}, jimengModel, `{"code":10000,"data":{"binary_data_base64":[` + oversized + `]}}`, 3, 3, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, expression := range []bool{false, true} {
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
				info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: tc.model}, RelayMode: relayconstant.RelayModeImagesGenerations}
				if expression {
					info.TieredBillingSnapshot = &billingexpr.BillingSnapshot{EstimatedImageCount: common.GetPointer(tc.reserved)}
				} else {
					info.PriceData.UsePrice = true
					info.PriceData.AddOtherRatio("n", float64(tc.reserved))
				}
				resp := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(tc.response))}
				usage, apiErr := tc.adapter.DoResponse(c, resp, info)
				require.Nil(t, apiErr)
				assert.Equal(t, tc.tokens, usage.(*dto.Usage).TotalTokens)
				if expression {
					billed := info.RequestedImageCount()
					if info.BillingImageCount != nil {
						billed = *info.BillingImageCount
					}
					assert.Equal(t, tc.billed, billed)
					assert.Equal(t, tc.reserved, *info.TieredBillingSnapshot.EstimatedImageCount)
				} else {
					assert.Equal(t, float64(tc.billed), info.PriceData.OtherRatios()["n"])
				}
			}
		})
	}
}
