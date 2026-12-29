package router

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/model"
	"github.com/186526/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type dubiasFixture struct {
	engine *gin.Engine
	bearer string
	user   model.User
	hits   atomic.Int32
}

func newDubiasFixture(t *testing.T, upstream http.HandlerFunc) *dubiasFixture {
	t.Helper()
	fixture := &dubiasFixture{engine: setupDubiasChat(t)}
	require.NoError(t, model.DB.AutoMigrate(&model.DubiasQuote{}, &model.DubiasRunLease{}))
	fixture.bearer, fixture.user = newPlaygroundSession(t, "fingerprint-user", "default")
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, req *http.Request) {
		fixture.hits.Add(1)
		writer.Header().Set("Content-Type", "application/json")
		upstream(writer, req)
	}))
	t.Cleanup(server.Close)
	channel := model.Channel{Name: "dubias", BaseURL: &server.URL, Type: constant.ChannelTypeOpenAI, Key: "synthetic", Status: common.ChannelStatusEnabled, Models: "fixture-dubias", Group: "vip"}
	require.NoError(t, channel.Insert())
	return fixture
}

func (fixture *dubiasFixture) post(t *testing.T, path, body string) *httptest.ResponseRecorder {
	return servePlayground(fixture.engine, playgroundJSONRequest(t, "/pg/dubias/"+path, fixture.bearer, "vip", body))
}

func (fixture *dubiasFixture) preview(t *testing.T, settings string) string {
	response := fixture.post(t, "estimate", settings)
	require.Equal(t, 200, response.Code, response.Body.String())
	require.Zero(t, fixture.hits.Load())
	price := gjson.ParseBytes(response.Body.Bytes())
	require.Positive(t, price.Get("detection.input").Int())
	require.Positive(t, price.Get("detection.min").Int())
	require.False(t, price.Get("challenges").Exists())
	remaining, err := model.GetUserQuota(fixture.user.Id, true)
	require.NoError(t, err)
	require.Equal(t, fixture.user.Quota, remaining)
	return fmt.Sprintf(`{"ticket":%q}`, price.Get("ticket").Str)
}

func dubiasAnswer(writer http.ResponseWriter) {
	_, _ = fmt.Fprintf(writer, `{"id":"fixture","object":"chat.completion","model":"fixture-dubias","choices":[{"index":0,"message":{"role":"assistant","content":%q},"finish_reason":"stop"}],"usage":{"prompt_tokens":12,"completion_tokens":332,"total_tokens":344}}`, strings.Repeat("51 273 107 326 ", 83))
}

func TestDubiasConcurrentRun(t *testing.T) {
	var entered atomic.Int32
	ready := make(chan struct{})
	fixture := newDubiasFixture(t, func(writer http.ResponseWriter, req *http.Request) {
		pos := entered.Add(1)
		if pos == 3 {
			close(ready)
		}
		select {
		case <-ready:
		case <-time.After(3 * time.Second):
			t.Error("serial dispatch")
			return
		}
		time.Sleep(time.Duration(3-pos) * 20 * time.Millisecond)
		dubiasAnswer(writer)
	})
	ticket := fixture.preview(t, `{"model":"fixture-dubias","parallel":true}`)
	require.NoError(t, model.DB.Model(&fixture.user).Update("aff_code", "dubtest").Error)
	other, _ := newPlaygroundSession(t, "fingerprint-other", "default")
	rejected := servePlayground(fixture.engine, playgroundJSONRequest(t, "/pg/dubias/run", other, "vip", ticket))
	require.Equal(t, 409, rejected.Code)
	response := fixture.post(t, "run", ticket)
	require.Equal(t, 200, response.Code, response.Body.String())
	require.Equal(t, "no", response.Header().Get("X-Accel-Buffering"))
	events := response.Body.String()
	require.Equal(t, int32(3), fixture.hits.Load(), events)
	require.Equal(t, 6, strings.Count(events, "event: sample"), events)
	require.Equal(t, 1, strings.Count(events, "event: done"), events)
	require.Contains(t, events, "event: ranking")
	require.NotContains(t, events, "51 273")
	require.NotContains(t, events, "ticket")
	_, last, _ := strings.Cut(events, "event: done\ndata: ")
	terminal := gjson.Parse(last)
	require.Equal(t, int64(1032), terminal.Get("quota").Int(), events)
	require.False(t, terminal.Get("incomplete").Bool())
	require.Equal(t, "openai", terminal.Get("samples.0.attempts.0.protocol").Str)
	remaining, err := model.GetUserQuota(fixture.user.Id, true)
	require.NoError(t, err)
	require.Equal(t, fixture.user.Quota-1032, remaining)
	require.Equal(t, 409, fixture.post(t, "run", ticket).Code)
	require.Equal(t, int32(3), fixture.hits.Load())
}

