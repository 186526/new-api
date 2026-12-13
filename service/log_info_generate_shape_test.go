package service

import (
	"testing"

	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func shapeLogOther(t *testing.T, relayInfo *relaycommon.RelayInfo) *model.LogOther {
	t.Helper()
	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(nil)
	other := model.NewLogOther()
	AppendRelayLogAdminInfo(ctx, relayInfo, other)
	return other
}

func shapeFromLog(t *testing.T, relayInfo *relaycommon.RelayInfo) map[string]any {
	t.Helper()
	other := shapeLogOther(t, relayInfo)
	adminInfo, ok := other.Snapshot()["admin_info"].(map[string]any)
	require.True(t, ok, "admin_info is missing from the log")
	value, ok := adminInfo["request_shape"].(map[string]any)
	require.True(t, ok, "request_shape is missing from admin_info")
	return value
}

func TestAppendRelayLogAdminInfo_PublishesLocalRewriteShape(t *testing.T) {
	// The decision relay/compatible_handler.go records when the only rewrite is
	// the model name and the body is a re-encoding of the inbound document.
	info := &relaycommon.RelayInfo{
		OriginModelName: "gpt-4o",
		RequestShape: relaycommon.RequestShape{
			Plan:    relaycommon.RequestShapeLocalRewrite,
			Reasons: relaycommon.ShapeReasonModelRewritten | relaycommon.ShapeReasonSerialized,
		},
	}

	value := shapeFromLog(t, info)
	assert.Equal(t, "local-rewrite", value["plan"])
	assert.Equal(t, []string{"model-rewritten", "serialized"}, value["reasons"])
}

func TestAppendRelayLogAdminInfo_PublishesPassThroughShape(t *testing.T) {
	// relay/compatible_handler.go:181 records this decision for the lane that
	// forwards the client's bytes unchanged.
	info := &relaycommon.RelayInfo{
		RequestShape: relaycommon.RequestShape{
			Plan:    relaycommon.RequestShapeFullConversion,
			Reasons: relaycommon.ShapeReasonPassThrough,
		},
	}

	value := shapeFromLog(t, info)
	assert.Equal(t, "full-conversion", value["plan"])
	assert.Equal(t, []string{"passthrough"}, value["reasons"])
}

func TestAppendRelayLogAdminInfo_OmitsRequestShapeWhenNoneRecorded(t *testing.T) {
	// A lane outside the two OpenAI handlers never calls RecordRequestShape, so
	// its RelayInfo keeps the zero shape. That zero value still carries the
	// full-conversion plan, and publishing it would claim a classification the
	// attempt never made.
	info := &relaycommon.RelayInfo{OriginModelName: "gpt-4o"}

	other := shapeLogOther(t, info)
	adminInfo, ok := other.Snapshot()["admin_info"].(map[string]any)
	require.True(t, ok, "admin_info is still published for other fields")
	assert.NotContains(t, adminInfo, "request_shape")
	assert.NotContains(t, other.JSONString(), "request_shape")
}
