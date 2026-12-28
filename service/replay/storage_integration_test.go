package replay

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/186526/new-api/setting/gatewaypolicy"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/require"
)

func isolatedRedis(t *testing.T) string {
	t.Helper()
	binary, err := exec.LookPath("redis-server")
	if err != nil {
		t.Skip("redis-server is required for the isolated two-instance integration test")
	}
	directory := t.TempDir()
	socket := filepath.Join(directory, "test.sock")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	command := exec.CommandContext(ctx, binary, "--port", "0", "--unixsocket", socket, "--unixsocketperm", "700",
		"--dir", directory, "--save", "", "--appendonly", "no", "--maxmemory", "64mb", "--maxmemory-policy", "noeviction")
	command.Dir = directory
	require.NoError(t, command.Start())
	t.Cleanup(func() {
		require.NoError(t, command.Process.Signal(os.Interrupt))
		require.NoError(t, command.Wait())
	})
	probe := redis.NewClient(&redis.Options{Network: "unix", Addr: socket, MaxRetries: -1})
	defer probe.Close()
	require.Eventually(t, func() bool {
		return probe.Ping(ctx).Err() == nil
	}, 5*time.Second, 20*time.Millisecond)
	return socket
}

func TestReplayStorageBudgetGuard(t *testing.T) {
	primary := usePrimary(t, isolatedRedis(t))
	t.Setenv("REPLAY_REDIS_CONN_STRING", "unix://"+isolatedRedis(t))
	t.Setenv("REPLAY_SNAPSHOT_MAX_BYTES", "33554432")
	t.Setenv("REPLAY_REPORT_MAX_BYTES", "8388608")
	t.Setenv("EXACT_CACHE_MAX_BYTES", "4194304")
	t.Cleanup(StartStorage())
	ctx := t.Context()
	state := storage.Load()
	snapshot := replayFixture()
	require.NoError(t, Save(ctx, snapshot))
	for _, limit := range []string{"46137344", "40000000", "0"} {
		require.NoError(t, state.client.ConfigSet(ctx, "maxmemory", limit).Err())
		state.check(ctx)
		require.False(t, StorageAvailable())
		require.ErrorIs(t, Save(ctx, replayFixture()), ErrStorage)
		loaded, err := Load(ctx, snapshot.ID)
		require.NoError(t, err)
		require.Equal(t, snapshot.ID, loaded.ID)
	}
	require.NoError(t, state.client.ConfigSet(ctx, "maxmemory", "64mb").Err())
	require.NoError(t, state.client.ConfigSet(ctx, "maxmemory-policy", "allkeys-lru").Err())
	state.check(ctx)
	require.False(t, StorageAvailable())
	require.NoError(t, state.client.ConfigSet(ctx, "maxmemory-policy", "noeviction").Err())
	state.check(ctx)
	require.True(t, StorageAvailable())
	require.NoError(t, Save(ctx, replayFixture()))
	require.Zero(t, primary.DBSize(ctx).Val())
}

func TestGatewayReplayTwoRedis(t *testing.T) {
	ctx := t.Context()
	primarySocket, archiveSocket := isolatedRedis(t), isolatedRedis(t)
	primary := usePrimary(t, primarySocket)
	alias := filepath.Dir(primarySocket) + "/./" + filepath.Base(primarySocket)
	t.Setenv("REPLAY_REDIS_CONN_STRING", "unix://"+alias+"?db=3")
	stop := StartStorage()
	require.False(t, StorageAvailable())
	require.ErrorIs(t, Save(ctx, replayFixture()), ErrStorage)
	stop()
	t.Setenv("REPLAY_REDIS_CONN_STRING", "unix://"+archiveSocket)
	t.Setenv("REPLAY_SNAPSHOT_MAX_COUNT", "1")
	stop = StartStorage()
	require.True(t, StorageAvailable())
	snap := replayFixture()
	require.NoError(t, Save(ctx, snap))
	require.ErrorIs(t, Save(ctx, replayFixture()), ErrCapacity)
	require.Zero(t, primary.DBSize(ctx).Val())
	stop()
	t.Cleanup(StartStorage())
	reopened, err := Load(ctx, snap.ID)
	require.NoError(t, err)
	require.Equal(t, snap.ID, reopened.ID)
	report := Run{ID: "test", Status: "running", CreatedAt: time.Now().Unix()}
	require.NoError(t, report.persist(ctx, "start"))
	report.finish(ctx)
	stored, err := GetRun(ctx, report.ID)
	require.NoError(t, err)
	require.Equal(t, "failed", stored.Status)
	archive := StorageClient()
	require.NoError(t, archive.ConfigSet(ctx, "maxmemory", "1").Err())
	require.ErrorIs(t, Save(ctx, snap), ErrStorage)
	require.NoError(t, primary.Set(ctx, "business", "ok", time.Minute).Err())
	require.NotContains(t, primary.Info(ctx, "errorstats").Val(), "errorstat_OOM")
	require.Contains(t, archive.Info(ctx, "errorstats").Val(), "errorstat_OOM")
	require.EqualValues(t, 1, primary.DBSize(ctx).Val())
	require.NoError(t, archive.ConfigSet(ctx, "maxmemory", "64mb").Err())
	require.NoError(t, Save(ctx, snap))
}

