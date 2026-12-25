package redaction

import (
	"context"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/hookjs"
)

const (
	// hookDetectCallLimit bounds one detector call. The hookjs runtime keeps its
	// own input ceiling, so the chunks stay below it as well.
	hookDetectCallLimit  = 1 << 20
	hookDetectMaxCalls   = MaxBodyBytes/hookDetectCallLimit + 1
	hookDetectBudget     = 300 * time.Millisecond
	hookDetectCallBudget = 150 * time.Millisecond
	// hookDetectMaxMatches bounds the spans one request may add.
	hookDetectMaxMatches = 2048
)

// hookSpanDetector answers the spans a Hook script reports for the strings of
// one request. It fails closed: a missing script, a timeout, an invalid answer
// or an over-budget call answers ErrLimit, which aborts the redaction instead
// of forwarding a body the script did not see.
type hookSpanDetector struct {
	key        string
	tokenGroup string
	tokenID    int
}

// HookDetectorRequest names the script and the token whose request it checks.
type HookDetectorRequest struct {
	ScriptKey  string
	TokenGroup string
	TokenID    int
}

// NewHookSpanDetector answers a detector for the request, or nil when no script
// is configured.
func NewHookSpanDetector(request HookDetectorRequest) SpanDetector {
	if request.ScriptKey == "" {
		return nil
	}
	return &hookSpanDetector{key: request.ScriptKey, tokenGroup: request.TokenGroup, tokenID: request.TokenID}
}

func (d *hookSpanDetector) Detect(ctx context.Context, texts []ScanText) ([]ExternalSpan, error) {
	scope, userScript := d.scriptScope()
	if !d.loaded(scope) {
		common.SysLog("request redaction: hook script is not loaded: " + d.key)
		return nil, ErrLimit
	}
	ctx, cancel := context.WithTimeout(ctx, hookDetectBudget)
	defer cancel()
	var spans []ExternalSpan
	calls := 0
	for start := 0; start < len(texts); {
		if calls == hookDetectMaxCalls {
			return nil, ErrLimit
		}
		items, next := hookChunk(texts, start)
		if len(items) == 0 {
			return nil, ErrLimit
		}
		calls++
		info := hookjs.HookInfo{TokenGroup: d.tokenGroup, TokenID: d.tokenID, Path: "/request-redaction", Method: "POST"}
		callCtx, callCancel := context.WithTimeout(ctx, hookDetectCallBudget)
		var matches []hookjs.RedactMatch
		var ok bool
		if userScript {
			matches, ok = hookjs.RunRedactScope(callCtx, scope, hookjs.RedactHookInput{Items: items, Info: info})
		} else {
			matches, ok = hookjs.RunRedact(callCtx, d.key, hookjs.RedactHookInput{Items: items, Info: info})
		}
		callCancel()
		if !ok {
			return nil, ErrLimit
		}
		if len(spans)+len(matches) > hookDetectMaxMatches {
			return nil, ErrLimit
		}
		for _, match := range matches {
			spans = append(spans, ExternalSpan{ID: match.ID, Start: match.Start, End: match.End, Label: match.Label, Restorable: match.Restorable})
		}
		start = next
	}
	if err := ctx.Err(); err != nil {
		return nil, ErrLimit
	}
	return spans, nil
}

// scriptScope reads the "user:<id>" form a token may bind its own script with.
// An administrator key keeps its own name, even one that happens to start
// with "user:", so a stored setting never turns into a user script.
func (d *hookSpanDetector) scriptScope() (hookjs.Scope, bool) {
	scope := hookjs.ParseScope(d.key)
	return scope, scope.IsUser()
}

// loaded answers whether the named script can run. A user script is compiled
// before the detector is built, so the registry answers exactly what this
// request runs.
func (d *hookSpanDetector) loaded(scope hookjs.Scope) bool {
	if scope.IsUser() {
		id, err := strconv.Atoi(scope.Key)
		return err == nil && hookjs.ProcessUserRegistry().Loaded(id)
	}
	return hookjs.Loaded(d.key)
}

// hookChunk answers the items from start that fit one call's byte ceiling,
// and the index the next chunk starts at.
func hookChunk(texts []ScanText, start int) ([]hookjs.RedactItem, int) {
	items := []hookjs.RedactItem{}
	size := 0
	for index := start; index < len(texts); index++ {
		item := texts[index]
		itemSize := len(item.Text) + len(item.Path) + len(item.Scope) + 64
		if len(items) > 0 && size+itemSize > hookDetectCallLimit {
			return items, index
		}
		size += itemSize
		items = append(items, hookjs.RedactItem{ID: item.ID, Scope: item.Scope, Path: item.Path, Text: item.Text})
	}
	return items, len(texts)
}
