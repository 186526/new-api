package pluginworker

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"runtime/debug"

	"github.com/186526/new-api/pkg/hookjs"
)

// The application imports this package before registering embedded plugins.
// A child exits here, before registration, config loading and main.
func init() {
	if len(os.Args) != 2 || os.Args[1] != workerArgument || os.Getenv("NEW_API_PLUGIN_CHILD") != "1" {
		return
	}
	debug.SetMemoryLimit(768 << 20)
	if err := serve(pipe{in: os.Stdin, out: os.Stdout}); err != nil && !errors.Is(err, io.EOF) {
		os.Exit(1)
	}
	os.Exit(0)
}

type worker struct {
	pipe
	versions map[string]*hookjs.Plugin
	order    []string
}

func serve(conn pipe) error {
	child := worker{pipe: conn, versions: make(map[string]*hookjs.Plugin)}
	for {
		request, err := conn.receive()
		if err != nil {
			return err
		}
		if request.Kind != "call" {
			return errors.New("invalid plugin request")
		}
		response := frame{Kind: "done"}
		response.Value, err = child.execute(request)
		if err != nil {
			response.Error = err.Error()
			if errors.Is(err, context.DeadlineExceeded) {
				response.Kind = "timeout"
			}
		}
		if err = conn.send(response); err != nil {
			return err
		}
	}
}

func (child *worker) execute(request frame) (json.RawMessage, error) {
	ctx, cancel := context.WithTimeout(context.Background(), request.Timeout+hostAllowance)
	defer cancel()
	plugin, err := child.load(ctx, request)
	if err != nil {
		return nil, err
	}
	return plugin.Execute(ctx, request.Name, request.Path, request.Value, child.host)
}

func (child *worker) load(ctx context.Context, request frame) (*hookjs.Plugin, error) {
	if plugin := child.versions[request.Key]; plugin != nil {
		return plugin, nil
	}
	if err := child.send(frame{Kind: "source"}); err != nil {
		return nil, err
	}
	source, err := child.receive()
	if err != nil {
		return nil, err
	}
	if source.Kind != "source" || len(source.Name) > maxSource {
		return nil, errors.New("invalid plugin source")
	}
	plugin, err := hookjs.NewPlugin(ctx, source.Name, request.Timeout, request.MemoryMiB)
	if err != nil {
		return nil, err
	}
	const maxVersions = 32
	if len(child.order) >= maxVersions {
		oldest := child.order[0]
		child.order = child.order[1:]
		if err = child.versions[oldest].Close(); err != nil {
			return nil, err
		}
		delete(child.versions, oldest)
	}
	child.versions[request.Key] = plugin
	child.order = append(child.order, request.Key)
	return plugin, nil
}

func (child *worker) host(name string, args json.RawMessage) (json.RawMessage, error) {
	if err := child.send(frame{Kind: "utility", Name: name, Value: args}); err != nil {
		return nil, err
	}
	answer, err := child.receive()
	if err != nil {
		return nil, err
	}
	if answer.Kind != "utility" {
		return nil, errors.New("invalid plugin utility response")
	}
	if answer.Error != "" {
		return nil, errors.New(answer.Error)
	}
	return answer.Value, nil
}
