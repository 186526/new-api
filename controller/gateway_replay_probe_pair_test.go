package controller

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/internal/replaytest"
	"github.com/186526/new-api/model"
	"github.com/186526/new-api/service/replay"
	"github.com/186526/new-api/setting/gatewaypolicy"
	"github.com/alicebob/miniredis/v2"
	"github.com/glebarez/sqlite"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"gorm.io/gorm"
)

func probePairRedis(t *testing.T, identity string) string {
	t.Helper()
	instance := miniredis.RunT(t)
	replaytest.SetArchiveInfo(instance, identity)
	return instance.Addr()
}

func probePairDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sql, err := db.DB()
	require.NoError(t, err)
	sql.SetMaxOpenConns(1)
	previousDB, originalPolicy := model.DB, gatewaypolicy.Get()
	previousRedis, enabled := common.RDB, common.RedisEnabled
	client := redis.NewClient(&redis.Options{Addr: probePairRedis(t, "primary")})
	t.Cleanup(func() {
		model.DB = previousDB
		gatewaypolicy.Publish(originalPolicy)
		common.RDB, common.RedisEnabled = previousRedis, enabled
		require.NoError(t, client.Close())
		require.NoError(t, sql.Close())
	})
	policy := originalPolicy
	policy.ShadowQuota = 1_000_000
	gatewaypolicy.Publish(policy)
	common.RDB, common.RedisEnabled = client, true
	t.Setenv("REPLAY_REDIS_CONN_STRING", "redis://"+probePairRedis(t, "replay"))
	t.Cleanup(replay.StartStorage())
	require.True(t, replay.StorageAvailable())
	model.DB = db
	require.NoError(t, db.AutoMigrate(&model.Channel{}))
	return db
}

