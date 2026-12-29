package router

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/186526/new-api/middleware"
	"github.com/186526/new-api/model"
	"github.com/186526/new-api/service"
	"github.com/186526/new-api/setting"
	"github.com/186526/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type failedDubiasFlush struct{ *httptest.ResponseRecorder }

func (*failedDubiasFlush) FlushError() error { return errors.New("client disconnected") }

func TestDubiasAcceptedRoundSurvivesAccessTokenExpiry(t *testing.T) {
	var first sync.Once
	fixture := newDubiasFixture(t, func(writer http.ResponseWriter, req *http.Request) {
		first.Do(func() {
			// Cross both the remaining lifetime and the parser's five-second leeway.
			time.Sleep(8 * time.Second)
		})
		dubiasAnswer(writer)
	})
	ticket := fixture.preview(t, `{"model":"fixture-dubias","parallel":false}`)
	identity, err := service.ParseAccessToken(fixture.bearer)
	require.NoError(t, err)
	issuedAt := time.Now().Add(2*time.Second - service.AccessTokenTTL)
	// Only the issuer uses virtual time. HTTP and the login session use real time.
	synctest.Test(t, func(t *testing.T) {
		time.Sleep(time.Until(issuedAt))
		token, _, err := service.IssueAccessToken(identity)
		require.NoError(t, err)
		fixture.bearer = token
	})
	response := fixture.post(t, "run", ticket)
	_, err = service.ParseAccessToken(fixture.bearer)
	require.ErrorIs(t, err, service.ErrAuthTokenExpired)
	require.Equal(t, int32(3), fixture.hits.Load())
	require.Equal(t, 1, strings.Count(response.Body.String(), "event: done"))
	require.Equal(t, http.StatusUnauthorized, fixture.post(t, "run", ticket).Code)
}

func TestDubiasFailedStartFlush(t *testing.T) {
	fixture := newDubiasFixture(t, func(http.ResponseWriter, *http.Request) { t.Error("dispatch after failed flush") })
	ticket := fixture.preview(t, `{"model":"fixture-dubias"}`)
	writer := &failedDubiasFlush{httptest.NewRecorder()}
	fixture.engine.ServeHTTP(writer, playgroundJSONRequest(t, "/pg/dubias/run", fixture.bearer, "vip", ticket))
	require.Zero(t, fixture.hits.Load())
	require.Equal(t, 409, fixture.post(t, "run", ticket).Code)
}

func TestDubiasStopsOnRevocation(t *testing.T) {
	var userID int
	fixture := newDubiasFixture(t, func(writer http.ResponseWriter, req *http.Request) {
		if _, err := model.RevokeAllUserSessions(userID, "test"); err != nil {
			t.Error(err)
		}
		dubiasAnswer(writer)
	})
	userID = fixture.user.Id
	ticket := fixture.preview(t, `{"model":"fixture-dubias","parallel":false}`)
	response := fixture.post(t, "run", ticket)
	require.Equal(t, int32(1), fixture.hits.Load())
	require.Contains(t, response.Body.String(), `"reason":"authorization"`)
	require.Equal(t, 1, strings.Count(response.Body.String(), "event: error"))
}

func TestDubiasStopsWhenDraining(t *testing.T) {
	drain := middleware.NewDraining()
	fixture := newDubiasFixture(t, func(writer http.ResponseWriter, req *http.Request) { drain.Begin(); dubiasAnswer(writer) })
	engine := gin.New()
	engine.Use(middleware.RequestId(), drain.RejectNewRequests(), middleware.BodyStorageCleanup())
	SetPlaygroundRouter(engine)
	fixture.engine = engine
	ticket := fixture.preview(t, `{"model":"fixture-dubias","parallel":false}`)
	response := fixture.post(t, "run", ticket)
	require.Equal(t, int32(1), fixture.hits.Load())
	require.Contains(t, response.Body.String(), `"reason":"draining"`)
	require.Contains(t, response.Body.String(), `"quota":344`)
	require.Equal(t, 503, fixture.post(t, "run", ticket).Code)
}

func TestDubiasEstimateInputs(t *testing.T) {
	fixture := newDubiasFixture(t, func(http.ResponseWriter, *http.Request) { t.Error("unexpected request") })
	for _, body := range []string{`{"model":"fixture-dubias","url":"https://invalid"}`, `{"model":"fixture-dubias","budget":5}`, `{"protocol":"gemini","model":"../invalid"}`, `{"model":"missing"}`} {
		require.Equal(t, 400, fixture.post(t, "estimate", body).Code)
	}
	original := ratio_setting.GroupGroupRatio2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateGroupGroupRatioByJSONString(original)) })
	require.NoError(t, ratio_setting.UpdateGroupGroupRatioByJSONString(`{"default":{"vip":2}}`))
	for _, protocol := range []string{"chat", "responses", "messages", "gemini"} {
		response := fixture.post(t, "estimate", `{"model":"fixture-dubias","image":true,"tokenizer":true,"protocol":"`+protocol+`"}`)
		require.Equal(t, 200, response.Code, response.Body.String())
		quote := gjson.ParseBytes(response.Body.Bytes())
		require.Positive(t, quote.Get("detection.input").Int(), response.Body.String())
		require.Equal(t, 2*(quote.Get("detection.input").Int()+quote.Get("detection.output").Int()), quote.Get("detection.min").Int(), response.Body.String())
		require.Greater(t, quote.Get("full.min").Int(), quote.Get("typical.min").Int())
	}
	require.Zero(t, fixture.hits.Load())
}

func TestDubiasAutoPreview(t *testing.T) {
	fixture := newDubiasFixture(t, func(http.ResponseWriter, *http.Request) { t.Error("unexpected request") })
	groups, auto, ratios := setting.UserUsableGroups2JSONString(), setting.AutoGroups2JsonString(), ratio_setting.GroupRatio2JSONString()
	t.Cleanup(func() {
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(groups))
		require.NoError(t, setting.UpdateAutoGroupsByJsonString(auto))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(ratios))
	})
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString("{\"default\":\"base\",\"vip\":\"vip\",\"auto\":\"automatic\"}"))
	require.NoError(t, setting.UpdateAutoGroupsByJsonString("[\"vip\",\"default\"]"))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString("{\"default\":1,\"vip\":2}"))
	require.NoError(t, model.DB.Create(&model.Ability{Group: "default", Model: "fixture-dubias", Enabled: true, ChannelId: 1}).Error)
	response := servePlayground(fixture.engine, playgroundJSONRequest(t, "/pg/dubias/estimate", fixture.bearer, "auto", "{\"model\":\"fixture-dubias\"}"))
	require.Equal(t, 200, response.Code, response.Body.String())
	quote := gjson.ParseBytes(response.Body.Bytes())
	require.Positive(t, quote.Get("detection.min").Int())
	require.Equal(t, 2*quote.Get("detection.min").Int(), quote.Get("detection.max").Int())
}
