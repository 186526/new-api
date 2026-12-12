package router

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/setting/websearch_setting"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newPlaygroundSession returns a dashboard session for a user of the given
// group, plus the bearer value the console sends.
func newPlaygroundSession(t *testing.T, username, group string) (string, model.User) {
	t.Helper()
	previousSecret := common.SessionSecret
	if common.SessionSecret == "" {
		common.SessionSecret = "playground-router-test-secret"
		t.Cleanup(func() { common.SessionSecret = previousSecret })
	}
	require.NoError(t, model.DB.AutoMigrate(&model.UserSession{}))

	user := model.User{
		Username: username, Password: "unused-password", Role: common.RoleCommonUser,
		Status: common.UserStatusEnabled, Group: group, Quota: 1_000_000, AuthVersion: 1,
	}
	require.NoError(t, model.DB.Create(&user).Error)
	session, err := service.CreateLoginSession(user.Id, "password", "127.0.0.1", "playground-router-test")
	require.NoError(t, err)
	return session.AccessToken, user
}

func newPlaygroundEngine(t *testing.T) *gin.Engine {
	t.Helper()
	engine := gin.New()
	SetPlaygroundRouter(engine)
	return engine
}

// applyPlaygroundGroupPolicies publishes web-search group policies for one test
// and restores the previous value.
func applyPlaygroundGroupPolicies(t *testing.T, raw string) {
	t.Helper()
	key := websearch_setting.GroupPoliciesOptionKey
	previous := websearch_setting.Get().GroupPolicies
	t.Cleanup(func() {
		require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{key: previous}))
		require.NoError(t, websearch_setting.UpdateAndSync())
	})
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{key: raw}))
	require.NoError(t, websearch_setting.UpdateAndSync())
}

func servePlayground(engine *gin.Engine, request *http.Request) *httptest.ResponseRecorder {
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, request)
	return recorder
}

func playgroundJSONRequest(t *testing.T, path, bearer, group, body string) *http.Request {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+bearer)
	if group != "" {
		request.Header.Set("X-Playground-Group", group)
	}
	return request
}

// TestPlaygroundRequiresTheDashboardSession pins the change this mission makes:
// the console routes authenticate with the session, and a plain API key that the
// token paths accept is not one.
func TestPlaygroundRequiresTheDashboardSession(t *testing.T) {
	setupRelayRouterTestDB(t)

	tokenUser := model.User{Username: "playground-token-user", Status: common.UserStatusEnabled, Group: "default", Quota: 100}
	require.NoError(t, model.DB.Create(&tokenUser).Error)
	require.NoError(t, model.DB.Create(&model.Token{
		UserId: tokenUser.Id, Key: "playgroundtokenkey", Status: common.TokenStatusEnabled,
		ExpiredTime: -1, UnlimitedQuota: true,
	}).Error)

	engine := newPlaygroundEngine(t)
	for _, path := range []string{
		"/pg/chat/completions",
		"/pg/tools/search",
		"/pg/alpha/search",
		"/pg/moonshot.service/v1/search",
		"/pg/systemone/v1/models",
		"/pg/systemone/v1/systemone",
	} {
		t.Run(path, func(t *testing.T) {
			method := http.MethodPost
			if strings.HasSuffix(path, "/models") {
				method = http.MethodGet
			}
			request := httptest.NewRequest(method, path, strings.NewReader(`{"model":"jev-latest"}`))
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("Authorization", "Bearer playgroundtokenkey")
			recorder := servePlayground(engine, request)
			require.Equal(t, http.StatusUnauthorized, recorder.Code, recorder.Body.String())
		})
	}
}

// TestPlaygroundToolsRelaysUnderTheSelectedGroup pins the whole path for a
// console search: session auth, header group, the tools routing name, and the
// channel of that group rather than the session's own group.
func TestPlaygroundToolsRelaysUnderTheSelectedGroup(t *testing.T) {
	setupRelayRouterTestDB(t)
	bearer, _ := newPlaygroundSession(t, "playground-tools-user", "default")
	require.NoError(t, model.DB.AutoMigrate(&model.Channel{}, &model.UserSubscription{}))

	var seenPath string
	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		seenPath = request.URL.Path
		writer.Header().Set("Content-Type", "application/json")
		_, err := io.WriteString(writer, `{"results":[{"title":"t","url":"https://example.com/","snippet":"s"}]}`)
		assert.NoError(t, err)
	}))
	t.Cleanup(upstream.Close)
	baseURL := upstream.URL

	vipChannel := model.Channel{
		Type: constant.ChannelTypeDeepSeek, Key: "synthetic-key", Status: common.ChannelStatusEnabled,
		Name: "playground-vip-tools", BaseURL: &baseURL, Models: constant.ToolsSearchModel, Group: "vip",
	}
	require.NoError(t, model.DB.Create(&vipChannel).Error)
	require.NoError(t, model.DB.Create(&model.Ability{
		Group: "vip", Model: constant.ToolsSearchModel, ChannelId: vipChannel.Id, Enabled: true,
	}).Error)

	engine := newPlaygroundEngine(t)
	recorder := servePlayground(engine, playgroundJSONRequest(t, "/pg/tools/search", bearer, "vip", `{"query":"deepseek"}`))
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	require.NotEmpty(t, seenPath, "the tools request never reached the upstream")
	assert.Contains(t, seenPath, "search")
}

