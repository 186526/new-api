package middleware

import (
	"context"
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/model"
	"github.com/186526/new-api/service"
	"github.com/186526/new-api/service/intent"
	"github.com/186526/new-api/setting/gatewaypolicy"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func virtualFixture(t *testing.T) func(string, string) *gin.Context {
	t.Helper()
	setupChannelRoutingTestDB(t, "sqlite")
	common.MemoryCacheEnabled = false
	for index, name := range []string{"small", "large"} {
		require.NoError(t, model.DB.Create(&model.Ability{Group: "team", ChannelId: index + 1, Model: name, Enabled: true}).Error)
	}
	before, prior, db := gatewaypolicy.Get(), sendIntent, common.RedisEnabled
	t.Cleanup(func() { gatewaypolicy.Publish(before); sendIntent = prior; common.RedisEnabled = db })
	common.RedisEnabled = false
	policy, err := gatewaypolicy.Parse(`{"intent_model":"jev-latest","routes":[{"name":"coding-auto","groups":["team"],"token_ids":[4],"prune":true,"members":[{"model":"small","context":200,"cheap":true},{"model":"large","context":16000,"vision":true}]}]}`)
	require.NoError(t, err)
	gatewaypolicy.Publish(policy)
	return func(path, raw string) *gin.Context {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("POST", path, strings.NewReader(raw))
		c.Request.Header.Set("Content-Type", "application/json")
		common.SetContextKey(c, constant.ContextKeyUsingGroup, "team")
		c.Set("token_id", 4)
		t.Cleanup(func() { common.CleanupBodyStorage(c) })
		return c
	}
}

func TestVirtualMembershipPermissionsAndCapacity(t *testing.T) {
	build := virtualFixture(t)
	const raw = `{"model":"coding-auto","messages":[{"role":"user","content":"hi"}],"metadata":{"call_type":"title_generation"},"other":9007199254740993}`
	c := build("/v1/chat/completions", raw)
	require.Equal(t, []string{"coding-auto"}, VirtualModels(c, []string{"team"}))
	require.Empty(t, VirtualModels(c, []string{"other"}))
	member, err := ResolveVirtualHTTP(c, "coding-auto")
	require.NoError(t, err)
	require.Equal(t, "small", member)
	body, err := io.ReadAll(c.Request.Body)
	require.NoError(t, err)
	require.Equal(t, strings.Replace(raw, "coding-auto", "small", 1), string(body))
	for _, grants := range []map[string]bool{{"small": true}, {"coding-auto": true}} {
		common.SetContextKey(c, constant.ContextKeyTokenModelLimitEnabled, true)
		common.SetContextKey(c, constant.ContextKeyTokenModelLimit, grants)
		_, _, err := ResolveVirtualBody(c, "coding-auto", []byte(raw), "")
		require.ErrorIs(t, err, errVirtualDenied)
	}
	for _, body := range []string{strings.Replace(raw, `"hi"`, `[{"type":"image_url","image_url":{"url":"https://invalid.invalid/image"}}]`, 1), strings.Replace(raw, `"other"`, `"max_tokens":300,"other"`, 1)} {
		member, err := ResolveVirtualHTTP(build("/v1/chat/completions", body), "coding-auto")
		require.NoError(t, err)
		require.Equal(t, "large", member)
	}
}

func TestVirtualSessionCountAndWebSocket(t *testing.T) {
	build := virtualFixture(t)
	require.NoError(t, model.DB.Create(&model.Channel{Id: 3, Type: constant.ChannelTypeTypeSafe, Status: common.ChannelStatusEnabled, Group: "team", Models: "jev-latest"}).Error)
	require.NoError(t, model.DB.Create(&model.Ability{Group: "team", ChannelId: 3, Model: "jev-latest", Enabled: true}).Error)
	calls := 0
	RegisterIntentTransport(func(ctx context.Context, c *gin.Context, policy gatewaypolicy.Policy, raw []byte) ([]byte, error) {
		calls++
		intent.RecordBackend(ctx, intent.Backend{Model: "jev-latest", Provider: "typesafe", ChannelID: 3})
		require.Equal(t, "jev-latest", gjson.GetBytes(raw, "model").String())
		require.Equal(t, "next", gjson.GetBytes(raw, "state").String())
		return []byte(`{"answers":{"route":{"choice":"simple"},"tool0":{"choice":"remove"}}}`), nil
	})
	session := common.GetUUID()
	raw := `{"model":"coding-auto","messages":[{"role":"assistant","content":[{"type":"tool_use","id":"call","name":"read","input":{}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"call","content":"old"}]},{"role":"assistant","content":"done"},{"role":"user","content":"next"}]}`
	for index, path := range []string{"/v1/messages/count_tokens", "/v1/messages", "/v1/messages/count_tokens", "/v1/messages"} {
		c := build(path, raw)
		c.Request.Header.Set("X-Session-Id", session)
		member, err := ResolveVirtualHTTP(c, "coding-auto")
		require.NoError(t, err)
		body, err := io.ReadAll(c.Request.Body)
		require.NoError(t, err)
		if index == 0 {
			require.Zero(t, calls)
			require.Equal(t, "large", member)
			continue
		}
		require.Equal(t, 1, calls)
		require.Equal(t, "small", member)
		require.Len(t, gjson.GetBytes(body, "messages").Array(), 2)
	}
	require.NoError(t, model.DB.Model(&model.Ability{}).Where("channel_id = ?", 3).Update("enabled", false).Error)
	stale := build("/v1/messages/count_tokens", raw)
	stale.Request.Header.Set("X-Session-Id", session)
	memberAfterRevocation, lookupErr := ResolveVirtualHTTP(stale, "coding-auto")
	require.NoError(t, lookupErr)
	require.Equal(t, "large", memberAfterRevocation)
	require.Equal(t, 1, calls)
	frame := `{"model":"coding-auto","input":"altered"}`
	c := build("/v1/responses", frame)
	member, body, err := ResolveVirtualBody(c, "coding-auto", []byte(frame), "small")
	require.NoError(t, err)
	require.Equal(t, "small", member)
	require.Equal(t, member, gjson.GetBytes(body, "model").String())
	require.Equal(t, 1, calls)
}

func TestVirtualGeminiCountAndPeak(t *testing.T) {
	build := virtualFixture(t)
	for _, prefix := range []string{"/v1beta", "/pg/v1beta"} {
		c := build(prefix+"/models/coding-auto:countTokens", `{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`)
		member, err := ResolveVirtualHTTP(c, "coding-auto")
		require.NoError(t, err)
		require.Equal(t, "large", member)
		require.Equal(t, prefix+"/models/large:countTokens", c.Request.URL.Path)
	}
	route := gatewaypolicy.Get().Routes[0]
	route.PeakStart, route.PeakEnd = 19, 6
	require.True(t, duringPeak(route, 2))
	require.False(t, duringPeak(route, 6))
	require.Equal(t, "large", chooseMember(route.Members, intent.Result{Reason: "strong_fallback"}, true))
	require.Equal(t, "small", chooseMember(route.Members, intent.Result{Reason: "complex"}, true))
}

func TestVirtualHookChoiceRetainsOriginalPermissions(t *testing.T) {
	build := virtualFixture(t)
	RegisterIntentTransport(func(context.Context, *gin.Context, gatewaypolicy.Policy, []byte) ([]byte, error) {
		t.Fatal("a concrete hook choice must not trigger a paid judgment")
		return nil, nil
	})
	policy := gatewaypolicy.Get()
	policy.CacheDiff, policy.Replay = false, false
	gatewaypolicy.Publish(policy)
	c := build("/v1/responses", `{"model":"coding-auto","input":"hello"}`)
	c.Request.Header.Set("X-Session-Id", common.GetUUID())
	finish := service.BeginGatewayObservation(c, false)
	defer finish()
	require.NoError(t, InstallGatewayBody(c, []byte(`{"model":"small","input":"hello"}`)))
	common.SetContextKey(c, constant.ContextKeyTokenModelLimitEnabled, true)
	common.SetContextKey(c, constant.ContextKeyTokenModelLimit, map[string]bool{"small": true})
	_, err := ResolveVirtualHTTP(c, "small")
	require.ErrorIs(t, err, errVirtualDenied)
	common.SetContextKey(c, constant.ContextKeyTokenModelLimit, map[string]bool{"small": true, "coding-auto": true})
	member, err := ResolveVirtualHTTP(c, "small")
	require.NoError(t, err)
	require.Equal(t, "small", member)
	c.Set("token_id", 5)
	_, err = ResolveVirtualHTTP(c, "small")
	require.ErrorIs(t, err, errVirtualDenied)
}

func TestPlaygroundPinRequiresAdminAndMembership(t *testing.T) {
	c := virtualFixture(t)("/pg/messages", `{}`)
	c.Request.Header.Set("X-Playground-Channel", "1")
	require.False(t, selectPlaygroundChannel(c, "small"))
	c.Set("role", common.RoleAdminUser)
	c.Set("use_access_token", true)
	require.False(t, selectPlaygroundChannel(c, "small"))
	c.Set("use_access_token", false)
	require.False(t, selectPlaygroundChannel(c, "large"))
	require.True(t, selectPlaygroundChannel(c, "small"))
	pin, pinned, _ := service.GetChannelConstraints(c).ResolvedPin()
	require.True(t, pinned)
	require.Equal(t, 1, pin.ChannelId)
}
