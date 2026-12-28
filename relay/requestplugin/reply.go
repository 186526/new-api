package requestplugin

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/i18n"
	"github.com/186526/new-api/pkg/jsplugin"
	"github.com/186526/new-api/pluginkit"
	"github.com/186526/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const maxFrame = 8 << 20

type output struct {
	index int
	path  string
	text  string
	final bool
}

type filter struct {
	instance jsplugin.Instance
	call     pluginkit.TransformContext
	held     map[int]string
	offset   map[int]int
	passed   bool
}

type replyWriter struct {
	gin.ResponseWriter
	ctx      *gin.Context
	parent   context.Context
	cancel   context.CancelFunc
	plan     *plan
	filters  []filter
	frame    []byte
	pending  map[int][]byte
	parts    map[[2]int]int
	emitted  map[int]*strings.Builder
	retained int
	mu       sync.Mutex
}

func (current *plan) reply(ctx *gin.Context) func() {
	instances := current.selectHooks(pluginkit.ReplyHook)
	if len(instances) == 0 {
		return func() {}
	}
	parent := ctx.Request.Context()
	child, cancel := context.WithCancel(parent)
	writer := &replyWriter{ResponseWriter: ctx.Writer, ctx: ctx, parent: parent, cancel: cancel,
		plan: current, pending: make(map[int][]byte), parts: make(map[[2]int]int), emitted: make(map[int]*strings.Builder)}
	for _, instance := range instances {
		writer.filters = append(writer.filters, filter{instance: instance, call: current.contextFor(instance, pluginkit.ReplyHook), held: make(map[int]string), offset: make(map[int]int)})
	}
	ctx.Writer = writer
	ctx.Request = ctx.Request.WithContext(child)
	return func() {
		defer cancel()
		defer func() { ctx.Writer = writer.ResponseWriter; ctx.Request = ctx.Request.WithContext(parent) }()
		writer.mu.Lock()
		defer writer.mu.Unlock()
		if current.rejection == nil && parent.Err() == nil && len(writer.pending) > 0 {
			if err := writer.drain(); err != nil {
				writer.stop(false)
			}
		}
	}
}

func (writer *replyWriter) Unwrap() http.ResponseWriter          { return writer.ResponseWriter }
func (writer *replyWriter) WriteString(text string) (int, error) { return writer.Write([]byte(text)) }
func (writer *replyWriter) Flush() {
	writer.mu.Lock()
	defer writer.mu.Unlock()
	if writer.plan.rejection == nil {
		writer.ResponseWriter.Flush()
	}
}

func (writer *replyWriter) stop(reject bool) {
	if writer.plan.rejection != nil {
		return
	}
	apiErr := failure(writer.ctx, false)
	if reject {
		apiErr = types.NewErrorWithStatusCode(errors.New(i18n.T(writer.ctx, i18n.MsgGatewayRequestRejected)), types.ErrorCode("response_rejected"), 400, types.ErrOptionWithSkipRetry())
	}
	writer.plan.rejection = apiErr
	if !writer.Written() {
		writer.Header().Del("Content-Length")
	}
	if writer.streaming() {
		writer.cancel()
	}
}

func (writer *replyWriter) streaming() bool {
	return common.MediaTypeOf(writer.Header().Get("Content-Type")) == "text/event-stream"
}

func (writer *replyWriter) Write(data []byte) (int, error) {
	writer.mu.Lock()
	defer writer.mu.Unlock()
	if writer.plan.rejection != nil {
		return len(data), nil
	}
	if writer.Status() < 200 || writer.Status() >= 300 || writer.Header().Get("Content-Encoding") != "" {
		return writer.ResponseWriter.Write(data)
	}
	if writer.streaming() {
		if err := writer.writeSSE(data); err != nil {
			return 0, err
		}
		return len(data), nil
	}
	if !gjson.ValidBytes(data) {
		return writer.ResponseWriter.Write(data)
	}
	if len(data) > maxFrame {
		writer.stop(false)
		return len(data), nil
	}
	patched := writer.check(data, false, false)
	if writer.plan.rejection != nil {
		return len(data), nil
	}
	if !bytes.Equal(data, patched) {
		writer.Header().Set("Content-Length", strconv.Itoa(len(patched)))
		writer.Header().Del("ETag")
		writer.Header().Del("Content-MD5")
	}
	if err := writer.send(patched); err != nil {
		return 0, err
	}
	return len(data), nil
}

func (writer *replyWriter) send(data []byte) error {
	written, err := writer.ResponseWriter.Write(data)
	if err == nil && written != len(data) {
		return io.ErrShortWrite
	}
	return err
}