func probePairServer(t *testing.T, captured chan string, events []string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		body, err := io.ReadAll(request.Body)
		if err != nil {
			t.Error(err)
			return
		}
		select {
		case captured <- string(body):
		default:
			t.Error("unexpected extra call")
		}
		writer.Header().Set("Content-Type", "text/event-stream")
		_, err = io.WriteString(writer, "data: "+strings.Join(events, "\n\ndata: ")+"\n\n")
		if err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func probePairJob(t *testing.T, host gatewayReplayHost, channels []int) replay.Run {
	t.Helper()
	const first = `{"role":"user","content":[{"type":"text","text":"private text"}]}`
	const more = `,{"role":"assistant","content":[{"type":"tool_use","id":"private-reference","name":"private-name","input":{"private-argument":"private"}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"private-reference","content":"private-result"}]}`
	var ids []string
	for index, turn := range []string{first, first + more} {
		input := `{"model":"deepseek-flash","system":[{"type":"text","text":"private system","cache_control":{"type":"ephemeral"}}],"messages":[` + turn + `],"tools":[{"name":"private-name","input_schema":{"type":"object","properties":{"private-argument":{"type":"string"}}}},{"name":"unsafe"},{"type":"web_search_20250305","name":"web_search"}],"max_tokens":500,"metadata":{"user_id":"private user"}}`
		snap := replay.Snapshot{ID: common.GetUUID(), Session: "private session", Path: "/v1/messages", Model: "deepseek-flash", Input: json.RawMessage(input), CreatedAt: time.Now().Unix() - int64(2-index)}
		require.NoError(t, replay.Save(t.Context(), snap))
		ids = append(ids, snap.ID)
	}
	run, err := replay.Start(t.Context(), replay.RunRequest{Mode: "live", SnapshotIDs: []string{ids[1], ids[0]}, Warmup: true, ChannelIDs: channels}, host)
	require.NoError(t, err)
	var done replay.Run
	require.Eventually(t, func() bool {
		done, err = replay.GetRun(t.Context(), run.ID)
		return err == nil && done.Status != "running"
	}, 4*time.Second, 5*time.Millisecond)
	require.Equal(t, "completed", done.Status, done.Error)
	require.Len(t, done.Results, 4)
	for index, result := range done.Results {
		require.Empty(t, result.Error)
		require.Equal(t, index < 2, result.Warmup)
		require.Equal(t, ids[index/2], result.SnapshotID)
		require.Equal(t, channels[index%2], result.ChannelID)
		require.NotNil(t, result.TTFTMillis)
		require.Equal(t, 1, result.ToolCount)
		require.Contains(t, result.Diagnostics, "response_tool_calls")
		require.True(t, result.CachePresent)
		require.Positive(t, result.ReservedQuota)
	}
	return done
}

func TestGatewayReplayChannelPair(t *testing.T) {
	db := probePairDB(t)
	claude, chat := make(chan string, 2), make(chan string, 2)
	servers := probeFixtureTransport{
		"claude.invalid": probePairServer(t, claude, []string{
			`{"type":"message_start","message":{"usage":{"input_tokens":7,"cache_read_input_tokens":5,"cache_creation_input_tokens":3}}}`,
			`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","name":"probe_fn_1","input":{}}}`,
			`{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":1}}`,
			`{"type":"message_stop"}`,
		}),
		"chat.invalid": probePairServer(t, chat, []string{
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"name":"probe_fn_1","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`,
			`{"choices":[],"usage":{"prompt_tokens":7,"completion_tokens":1,"prompt_tokens_details":{"cached_tokens":0}}}`, "[DONE]",
		}),
	}
	var ids []int
	for index, channelType := range []int{constant.ChannelTypeAnthropic, constant.ChannelTypeOpenAI} {
		endpoint := []string{"https://claude.invalid", "https://chat.invalid"}[index]
		channel := model.Channel{Type: channelType, Key: "fixture", Name: endpoint, BaseURL: &endpoint, Models: "deepseek-flash", Status: common.ChannelStatusEnabled}
		require.NoError(t, db.Create(&channel).Error)
		ids = append(ids, channel.Id)
	}
	done := probePairJob(t, gatewayReplayHost{transport: servers}, ids)
	require.Equal(t, 5, *done.Results[2].CacheReadTokens)
	require.Equal(t, 3, *done.Results[2].CacheWriteTokens)
	require.Zero(t, *done.Results[3].CacheReadTokens)
	require.Nil(t, done.Results[3].CacheWriteTokens)
	require.Equal(t, done.Results[2].ToolSchema, done.Results[3].ToolSchema)
	require.Contains(t, done.Results[3].ChangedFields, "cache_read_tokens")
	require.Len(t, done.Channels, 2)
	require.Equal(t, 1, done.Channels[0].Samples)
	checkProbePairPrefix(t, claude, true)
	checkProbePairPrefix(t, chat, false)
}

func checkProbePairPrefix(t *testing.T, captured chan string, claude bool) {
	t.Helper()
	require.Len(t, captured, 2)
	warm, next := gjson.Parse(<-captured), gjson.Parse(<-captured)
	for _, body := range []gjson.Result{warm, next} {
		require.NotContains(t, body.Raw, "private")
		require.NotContains(t, body.Raw, "unsafe")
		require.NotContains(t, body.Raw, "web_search")
		require.EqualValues(t, 1, body.Get("tools.#").Int())
	}
	require.Equal(t, warm.Get("tools").Raw, next.Get("tools").Raw)
	for index, message := range warm.Get("messages").Array() {
		require.Equal(t, message.Raw, next.Get("messages").Array()[index].Raw)
	}
	if claude {
		require.Equal(t, warm.Get("system").Raw, next.Get("system").Raw)
		require.Equal(t, "ephemeral", next.Get("messages.0.content.0.cache_control.type").Str)
		require.Equal(t, "ephemeral", next.Get("system.1.cache_control.type").Str)
		require.Equal(t, "tool_use", next.Get("messages.1.content.0.type").Str)
		require.Equal(t, "tool_result", next.Get("messages.2.content.0.type").Str)
		require.Equal(t, next.Get("messages.1.content.0.id").Str, next.Get("messages.2.content.0.tool_use_id").Str)
		require.Equal(t, next.Get("tools.0.name").Str, next.Get("messages.1.content.0.name").Str)
		return
	}
	require.NotEmpty(t, next.Get("prompt_cache_key").Str)
	require.Equal(t, warm.Get("prompt_cache_key").Str, next.Get("prompt_cache_key").Str)
	require.NotContains(t, next.Raw, "cache_control")
	require.Equal(t, "tool", next.Get("messages.3.role").Str)
	require.Equal(t, next.Get("messages.2.tool_calls.0.id").Str, next.Get("messages.3.tool_call_id").Str)
	require.Equal(t, next.Get("tools.0.function.name").Str, next.Get("messages.2.tool_calls.0.function.name").Str)
}
