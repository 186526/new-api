package relay

import (
	"sync"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/gin-gonic/gin"
)

// The protocol bridge lets a channel serve an inbound protocol its adaptor has
// no converter for: the request is converted into the channel's native relay
// format, the adaptor's own native converter builds the upstream body, and the
// response writer converts whatever the adaptor wrote back into the inbound
// protocol. It covers only the directions common.LegacyEndpointSupportFor
// leaves false, so every direction an adaptor already serves keeps its existing
// path byte for byte.

// protocolBridge is the handle a bridged attempt holds until its handler is
// done. It has two phases, because the answer has to be delivered before the
// quota is settled while the relay info has to keep the attempt's native shape
// until settlement has read it:
//
//   - Deliver stops the keepalive, flushes and converts the answer, puts the
//     original writer back, and reports an answer the client never received.
//   - Restore puts the five relay-info fields back for the caller.
//
// Restore runs Deliver first, so a handler that only defers Restore still
// reports a refused answer. Both phases are idempotent, and Deliver answers the
// same error on a second call.
type protocolBridge struct {
	writer *bridgeResponseWriter
	c      *gin.Context
	info   *relaycommon.RelayInfo

	savedApplied types.RelayFormat
	savedFormat  types.RelayFormat
	savedMode    int
	savedPath    string
	savedFinal   types.RelayFormat
	savedWriter  gin.ResponseWriter

	deliverOnce sync.Once
	delivery    *types.NewAPIError
	restoreOnce sync.Once
}

// bridgeTarget reports the native format an inbound protocol has to be bridged
// to, and whether the bridge applies at all. It declines when the switch is
// off, when a pass-through body is on (the client's own bytes reach the
// upstream and nothing here may rewrite them), when the channel has no native
// text format, when the inbound protocol already is that format, and when the
// adaptor serves the direction itself.
func bridgeTarget(info *relaycommon.RelayInfo, inbound types.RelayFormat) (types.RelayFormat, bool) {
	if !model_setting.GetGlobalSettings().ProtocolBridgeEnabled {
		return "", false
	}
	if model_setting.GetGlobalSettings().PassThroughRequestEnabled || info.ChannelSetting.PassThroughBodyEnabled {
		return "", false
	}
	// Compaction is its own upstream endpoint. Bridging it to chat would send
	// a full conversation instead of compacting the history.
	if info.RelayMode == relayconstant.RelayModeResponsesCompact {
		return "", false
	}
	native, ok := nativeRelayFormatForRequest(info)
	if !ok || native == inbound {
		return "", false
	}
	if legacyAccepts(info.GetChannelType(), inbound) {
		return "", false
	}
	return native, true
}

// enterProtocolBridge switches the attempt into the channel's native format and
// wraps the response writer so the answer comes back in the inbound protocol.
// It returns nil when the bridge does not apply, and otherwise the handle the
// handler has to defer and to deliver before it settles quota.
func enterProtocolBridge(c *gin.Context, info *relaycommon.RelayInfo, inbound types.RelayFormat) *protocolBridge {
	native, ok := bridgeTarget(info, inbound)
	if !ok {
		return nil
	}
	bridge := &protocolBridge{
		c:            c,
		info:         info,
		savedApplied: info.ProtocolBridgeApplied,
		savedFormat:  info.RelayFormat,
		savedMode:    info.RelayMode,
		savedPath:    info.RequestURLPath,
		savedFinal:   info.FinalRequestRelayFormat,
		savedWriter:  c.Writer,
	}

	info.RelayFormat = native
	info.RelayMode, info.RequestURLPath = nativeRelayMode(native, info.UpstreamModelName)
	info.FinalRequestRelayFormat = ""

	bridge.writer = newBridgeResponseWriter(c, info, native, inbound, c.Writer)
	c.Writer = bridge.writer
	return bridge
}

// Deliver writes the buffered answer to the client and reports a failure it
// could not deliver. A handler that settles quota itself calls it first, so the
// delivery error exists by the time the reservation is settled.
func (b *protocolBridge) Deliver() *types.NewAPIError {
	b.deliverOnce.Do(func() {
		b.writer.stopKeepalive()
		err := b.writer.finish()
		b.c.Writer = b.savedWriter
		b.delivery = b.writer.deliveryError(err)
	})
	return b.delivery
}

// Restore delivers the answer if Deliver did not run yet, then puts the relay
// info back. It runs from the handler's defer: the settlement has already read
// RelayMode and RequestURLPath by then, so a bridged attempt keeps the native
// shape it was billed with instead of the inbound protocol the client asked
// in.
func (b *protocolBridge) Restore() *types.NewAPIError {
	delivery := b.Deliver()
	b.restoreOnce.Do(func() {
		b.info.RelayFormat = b.savedFormat
		b.info.RelayMode = b.savedMode
		b.info.RequestURLPath = b.savedPath
		b.info.FinalRequestRelayFormat = b.savedFinal
		b.info.ProtocolBridgeApplied = b.savedApplied
	})
	return delivery
}
