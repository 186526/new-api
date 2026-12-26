package helper

import (
	"context"
	"net/http"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/pkg/hookjs"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
)

// A failed observer is detached from this stream. The original bytes and
// settlement always continue through the protocol handler.
func observeStreamFrame(c *gin.Context, info *relaycommon.RelayInfo, observers []hookjs.Scope, data string) []hookjs.Scope {
	call := hookjs.HookInfo{Stream: true, Protocol: string(info.GetFinalRequestRelayFormat()), Model: info.OriginModelName, Path: info.RequestURLPath, Group: info.UsingGroup, RequestID: c.GetString(common.RequestIdKey)}
	active := observers[:0]
	for _, observer := range observers {
		if err := hookjs.ObserveFrame(c.Request.Context(), observer, call, data); err == nil {
			active = append(active, observer)
		} else {
			common.SysLog(common.LogText("stream hook %s stopped: %s", observer.String(), err.Error()))
		}
	}
	return active
}

func streamFrameObservers(c *gin.Context) []hookjs.Scope {
	chain, _ := common.GetContextKeyType[[]hookjs.Scope](c, hookjs.ContextKeyHookChain)
	if len(chain) == 0 {
		return nil
	}
	return hookjs.FrameObservers(c.Request.Context(), chain)
}

// streamObserveTimeout bounds the response Hook that runs after the last frame
// reached the client. The bytes are already delivered, so a slow author script
// may not hold the connection open; a timeout only loses the annotation.
const streamObserveTimeout = 100 * time.Millisecond

func streamTerminalScopes(c *gin.Context) []hookjs.Scope {
	if chain, ok := common.GetContextKeyType[[]hookjs.Scope](c, hookjs.ContextKeyHookChain); ok {
		return chain
	}
	key, ok := common.GetContextKeyType[string](c, hookjs.ContextKeyHookKey)
	if !ok || !hookjs.Loaded(key) {
		return nil
	}
	return []hookjs.Scope{{Level: hookjs.ScopeGlobal, Key: key}}
}

// Only the administrator's annotation can change the consume log. The
// request context still carries per-request script state after a disconnect.
func observeStreamTerminal(c *gin.Context, info *relaycommon.RelayInfo) {
	chain := streamTerminalScopes(c)
	if len(chain) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(c.Request.Context()), streamObserveTimeout)
	defer cancel()
	observed := observeStreamScopes(ctx, chain, streamObservationInput(c, info))
	if observed == nil {
		return
	}
	if observed.note != "" {
		c.Set(hookjs.ContextKeyObservation, observed.note)
	}
	if len(observed.tags) > 0 {
		c.Set(hookjs.ContextKeyObservationTags, observed.tags)
	}
}

// The middleware may already have released the client body. A legacy hook
// without cached facts can consult memory, but must not reopen a disk body
// or consume the request reader after the stream.
func streamRequestFacts(c *gin.Context) hookjs.RequestFacts {
	if facts, ok := common.GetContextKeyType[hookjs.RequestFacts](c, hookjs.ContextKeyRequestFacts); ok {
		return facts
	}
	storage, ok := common.GetContextKeyType[common.BodyStorage](c, common.KeyBodyStorage)
	if !ok || storage.IsDisk() {
		return hookjs.RequestFacts{}
	}
	body, err := storage.Bytes()
	if err != nil {
		return hookjs.RequestFacts{}
	}
	return hookjs.BodyFactsFor(body)
}

func streamObservationInput(c *gin.Context, info *relaycommon.RelayInfo) hookjs.ObserveInput {
	status := info.StreamStatus
	observation := status.Observation()
	terminalError := ""
	if endErr := status.EndError(); endErr != nil && !status.IsNormalEnd() {
		terminalError = endErr.Error()
	}
	facts := streamRequestFacts(c)
	return hookjs.ObserveInput{
		Info: hookjs.HookInfo{
			Model:        info.OriginModelName,
			Group:        info.UsingGroup,
			Path:         info.RequestURLPath,
			Method:       http.MethodPost,
			Stream:       true,
			RequestID:    c.GetString(common.RequestIdKey),
			TokenGroup:   c.GetString(string(constant.ContextKeyUserGroup)),
			TokenID:      c.GetInt(string(constant.ContextKeyTokenId)),
			HasTools:     facts.HasTools,
			ContextChars: facts.ContextChars,
		},
		Terminal: hookjs.ObserveTerminal{
			Format:       string(info.GetFinalRequestRelayFormat()),
			Status:       c.Writer.Status(),
			FinishReason: string(status.EndReason()),
			Truncated:    status.IncompleteEnd(),
			Error:        terminalError,
			Usage: map[string]any{
				"upstream": observation.UpstreamTerminal,
				"reported": observation.UpstreamUsage,
				"source":   observation.UsageSource,
				"last":     observation.LastEvent,
			},
		},
	}
}

// scopeObservation is the note and tags one run of scopes wrote.
type scopeObservation struct {
	note string
	tags map[string]string
}

// observeStreamScopes runs every scope in order and answers the first
// administrator annotation. A user script's note is logged and never returned,
// so it cannot reach the request log's observation keys.
func observeStreamScopes(ctx context.Context, chain []hookjs.Scope, input hookjs.ObserveInput) *scopeObservation {
	var observed *scopeObservation
	for _, scope := range chain {
		result, called := hookjs.RunObserveScope(ctx, scope, input)
		if !called || result.Action != hookjs.ResponseActionAnnotate {
			continue
		}
		if scope.IsUser() {
			if result.Note != "" {
				common.SysLog("user hook observation " + scope.String() + ": " + result.Note)
			}
			continue
		}
		if observed == nil {
			observed = &scopeObservation{note: result.Note, tags: result.Tags}
		}
	}
	return observed
}
