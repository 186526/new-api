package replay

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/setting/gatewaypolicy"
	"github.com/alicebob/miniredis/v2/server"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/require"
)

func TestGatewayReplayRejectsUnsafeStorage(t *testing.T) {
	for _, mode := range []string{"missing", "invalid", "same", "alias", "unknown"} {
		t.Run(mode, func(t *testing.T) {
			primary := usePrimary(t, redisFixture(t, "primary").Addr())
			var url string
			switch mode {
			case "invalid":
				url = "invalid"
			case "same":
				url = "redis://" + primary.Options().Addr + "/3"
			case "alias":
				url = "redis://" + redisFixture(t, "primary").Addr()
			case "unknown":
				url = "redis://" + redisFixture(t, "").Addr()
			}
			t.Setenv("REPLAY_REDIS_CONN_STRING", url)
			t.Cleanup(StartStorage())
			require.False(t, StorageAvailable())
			require.ErrorIs(t, Save(t.Context(), replayFixture()), ErrStorage)
			require.Zero(t, primary.DBSize(t.Context()).Val())
		})
	}
}

func TestGatewayReplaySplitWithoutRedis(t *testing.T) {
	before := common.ServerRole
	t.Cleanup(func() { common.ServerRole = before })
	t.Setenv("REPLAY_REDIS_CONN_STRING", "")
	for _, role := range []string{common.ServerRoleAdmin, common.ServerRoleProxy} {
		common.ServerRole = role
		stop := StartStorage()
		require.False(t, StorageAvailable())
		require.ErrorIs(t, Save(t.Context(), replayFixture()), ErrStorage)
		stop()
	}
}

func TestGatewayReplayCapturePaused(t *testing.T) {
	useStorage(t)
	ctx := t.Context()
	snap := replayFixture()
	require.NoError(t, Save(ctx, snap))
	policy := gatewaypolicy.Get()
	t.Cleanup(func() { gatewaypolicy.Publish(policy) })
	paused, allow := policy, false
	paused.ReplayCapture = &allow
	gatewaypolicy.Publish(paused)
	require.ErrorIs(t, Save(ctx, replayFixture()), ErrDisabled)
	loaded, err := Load(ctx, snap.ID)
	require.NoError(t, err)
	require.Equal(t, snap.ID, loaded.ID)
	records, err := List(ctx, 50)
	require.NoError(t, err)
	require.Len(t, records, 1)
}

func TestGatewayReplayCapacityConcurrent(t *testing.T) {
	t.Setenv("REPLAY_SNAPSHOT_MAX_COUNT", "4")
	primary, _ := useStorage(t)
	ctx := t.Context()
	results := make(chan error, 16)
	var workers sync.WaitGroup
	for range cap(results) {
		workers.Go(func() { results <- Save(ctx, replayFixture()) })
	}
	workers.Wait()
	close(results)
	saved := 0
	for err := range results {
		if err == nil {
			saved++
		} else {
			require.ErrorIs(t, err, ErrCapacity)
		}
	}
	require.Equal(t, 4, saved)
	items, err := List(ctx, 100)
	require.NoError(t, err)
	require.Len(t, items, 4)
	require.Zero(t, primary.DBSize(ctx).Val())
	require.EqualValues(t, 7, StorageClient().HLen(ctx, indexKey+":sizes").Val())
	require.Equal(t, StorageClient().HGet(ctx, indexKey+":sizes", "@bytes").Val(), StorageClient().HGet(ctx, indexKey+":sizes", "@total").Val())
}

func TestGatewayReplayCapacityDelta(t *testing.T) {
	useStorage(t)
	ctx := t.Context()
	client := StorageClient()
	limit := newCapacity("snapshot", 12, 1)
	write := recordWrite{action: "snapshot", id: "repeat", created: time.Now().Unix(), data: []byte("12345"), summary: []byte("1234")}
	require.NoError(t, limit.apply(ctx, client, write))
	require.NoError(t, limit.apply(ctx, client, write))
	write.data = []byte("12345678")
	require.NoError(t, limit.apply(ctx, client, write))
	write.data = []byte("123456789")
	require.ErrorIs(t, limit.apply(ctx, client, write), ErrCapacity)
	require.Equal(t, "12345678", client.Get(ctx, prefix+"snapshot:repeat").Val())
	require.Equal(t, "12", client.HGet(ctx, indexKey+":sizes", "@bytes").Val())
	write.data = []byte("1")
	require.NoError(t, limit.apply(ctx, client, write))
	require.Equal(t, "5", client.HGet(ctx, indexKey+":sizes", "@bytes").Val())
	require.NoError(t, client.HDel(ctx, indexKey+":sizes", "@bytes").Err())
	require.ErrorIs(t, limit.apply(ctx, client, write), ErrStorage)
	require.Equal(t, "1", client.Get(ctx, prefix+"snapshot:repeat").Val())
	require.NoError(t, limit.apply(ctx, client, recordWrite{action: "clean"}))
	require.Equal(t, "5", client.HGet(ctx, indexKey+":sizes", "@bytes").Val())
	require.NoError(t, limit.apply(ctx, client, write))
}

