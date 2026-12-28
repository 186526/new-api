package controller

import (
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/middleware"
	"github.com/186526/new-api/model"
	"github.com/186526/new-api/pkg/jsplugin"
	"github.com/186526/new-api/plugins"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type nativeImageCase struct {
	name               string
	frames             string
	chargedImages      int
	legacyJSON         bool
	upstreamJSON       bool
	upstreamDisconnect bool
	clientDisconnect   bool
}

func TestAlibabaNativeStreamHTTPSettlement(t *testing.T) {
	source, err := plugins.Source("alibaba")
	require.NoError(t, err)
	plugin, err := jsplugin.CompilePlugin(source, jsplugin.Options{Key: "alibaba"})
	require.NoError(t, err)
	index := slices.IndexFunc(plugin.Meta.Routes, func(route jsplugin.Route) bool {
		return route.Path == "/ali/api/v1/services/aigc/multimodal-generation/generation"
	})
	require.GreaterOrEqual(t, index, 0)
	pinned := jsplugin.PinnedRoute{Plugin: plugin, Route: plugin.Meta.Routes[index]}
	const complete = "event:result\ndata:{\"output\":{\"choices\":[{\"message\":{\"content\":[{\"image\":\"https://cdn.example/1.png\"}]},\"finish_reason\":\"stop\"}]},\"usage\":{\"image_count\":1}}\n\n"
	const failure = "event:error\ndata:{\"code\":\"InvalidParameter\",\"message\":\"bad input\"}\n\n"
	const metadata = "event:result\ndata:{\"request_id\":\"synthetic\"}\n\n"
	const usage = "event:result\ndata:{\"usage\":{\"image_count\":0}}\n\n"
	partial := strings.Replace(complete, "stop", "null", 1)
	empty := strings.Replace(complete, `[{"image":"https://cdn.example/1.png"}]`, "[]", 1)
	blank := strings.Replace(empty, "[]", `[{"text":" "},{"image":""}]`, 1)
	const validResult = `{"output":{"results":[{"url":"https://cdn.example/1.png"}]},"usage":{"image_count":1}}`
	const blankResult = `{"output":{"results":[{"url":"  "}]},"usage":{"image_count":1}}`
	for _, tc := range []nativeImageCase{
		{name: "metadata followed by error", frames: metadata + failure},
		{name: "usage followed by error", frames: usage + failure},
		{name: "metadata EOF", frames: metadata},
		{name: "terminal without output", frames: empty},
		{name: "blank terminal", frames: blank},
		{name: "blank legacy terminal", frames: blank, legacyJSON: true},
		{name: "gateway JSON blank message", frames: strings.TrimSpace(strings.TrimPrefix(blank, "event:result\ndata:")), legacyJSON: true, upstreamJSON: true},
		{name: "gateway JSON blank URL", frames: blankResult, legacyJSON: true, upstreamJSON: true},
		{name: "gateway JSON image", frames: validResult, legacyJSON: true, upstreamJSON: true, chargedImages: 1},
		{name: "upstream disconnect", frames: metadata, upstreamDisconnect: true},
		{name: "client disconnect before output", frames: metadata, clientDisconnect: true},
		{name: "client disconnect after image", frames: partial, clientDisconnect: true, chargedImages: 3},
		{name: "legacy JSON", frames: complete, legacyJSON: true, chargedImages: 1},
		{name: "complete", frames: complete, chargedImages: 1},
		{name: "error only", frames: failure},
		{name: "error after image", frames: partial + failure, chargedImages: 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account := tc.newAccount(t)
			var attempts atomic.Int32
			upstream := tc.serve(t, &attempts)
			defer upstream.Close()
			gateway := account.gateway(pinned, upstream.URL)
			tc.request(t, gateway, pinned.Route.Path)
			require.Equal(t, int32(1), attempts.Load())
			account.checkSettlement(t, tc.chargedImages)
		})
	}
}

func (tc nativeImageCase) serve(t *testing.T, attempts *atomic.Int32) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		attempts.Add(1)
		writer.Header().Set("Content-Type", "text/event-stream")
		if tc.upstreamJSON {
			writer.Header().Set("Content-Type", "application/json")
		}
		if tc.upstreamDisconnect {
			writer.Header().Set("Content-Length", "65536")
		}
		if _, err := io.WriteString(writer, tc.frames); err != nil {
			t.Errorf("write synthetic image frame: %v", err)
			return
		}
		if !tc.clientDisconnect {
			return
		}
		writer.(http.Flusher).Flush()
		select {
		case <-request.Context().Done():
		case <-time.After(3 * time.Second):
			t.Error("upstream request was not cancelled")
		}
	}))
}