// TestPlaygroundToolsHonoursTheGroupProviderRule pins the fix for the console
// policy bypass: a group whose tools/search rule names one provider must serve a
// playground search through that provider, exactly as the API path does. The
// vip group also holds a DeepSeek channel, so a contract that never resolves for
// /pg would silently reach the channel provider instead of Exa.
func TestPlaygroundToolsHonoursTheGroupProviderRule(t *testing.T) {
	setupRelayRouterTestDB(t)
	bearer, _ := newPlaygroundSession(t, "playground-policy-user", "default")
	require.NoError(t, model.DB.AutoMigrate(&model.Channel{}, &model.UserSubscription{}))
	applyPlaygroundGroupPolicies(t, `{"vip":{"tools/search":{"mode":"only","providers":["exa"]}}}`)

	var channelHits, exaHits atomic.Int32
	channel := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		channelHits.Add(1)
		writer.Header().Set("Content-Type", "application/json")
		_, err := io.WriteString(writer, `{"results":[{"title":"channel","url":"https://channel.example/","snippet":"s"}]}`)
		assert.NoError(t, err)
	}))
	t.Cleanup(channel.Close)
	exa := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		exaHits.Add(1)
		assert.Equal(t, "/search", request.URL.Path)
		writer.Header().Set("Content-Type", "application/json")
		_, err := io.WriteString(writer, `{"results":[{"title":"exa","url":"https://exa.example/","highlights":["s"]}]}`)
		assert.NoError(t, err)
	}))
	t.Cleanup(exa.Close)

	previous := websearch_setting.Get()
	t.Cleanup(func() {
		require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
			"websearch_setting.exa_base_url": previous.ExaBaseURL,
			"websearch_setting.exa_api_key":  previous.ExaAPIKey,
		}))
		require.NoError(t, websearch_setting.UpdateAndSync())
	})
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		"websearch_setting.exa_base_url": exa.URL,
		"websearch_setting.exa_api_key":  "playground-global-exa-key",
	}))
	require.NoError(t, websearch_setting.UpdateAndSync())

	baseURL := channel.URL
	vipChannel := model.Channel{
		Type: constant.ChannelTypeDeepSeek, Key: "synthetic-key", Status: common.ChannelStatusEnabled,
		Name: "playground-policy-vip", BaseURL: &baseURL, Models: constant.ToolsSearchModel, Group: "vip",
	}
	require.NoError(t, model.DB.Create(&vipChannel).Error)
	require.NoError(t, model.DB.Create(&model.Ability{
		Group: "vip", Model: constant.ToolsSearchModel, ChannelId: vipChannel.Id, Enabled: true,
	}).Error)

	engine := newPlaygroundEngine(t)
	recorder := servePlayground(engine, playgroundJSONRequest(t, "/pg/tools/search", bearer, "vip", `{"query":"exa"}`))
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	assert.EqualValues(t, 1, exaHits.Load(), "the group rule must send the playground search to exa")
	assert.Zero(t, channelHits.Load(), "the channel provider must not answer a search the rule excludes")
	assert.Contains(t, recorder.Body.String(), "exa.example")
}

// TestPlaygroundToolsRefusesAnUnusableGroup keeps a group the caller cannot use
// out of channel selection entirely.
func TestPlaygroundToolsRefusesAnUnusableGroup(t *testing.T) {
	setupRelayRouterTestDB(t)
	bearer, _ := newPlaygroundSession(t, "playground-denied-user", "default")

	engine := newPlaygroundEngine(t)
	recorder := servePlayground(engine, playgroundJSONRequest(t, "/pg/tools/search", bearer, "forbidden", `{"query":"deepseek"}`))
	require.Equal(t, http.StatusForbidden, recorder.Code, recorder.Body.String())
}

