package hookjs

import (
	"encoding/json"
	"unicode/utf8"

	"github.com/186526/new-api/relaykit/ir"
)

// Model-only rules never marshal the message list or upload contents into
// QuickJS. A view is local to a single call, never to the pooled instance.
type lazyViewKey struct{}
type lazyView struct {
	limit     int
	route     ir.Route
	raw       []byte
	remaining []byte
	loaded    bool
	response  bool
}

func (view *lazyView) read() (string, bool) {
	if view == nil {
		return "", false
	}
	if !view.loaded {
		view.loaded = true
		if view.limit == 0 {
			view.limit = hookjsInputLimit
		}
		if len(view.raw) > view.limit && (view.response || view.route.Family != ir.Decision) {
			return "", false
		}
		data, err := view.decode()
		if err != nil || len(data) > view.limit {
			return "", false
		}
		view.remaining = data
	}
	// The host bridge accepts at most 128 KiB in a response. Split on a
	// codepoint boundary so that UTF-8 conversion never loses a character.
	size := min(len(view.remaining), 120<<10)
	for size > 0 && size < len(view.remaining) && !utf8.RuneStart(view.remaining[size]) {
		size--
	}
	part := string(view.remaining[:size])
	view.remaining = view.remaining[size:]
	return part, true
}

func (view *lazyView) decode() ([]byte, error) {
	if !view.response {
		return ir.HookView(view.route, view.raw)
	}
	answer, err := ir.DecodeResponse(view.route, view.raw)
	if err != nil {
		return nil, err
	}
	if chat, ok := answer.Body.(*ir.ConversationResponse); ok {
		return json.Marshal(chat.Messages)
	}
	return []byte("null"), nil
}
