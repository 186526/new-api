package replay

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/internal/replaytest"
	"github.com/186526/new-api/relaykit/relayconvert/convmeta"
	"github.com/186526/new-api/setting/gatewaypolicy"
	"github.com/alicebob/miniredis/v2"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestGatewayReplaySanitize(t *testing.T) {
	raw := []byte(`{"model":"private-model","authorization":"private-key","messages":[{"role":"user","content":"private text"},{"role":"assistant","tool_calls":[{"id":"private-id","type":"function","function":{"name":"private-fn","arguments":"private data"}}]},{"role":"tool","tool_call_id":"private-id","content":"private"}],"tools":[{"type":"function","function":{"name":"private-fn","parameters":{"type":"object","properties":{"private-field":{"type":"string"}},"required":["private-field"]}}}],"metadata":{"token":"private"},"image_url":"https://private.invalid","max_tokens":7,"stream":true}`)
	safe, err := Sanitize(raw)
	require.NoError(t, err)
	require.NotContains(t, string(safe), "private")
	require.True(t, gjson.GetBytes(safe, "stream").Bool())
	require.Equal(t, "object", gjson.GetBytes(safe, "tools.0.function.parameters.type").Str)
	require.Equal(t, gjson.GetBytes(safe, "messages.1.tool_calls.0.id").Str, gjson.GetBytes(safe, "messages.2.tool_call_id").Str)
	again, err := Sanitize(safe)
	require.NoError(t, err)
	require.Equal(t, safe, again)
	for _, bad := range []string{"null", "[]", "{", strings.Repeat(" ", MaxSnapshotBytes+1), `{"input":` + strings.Repeat("[", 60) + strings.Repeat("]", 60) + "}"} {
		_, err := Sanitize([]byte(bad))
		require.Error(t, err)
	}
}

func replayFixture() Snapshot {
	return Snapshot{ID: common.GetUUID(), Model: "deepseek-flash", Path: "/v1/chat/completions", Session: "private-session", Input: json.RawMessage(`{"model":"deepseek-flash","messages":[{"role":"user","content":"private-message"}],"max_tokens":16}`), Attempts: []Attempt{{Protocol: "claude", Model: "deepseek-flash", Converted: json.RawMessage(`{"system":"private-history"}`), Outbound: json.RawMessage(`{"key":"private-credential"}`), Status: 200}}}
}

func redisFixture(t *testing.T, identity string) *miniredis.Miniredis {
	t.Helper()
	instance := miniredis.RunT(t)
	replaytest.SetArchiveInfo(instance, identity)
	return instance
}

func usePrimary(t *testing.T, address string) *redis.Client {
	t.Helper()
	client := redis.NewClient(&redis.Options{Addr: address, MaxRetries: -1})
	old, enabled := common.RDB, common.RedisEnabled
	common.RDB, common.RedisEnabled = client, true
	t.Cleanup(func() { common.RDB, common.RedisEnabled = old, enabled; require.NoError(t, client.Close()) })
	return client
}

func useStorage(t *testing.T) (*redis.Client, *miniredis.Miniredis) {
	t.Helper()
	primary := usePrimary(t, redisFixture(t, "primary").Addr())
	instance := redisFixture(t, "replay")
	t.Setenv("REPLAY_REDIS_CONN_STRING", "redis://"+instance.Addr())
	t.Cleanup(StartStorage())
	require.True(t, StorageAvailable())
	return primary, instance
}

func TestGatewayReplayStore(t *testing.T) {
	ctx := t.Context()
	client, instance := useStorage(t)
	snap := replayFixture()
	require.NoError(t, Save(ctx, snap))
	key := prefix + "snapshot:" + snap.ID
	require.Zero(t, client.DBSize(ctx).Val())
	data, err := StorageClient().Get(ctx, key).Bytes()
	require.NoError(t, err)
	require.NotContains(t, string(data), snap.Model)
	require.Error(t, openRecord(key+"other", data, &Snapshot{}))
	require.LessOrEqual(t, instance.TTL(key), retention)
	stored, err := Load(ctx, snap.ID)
	require.NoError(t, err)
	encoded, err := json.Marshal(stored)
	require.NoError(t, err)
	require.NotContains(t, string(encoded), "private")
	require.NotContains(t, string(stored.Input), "private")
	items, err := List(ctx, 5)
	require.NoError(t, err)
	require.NotEmpty(t, items)
	for _, item := range items {
		require.Nil(t, item.Input)
		require.Nil(t, item.Attempts)
	}
	snap.Input = json.RawMessage(strings.Repeat(" ", MaxSnapshotBytes+1))
	require.NoError(t, Save(ctx, snap))
	stored, err = Load(ctx, snap.ID)
	require.NoError(t, err)
	require.True(t, stored.MetadataOnly)
	require.Nil(t, stored.Attempts[0].Converted)
	instance.FastForward(retention)
	_, err = Load(ctx, snap.ID)
	require.ErrorIs(t, err, ErrNotFound)
	previous := gatewaypolicy.Get()
	t.Cleanup(func() { gatewaypolicy.Publish(previous) })
	policy := previous
	policy.ShadowQuota = 12
	gatewaypolicy.Publish(policy)
	run := Run{RunRequest: RunRequest{MaxQuota: 12}}
	require.NoError(t, run.reserve(ctx, 11))
	other := Run{RunRequest: RunRequest{MaxQuota: 12}}
	require.ErrorIs(t, other.reserve(ctx, 2), ErrBudget)
	other.ID = common.GetUUID()
	require.NoError(t, client.Set(ctx, prefix+"cancel:"+other.ID, "1", jobTimeout).Err())
	require.ErrorIs(t, other.reserve(ctx, 1), context.Canceled)
	require.Zero(t, other.ReservedQuota)
}

