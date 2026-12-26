package relay

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/gatewaypolicy"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestVirtualRouteSystemOneBilledOnce(t *testing.T) {
	upstream := newSafeguardTestUpstream(t, `{"answers":{"route":{"label":"simple","probability":0.99}},"usage":{"input_tokens":9,"output_tokens":2}}`)
	setupSafeguardTestStack(t, upstream.server.URL)
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 11).Update("models", "jev-intent").Error)
	require.NoError(t, model.DB.Create(&model.Ability{Group: safeguardTestGroup, Model: "jev-intent", ChannelId: 11, Enabled: true, Weight: 100}).Error)
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"jev-intent":1}`))
	old, redis := gatewaypolicy.Get(), common.RedisEnabled
	t.Cleanup(func() { gatewaypolicy.Publish(old); common.RedisEnabled = redis })
	common.RedisEnabled = false
	policy, err := gatewaypolicy.Parse(`{"intent_model":"jev-intent","routes":[{"name":"coding-auto","members":[{"model":"safeguard-judge","context":8192,"cheap":true},{"model":"unpriced-judge","context":65536}]}]}`)
	require.NoError(t, err)
	gatewaypolicy.Publish(policy)
	session := common.GetUUID()
	first := 0
	for index, path := range []string{"/v1/messages", "/v1/messages", "/v1/messages/count_tokens"} {
		c := safeguardContext(t)
		c.Request = httptest.NewRequest("POST", path, strings.NewReader(`{"model":"coding-auto","messages":[{"role":"user","content":"What is two plus two?"}]}`))
		c.Request.Header.Set("X-Session-Id", session)
		member, err := middleware.ResolveVirtualHTTP(c, "coding-auto")
		common.CleanupBodyStorage(c)
		require.NoError(t, err)
		require.Equal(t, int32(1), upstream.hits.Load())
		require.Equal(t, safeguardTestModel, member)
		var user model.User
		require.NoError(t, model.DB.First(&user, safeguardTestUserID).Error)
		if index == 0 {
			first = user.Quota
			require.Less(t, first, safeguardTestQuota)
		} else {
			require.Equal(t, first, user.Quota)
		}
	}
	sent := <-upstream.bodies
	require.Equal(t, "jev-intent", gjson.GetBytes(sent, "model").String())
	require.Equal(t, "choice", gjson.GetBytes(sent, "questions.route.type").String())
}