// TestPlaygroundSystemOneModelsListsOnlyTheSelectedGroup covers the listing the
// console needs for its model picker, which must not leak another group's models.
func TestPlaygroundSystemOneModelsListsOnlyTheSelectedGroup(t *testing.T) {
	setupRelayRouterTestDB(t)
	bearer, _ := newPlaygroundSession(t, "playground-models-user", "default")
	require.NoError(t, model.DB.Create(&[]model.Ability{
		{Group: "default", Model: "jev-default", ChannelId: 1, Enabled: true},
		{Group: "vip", Model: "jev-vip", ChannelId: 1, Enabled: true},
		{Group: "vip", Model: "gemini-3.5-flash", ChannelId: 1, Enabled: true},
	}).Error)

	engine := newPlaygroundEngine(t)
	for group, want := range map[string]string{"default": "jev-default", "vip": "jev-vip"} {
		request := httptest.NewRequest(http.MethodGet, "/pg/systemone/v1/models", nil)
		request.Header.Set("Authorization", "Bearer "+bearer)
		request.Header.Set("X-Playground-Group", group)
		recorder := servePlayground(engine, request)
		require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
		var document struct {
			Models []struct {
				Name string `json:"name"`
			} `json:"models"`
		}
		require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &document), recorder.Body.String())
		require.Len(t, document.Models, 1, recorder.Body.String())
		assert.Equal(t, want, document.Models[0].Name)
	}
}

// TestPlaygroundSystemOneAnswersAnUnauthorizedCallerInItsOwnFamily keeps the
// console's System One panel able to parse a signed-out refusal.
func TestPlaygroundSystemOneAnswersAnUnauthorizedCallerInItsOwnFamily(t *testing.T) {
	setupRelayRouterTestDB(t)
	engine := newPlaygroundEngine(t)

	recorder := servePlayground(engine, httptest.NewRequest(http.MethodGet, "/pg/systemone/v1/models", nil))
	require.Equal(t, http.StatusUnauthorized, recorder.Code, recorder.Body.String())
	assert.Contains(t, recorder.Body.String(), `"detail"`)

	recorder = servePlayground(engine, httptest.NewRequest(http.MethodPost, "/pg/systemone/v1/systemone", strings.NewReader(`{"model":"jev-latest"}`)))
	require.Equal(t, http.StatusUnauthorized, recorder.Code, recorder.Body.String())
	assert.Contains(t, recorder.Body.String(), `"detail"`)
}