func TestGatewayReplayUpdateCannotRenew(t *testing.T) {
	_, instance := useStorage(t)
	snap := replayFixture()
	snap.CreatedAt = time.Now().Add(-retention + time.Minute).Unix()
	ctx := t.Context()
	require.NoError(t, Save(ctx, snap))
	snap.CreatedAt = time.Now().Unix()
	require.NoError(t, Save(ctx, snap))
	require.LessOrEqual(t, instance.TTL(prefix+"snapshot:"+snap.ID), time.Minute)
	require.LessOrEqual(t, instance.TTL(prefix+"meta:"+snap.ID), time.Minute)
	require.NoError(t, StorageClient().Del(ctx, prefix+"snapshot:"+snap.ID).Err())
	items, err := List(ctx, 10)
	require.NoError(t, err)
	require.Empty(t, items)
	require.ErrorIs(t, Save(ctx, snap), ErrStorage)
}

func TestGatewayReplayCapacityExpiry(t *testing.T) {
	useStorage(t)
	ctx := t.Context()
	client := StorageClient()
	limit := storage.Load().snapshots
	for index := range 35 {
		snap := replayFixture()
		snap.ID = strconv.Itoa(index)
		require.NoError(t, Save(ctx, snap))
		require.NoError(t, client.Del(ctx, prefix+"snapshot:"+snap.ID, prefix+"meta:"+snap.ID).Err())
		require.NoError(t, client.ZAdd(ctx, indexKey, &redis.Z{Member: snap.ID, Score: 0}).Err())
	}
	require.NoError(t, limit.apply(ctx, client, recordWrite{action: "clean"}))
	require.EqualValues(t, 3, client.ZCard(ctx, indexKey).Val())
	require.NoError(t, limit.apply(ctx, client, recordWrite{action: "clean"}))
	require.EqualValues(t, 0, client.ZCard(ctx, indexKey).Val())
	require.Equal(t, "0", client.HGet(ctx, indexKey+":sizes", "@bytes").Val())
	require.NoError(t, Save(ctx, replayFixture()))
}

func TestGatewayReplayAuditMissingBody(t *testing.T) {
	primary, _ := useStorage(t)
	ctx := t.Context()
	client := StorageClient()
	for index := range 35 {
		snapshot := replayFixture()
		snapshot.ID = strconv.Itoa(index)
		snapshot.CreatedAt = time.Now().Unix() - 100 + int64(index)
		require.NoError(t, Save(ctx, snapshot))
	}
	require.NoError(t, client.Del(ctx, prefix+"snapshot:34").Err())
	limit := storage.Load().snapshots
	for range 12 {
		require.NoError(t, limit.apply(ctx, client, recordWrite{action: "clean"}))
	}
	require.EqualValues(t, 34, client.ZCard(ctx, indexKey).Val())
	require.Zero(t, client.Exists(ctx, prefix+"meta:34").Val())
	require.False(t, client.HExists(ctx, indexKey+":sizes", "34").Val())
	require.NoError(t, Save(ctx, replayFixture()))
	require.Zero(t, primary.DBSize(ctx).Val())
}

func TestGatewayReplayRepairPreservesValidIDs(t *testing.T) {
	useStorage(t)
	ctx := t.Context()
	client := StorageClient()
	for _, id := range []string{"cursor", "offset"} {
		snapshot := replayFixture()
		snapshot.ID = id
		require.NoError(t, Save(ctx, snapshot))
	}
	require.NoError(t, client.HDel(ctx, indexKey+":sizes", "@bytes").Err())
	require.NoError(t, storage.Load().snapshots.apply(ctx, client, recordWrite{action: "clean"}))
	require.NoError(t, Save(ctx, replayFixture()))
	require.EqualValues(t, 6, client.HLen(ctx, indexKey+":sizes").Val())
	require.True(t, client.HExists(ctx, indexKey+":sizes", "cursor").Val())
	require.True(t, client.HExists(ctx, indexKey+":sizes", "offset").Val())
}

