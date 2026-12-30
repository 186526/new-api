package hookjs

import (
	"context"
	"encoding/json"
	"errors"
	"sync"

	"github.com/186526/new-api/relaykit/ir"
	"github.com/186526/new-api/types"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// Each runtime represents one installed script revision. State follows the
// logical request even if the next event runs in a different pooled instance.
type executionKey struct{}
type execution struct {
	mu      sync.Mutex
	scopes  map[*Runtime]ruleReply
	session *sessionView
	route   ir.Route
}

type sessionView struct {
	Usage types.SessionUsage `json:"usage"`
}
type ruleReply struct {
	Result json.RawMessage `json:"result"`
	State  json.RawMessage `json:"state"`
	Frames bool            `json:"frames"`
}

func WithExecution(ctx context.Context, usage *types.SessionUsage) context.Context {
	return WithExecutionRoute(ctx, usage, ir.Route{})
}

func WithExecutionRoute(ctx context.Context, usage *types.SessionUsage, route ir.Route) context.Context {
	call := &execution{route: route, scopes: make(map[*Runtime]ruleReply)}
	if usage != nil {
		call.session = &sessionView{Usage: *usage}
	}
	return context.WithValue(ctx, executionKey{}, call)
}

func executionOf(ctx context.Context) *execution {
	call, _ := ctx.Value(executionKey{}).(*execution)
	return call
}

func (call *execution) current(runtime *Runtime) ruleReply {
	if call == nil {
		return ruleReply{}
	}
	call.mu.Lock()
	defer call.mu.Unlock()
	return call.scopes[runtime]
}

func (call *execution) remember(runtime *Runtime, reply ruleReply) error {
	if len(reply.State) > 64<<10 || !gjson.ParseBytes(reply.State).IsObject() {
		return errors.New("invalid or oversized Hook state")
	}
	if call != nil {
		reply.Result = nil
		call.mu.Lock()
		call.scopes[runtime] = reply
		call.mu.Unlock()
	}
	return nil
}

type ruleCall struct {
	ScriptCall
	Route   ir.Route        `json:"route"`
	State   json.RawMessage `json:"state,omitempty"`
	Session *sessionView    `json:"session,omitempty"`
}

func (r *Runtime) dispatch(ctx context.Context, event ScriptCall) ([]byte, error) {
	if !r.chained {
		encoded, err := encodeScriptCall(event)
		if err != nil {
			return nil, err
		}
		return r.run(ctx, encoded)
	}
	call := executionOf(ctx)
	input := ruleCall{ScriptCall: event, Route: ir.RouteForPath(event.Info.Path), State: call.current(r).State}
	if call != nil {
		input.Session = call.session
		if call.route.Family != "" {
			input.Route = call.route
		}
	}
	if input.Route.Family == "" {
		input.Route = ir.RouteForPath("/v1/chat/completions")
		if event.Info.Protocol != "" {
			input.Route.Protocol = event.Info.Protocol
		}
	}
	if event.Kind == "request" {
		if input.Info.Model == "" {
			input.Info.Model = ir.ModelFromPath(input.Info.Path)
		}
		if input.Info.Model == "" {
			input.Info.Model = gjson.GetBytes(event.Body, "model").String()
		}
		input.Body = nil
	}
	if event.Kind == "request" || event.Kind == "response" {
		ctx = context.WithValue(ctx, lazyViewKey{}, &lazyView{limit: r.config.inputLimit, route: input.Route, raw: event.Body, response: event.Kind == "response"})
	}
	encoded, err := json.Marshal(input)
	if err != nil {
		return nil, err
	}
	output, err := r.run(ctx, encoded)
	if err != nil {
		return nil, err
	}
	var reply ruleReply
	if err = json.Unmarshal(output, &reply); err != nil {
		return nil, err
	}
	if err = call.remember(r, reply); err != nil {
		return nil, err
	}
	if event.Kind == "request" && gjson.GetBytes(reply.Result, "action").String() == "rewrite" {
		return input.rewrite(event.Body, reply.Result)
	}
	return reply.Result, nil
}

func (input *ruleCall) rewrite(raw, answer []byte) ([]byte, error) {
	draft := gjson.GetBytes(answer, "body")
	if !draft.Exists() {
		return answer, nil
	}
	if !draft.IsObject() {
		return nil, ErrInvalidResult
	}
	next := draft.Get("model")
	view := []byte(draft.Raw)
	var err error
	// Model changes go through the host's key and group checks separately.
	if next.String() != input.Info.Model {
		if next.Type != gjson.String || next.String() == "" {
			return nil, ErrInvalidResult
		}
		answer, err = sjson.SetBytes(answer, "model", next.String())
		if err != nil {
			return nil, err
		}
		if input.Info.Model == "" {
			view, err = sjson.DeleteBytes(view, "model")
		} else {
			view, err = sjson.SetBytes(view, "model", input.Info.Model)
		}
		if err != nil {
			return nil, err
		}
	}
	modified, err := ir.ApplyHookView(input.Route, raw, view)
	if err != nil {
		return nil, err
	}
	if string(modified) == string(raw) {
		return sjson.DeleteBytes(answer, "body")
	}
	return sjson.SetRawBytes(answer, "body", modified)
}

// FrameObservers is resolved once, after the request rules have registered
// interest. A normal stream never enters JavaScript per chunk.
func FrameObservers(ctx context.Context, chain []Scope) []Scope {
	call := executionOf(ctx)
	var observers []Scope
	for _, scope := range chain {
		if call.current(runtimeForScope(scope)).Frames {
			observers = append(observers, scope)
		}
	}
	return observers
}

func ObserveFrame(ctx context.Context, scope Scope, info HookInfo, frame string) error {
	runtime, release, ok := acquireScope(ctx, scope)
	if !ok {
		return ErrUserLimit
	}
	defer release()
	if !executionOf(ctx).current(runtime).Frames {
		return nil
	}
	data, err := encodeHookFrame(info, frame)
	if err != nil {
		return err
	}
	_, err = runtime.dispatch(ctx, ScriptCall{Kind: "frame", Side: "response", Stream: true, ScopeLevel: scope.Level, Info: info, Body: data})
	return err
}

// Decode only on explicit observation. A provider-specific non-JSON frame
// still reaches the observer as received.
func encodeHookFrame(info HookInfo, frame string) ([]byte, error) {
	payload := struct {
		Data  string       `json:"data"`
		Text  string       `json:"text"`
		Type  string       `json:"type"`
		Phase ir.Lifecycle `json:"phase,omitempty"`
		Index int          `json:"index"`
	}{Data: frame}
	route := ir.RouteForPath(info.Path)
	if info.Protocol != "" {
		route.Protocol = info.Protocol
	}
	if event, err := ir.DecodeEvent(route, []byte(frame)); err == nil {
		payload.Text, payload.Type, payload.Phase, payload.Index = event.Text, event.Type, event.Phase, event.Index
	}
	return json.Marshal(payload)
}