func TestGatewayReplayRedisUnavailable(t *testing.T) {
	primary, instance := useStorage(t)
	instance.Close()
	snap := replayFixture()
	require.Error(t, Save(t.Context(), snap))
	_, cached := snapshots.get(snap.ID)
	require.False(t, cached)
	_, err := Load(t.Context(), snap.ID)
	require.Error(t, err)
	_, err = List(t.Context(), 100)
	require.Error(t, err)
	run := Run{ID: common.GetUUID(), CreatedAt: time.Now().Unix()}
	require.Error(t, run.save(t.Context()))
	require.Zero(t, primary.DBSize(t.Context()).Val())
}

type replayTestHost struct{ started chan struct{} }

func (replayTestHost) Options(context.Context, int) *convmeta.Options    { return &convmeta.Options{} }
func (replayTestHost) Project(context.Context, *Result, json.RawMessage) {}
func (host replayTestHost) Probe(ctx context.Context, probe Probe, result *Result) {
	close(host.started)
	<-ctx.Done()
}

func waitReplay(t *testing.T, id string) Run {
	t.Helper()
	var run Run
	require.Eventually(t, func() bool {
		var err error
		run, err = GetRun(t.Context(), id)
		_, running := active.Load(id)
		return err == nil && run.Status != "running" && !running
	}, 3*time.Second, time.Millisecond*5)
	return run
}

func TestGatewayReplayJobs(t *testing.T) {
	ctx := t.Context()
	snap := replayFixture()
	snap.CreatedAt = time.Now().Unix() - 1
	require.NoError(t, Save(ctx, snap))
	host := replayTestHost{started: make(chan struct{})}
	request := RunRequest{Mode: "offline", SnapshotIDs: []string{snap.ID}}
	run, err := Start(ctx, request, host)
	require.NoError(t, err)
	done := waitReplay(t, run.ID)
	require.Equal(t, "completed", done.Status)
	require.Len(t, done.Results, 1)
	require.NotNil(t, done.Results[0].Changed)
	require.True(t, *done.Results[0].Changed)
	require.Contains(t, done.Results[0].ChangedFields, "messages")
	request.Mode = "live"
	request.ChannelIDs = []int{1}
	_, err = Start(ctx, request, host)
	require.ErrorIs(t, err, ErrBudget)
	initial := gatewaypolicy.Get()
	t.Cleanup(func() { gatewaypolicy.Publish(initial) })
	policy := initial
	policy.ShadowQuota = 500
	gatewaypolicy.Publish(policy)
	_, err = Start(ctx, request, host)
	require.ErrorIs(t, err, ErrBudget)
	useStorage(t)
	require.NoError(t, Save(ctx, snap))
	later := replayFixture()
	require.NoError(t, Save(ctx, later))
	request.Warmup = true
	other := replayFixture()
	other.Session = "another"
	require.NoError(t, Save(ctx, other))
	request.SnapshotIDs = []string{other.ID, snap.ID}
	_, err = Start(ctx, request, host)
	require.ErrorIs(t, err, ErrInvalid)
	request.SnapshotIDs = []string{later.ID, snap.ID}
	run, err = Start(ctx, request, host)
	require.NoError(t, err)
	require.Equal(t, snap.ID, run.SnapshotIDs[0])
	select {
	case <-host.started:
	case <-time.After(time.Second):
		t.Fatal("probe did not start")
	}
	_, err = Stop(ctx, run.ID)
	require.NoError(t, err)
	done = waitReplay(t, run.ID)
	require.Equal(t, "cancelled", done.Status)
	require.Len(t, done.Results, 1)
	require.True(t, done.Results[0].Warmup)
}

func TestGatewayReplayLocalBounds(t *testing.T) {
	cache := memoryStore{entries: make(map[string]localRecord)}
	expires := time.Now().Add(retention)
	cache.put("expired", localRecord{data: []byte("x"), expires: time.Now().Add(-time.Minute)})
	_, found := cache.get("expired")
	require.False(t, found)
	data := make([]byte, MaxSnapshotBytes)
	for index := range 20 {
		cache.put(common.GetUUID(), localRecord{data: data, expires: expires.Add(time.Duration(index))})
	}
	require.Len(t, cache.entries, 16)
	require.Equal(t, 32<<20, cache.bytes)
}

func TestGatewayReplayWarmupCannotMaskFailure(t *testing.T) {
	run := Run{ID: common.GetUUID(), RunRequest: RunRequest{Mode: "live"}, Results: []Result{{Warmup: true}, {Error: "terminal_missing"}}}
	run.finish(t.Context())
	require.Equal(t, "failed", run.Status)
	jobs.discard(run.ID)
}

func TestGatewayReplaySameSecondOrdering(t *testing.T) {
	first, second := replayFixture(), replayFixture()
	first.CreatedAt = time.Now().Unix() - 1
	second.CreatedAt = first.CreatedAt
	first.CreatedMicros = first.CreatedAt*1_000_000 + 1
	second.CreatedMicros = first.CreatedMicros + 213
	for _, snap := range []Snapshot{first, second} {
		require.NoError(t, Save(t.Context(), snap))
		t.Cleanup(func() { snapshots.discard(snap.ID) })
	}
	turns, err := prepareRun(t.Context(), RunRequest{Mode: "live", Warmup: true, SnapshotIDs: []string{second.ID, first.ID}})
	require.NoError(t, err)
	require.Equal(t, first.ID, turns[0].ID)
}
