package pluginworker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/186526/new-api/pluginkit"
)

type process struct {
	pipe
	cancel context.CancelFunc
	done   chan struct{}
}

func start() (*process, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(ctx, exe, workerArgument)
	cmd.Env = []string{"NEW_API_PLUGIN_CHILD=1", "GOMAXPROCS=2"}
	input, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		input.Close()
		cancel()
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		cancel()
		return nil, err
	}
	child := &process{pipe: pipe{in: output, out: input}, cancel: cancel, done: make(chan struct{})}
	go func() {
		_ = cmd.Wait()
		close(child.done)
	}()
	return child, nil
}

func (child *process) close() {
	child.cancel()
	<-child.done
}

func (child *process) exchange(request frame, source string, host pluginkit.SandboxHost) (frame, error) {
	if err := child.send(request); err != nil {
		return frame{}, err
	}
	for {
		response, err := child.receive()
		if err != nil {
			return frame{}, err
		}
		switch response.Kind {
		case "source":
			err = child.send(frame{Kind: "source", Name: source})
		case "utility":
			reply := frame{Kind: "utility"}
			if host == nil {
				reply.Error = "utility unavailable outside plugin call"
			} else {
				value, callErr := host(response.Name, response.Value)
				if callErr != nil {
					reply.Error = callErr.Error()
				} else {
					reply.Value = value
				}
			}
			err = child.send(reply)
		case "done", "timeout":
			return response, nil
		default:
			return frame{}, errors.New("unexpected plugin worker message")
		}
		if err != nil {
			return frame{}, err
		}
	}
}

// Single-flight per process. A broken pipe after a host callback is never
// retried: even an incomplete function may already have sent a request.
func (child *process) invoke(ctx context.Context, call frame, source string, host pluginkit.SandboxHost) (frame, error) {
	stop := context.AfterFunc(ctx, child.cancel)
	response, err := child.exchange(call, source, host)
	if !stop() || ctx.Err() != nil {
		return frame{}, ctx.Err()
	}
	return response, err
}

type pool struct {
	mu      sync.Mutex
	idle    []*process
	slots   chan struct{}
	pending chan struct{}
	closed  bool
}

func newPool() *pool {
	return &pool{slots: make(chan struct{}, 2), pending: make(chan struct{}, 64)}
}

func (workers *pool) acquire(ctx context.Context) (*process, error) {
	select {
	case workers.pending <- struct{}{}:
		defer func() { <-workers.pending }()
	default:
		return nil, pluginkit.ErrCallAdmissionTimeout
	}
	select {
	case workers.slots <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	workers.mu.Lock()
	defer workers.mu.Unlock()
	if workers.closed {
		<-workers.slots
		return nil, errors.New("plugin worker pool closed")
	}
	for len(workers.idle) > 0 {
		last := len(workers.idle) - 1
		child := workers.idle[last]
		workers.idle = workers.idle[:last]
		select {
		case <-child.done:
			child.cancel()
		default:
			return child, nil
		}
	}
	child, err := start()
	if err != nil {
		<-workers.slots
	}
	return child, err
}

func (workers *pool) release(child *process, reusable bool) {
	workers.mu.Lock()
	if reusable && !workers.closed {
		workers.idle = append(workers.idle, child)
	} else {
		child.close()
	}
	workers.mu.Unlock()
	<-workers.slots
}

func (workers *pool) close() {
	workers.mu.Lock()
	defer workers.mu.Unlock()
	workers.closed = true
	for _, child := range workers.idle {
		child.close()
	}
	workers.idle = nil
}

type sandbox struct {
	manifest manifest
	pool     *pool
	source   string
	digest   string
	timeout  time.Duration
}

func (plugin *sandbox) invoke(ctx context.Context, call pluginkit.SandboxCall, host pluginkit.SandboxHost) (json.RawMessage, error) {
	ctx, cancel := context.WithTimeout(ctx, plugin.timeout+hostAllowance)
	defer cancel()
	child, err := plugin.pool.acquire(ctx)
	if err != nil {
		return nil, err
	}
	reusable := false
	defer func() { plugin.pool.release(child, reusable) }()
	data, err := encodeArguments(call.Args)
	if err != nil || len(data) > maxPayload {
		reusable = true
		if err == nil {
			err = errors.New("plugin input exceeds limit")
		}
		return nil, err
	}
	memory := int(call.MemoryLimit >> 20)
	if memory == 0 && call.MemoryLimit > 0 {
		return nil, errors.New("plugin memory limit below 1 MiB")
	}
	if call.MemoryLimit <= 0 {
		memory = 512
	}
	key := fmt.Sprintf("%s/%d/%d", plugin.digest, plugin.timeout, memory)
	request := frame{Kind: "call", Key: key, Name: call.Operation, Path: call.Path, MemoryMiB: memory, Timeout: plugin.timeout, Value: data}
	if err := ctx.Err(); err != nil {
		reusable = true
		return nil, err
	}
	response, err := child.invoke(ctx, request, plugin.source, host)
	if err != nil {
		return nil, fmt.Errorf("plugin worker interrupted: %w", err)
	}
	reusable = true
	if response.Kind == "timeout" {
		return nil, pluginkit.ErrCallTimeout
	}
	if strings.HasPrefix(response.Error, "quickjs evaluation failed: InternalError: out of memory") {
		return nil, pluginkit.ErrMemoryLimit
	}
	if strings.HasPrefix(response.Error, "quickjs evaluation failed: ") {
		exception := &pluginkit.SandboxException{Message: response.Error}
		switch message := exception.PublicMessage(); message {
		case "json: unsupported value: +Inf", "json: unsupported value: -Inf", "json: unsupported value: NaN":
			return nil, errors.New(message)
		}
		return nil, exception
	}
	if response.Error != "" {
		return nil, errors.New(response.Error)
	}
	return response.Value, nil
}