func TestReplayTwoRedisConcurrentAccounting(t *testing.T) {
	primary := usePrimary(t, isolatedRedis(t))
	t.Setenv("REPLAY_REDIS_CONN_STRING", "unix://"+isolatedRedis(t))
	t.Setenv("REPLAY_SNAPSHOT_MAX_COUNT", "4")
	t.Cleanup(StartStorage())
	client := StorageClient()
	ctx := t.Context()
	require.True(t, StorageAvailable())
	var workers sync.WaitGroup
	writes := make(chan error, 12)
	for range cap(writes) {
		workers.Go(func() { writes <- Save(ctx, replayFixture()) })
	}
	workers.Wait()
	close(writes)
	saved := 0
	for err := range writes {
		if err == nil {
			saved++
			continue
		}
		require.ErrorIs(t, err, ErrCapacity)
	}
	require.Equal(t, 4, saved)
	records, err := List(ctx, 100)
	require.NoError(t, err)
	require.Len(t, records, 4)
	loaded, err := Load(ctx, records[0].ID)
	require.NoError(t, err)
	require.NoError(t, Save(ctx, loaded))
	require.EqualValues(t, 4, client.ZCard(ctx, indexKey).Val())
	require.NoError(t, client.Del(ctx, prefix+"snapshot:"+loaded.ID).Err())
	state := storage.Load()
	require.NoError(t, state.snapshots.apply(ctx, client, recordWrite{action: "clean"}))
	require.Zero(t, client.Exists(ctx, prefix+"meta:"+loaded.ID).Val())
	require.NoError(t, Save(ctx, replayFixture()))
	checkSnapshotLengths(t, client)
	require.Zero(t, primary.DBSize(ctx).Val())
}

func checkSnapshotLengths(t *testing.T, client *redis.Client) {
	t.Helper()
	ctx := t.Context()
	items, err := List(ctx, 100)
	require.NoError(t, err)
	require.Len(t, items, 4)
	var used int64
	for _, item := range items {
		for _, kind := range []string{"snapshot:", "meta:"} {
			length, err := client.StrLen(ctx, prefix+kind+item.ID).Result()
			require.NoError(t, err)
			require.Positive(t, length)
			used += length
		}
	}
	require.Equal(t, strconv.FormatInt(used, 10), client.HGet(ctx, indexKey+":sizes", "@bytes").Val())
}

func TestReplayTwoRedisExpiryAndCancellation(t *testing.T) {
	primary := usePrimary(t, isolatedRedis(t))
	t.Setenv("REPLAY_REDIS_CONN_STRING", "unix://"+isolatedRedis(t))
	t.Setenv("REPLAY_SNAPSHOT_MAX_COUNT", "1")
	t.Cleanup(StartStorage())
	ctx := t.Context()
	state := storage.Load()
	snap := replayFixture()
	snap.CreatedAt = time.Now().Add(-retention + 2*time.Second).Unix()
	require.NoError(t, Save(ctx, snap))
	require.ErrorIs(t, Save(ctx, replayFixture()), ErrCapacity)
	require.Eventually(t, func() bool {
		return state.client.Exists(ctx, prefix+"snapshot:"+snap.ID).Val() == 0
	}, 4*time.Second, 50*time.Millisecond)
	require.NoError(t, state.snapshots.apply(ctx, state.client, recordWrite{action: "clean"}))
	require.NoError(t, Save(ctx, replayFixture()))
	before := gatewaypolicy.Get()
	t.Cleanup(func() { gatewaypolicy.Publish(before) })
	policy := before
	policy.ShadowQuota = 10
	gatewaypolicy.Publish(policy)
	run := Run{ID: "remote", Status: "running", CreatedAt: time.Now().Unix(), RunRequest: RunRequest{Mode: "live", MaxQuota: 10, ChannelIDs: []int{1}}}
	require.NoError(t, run.persist(ctx, "start"))
	require.NoError(t, run.reserve(ctx, 2))
	require.NoError(t, run.save(ctx))
	// The cancelling manager has no process-local worker handle.
	stopping, err := Stop(ctx, run.ID)
	require.NoError(t, err)
	require.Equal(t, "cancelling", stopping.Status)
	require.Equal(t, "1", primary.Get(ctx, prefix+"cancel:"+run.ID).Val())
	host := &reserveHost{}
	require.False(t, run.probe(ctx, host, replayFixture(), false))
	require.Zero(t, host.sent)
	run.finish(ctx)
	report, err := GetRun(ctx, run.ID)
	require.NoError(t, err)
	require.Equal(t, "cancelled", report.Status)
	require.Equal(t, 2, report.ReservedQuota)
	require.Equal(t, "0", state.client.HGet(ctx, prefix+"run:index:sizes", "@reserved").Val())
}
