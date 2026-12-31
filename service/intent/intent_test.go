package intent

import (
	"context"
	"encoding/json"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/186526/new-api/common"
	"github.com/alicebob/miniredis/v2"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestJudgementOnlyOnce(t *testing.T) {
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	defer client.Close()
	for _, store := range []*redis.Client{nil, client} {
		key := common.GetUUID()
		var calls atomic.Int32
		var group sync.WaitGroup
		for range 14 {
			group.Go(func() {
				result := decide(context.Background(), store, key, func() decision { calls.Add(1); return decision{Simple: true} })
				if !result.Simple {
					t.Error("lost decision")
				}
			})
		}
		group.Wait()
		require.Equal(t, int32(1), calls.Load())
	}
}
func TestOnlyRemoveCompletedIrrelevantTools(t *testing.T) {
	raw := []byte(`{"model":"coding-auto","messages":[{"role":"assistant","content":[{"type":"tool_use","id":"x","input":{"path":"abc"}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"x","content":"old"}]},{"role":"assistant","content":"ok"},{"role":"user","content":"next"}]}`)
	plan := inspect(raw)
	require.Len(t, plan.tools, 1)
	output := plan.prune(raw, []string{plan.tools[0].digest})
	require.True(t, json.Valid(output))
	require.Len(t, gjson.GetBytes(output, "messages").Array(), 2)
	require.Equal(t, "next", gjson.GetBytes(output, "messages.1.content").String())
	require.Equal(t, raw, plan.prune(raw, []string{"unknown"}))
}
func TestReadDecision(t *testing.T) {
	for _, body := range []string{`{"answers":{"route":{"choice":"simple"}}}`, `{"answers":{"route":{"probabilities":{"simple":0.96,"complex":0.04}}}}`} {
		require.Equal(t, "simple", choice(gjson.Get(body, "answers.route"), "simple", "complex"))
	}
}

func TestUncertainDecisionsKeepToolsAndUseStrongModel(t *testing.T) {
	for _, response := range []string{
		`{"choice":"remove","probability":0.4}`,
		`{"label":"remove","confidence":1.3}`,
		`{"choice":"remove","probabilities":{"keep":0.7,"remove":0.3}}`,
		`{"choice":"remove","scores":{"keep":0.6,"remove":0.4}}`,
	} {
		require.NotEqual(t, "remove", choice(gjson.Parse(response), "remove", "keep"))
	}
}

func TestSignedToolHistoryIsIneligible(t *testing.T) {
	for _, raw := range []string{
		`{"input":[{"type":"reasoning","encrypted_content":"keep"},{"type":"function_call","call_id":"a"},{"type":"function_call_output","call_id":"a"},{"role":"assistant","content":"ok"},{"role":"user","content":"next"}]}`,
		`{"contents":[{"role":"model","parts":[{"thought_signature":"keep","functionCall":{"id":"a"}}]},{"parts":[{"functionResponse":{"id":"a"}}]},{"role":"model"},{"role":"user"}]}`,
		`{"messages":[{"role":"assistant","tool_calls":[{"type":"function","id":"a","extra_content":{"google":{"thought_signature":"keep"}}}]},{"role":"tool","tool_call_id":"a"},{"role":"assistant"},{"role":"user"}]}`,
	} {
		require.Empty(t, inspect([]byte(raw)).tools, raw)
	}
}

func TestSessionDecisionExpiresAndDoesNotPruneANewTask(t *testing.T) {
	server := miniredis.RunT(t)
	prevEnabled, prevClient := common.RedisEnabled, common.RDB
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	common.RedisEnabled, common.RDB = true, client
	t.Cleanup(func() { common.RedisEnabled, common.RDB = prevEnabled, prevClient; client.Close() })
	calls := 0
	judge := func(context.Context, []byte) ([]byte, error) {
		calls++
		return []byte(`{"answers":{"route":"simple","tool0":"remove"}}`), nil
	}
	request := Request{Session: common.GetUUID(), Model: "jev", Prune: true, Body: []byte(`{"input":[{"type":"function_call","call_id":"a"},{"type":"function_call_output","call_id":"a"},{"role":"assistant","content":"ok"},{"role":"user","content":"next"}]}`)}
	require.Equal(t, 1, Evaluate(t.Context(), request, judge).Removed)
	request.Body = []byte(`{"input":[{"type":"function_call","call_id":"a"},{"type":"function_call_output","call_id":"a"},{"role":"assistant","content":"ok"},{"role":"user","content":"new task"}]}`)
	result := Evaluate(t.Context(), request, judge)
	require.False(t, result.Simple)
	require.Equal(t, request.Body, result.Body)
	require.Equal(t, 1, calls)
	server.FastForward(31 * time.Minute)
	request.CountOnly = true
	require.False(t, Evaluate(t.Context(), request, judge).Simple)
	require.Equal(t, 1, calls)
	request.CountOnly = false
	require.True(t, Evaluate(t.Context(), request, judge).Simple)
	require.Equal(t, 2, calls)
}

func TestIntentScopeAndAuthorization(t *testing.T) {
	actual := Backend{Model: "jev-latest", Provider: "typesafe", ChannelID: 32}
	allowed := true
	request := Request{Session: common.GetUUID(), Model: "fast", PolicyVersion: "v1", Body: []byte(`{"messages":[{"role":"user","content":"ping"}]}`), Authorize: func(backend Backend) bool { return backend == actual && allowed }}
	calls := 0
	judge := func(ctx context.Context, _ []byte) ([]byte, error) {
		calls++
		RecordBackend(ctx, actual)
		return []byte(`{"answers":{"route":"simple"}}`), nil
	}
	require.True(t, Evaluate(t.Context(), request, judge).Simple)
	request.CountOnly = true
	require.True(t, Evaluate(t.Context(), request, judge).Simple)
	allowed = false
	require.False(t, Evaluate(t.Context(), request, judge).Simple)
	allowed = true
	request.CountOnly = false
	request.PolicyVersion = "v2"
	require.False(t, Evaluate(t.Context(), request, judge).Simple)
	request.PolicyVersion = "v1"
	request.Model = "other"
	require.False(t, Evaluate(t.Context(), request, judge).Simple)
	require.Equal(t, 1, calls)
}