func TestGatewayReplayDetectsPositiveCounterDrift(t *testing.T) {
	useStorage(t)
	ctx := t.Context()
	client := StorageClient()
	limit := newCapacity("snapshot", 12, 10)
	write := recordWrite{action: "snapshot", id: "first", created: time.Now().Unix(), data: []byte("123456"), summary: []byte("1234")}
	require.NoError(t, limit.apply(ctx, client, write))
	require.NoError(t, client.HSet(ctx, indexKey+":sizes", "@bytes", 1).Err())
	write.id = "next"
	require.ErrorIs(t, limit.apply(ctx, client, write), ErrStorage)
	require.NoError(t, limit.apply(ctx, client, recordWrite{action: "clean"}))
	require.Equal(t, "10", client.HGet(ctx, indexKey+":sizes", "@bytes").Val())
	require.ErrorIs(t, limit.apply(ctx, client, write), ErrCapacity)
	require.Zero(t, client.Exists(ctx, prefix+"snapshot:next").Val())
}

func TestGatewayReplayRecoverOrphanedRun(t *testing.T) {
	useStorage(t)
	ctx := t.Context()
	client := StorageClient()
	limit := storage.Load().reports
	require.NoError(t, client.ZAdd(ctx, limit.index+":active", &redis.Z{Member: "stale", Score: 1}).Err())
	require.NoError(t, limit.apply(ctx, client, recordWrite{action: "clean"}))
	require.Zero(t, client.ZCard(ctx, limit.index+":active").Val())
	run := Run{ID: "next", CreatedAt: time.Now().Unix(), Status: "running"}
	require.NoError(t, run.persist(ctx, "start"))
}

func TestGatewayReplayReportCapacity(t *testing.T) {
	t.Setenv("REPLAY_REPORT_MAX_BYTES", strconv.Itoa(MaxSnapshotBytes))
	useStorage(t)
	ctx := t.Context()
	client := StorageClient()
	run := Run{ID: "first", Status: "running", CreatedAt: time.Now().Add(-time.Hour).Unix()}
	require.NoError(t, run.persist(ctx, "start"))
	key := prefix + "run:" + run.ID
	usage := prefix + "run:index:sizes"
	require.LessOrEqual(t, client.PTTL(ctx, key).Val(), retention-time.Hour)
	reserved, err := client.HGet(ctx, usage, "@reserved").Int64()
	require.NoError(t, err)
	require.EqualValues(t, MaxSnapshotBytes, reserved+client.StrLen(ctx, key).Val())
	second := Run{ID: "other", Status: "running", CreatedAt: time.Now().Unix()}
	require.ErrorIs(t, second.persist(ctx, "start"), ErrCapacity)
	run.Results = []Result{{Model: string(make([]byte, MaxSnapshotBytes))}}
	run.finish(ctx)
	stored, err := GetRun(ctx, run.ID)
	require.NoError(t, err)
	require.Equal(t, "failed", stored.Status)
	require.Equal(t, "report_too_large", stored.Error)
	require.Equal(t, "0", client.HGet(ctx, usage, "@reserved").Val())
	require.LessOrEqual(t, client.PTTL(ctx, key).Val(), retention-time.Hour)
	require.ErrorIs(t, run.save(ctx), ErrStorage)
}

func TestGatewayReplayAbandonedReport(t *testing.T) {
	useStorage(t)
	ctx := t.Context()
	run := Run{ID: "crash", Status: "running", CreatedAt: time.Now().Add(-jobTimeout - time.Minute).Unix()}
	require.NoError(t, run.persist(ctx, "start"))
	client := StorageClient()
	require.NoError(t, storage.Load().reports.apply(ctx, client, recordWrite{action: "clean"}))
	require.Equal(t, "0", client.HGet(ctx, prefix+"run:index:sizes", "@reserved").Val())
	failed, err := GetRun(ctx, run.ID)
	require.NoError(t, err)
	require.Equal(t, "timeout", failed.Error)
	var persisted Run
	require.NoError(t, jobs.read(ctx, prefix+"run:"+run.ID, run.ID, &persisted))
	require.Equal(t, "failed", persisted.Status)
	require.Equal(t, "timeout", persisted.Error)
	require.ErrorIs(t, run.save(ctx), ErrStorage)
}

