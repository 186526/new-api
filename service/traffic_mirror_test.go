package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/internal/replaytest"
	"github.com/186526/new-api/relaykit/relayconvert/convmeta"
	"github.com/186526/new-api/service/replay"
	"github.com/186526/new-api/setting/gatewaypolicy"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestTrafficStableCohorts(t *testing.T) {
	param, rule := trafficRoute(t)
	policy := gatewaypolicy.Defaults()
	for _, percent := range []int{0, 37, 100} {
		rule.Percent = percent
		policy.Experiments = []gatewaypolicy.TrafficExperiment{rule}
		gatewaypolicy.Publish(policy)
		selected := 0
		for index := range 1000 {
			param.Ctx.Set("gateway_scoped_session", fmt.Sprint(index))
			target := assignedCanary(param, "vip")
			require.Equal(t, target, assignedCanary(param, "vip"))
			if target == rule.ChannelID {
				selected++
			}
		}
		if percent == 37 {
			require.InDelta(t, 370, selected, 70)
		} else {
			require.Equal(t, percent*10, selected)
		}
	}
	require.Zero(t, assignedCanary(param, "other"))
	param.Ctx.Set("id", 2)
	require.Zero(t, assignedCanary(param, "vip"))
	param.Ctx.Set("id", rule.UserID)
	param.Ctx.Set("token_id", 20)
	require.Zero(t, assignedCanary(param, "vip"))
	param.Ctx.Set("token_id", rule.TokenID)
	param.ModelName = "other"
	require.Zero(t, assignedCanary(param, "vip"))
	param.ModelName = rule.Model
	policy.Enabled = false
	gatewaypolicy.Publish(policy)
	require.Zero(t, assignedCanary(param, "vip"))
}

func TestTrafficMirrorUnsafeInput(t *testing.T) {
	bodies := []string{
		`{"tools":[{"type":"mcp"}]}`,
		`{"store":true}`, `{"background":true}`, `{"previous_response_id":"ref"}`,
		`{"messages":[{"role":"tool"}]}`, `{"messages":[{"content":[{"type":"tool_use"}]}]}`,
		`{"contents":[{"parts":[{"functionCall":{}}]}]}`, `{"input":"text"}`,
		`{"store":false,"input":[{"type":"function_call_output"}]}`,
	}
	for _, input := range bodies {
		require.False(t, mirrorSafeRequest("/v1/responses", []byte(input)), input)
		if input != `{"input":"text"}` {
			require.False(t, mirrorSafeRequest("/v1/messages", []byte(input)), input)
		}
	}
	require.True(t, mirrorSafeRequest("/v1/responses", []byte(`{"store":false,"input":"text"}`)))
}

func TestTrafficQueueDropsExcessWork(t *testing.T) {
	queue := trafficQueue{kind: "mirror", pending: make(chan func(context.Context), 1)}
	started := make(chan struct{}, 2)
	release := make(chan struct{})
	work := func(ctx context.Context) {
		started <- struct{}{}
		select {
		case <-ctx.Done():
		case <-release:
		}
	}
	for range 2 {
		queue.enqueue(work)
		select {
		case <-started:
		case <-time.After(time.Second):
			t.Fatal("worker did not start")
		}
	}
	completed := make(chan struct{}, 2)
	queue.enqueue(func(ctx context.Context) { completed <- struct{}{} })
	queue.enqueue(func(ctx context.Context) { completed <- struct{}{} })
	close(release)
	waitTraffic(t, &queue)
	require.Len(t, completed, 1)
}

func waitTraffic(t *testing.T, queue *trafficQueue) {
	t.Helper()
	require.Eventually(t, func() bool {
		queue.mu.Lock()
		defer queue.mu.Unlock()
		return queue.workers == 0
	}, 3*time.Second, 5*time.Millisecond)
}

