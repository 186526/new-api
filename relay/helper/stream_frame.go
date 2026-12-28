package helper

import (
	"github.com/186526/new-api/common"
	"github.com/186526/new-api/relaykit/types"
	"github.com/186526/new-api/service/upstreamhealth"
	"github.com/gin-gonic/gin"
)

// WriteStreamFrame renders directly because Context.Render stores write errors
// without returning them to the stream handler.
func WriteStreamFrame(c *gin.Context, payload string) error {
	if err := common.WriteEventData(c.Writer, payload); err != nil {
		return err
	}
	if err := FlushWriter(c); err != nil {
		return err
	}
	if status := responseStreamStatus(c); status != nil && !status.OutputDelivered() && upstreamhealth.FrameHasOutput(payload) {
		status.MarkOutputDelivered()
	}
	return nil
}

// StreamWriteError leaves cancellation to the channel's settlement path. A
// live client's failed write must not retry an answer already partly sent.
func StreamWriteError(c *gin.Context, channel string, err error) *types.NewAPIError {
	common.SysLog(common.LogText("%s stream write failed: %s", channel, err.Error()))
	if requestContextDone(c) {
		return nil
	}
	return WriteError(err)
}

func writeNamedStreamEvent(c *gin.Context, event, payload string) error {
	fail := frameWriteFailureFor(event, payload)
	header := common.CustomEvent{Data: "event: " + event + "\n"}
	if err := header.Render(c.Writer); err != nil {
		fail(c)
		return err
	}
	if err := WriteStreamFrame(c, payload); err != nil {
		fail(c)
		return err
	}
	markDownstreamTerminal(c, event)
	return nil
}