func (writer *replyWriter) check(data []byte, stream, final bool) []byte {
	fields := writer.fields(data, stream)
	if len(fields) == 0 {
		return data
	}
	if len(fields) > 1024 || len(writer.parts) > 1024 {
		writer.stop(false)
		return nil
	}
	combined, positions := combineOutputs(fields, final || !stream)
	for index := range writer.filters {
		if !writer.filters[index].run(writer, combined, stream) {
			return nil
		}
	}
	for index, item := range combined {
		group := positions[item.index]
		// A Gemini candidate can carry several text parts. A mask may span
		// two parts, but the hook sees only one output per candidate index.
		if len(group) == 1 {
			fields[group[0]].text = item.text
			continue
		}
		var original strings.Builder
		for _, position := range group {
			original.WriteString(fields[position].text)
		}
		if original.String() == item.text {
			continue
		}
		for _, position := range group {
			fields[position].text = ""
		}
		fields[group[0]].text = combined[index].text
	}
	for _, field := range fields {
		patched, err := sjson.SetBytes(data, field.path, field.text)
		if err != nil {
			writer.stop(false)
			return nil
		}
		data = patched
		if stream && writer.plan.client.Format == types.RelayFormatOpenAIResponses {
			writer.retained += len(field.text)
			if writer.retained > maxFrame {
				writer.stop(false)
				return nil
			}
			if writer.emitted[field.index] == nil {
				writer.emitted[field.index] = new(strings.Builder)
			}
			writer.emitted[field.index].WriteString(field.text)
		}
	}
	return data
}

func combineOutputs(fields []output, final bool) ([]output, map[int][]int) {
	positions := map[int][]int{}
	var combined []output
	for position, item := range fields {
		if len(positions[item.index]) == 0 {
			combined = append(combined, item)
		}
		positions[item.index] = append(positions[item.index], position)
	}
	for index, item := range combined {
		var text strings.Builder
		for _, position := range positions[item.index] {
			text.WriteString(fields[position].text)
		}
		combined[index].text = text.String()
		combined[index].final = final || item.final
	}
	return combined, positions
}

func (target *filter) run(writer *replyWriter, fields []output, stream bool) bool {
	if target.passed {
		return true
	}
	outputs := make([]pluginkit.ReplyOutput, 0, len(fields))
	for _, field := range fields {
		outputs = append(outputs, pluginkit.ReplyOutput{Index: field.index, Text: target.held[field.index] + field.text, Offset: target.offset[field.index], Final: field.final})
	}
	ctx, cancel := context.WithTimeout(writer.parent, time.Second)
	defer cancel()
	if writer.plan.root.ChannelMeta != nil {
		target.call.UpstreamModel = writer.plan.root.UpstreamModelName
	}
	result, err := target.instance.Plugin.CallReply(ctx, target.call, stream, outputs)
	if err != nil {
		if !target.instance.Plugin.Meta.Optional {
			writer.stop(false)
			return false
		}
		result = pluginkit.ReplyResult{Action: "pass"}
	}
	if result.Action == "stop" {
		writer.stop(true)
		return false
	}
	target.passed = result.Action == "pass"
	for index, item := range outputs {
		released, held := mask(item, result)
		target.offset[item.Index] += pluginkit.UTF16Len(item.Text) - pluginkit.UTF16Len(held)
		target.held[item.Index] = held
		fields[index].text = released
	}
	return true
}

func mask(item pluginkit.ReplyOutput, result pluginkit.ReplyResult) (string, string) {
	if len(result.Masks) == 0 && (result.Hold == 0 || item.Final) {
		return item.Text, ""
	}
	text := utf16.Encode([]rune(item.Text))
	limit := len(text)
	if !item.Final {
		limit = max(0, len(text)-result.Hold)
		if limit > 0 && limit < len(text) && utf16.IsSurrogate(rune(text[limit-1])) && text[limit] >= 0xdc00 && text[limit] <= 0xdfff {
			limit--
		}
	}
	spans := slices.Clone(result.Masks)
	slices.SortFunc(spans, func(first, second pluginkit.ReplyMask) int { return first.Start - second.Start })
	cursor := 0
	var sent []uint16
	for _, span := range spans {
		if span.Index != item.Index || span.End <= cursor {
			continue
		}
		if span.Start >= cursor {
			sent = append(sent, text[cursor:span.Start]...)
			sent = append(sent, '*', '*', '*')
		}
		cursor = span.End
		limit = max(limit, cursor)
	}
	sent = append(sent, text[cursor:limit]...)
	return string(utf16.Decode(sent)), string(utf16.Decode(text[limit:]))
}