func TestGatewayReplayLegacyReadOnly(t *testing.T) {
	t.Setenv("REPLAY_REDIS_LEGACY_READ_UNTIL", time.Now().Add(time.Hour).Format(time.RFC3339))
	primary, _ := useStorage(t)
	ctx := t.Context()
	snap := replayFixture()
	snap.CreatedAt = time.Now().Unix() - 1
	key := prefix + "snapshot:" + snap.ID
	sanitized, err := prepare(snap)
	require.NoError(t, err)
	body, err := seal(key, sanitized)
	require.NoError(t, err)
	metaKey := prefix + "meta:" + snap.ID
	sanitized.Input, sanitized.Attempts = nil, nil
	summary, err := seal(metaKey, sanitized)
	require.NoError(t, err)
	require.NoError(t, primary.Set(ctx, key, body, time.Minute).Err())
	require.NoError(t, primary.Set(ctx, metaKey, summary, time.Minute).Err())
	require.NoError(t, primary.ZAdd(ctx, indexKey, &redis.Z{Member: snap.ID, Score: float64(snap.CreatedAt)}).Err())
	loaded, err := Load(ctx, snap.ID)
	require.NoError(t, err)
	require.Equal(t, snap.ID, loaded.ID)
	require.Zero(t, StorageClient().Exists(ctx, key).Val())
	newer := replayFixture()
	require.NoError(t, Save(ctx, newer))
	list, err := List(ctx, 2)
	require.NoError(t, err)
	require.Len(t, list, 2)
	require.Equal(t, newer.ID, list[0].ID)
	require.Equal(t, snap.ID, list[1].ID)
	require.LessOrEqual(t, primary.PTTL(ctx, key).Val(), time.Minute)
	require.NoError(t, Save(ctx, snap))
	list, err = List(ctx, 3)
	require.NoError(t, err)
	require.Len(t, list, 2)
	require.EqualValues(t, 3, primary.DBSize(ctx).Val())
}

func TestGatewayReplayStopWithReportOutage(t *testing.T) {
	primary, instance := useStorage(t)
	ctx := t.Context()
	run := Run{ID: "stop", CreatedAt: time.Now().Unix(), Status: "running"}
	require.NoError(t, run.persist(ctx, "start"))
	instance.Close()
	stopping, err := Stop(ctx, run.ID)
	require.NoError(t, err)
	require.Equal(t, "cancelling", stopping.Status)
	require.Equal(t, "1", primary.Get(ctx, prefix+"cancel:"+run.ID).Val())
}

func TestGatewayReplayCancelledWrite(t *testing.T) {
	primary, _ := useStorage(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, Save(ctx, replayFixture()), context.Canceled)
	require.Zero(t, primary.DBSize(t.Context()).Val())
	require.Zero(t, StorageClient().DBSize(t.Context()).Val())
}

func TestGatewayReplayTimedOutWrite(t *testing.T) {
	primary, instance := useStorage(t)
	instance.Server().SetPreHook(func(peer *server.Peer, cmd string, args ...string) bool {
		if strings.EqualFold(cmd, "info") {
			peer.WriteBulk("# Server\r\nrun_id:replay\r\n")
			return true
		}
		return strings.EqualFold(cmd, "evalsha")
	})
	snap := replayFixture()
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	require.Error(t, Save(ctx, snap))
	require.False(t, instance.Exists(prefix+"snapshot:"+snap.ID))
	_, cached := snapshots.get(snap.ID)
	require.False(t, cached)
	require.Zero(t, primary.DBSize(t.Context()).Val())
}

type reserveHost struct {
	replayTestHost
	sent int
}

func (host *reserveHost) Probe(_ context.Context, probe Probe, result *Result) {
	if err := probe.Reserve(3); err != nil {
		if errors.Is(err, context.Canceled) {
			result.Error = "cancelled"
			return
		}
		result.Error = "budget_exceeded"
		return
	}
	host.sent++
}

func TestGatewayReplayMissingRunStopsPaidTraffic(t *testing.T) {
	primary, _ := useStorage(t)
	before := gatewaypolicy.Get()
	t.Cleanup(func() { gatewaypolicy.Publish(before) })
	policy := before
	policy.ShadowQuota = 10
	gatewaypolicy.Publish(policy)
	ctx := t.Context()
	run := Run{ID: "pay", Status: "running", CreatedAt: time.Now().Unix(), RunRequest: RunRequest{MaxQuota: 10, ChannelIDs: []int{1, 2}}}
	require.NoError(t, run.persist(ctx, "start"))
	require.NoError(t, StorageClient().Del(ctx, prefix+"run:"+run.ID).Err())
	host := &reserveHost{}
	require.False(t, run.probe(ctx, host, replayFixture(), false))
	require.Zero(t, host.sent)
	require.Equal(t, "storage_failed", run.Error)
	require.EqualValues(t, 3, run.ReservedQuota)
	require.EqualValues(t, 1, primary.DBSize(ctx).Val())
}
