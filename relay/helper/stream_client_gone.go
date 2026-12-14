package helper

import (
	relaycommon "github.com/QuantumNous/new-api/relay/common"

	"github.com/gin-gonic/gin"
)

// RecordClientGoneStream records a stream this handler read itself as one the
// client left. The self-scanning lanes (ollama, cloudflare, tencent) read the
// upstream body with their own loop, so StreamScannerHandler never publishes a
// status for them; without this record the status would be nil after a
// settlement, and the consume log would publish no stream status at all for a
// stream that did not finish cleanly. A nil status is read as a clean end by
// the request policy and the health sample, so the status is built here and the
// three readers see the same departure.
func RecordClientGoneStream(c *gin.Context, info *relaycommon.RelayInfo) {
	if info == nil {
		return
	}
	if info.StreamStatus == nil {
		info.StreamStatus = relaycommon.NewStreamStatus()
	}
	info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonClientGone, c.Request.Context().Err())
	info.StreamStatus.SetCancelSource(relaycommon.StreamCancelSourceClientContext)
}