func trafficStorage(t *testing.T) *miniredis.Miniredis {
	t.Helper()
	primary, _, store, _ := useIndependentAuthSessionRedis(t)
	for _, instance := range []*miniredis.Miniredis{primary, store} {
		identity := instance.Addr()
		replaytest.SetArchiveInfo(instance, identity)
	}
	t.Setenv("REPLAY_REDIS_CONN_STRING", "redis://"+store.Addr())
	t.Cleanup(replay.StartStorage())
	require.True(t, replay.StorageAvailable())
	return primary
}

type trafficHost struct {
	calls    int
	received string
}

func (*trafficHost) Options(context.Context, int) *convmeta.Options           { return &convmeta.Options{} }
func (*trafficHost) Project(context.Context, *replay.Result, json.RawMessage) {}
func (host *trafficHost) Probe(ctx context.Context, probe replay.Probe, result *replay.Result) {
	if probe.Reserve(4) != nil {
		result.Error = "budget_exceeded"
		return
	}
	host.calls++
	host.received = string(probe.Snapshot.Input)
	result.ProjectedQuota = common.GetPointer(3)
	result.OutputTokens = common.GetPointer(8)
	result.Status = 200
}

func TestTrafficMirrorUsesSharedBudgetAndIndependentStatistics(t *testing.T) {
	param, rule := trafficRoute(t)
	primary := trafficStorage(t)
	previous := gatewaypolicy.Get()
	t.Cleanup(func() { gatewaypolicy.Publish(previous) })
	rule.Mode = "mirror"
	policy := gatewaypolicy.Defaults()
	policy.ShadowQuota = 8
	policy.CacheDiff = false
	policy.SamplePercent = 0
	policy.Experiments = []gatewaypolicy.TrafficExperiment{rule}
	gatewaypolicy.Publish(policy)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Set("id", rule.UserID)
	ctx.Set("token_id", rule.TokenID)
	body := fmt.Sprintf(`{"model":%q,"messages":[{"role":"user","content":"private"}],"max_tokens":3}`, param.ModelName)
	ctx.Request = httptest.NewRequest("POST", "/v1/messages", strings.NewReader(body))
	ctx.Request.Header.Set("X-Session-Id", "conversation")
	t.Cleanup(func() { common.CleanupBodyStorage(ctx) })
	finish := BeginGatewayObservation(ctx, false)
	info := observeAttempt(t, ctx, "provider", body)
	info.UsingGroup = rule.Group
	info.OriginModelName = rule.Model
	info.StartTime = time.Now().Add(-time.Second)
	observation(ctx).snapshot.ResolvedModel = rule.Model
	recordTrafficQuota(ctx, info, 15)
	CompleteGatewayRequest(ctx, info, true)
	host := &trafficHost{}
	MirrorGatewayRequest(ctx, host)
	finish()
	waitTraffic(t, &mirrorQueue)
	require.Equal(t, 1, host.calls)
	require.NotContains(t, host.received, "private")
	require.Len(t, primary.Keys(), 1)
	require.Contains(t, primary.Keys()[0], ":budget:")
	rows := TrafficReports(t.Context())
	require.Len(t, rows, 1)
	report := rows[0]
	require.True(t, report.Available)
	require.NotEmpty(t, report.LastRunID)
	require.EqualValues(t, 1, report.Baseline.Successes)
	require.EqualValues(t, 15, report.Baseline.Quota)
	require.EqualValues(t, 3, report.Candidate.Quota)
	require.EqualValues(t, 8, report.Candidate.Output)
	require.EqualValues(t, 1, report.Candidate.Successes)
	rule.Percent = 10
	policy.Experiments = []gatewaypolicy.TrafficExperiment{rule}
	gatewaypolicy.Publish(policy)
	require.EqualValues(t, 1, TrafficReports(t.Context())[0].Candidate.Requests)
	rule.Version = "v2"
	policy.Experiments = []gatewaypolicy.TrafficExperiment{rule}
	gatewaypolicy.Publish(policy)
	require.Zero(t, TrafficReports(t.Context())[0].Candidate.Requests)
}