// TestPlaygroundSystemOneDecisionJSONAndMultipart runs the decision request the
// console builds in both encodings it can send.
func TestPlaygroundSystemOneDecisionJSONAndMultipart(t *testing.T) {
	setupRelayRouterTestDB(t)
	bearer, _ := newPlaygroundSession(t, "playground-decision-user", "default")
	require.NoError(t, model.DB.AutoMigrate(&model.Channel{}, &model.UserSubscription{}))

	previousCountToken := constant.CountToken
	constant.CountToken = false
	t.Cleanup(func() { constant.CountToken = previousCountToken })
	previousRatio := ratio_setting.ModelRatio2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(previousRatio)) })
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"jev-latest":0}`))

	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		_, err := io.WriteString(writer, `{"model":"jev-latest","answers":{"q":{"type":"noul","noul":0.9}},"usage":{"input_tokens":11,"output_tokens":2}}`)
		assert.NoError(t, err)
	}))
	t.Cleanup(upstream.Close)
	baseURL := upstream.URL
	channel := model.Channel{
		Type: constant.ChannelTypeOpenAI, Key: "synthetic-key", Status: common.ChannelStatusEnabled,
		Name: "playground-decision", BaseURL: &baseURL, Models: "jev-latest", Group: "default",
	}
	require.NoError(t, model.DB.Create(&channel).Error)
	require.NoError(t, model.DB.Create(&model.Ability{
		Group: "default", Model: "jev-latest", ChannelId: channel.Id, Enabled: true,
	}).Error)

	engine := newPlaygroundEngine(t)
	const decision = `{"model":"jev-latest","state":"x","questions":{"q":{"type":"noul","instructions":"y"}}}`
	recorder := servePlayground(engine, playgroundJSONRequest(t, "/pg/systemone/v1/systemone", bearer, "", decision))
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	assert.JSONEq(t, `{"model":"jev-latest","answers":{"q":{"type":"noul","noul":0.9}},"usage":{"input_tokens":11,"output_tokens":2}}`, recorder.Body.String())

	// The same decision as a multipart body: the request part is the document
	// and the image travels beside it.
	const fixturePNG = "iVBORw0KGgoAAAANSUhEUgAAABAAAAAQCAIAAACQkWg2AAAAHElEQVR4nGP4TyJgoKcGBgbsaFQDfTUQB4aDBgDAen2fpitsVAAAAABJRU5ErkJggg=="
	request := newSystemOneMultipartRequest(t, "/pg/systemone/v1/systemone", fixturePNG)
	request.Header.Set("Authorization", "Bearer "+bearer)
	recorder = servePlayground(engine, request)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	assert.JSONEq(t, `{"model":"jev-latest","answers":{"q":{"type":"noul","noul":0.9}},"usage":{"input_tokens":11,"output_tokens":2}}`, recorder.Body.String())
}

// TestPlaygroundSystemOneModelsRefusesAnUnusableGroup keeps the model list from
// listing a group the caller could then not relay under.
func TestPlaygroundSystemOneModelsRefusesAnUnusableGroup(t *testing.T) {
	setupRelayRouterTestDB(t)
	bearer, _ := newPlaygroundSession(t, "playground-models-denied", "default")

	engine := newPlaygroundEngine(t)
	request := httptest.NewRequest(http.MethodGet, "/pg/systemone/v1/models", nil)
	request.Header.Set("Authorization", "Bearer "+bearer)
	request.Header.Set("X-Playground-Group", "forbidden")
	recorder := servePlayground(engine, request)
	require.Equal(t, http.StatusForbidden, recorder.Code, recorder.Body.String())
	assert.Contains(t, recorder.Body.String(), `"detail"`)
}

// TestPlaygroundSystemOneRefusesAForeignModelAndABoxWithoutImages shows the
// console receives the contract's own validation documents, not an OpenAI error.
func TestPlaygroundSystemOneRefusesAForeignModelAndABoxWithoutImages(t *testing.T) {
	setupRelayRouterTestDB(t)
	bearer, _ := newPlaygroundSession(t, "playground-validation-user", "default")
	require.NoError(t, model.DB.AutoMigrate(&model.Channel{}, &model.UserSubscription{}))
	previousCountToken := constant.CountToken
	constant.CountToken = false
	t.Cleanup(func() { constant.CountToken = previousCountToken })
	previousRatio := ratio_setting.ModelRatio2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(previousRatio)) })
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"jev-latest":0}`))
	baseURL := "http://127.0.0.1:1"
	channel := model.Channel{
		Type: constant.ChannelTypeOpenAI, Key: "synthetic-key", Status: common.ChannelStatusEnabled,
		Name: "playground-validation", BaseURL: &baseURL, Models: "jev-latest", Group: "default",
	}
	require.NoError(t, model.DB.Create(&channel).Error)
	require.NoError(t, model.DB.Create(&model.Ability{
		Group: "default", Model: "jev-latest", ChannelId: channel.Id, Enabled: true,
	}).Error)
	engine := newPlaygroundEngine(t)

	recorder := servePlayground(engine, playgroundJSONRequest(t, "/pg/systemone/v1/systemone", bearer, "",
		`{"model":"gemini-3.5-flash","state":"x","questions":{"q":{"type":"noul","instructions":"y"}}}`))
	require.Equal(t, http.StatusBadRequest, recorder.Code, recorder.Body.String())
	assert.Contains(t, recorder.Body.String(), `"detail"`)

	// A box question needs the images header, which the console omits until the
	// caller attaches one; that is a 422 with the field locations.
	box := `{"model":"jev-latest","state":"x","questions":{"q":{"type":"box","instructions":"where?"}}}`
	recorder = servePlayground(engine, playgroundJSONRequest(t, "/pg/systemone/v1/systemone", bearer, "", box))
	require.Equal(t, http.StatusUnprocessableEntity, recorder.Code, recorder.Body.String())
	var document struct {
		Detail []map[string]any `json:"detail"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &document), recorder.Body.String())
	require.NotEmpty(t, document.Detail)
}

// TestPlaygroundSystemOneRejectsADeclaredBodyAbove32MiB keeps the contract's
// body ceiling on the console path as well.
func TestPlaygroundSystemOneRejectsADeclaredBodyAbove32MiB(t *testing.T) {
	setupRelayRouterTestDB(t)
	bearer, _ := newPlaygroundSession(t, "playground-limit-user", "default")
	engine := newPlaygroundEngine(t)

	request := httptest.NewRequest(http.MethodPost, "/pg/systemone/v1/systemone", bytes.NewReader([]byte(`{"model":"jev-latest"}`)))
	request.ContentLength = (32 << 20) + 1
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+bearer)
	recorder := servePlayground(engine, request)
	require.Equal(t, http.StatusRequestEntityTooLarge, recorder.Code, recorder.Body.String())
	assert.Contains(t, recorder.Body.String(), `"detail"`)
}
