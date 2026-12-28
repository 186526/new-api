package jsplugin

import (
	"context"
	"fmt"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	pluginruntime "github.com/186526/new-api/pkg/jsplugin"
	"github.com/186526/new-api/relay/helper"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

type submitEventStream struct {
	client    *gin.Context
	frame     strings.Builder
	delivered bool
}

type submitFrame struct {
	eventName string
	lastID    string
	data      []string
	size      int
}

func (frame *submitFrame) appendField(line string) {
	field, value, _ := strings.Cut(line, ":")
	value, _ = strings.CutPrefix(value, " ")
	switch field {
	case "data":
		frame.data = append(frame.data, value)
	case "event":
		frame.eventName = value
	case "id":
		if !strings.ContainsRune(value, '\x00') {
			frame.lastID = value
		}
	}
}

type submitEventDecoder struct {
	plugin          *pluginruntime.LoadedPlugin
	driverContext   map[string]any
	hook            string
	state           any
	accumulated     *pluginruntime.JSONState
	observedContent bool
}

func (decoder *submitEventDecoder) result() (any, error) {
	if decoder.accumulated != nil {
		return decoder.accumulated.Value()
	}
	return decoder.state, nil
}

func (a *TaskAdaptor) relaysSubmitEvents(client *gin.Context) bool {
	value, _ := client.Get(pluginruntime.ContextKeyPinnedRoute)
	native, ok := value.(pluginruntime.PinnedRoute)
	if !ok || native.Plugin != a.plugin {
		return false
	}
	// Older Alibaba drivers request upstream SSE even for JSON clients.
	return a.plugin.Meta.Key != "alibaba" || client.GetHeader("X-DashScope-Sse") == "enable"
}

func (stream *submitEventStream) flush(hasData bool) error {
	if stream.client == nil {
		return nil
	}
	helper.SetEventStreamHeaders(stream.client)
	if _, err := stream.client.Writer.WriteString(stream.frame.String()); err != nil {
		return fmt.Errorf("write task submit stream: %w", err)
	}
	stream.frame.Reset()
	if err := helper.FlushWriter(stream.client); err != nil {
		return fmt.Errorf("flush task submit stream: %w", err)
	}
	stream.delivered = stream.delivered || hasData
	return nil
}

func (a *TaskAdaptor) readSubmitEvents(parent context.Context, resp *http.Response, driverContext map[string]any) (any, error) {
	return new(submitEventStream).read(parent, resp, driverContext, a.plugin)
}

// Native routes forward complete frames. Protocol bridges only consume the
// plugin's bounded result and keep their own response format.
func (stream *submitEventStream) read(parent context.Context, resp *http.Response, driverContext map[string]any, plugin *pluginruntime.LoadedPlugin) (any, error) {
	mediaType, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil || mediaType != "text/event-stream" {
		return nil, fmt.Errorf("expected a text/event-stream submit response")
	}
	ctx, cancel := context.WithCancelCause(parent)
	defer cancel(nil)
	stopClose := context.AfterFunc(ctx, func() { _ = resp.Body.Close() })
	defer stopClose()
	idleTimeout := time.Duration(constant.StreamingTimeout) * time.Second
	if idleTimeout <= 0 {
		idleTimeout = 30 * time.Second
	}
	timer := time.AfterFunc(idleTimeout, func() { cancel(fmt.Errorf("task submit stream idle timeout")) })
	defer timer.Stop()

	scanner := helper.NewStreamScanner(resp.Body, maxTaskPluginPersistedJSONBytes+1)
	decoder := submitEventDecoder{plugin: plugin, driverContext: driverContext, hook: "parseSubmitEvent"}
	if pluginruntime.UsesSubmitEventDelta(plugin.Meta, plugin.Engine) {
		decoder.hook = "parseSubmitEventDelta"
		decoder.accumulated = pluginruntime.NewJSONState(maxTaskPluginPersistedJSONBytes)
	}
	frame := submitFrame{eventName: "message"}
	firstLine := true
	for scanner.Scan() {
		if err := context.Cause(ctx); err != nil {
			return nil, err
		}
		timer.Reset(idleTimeout)
		line := scanner.Text()
		if firstLine {
			line = strings.TrimPrefix(line, "\ufeff")
			firstLine = false
		}
		done, err := stream.consume(ctx, &frame, &decoder, line)
		if err != nil {
			return nil, err
		}
		if done {
			return decoder.result()
		}
	}
	if err := context.Cause(ctx); err != nil {
		return nil, err
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read task submit stream: %w", err)
	}
	if stream.delivered && frame.size == 0 {
		// Only a clean EOF can use vendor usage without an explicit terminator.
		return decoder.result()
	}
	return nil, fmt.Errorf("task submit stream ended before the plugin reported completion")
}

func (stream *submitEventStream) consume(ctx context.Context, frame *submitFrame, decoder *submitEventDecoder, line string) (bool, error) {
	frame.size += len(line) + 1
	if frame.size > maxTaskPluginPersistedJSONBytes {
		return false, fmt.Errorf("task submit SSE event exceeds size limit")
	}
	if stream.client != nil {
		stream.frame.WriteString(line)
		stream.frame.WriteByte('\n')
	}
	if line != "" {
		frame.appendField(line)
		return false, nil
	}
	data, eventName := frame.data, frame.eventName
	*frame = submitFrame{lastID: frame.lastID, eventName: "message"}
	if len(data) == 0 {
		return false, stream.flush(false)
	}
	if eventName == "" {
		eventName = "message"
	}
	payload := strings.Join(data, "\n")
	// Legacy drivers throw when parsing an error event. Deliver that
	// frame once without treating it as billable output.
	if eventName == "error" {
		if err := stream.flush(false); err != nil {
			return false, err
		}
	}
	event := map[string]any{"event": eventName, "id": frame.lastID, "data": payload}
	done, err := decoder.decode(ctx, event)
	if err != nil || eventName == "error" {
		return done, err
	}
	alibaba := decoder.plugin.Meta.Key == "alibaba"
	if !decoder.observedContent {
		if alibaba {
			decoder.observedContent = alibabaFrameHasOutput(payload)
		} else {
			decoder.observedContent = strings.TrimSpace(payload) != ""
		}
	}
	// Aggregation observes content upstream but only a successful native
	// flush can retain the reservation if the stream is interrupted.
	if err := stream.flush(decoder.observedContent); err != nil {
		return false, err
	}
	if done && alibaba && !decoder.observedContent {
		return false, fmt.Errorf("interleaved image stream ended without content")
	}
	return done, nil
}

// DashScope can send request identifiers, cumulative usage and empty stop
// frames before delivering any part recognized by the driver's imageContent.
func alibabaFrameHasOutput(payload string) bool {
	for _, choice := range gjson.Get(payload, "output.choices").Array() {
		for _, part := range choice.Get("message.content").Array() {
			for _, key := range []string{"text", "image"} {
				value := part.Get(key)
				if value.Type == gjson.String && strings.TrimSpace(value.Str) != "" {
					return true
				}
			}
		}
	}
	return false
}

func (decoder *submitEventDecoder) decode(ctx context.Context, event map[string]any) (bool, error) {
	value, err := decoder.plugin.Engine.Call(ctx, decoder.hook, decoder.driverContext, event, decoder.state)
	if err != nil {
		return false, err
	}
	result, ok := value.(map[string]any)
	if !ok {
		return false, fmt.Errorf("%s must return an object", decoder.hook)
	}
	nextState, hasState := result["state"]
	done, hasDone := result["done"].(bool)
	if !hasState || !hasDone {
		return false, fmt.Errorf("%s must return state and a boolean done", decoder.hook)
	}
	encoded, err := common.Marshal(nextState)
	if err != nil {
		return false, fmt.Errorf("invalid submit stream state: %w", err)
	}
	if len(encoded) > maxTaskPluginPersistedJSONBytes {
		return false, fmt.Errorf("task submit stream state exceeds size limit")
	}
	if decoder.accumulated != nil {
		if len(result) != 3 {
			return false, fmt.Errorf("parseSubmitEventDelta must return only changes, state and done")
		}
		// Control state is separate from the full result and is the only
		// snapshot passed back to JS on the next event.
		if len(encoded) > 64<<10 {
			return false, fmt.Errorf("task submit stream control state exceeds size limit")
		}
		if err = decoder.accumulated.Apply(ctx, result["changes"]); err != nil {
			return false, fmt.Errorf("invalid submit stream changes: %w", err)
		}
	}
	// Keep the exact encoded-byte limit above. Plain JSON state goes back
	// to the next event as is; codec-specific values (for example exported
	// typed arrays) retain the old normalization.
	if isPlainJSONValue(nextState, 0) {
		decoder.state = nextState
	} else {
		var decoded any
		if err = common.Unmarshal(encoded, &decoded); err != nil {
			return false, err
		}
		decoder.state = decoded
	}
	return done, nil
}
