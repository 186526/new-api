package controller

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service/replay"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"gorm.io/gorm"
)

func TestGatewayReplayAccess(t *testing.T) {
	for _, handler := range []gin.HandlerFunc{GetGatewayReplay, ListGatewayReplays, StartGatewayReplay, GetGatewayRun, StopGatewayRun} {
		recorder := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(recorder)
		ctx.Request = httptest.NewRequest(http.MethodGet, "/", nil)
		handler(ctx)
		require.Equal(t, http.StatusForbidden, recorder.Code)
	}
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Set("role", common.RoleAdminUser)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"mode":"live","snapshot_ids":["id"],"channel_ids":[1],"url":"not-allowed"}`))
	StartGatewayReplay(ctx)
	require.Equal(t, http.StatusBadRequest, recorder.Code)
}

func TestGatewayReplayLiveIsolation(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	previous := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = previous; require.NoError(t, sqlDB.Close()) })
	require.NoError(t, db.AutoMigrate(&model.Channel{}))
	captured := make(chan string, 2)
	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		body, err := io.ReadAll(request.Body)
		if err != nil {
			t.Error(err)
			return
		}
		captured <- string(body)
		writer.Header().Set("Content-Type", "text/event-stream")
		_, err = io.WriteString(writer, "data: "+`{"choices":[{"delta":{"content":"discard me"},"finish_reason":"stop"}]}`+"\n\ndata: "+`{"choices":[],"usage":{"prompt_tokens":7,"completion_tokens":2,"prompt_tokens_details":{"cached_tokens":0}}}`+"\n\ndata: [DONE]\n\n")
		if err != nil {
			t.Error(err)
		}
	}))
	defer upstream.Close()
	endpoint := "https://fixture.invalid"
	channel := model.Channel{Type: constant.ChannelTypeOpenAI, Key: "fixture", Name: "test", BaseURL: &endpoint, Models: "deepseek-flash", Status: common.ChannelStatusEnabled}
	require.NoError(t, db.Create(&channel).Error)
	raw := []byte(`{"model":"deepseek-flash","messages":[{"role":"user","content":"private text"}],"tools":[{"type":"function","function":{"name":"unsafe"}}],"store":true,"n":999,"max_tokens":99999}`)
	input, err := replay.Sanitize(raw)
	require.NoError(t, err)
	snap := replay.Snapshot{Path: "/v1/chat/completions", Model: channel.Models, Input: input}
	probe := replay.Probe{Snapshot: snap, Session: "test", Reserve: func(int) error { return replay.ErrBudget }}
	host := gatewayReplayHost{transport: probeFixtureTransport{"fixture.invalid": upstream}}
	result := replay.Result{ChannelID: channel.Id, Terminal: "missing"}
	host.Probe(t.Context(), probe, &result)
	require.Equal(t, "budget_exceeded", result.Error)
	require.Empty(t, captured)
	result = replay.Result{ChannelID: channel.Id, Terminal: "missing"}
	probe.Reserve = func(amount int) error { require.Positive(t, amount); return nil }
	host.Probe(t.Context(), probe, &result)
	require.Empty(t, result.Error)
	require.Equal(t, "completed", result.Terminal)
	require.NotNil(t, result.TTFTMillis)
	require.True(t, result.CachePresent)
	require.Zero(t, *result.CacheReadTokens)
	require.True(t, result.UsagePresent)
	require.Equal(t, 7, *result.InputTokens)
	require.NotNil(t, result.ProjectedQuota)
	require.Equal(t, 1, result.DeclaredToolCount)
	require.Len(t, result.DeclaredToolSchema, 64)
	require.Zero(t, result.ToolCount)
	require.Empty(t, result.ToolSchema)
	require.Len(t, captured, 1)
	body := <-captured
	require.NotContains(t, body, "private")
	require.NotContains(t, body, "tools")
	require.Equal(t, "false", gjson.Get(body, "store").Raw)
	require.EqualValues(t, 64, gjson.Get(body, "max_tokens").Int())
	require.EqualValues(t, 1, gjson.Get(body, "n").Int())
	encoded, err := json.Marshal(result)
	require.NoError(t, err)
	require.NotContains(t, string(encoded), "discard me")
}

func TestGatewayReplayTerminal(t *testing.T) {
	for _, test := range []struct{ format, frame, terminal string }{
		{"openai_responses", `{"type":"response.failed"}`, "failed"},
		{"openai_responses", `{"type":"response.completed","response":{"usage":{"input_tokens":4,"output_tokens":2}}}`, "completed"},
		{"claude", `{"type":"message_stop"}`, "completed"},
		{"gemini", `{"candidates":[{"finishReason":"MAX_TOKENS"}]}`, "limit"},
		{"openai", `{"choices":[{"delta":{"role":"assistant"}}]}`, "missing"},
	} {
		result := replay.Result{Protocol: test.format, Terminal: "missing"}
		observeProbeFrame(gjson.Parse(test.frame), &result)
		require.Equal(t, test.terminal, result.Terminal)
		require.Nil(t, result.TTFTMillis)
		require.False(t, result.CachePresent)
	}
}

func TestGatewayReplayUsage(t *testing.T) {
	result := replay.Result{Protocol: "gemini"}
	observeProbeUsage(gjson.Parse(`{"cachedContentTokenCount":null,"candidatesTokenCount":2,"thoughtsTokenCount":3}`), &result)
	require.False(t, result.CachePresent)
	require.True(t, result.UsagePresent)
	require.Equal(t, 5, *result.OutputTokens)
	observeProbeUsage(gjson.Parse(`{"cachedContentTokenCount":0,"thoughtsTokenCount":4,"totalTokenCount":12}`), &result)
	require.True(t, result.CachePresent)
	require.Zero(t, *result.CacheReadTokens)
	require.Equal(t, 6, *result.OutputTokens)
	require.Equal(t, 4, *result.ReasoningTokens)
	require.Equal(t, 12, *result.TotalTokens)
	observeProbeUsage(gjson.Parse(`{"candidatesTokenCount":-1}`), &result)
	require.Equal(t, "invalid_usage", result.Error)
}

func TestGatewayReplayAdmin(t *testing.T) {
	snapshot := replay.Snapshot{ID: common.GetUUID(), Path: "/v1/messages", Model: "deepseek-flash",
		Input:    json.RawMessage(`{"messages":[{"role":"user","content":"private"}],"max_tokens":8}`),
		Attempts: []replay.Attempt{{Protocol: "openai", Converted: json.RawMessage(`{"messages":[]}`)}}}
	require.NoError(t, replay.Save(t.Context(), snapshot))
	server := gin.New()
	server.Use(func(ctx *gin.Context) { ctx.Set("role", common.RoleAdminUser) })
	server.GET("/replays", ListGatewayReplays)
	server.GET("/replays/:id", GetGatewayReplay)
	server.POST("/replays/runs", StartGatewayReplay)
	server.GET("/replays/runs/:id", GetGatewayRun)
	call := func(method, path, body string) gjson.Result {
		recorder := httptest.NewRecorder()
		server.ServeHTTP(recorder, httptest.NewRequest(method, path, strings.NewReader(body)))
		require.Equal(t, http.StatusOK, recorder.Code)
		require.NotContains(t, recorder.Body.String(), "private")
		require.True(t, gjson.Get(recorder.Body.String(), "success").Bool())
		return gjson.Get(recorder.Body.String(), "data")
	}
	require.False(t, call("GET", "/replays", "").Get("items.0.input").Exists())
	require.True(t, call("GET", "/replays/"+snapshot.ID, "").Get("input").Exists())
	start := call("POST", "/replays/runs", `{"mode":"offline","snapshot_ids":["`+snapshot.ID+`"]}`)
	var done gjson.Result
	require.Eventually(t, func() bool {
		done = call("GET", "/replays/runs/"+start.Get("id").Str, "")
		return done.Get("status").Str != "running"
	}, time.Second, time.Millisecond*5)
	require.Equal(t, "completed", done.Get("status").Str)
	require.True(t, done.Get("results.0.changed").Bool())
	require.True(t, done.Get("results.0.captured_projected_quota").Exists())
	require.Equal(t, gjson.Number, done.Get("results.0.projected_quota").Type)
}
