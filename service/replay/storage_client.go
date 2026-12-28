package replay

import (
	"context"
	"errors"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/186526/new-api/common"
	appmetrics "github.com/186526/new-api/pkg/metrics"
	"github.com/go-redis/redis/v8"
)

var ErrStorage = errors.New("replay storage unavailable")
var ErrCapacity = errors.New("replay storage full")
var storage atomic.Pointer[storageState]

type storageState struct {
	client      *redis.Client
	ready       atomic.Bool
	snapshots   capacity
	reports     capacity
	legacyUntil time.Time
	local       bool
}

func localOnly() bool {
	if state := storage.Load(); state != nil {
		return state.local
	}
	return common.ServerRole == common.ServerRoleAll && shared() == nil
}

func StorageAvailable() bool {
	if state := storage.Load(); state != nil {
		return state.local || state.ready.Load()
	}
	return localOnly()
}

func StorageClient() *redis.Client {
	if state := storage.Load(); state != nil {
		return state.client
	}
	return nil
}

func legacyClient() *redis.Client {
	if state := storage.Load(); state != nil && time.Now().Before(state.legacyUntil) {
		return shared()
	}
	return nil
}

func StartStorage() func() {
	address := os.Getenv("REPLAY_REDIS_CONN_STRING")
	state := &storageState{
		snapshots: newCapacity("snapshot", 32<<20, 4096),
		reports:   newCapacity("report", 8<<20, 1024),
		local:     address == "" && shared() == nil && common.ServerRole == common.ServerRoleAll,
	}
	state.legacyUntil, _ = time.Parse(time.RFC3339, os.Getenv("REPLAY_REDIS_LEGACY_READ_UNTIL"))
	if address != "" {
		state.client = replayClient(address, shared())
	}
	storage.Store(state)
	if state.client == nil {
		if !state.local {
			appmetrics.ObserveReplay("failure", "storage_config")
		}
		return func() { storage.CompareAndSwap(state, nil) }
	}
	ctx, cancel := context.WithCancel(context.Background())
	state.check(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				state.check(ctx)
			}
		}
	}()
	return func() {
		cancel()
		<-done
		storage.CompareAndSwap(state, nil)
		if err := state.client.Close(); err != nil {
			appmetrics.ObserveReplay("failure", "storage_close")
		}
	}
}

func replayClient(address string, primary *redis.Client) *redis.Client {
	options, err := redis.ParseURL(address)
	if err != nil || primary == nil && common.ServerRole != common.ServerRoleAll {
		return nil
	}
	if primary != nil && strings.EqualFold(primary.Options().Addr, options.Addr) {
		return nil
	}
	options.PoolSize, options.MinIdleConns, options.MaxRetries = 4, 0, -1
	options.PoolTimeout = 50 * time.Millisecond
	options.DialTimeout, options.ReadTimeout, options.WriteTimeout = time.Second, time.Second, time.Second
	options.MaxConnAge = 5 * time.Minute
	options.OnConnect = func(ctx context.Context, conn *redis.Conn) error {
		current := serverIdentity(conn.Info(ctx, "server"))
		if current == "" {
			return ErrStorage
		}
		if primary != nil {
			other := serverIdentity(primary.Info(ctx, "server"))
			if other == "" || current == other {
				return ErrStorage
			}
		}
		return nil
	}
	return redis.NewClient(options)
}

func serverIdentity(info *redis.StringCmd) string {
	raw, err := info.Result()
	if err != nil {
		return ""
	}
	for line := range strings.SplitSeq(raw, "\n") {
		if value, found := strings.CutPrefix(line, "run_id:"); found {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func (state *storageState) fitsArchive(info string) bool {
	var ceiling int64
	var policy string
	for line := range strings.SplitSeq(info, "\n") {
		name, value, _ := strings.Cut(strings.TrimSpace(line), ":")
		switch name {
		case "maxmemory":
			var err error
			ceiling, err = strconv.ParseInt(value, 10, 64)
			if err != nil {
				return false
			}
		case "maxmemory_policy":
			policy = value
		}
	}
	if policy != "noeviction" || ceiling <= 0 {
		return false
	}
	for _, limit := range []capacity{state.snapshots, state.reports} {
		if limit.bytes < 0 || limit.bytes >= ceiling {
			return false
		}
		ceiling -= limit.bytes
	}
	return int64(exactCapacity()) < ceiling
}

func (state *storageState) check(parent context.Context) {
	ctx, cancel := context.WithTimeout(parent, time.Second)
	defer cancel()
	memory, err := state.client.Info(ctx, "memory").Result()
	if err != nil {
		state.ready.Store(false)
		appmetrics.ObserveReplay("failure", "storage_check")
		return
	}
	if !state.fitsArchive(memory) {
		state.ready.Store(false)
		appmetrics.ObserveReplay("failure", "storage_config")
		return
	}
	state.ready.Store(true)
	if common.RunsAdmin() {
		for _, limit := range []capacity{state.snapshots, state.reports} {
			if err := limit.apply(ctx, state.client, recordWrite{action: "clean"}); err != nil {
				appmetrics.ObserveReplay("failure", "capacity_check")
			}
		}
	}
}
