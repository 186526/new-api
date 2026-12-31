package hookjs

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

const (
	MaxToolTime  = 15 * time.Second
	MaxToolCalls = 3
	MaxToolBytes = 64 << 10
)

type ToolExecutor func(context.Context, string, json.RawMessage) (json.RawMessage, error)
type toolKey struct{}
type decidingKey struct{}
type clockKey struct{}
type executionClock struct {
	started   time.Time
	remaining time.Duration
	timer     *time.Timer
	calls     int
}

func WithTools(ctx context.Context, execute ToolExecutor) context.Context {
	return context.WithValue(ctx, toolKey{}, execute)
}

// Only Go entry points can grant capability. Never trust the event kind or
// script level read back from JavaScript.
func callContext(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if ctx.Value(toolKey{}) == nil {
		return context.WithTimeout(ctx, timeout)
	}
	parent, cancel := context.WithTimeout(ctx, MaxToolTime+timeout)
	active, stop := context.WithCancelCause(parent)
	clock := &executionClock{remaining: timeout, started: time.Now()}
	clock.timer = time.AfterFunc(timeout, func() { stop(context.DeadlineExceeded) })
	return context.WithValue(active, clockKey{}, clock), func() {
		clock.timer.Stop()
		stop(context.Canceled)
		cancel()
	}
}

func invokeTool(ctx context.Context, name, arguments string) (string, bool) {
	execute, ok := ctx.Value(toolKey{}).(ToolExecutor)
	clock, timed := ctx.Value(clockKey{}).(*executionClock)
	if !ok || !timed || ctx.Value(decidingKey{}) == true || clock.calls >= MaxToolCalls || len(arguments) > MaxToolBytes || !json.Valid([]byte(arguments)) {
		return "", false
	}
	if name != "search" && name != "fetch" && name != "safeguard" && name != "decide" {
		return "", false
	}
	if !clock.timer.Stop() {
		return "", false
	}
	clock.remaining -= time.Since(clock.started)
	defer func() {
		if ctx.Err() == nil {
			clock.started = time.Now()
			clock.timer.Reset(clock.remaining)
		}
	}()
	if clock.remaining <= 0 || ctx.Err() != nil {
		return "", false
	}
	clock.calls++
	toolCtx, cancel := context.WithTimeout(ctx, MaxToolTime)
	defer cancel()
	if name == "decide" {
		// A child may pass through other host code. No downstream runtime can
		// acquire tools using the capability that belongs to its caller.
		toolCtx = context.WithValue(toolCtx, decidingKey{}, true)
	}
	result, err := execute(toolCtx, name, json.RawMessage(arguments))
	if len(result) > MaxToolBytes || !json.Valid(result) {
		err = errors.New("invalid or oversized tool result")
	}
	if err != nil {
		return `{"error":"Tool request failed"}`, true
	}
	return `{"value":` + string(result) + "}", true
}

// Drafts have no live request, credentials or billing authority.
func PreviewTool(_ context.Context, name string, arguments json.RawMessage) (json.RawMessage, error) {
	switch name {
	case "decide":
		return previewDecision(arguments)
	case "search":
		return json.RawMessage(`{"results":[],"simulated":true}`), nil
	case "fetch":
		return json.RawMessage(`{"content":"","simulated":true}`), nil
	case "safeguard":
		return json.RawMessage(`{"flagged":false,"verdicts":{},"simulated":true}`), nil
	}
	return nil, errors.New("unknown tool")
}
