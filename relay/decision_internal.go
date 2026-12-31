package relay

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/middleware"
	"github.com/186526/new-api/pkg/hookjs"
	relayconstant "github.com/186526/new-api/relay/constant"
	"github.com/186526/new-api/relaykit/decision"
	"github.com/186526/new-api/service/intent"
	"github.com/186526/new-api/service/safeguard"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

func init() {
	middleware.RegisterDecisionTool(func(parent *gin.Context, raw json.RawMessage) (json.RawMessage, error) {
		if !middleware.DecisionModelAllowed(parent, gjson.GetBytes(raw, "model").String()) {
			return nil, errors.New("decision model unavailable")
		}
		child := decisionChild(parent.Request.Context(), parent, "/v1/decisions")
		group := common.GetContextKeyString(parent, constant.ContextKeyUsingGroup)
		if group == "" {
			group = common.GetContextKeyString(parent, constant.ContextKeyTokenGroup)
		}
		answer, err := runInternalDecision(child, decision.OpenAI, raw, group)
		if err != nil {
			return nil, err
		}
		return hookjs.DecisionToolResult(answer)
	})
}

func decisionChild(ctx context.Context, parent *gin.Context, path string) *gin.Context {
	child, constraints := judgingContext(ctx, parent)
	common.SetContextKey(child, constant.ContextKeyChannelConstraints, constraints)
	common.SetContextKey(child, constant.ContextKeyRequestStartTime, time.Now())
	for _, key := range []string{"gateway_input_model", "gateway_virtual_model", "decision_input_model", "decision_provider", "decision_model", "decision_channel_id", "gateway_hook_transport"} {
		delete(child.Keys, key)
	}
	child.Request.Method = http.MethodPost
	child.Request.URL.Path = path
	child.Request.URL.RawQuery = ""
	child.Request.URL.RawPath = ""
	child.Request.RequestURI = path
	child.Request.Header = http.Header{"Content-Type": []string{"application/json"}}
	child.Set("relay_mode", int(relayconstant.RelayModeSystemOne))
	return child
}

// Child calls go directly to the executor. They never run inbound middleware.
func runInternalDecision(child *gin.Context, protocol string, body []byte, group string) ([]byte, error) {
	restore, err := installRequestBody(child, body)
	if err != nil {
		return nil, err
	}
	defer restore()
	ctx := child.Request.Context()
	name := gjson.GetBytes(body, "model").String()
	common.SetContextKey(child, constant.ContextKeyOriginalModel, name)
	child.Set("decision_input_model", name)
	reply, apiErr := ExecuteDecision(child, protocol, body, group, safeguard.NoBilling(ctx))
	if apiErr != nil {
		return nil, apiErr
	}
	intent.RecordBackend(ctx, intent.Backend{Model: child.GetString("decision_model"), Provider: child.GetString("decision_provider"), ChannelID: child.GetInt("decision_channel_id")})
	return reply, nil
}