func (tc nativeImageCase) request(t *testing.T, gateway *httptest.Server, path string) {
	t.Helper()
	defer gateway.Close()
	const input = `{"model":"wan2.6-image","input":{"messages":[{"role":"user","content":[{"text":"synthetic"}]}]},"parameters":{"enable_interleave":true,"max_images":3}}`
	request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, gateway.URL+path, strings.NewReader(input))
	require.NoError(t, err)
	request.Header.Set("Content-Type", "application/json")
	if !tc.legacyJSON {
		request.Header.Set("X-DashScope-Sse", "enable")
	}
	client := gateway.Client()
	client.Timeout = 10 * time.Second
	response, err := client.Do(request)
	require.NoError(t, err)
	defer response.Body.Close()
	var body []byte
	if tc.clientDisconnect {
		body = make([]byte, len(tc.frames))
		_, err = io.ReadFull(response.Body, body)
	} else {
		body, err = io.ReadAll(response.Body)
	}
	require.NoError(t, err)
	if tc.legacyJSON {
		require.Contains(t, response.Header.Get("Content-Type"), "application/json")
		if tc.chargedImages == 0 {
			require.Equal(t, http.StatusBadGateway, response.StatusCode)
			return
		}
		require.Equal(t, http.StatusOK, response.StatusCode)
		require.Contains(t, string(body), "cdn.example")
		return
	}
	require.Equal(t, http.StatusOK, response.StatusCode)
	require.Equal(t, "text/event-stream", response.Header.Get("Content-Type"))
	require.Equal(t, tc.frames, string(body))
}

type nativeImageAccount struct {
	db      *gorm.DB
	user    model.User
	token   model.Token
	channel model.Channel
}

func (tc nativeImageCase) newAccount(t *testing.T) *nativeImageAccount {
	t.Helper()
	db := setupImmediateTaskSettlementDatabase(t)
	require.NoError(t, db.AutoMigrate(&model.Token{}))
	t.Cleanup(func() { require.NoError(t, db.Migrator().DropTable(&model.Token{})) })
	withTieredBillingConfig(t, map[string]string{"wan2.6-image": "tiered_expr"}, map[string]string{"wan2.6-image": `tier("small", u("image_count") * 0.01)`})
	initial := common.QuotaRound(20 * common.QuotaPerUnit)
	account := &nativeImageAccount{
		db:      db,
		user:    model.User{Username: "native_user", AffCode: "native123", Quota: initial},
		channel: model.Channel{Name: "native-provider", Type: constant.ChannelTypeTaskPlugin},
	}
	require.NoError(t, db.Create(&account.user).Error)
	key, err := common.GenerateKey()
	require.NoError(t, err)
	account.token = model.Token{UserId: account.user.Id, Key: key, RemainQuota: initial}
	require.NoError(t, db.Create(&account.token).Error)
	if tc.upstreamJSON {
		account.channel.Type = constant.ChannelTypeNewAPI
	}
	require.NoError(t, db.Create(&account.channel).Error)
	return account
}

func (account *nativeImageAccount) gateway(pinned jsplugin.PinnedRoute, baseURL string) *httptest.Server {
	engine := gin.New()
	engine.POST(pinned.Route.Path, func(client *gin.Context) {
		client.Set("group", "default")
		client.Set("username", account.user.Username)
		client.Set(jsplugin.ContextKeyPinnedRoute, pinned)
		common.SetContextKey(client, constant.ContextKeyOriginalModel, "wan2.6-image")
		common.SetContextKey(client, constant.ContextKeyChannelBaseUrl, baseURL)
		common.SetContextKey(client, constant.ContextKeyChannelId, account.channel.Id)
		common.SetContextKey(client, constant.ContextKeyChannelType, account.channel.Type)
		common.SetContextKey(client, constant.ContextKeyUserId, account.user.Id)
		common.SetContextKey(client, constant.ContextKeyUserQuota, account.user.Quota)
		common.SetContextKey(client, constant.ContextKeyTokenId, account.token.Id)
		common.SetContextKey(client, constant.ContextKeyTokenKey, account.token.Key)
		common.SetContextKey(client, constant.ContextKeyUserGroup, "default")
		common.SetContextKey(client, constant.ContextKeyUserSetting, dto.UserSetting{BillingPreference: "wallet_only"})
	}, middleware.PrepareTaskPluginRoute(), RelayTask)
	return httptest.NewServer(engine)
}

func (account *nativeImageAccount) checkSettlement(t *testing.T, images int) {
	t.Helper()
	_, finished := model.WaitDetachedQuotaWork(2 * time.Second)
	require.True(t, finished)
	var wallet model.User
	var token model.Token
	require.NoError(t, account.db.First(&wallet, account.user.Id).Error)
	require.NoError(t, account.db.First(&token, account.token.Id).Error)
	var logs []model.Log
	require.NoError(t, account.db.Where("user_id = ? AND type = ?", account.user.Id, model.LogTypeConsume).Find(&logs).Error)
	expected := common.QuotaRound(float64(images) * 0.01 * common.QuotaPerUnit)
	require.Equal(t, expected, account.user.Quota-wallet.Quota)
	require.Equal(t, expected, account.token.RemainQuota-token.RemainQuota)
	if expected == 0 {
		require.Empty(t, logs)
		return
	}
	require.Len(t, logs, 1)
	require.Equal(t, expected, logs[0].Quota)
}