func TestDubiasSerialProbeMissingUsage(t *testing.T) {
	var active atomic.Int32
	var calls atomic.Int32
	fixture := newDubiasFixture(t, func(writer http.ResponseWriter, req *http.Request) {
		if active.Add(1) != 1 {
			t.Error("unexpected overlap")
		}
		defer active.Add(-1)
		if calls.Add(1) <= 3 {
			dubiasAnswer(writer)
			return
		}
		_, _ = io.WriteString(writer, `{"id":"fixture","object":"chat.completion","model":"fixture-dubias","choices":[{"index":0,"message":{"role":"assistant","content":"OK"},"finish_reason":"stop"}]}`)
	})
	ticket := fixture.preview(t, `{"model":"fixture-dubias","parallel":false,"tokenizer":true}`)
	response := fixture.post(t, "run", ticket)
	events := response.Body.String()
	require.Equal(t, 200, response.Code, events)
	require.Equal(t, int32(4), fixture.hits.Load(), events)
	require.Contains(t, events, "insufficient")
	require.Less(t, strings.Index(events, "event: ranking"), strings.Index(events, "event: tokenizer"))
}

func TestDubiasReprice(t *testing.T) {
	fixture := newDubiasFixture(t, func(http.ResponseWriter, *http.Request) { t.Error("unexpected dispatch") })
	ticket := fixture.preview(t, `{"model":"fixture-dubias"}`)
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"fixture-dubias":2}`))
	require.Equal(t, 409, fixture.post(t, "run", ticket).Code)
	require.Zero(t, fixture.hits.Load())
}

func TestDubiasNativeRoutes(t *testing.T) {
	for _, test := range []struct {
		protocol, model, path, reply, format string
		channel                              int
	}{
		{"responses", "fixture-dubias", "/v1/responses", `{"id":"resp_01","object":"response","model":"fixture-dubias","status":"completed","output":[{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":%q}]}],"usage":{"input_tokens":12,"output_tokens":332,"total_tokens":344}}`, "openai_responses", constant.ChannelTypeOpenAI},
		{"messages", "fixture-dubias", "/v1/messages", `{"id":"msg_01","type":"message","model":"fixture-dubias","role":"assistant","stop_reason":"end_turn","content":[{"type":"text","text":%q}],"usage":{"input_tokens":12,"output_tokens":332}}`, "claude", constant.ChannelTypeAnthropic},
		{"gemini", "google/gemini-2.5-pro:free", "/models/google/gemini-2.5-pro:free:generateContent", `{"candidates":[{"content":{"role":"model","parts":[{"text":%q}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":12,"candidatesTokenCount":332,"totalTokenCount":344}}`, "gemini", constant.ChannelTypeGemini},
		{"gemini", "qwen3:32b", "/models/qwen3:32b:generateContent", `{"candidates":[{"content":{"role":"model","parts":[{"text":%q}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":12,"candidatesTokenCount":332,"totalTokenCount":344}}`, "gemini", constant.ChannelTypeGemini},
	} {
		t.Run(test.protocol+"-"+test.model, func(t *testing.T) {
			fixture := newDubiasFixture(t, func(writer http.ResponseWriter, req *http.Request) {
				if !strings.HasSuffix(req.URL.Path, test.path) {
					t.Errorf("unexpected path %s", req.URL.Path)
				}
				_, _ = fmt.Fprintf(writer, test.reply, strings.Repeat("51 273 107 326 ", 83))
			})
			require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(fmt.Sprintf(`{%q:1}`, test.model)))
			require.NoError(t, model.DB.Model(&model.Channel{}).Where("name = ?", "dubias").Updates(map[string]any{"type": test.channel, "models": test.model}).Error)
			require.NoError(t, model.DB.Model(&model.Ability{}).Where("model = ?", "fixture-dubias").Update("model", test.model).Error)
			ticket := fixture.preview(t, fmt.Sprintf(`{"model":%q,"protocol":%q,"parallel":false}`, test.model, test.protocol))
			response := fixture.post(t, "run", ticket)
			events := response.Body.String()
			require.Equal(t, int32(3), fixture.hits.Load(), events)
			require.Equal(t, 6, strings.Count(events, `"status":"success"`), events)
			require.Contains(t, events, `"protocol":"`+test.format+`"`)
			require.Contains(t, events, `"incomplete":false`)
		})
	}
}

func TestDubiasInvalidGeminiMappingRefunds(t *testing.T) {
	fixture := newDubiasFixture(t, func(http.ResponseWriter, *http.Request) { t.Error("invalid mapping dispatched") })
	constant.CountToken = true
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("name = ?", "dubias").Updates(map[string]any{"type": constant.ChannelTypeGemini, "model_mapping": `{"fixture-dubias":"bad?query"}`}).Error)
	ticket := fixture.preview(t, `{"model":"fixture-dubias","protocol":"gemini","parallel":false}`)
	response := fixture.post(t, "run", ticket)
	require.Equal(t, 200, response.Code, response.Body.String())
	require.Zero(t, fixture.hits.Load())
	require.Contains(t, response.Body.String(), `"status":"unsent"`)
	model.WaitDetachedQuotaWork(3 * time.Second)
	remaining, err := model.GetUserQuota(fixture.user.Id, true)
	require.NoError(t, err)
	require.Equal(t, fixture.user.Quota, remaining)
}
