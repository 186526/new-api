package middleware

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/i18n"
	"github.com/186526/new-api/pkg/hookjs"
	"github.com/186526/new-api/relaykit/ir"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/sjson"
)

func hasInboundPolicy() bool {
	return hookjs.Enabled("context") || hookjs.Enabled("toolPolicy") || hookjs.Enabled("toolResult") || hookjs.Enabled("media") || hookjs.Enabled("routing") || hookjs.Enabled("sampling")
}

type inboundPolicy struct {
	ctx    *gin.Context
	route  ir.Route
	Model  string `json:"model"`
	Group  string `json:"group"`
	body   []byte
	target string
}

func applyInboundPolicy(ctx *gin.Context, body []byte) ([]byte, *hookRejection) {
	route := hookRoute(ctx)
	if route.Family != ir.Conversation {
		return body, nil
	}
	policy := inboundPolicy{ctx: ctx, route: route, Model: requestModel(ctx), Group: ctx.GetString(string(constant.ContextKeyUsingGroup)), body: body}
	for _, step := range []func() error{policy.history, policy.tools, policy.results, policy.media, policy.sampling, policy.routing} {
		if err := step(); err != nil {
			ctx.Set(hookRejectionKey, true)
			return body, &hookRejection{status: http.StatusForbidden, message: i18n.T(ctx, i18n.MsgGatewayRequestRejected)}
		}
	}
	if !bytes.Equal(body, policy.body) {
		applyBodyRewrite(ctx, policy.body)
		ctx.Set(hookFactsKey, nil)
		ctx.Set(hookjs.ContextKeyRequestFacts, hookjs.BodyFactsFor(policy.body))
	}
	return policy.body, rewriteRejection(ctx)
}

type policyDecision struct {
	Action      string   `json:"action"`
	KeepLast    int      `json:"keepLast"`
	Allow       []string `json:"allow"`
	Choice      string   `json:"choice"`
	Temperature *float64 `json:"temperature"`
	MaxTokens   *int     `json:"maxTokens"`
	Model       string   `json:"model"`
}

func (policy *inboundPolicy) decide(name string, input any, rewrite func(policyDecision) ([]byte, error)) error {
	var candidate []byte
	var result policyDecision
	apply, err := hookjs.Decide(policy.ctx, name, input, func(raw json.RawMessage) error {
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&result); err != nil {
			return err
		}
		switch result.Action {
		case "default", "skip", "reject":
			return nil
		case "apply":
			var err error
			candidate, err = rewrite(result)
			return err
		default:
			return hookjs.ErrInvalidResult
		}
	})
	if !apply || err != nil {
		return err
	}
	if result.Action == "reject" {
		return hookjs.ErrRejected
	}
	if result.Action == "apply" {
		policy.body = candidate
		if name == "routing" {
			policy.target = result.Model
		}
	}
	return nil
}

func (policy *inboundPolicy) history() error {
	if !hookjs.Enabled("context") {
		return nil
	}
	path, messages, turns := policy.route.Turns(policy.body)
	if len(turns) == 0 {
		return nil
	}
	return policy.decide("context", struct {
		*inboundPolicy
		Turns int `json:"turns"`
	}{policy, len(turns)}, func(decision policyDecision) ([]byte, error) {
		if decision.KeepLast < 1 {
			return nil, hookjs.ErrInvalidResult
		}
		if decision.KeepLast >= len(turns) {
			return policy.body, nil
		}
		return ir.KeepTurns(policy.body, path, messages, turns[len(turns)-decision.KeepLast])
	})
}

func (policy *inboundPolicy) tools() error {
	if !hookjs.Enabled("toolPolicy") {
		return nil
	}
	names := ir.ToolNames(policy.body)
	if len(names) == 0 {
		return nil
	}
	return policy.decide("toolPolicy", struct {
		*inboundPolicy
		Tools []string `json:"tools"`
	}{policy, names}, func(decision policyDecision) ([]byte, error) {
		if decision.Allow == nil {
			return nil, errors.New("missing allow list")
		}
		return policy.route.FilterTools(policy.body, decision.Allow, decision.Choice)
	})
}

func (policy *inboundPolicy) sampling() error {
	if !hookjs.Enabled("sampling") {
		return nil
	}
	return policy.decide("sampling", policy, func(decision policyDecision) ([]byte, error) {
		if decision.Temperature == nil && decision.MaxTokens == nil {
			return nil, hookjs.ErrInvalidResult
		}
		return policy.route.Sample(policy.body, decision.Temperature, decision.MaxTokens)
	})
}

func (policy *inboundPolicy) routing() error {
	if !hookjs.Enabled("routing") {
		return nil
	}
	images := 0
	for _, item := range ir.IndexContent(policy.route, policy.body).Media {
		if item.Kind == "image" {
			images++
		}
	}
	input := struct {
		*inboundPolicy
		Images int `json:"imageCount"`
		Tools  int `json:"toolCount"`
	}{policy, images, len(ir.ToolNames(policy.body))}
	err := policy.decide("routing", input, func(decision policyDecision) ([]byte, error) {
		if strings.TrimSpace(decision.Model) == "" {
			return nil, hookjs.ErrInvalidResult
		}
		return policy.body, nil
	})
	if err != nil {
		return err
	}
	if policy.target != "" {
		policy.body = applyModelRewrite(policy.ctx, hookScope{}, policy.body, policy.target, capabilitiesFor(hookScope{}))
	}
	return nil
}

func (policy *inboundPolicy) batch(name string, items any, size int, replace string) ([]ir.MediaAction, error) {
	var actions []ir.MediaAction
	apply, err := hookjs.Decide(policy.ctx, name, map[string]any{"items": items}, func(raw json.RawMessage) error {
		if err := json.Unmarshal(raw, &actions); err != nil {
			return err
		}
		if len(actions) != size {
			return hookjs.ErrInvalidResult
		}
		for _, decision := range actions {
			switch decision.Action {
			case "skip", "default", "reject", replace:
			case "drop", "keep":
				if name != "media" {
					return hookjs.ErrInvalidResult
				}
			default:
				return hookjs.ErrInvalidResult
			}
		}
		return nil
	})
	if !apply || err != nil {
		return nil, err
	}
	for _, action := range actions {
		if action.Action == "reject" {
			return nil, hookjs.ErrRejected
		}
	}
	return actions, nil
}

func (policy *inboundPolicy) media() error {
	if !hookjs.Enabled("media") {
		return nil
	}
	index := ir.IndexContent(policy.route, policy.body)
	if len(index.Media) == 0 {
		return nil
	}
	decisions, err := policy.batch("media", index.Media, len(index.Media), "replace")
	if decisions == nil {
		return err
	}
	policy.body, err = index.RewriteMedia(policy.body, decisions)
	return err
}

func (policy *inboundPolicy) results() error {
	if !hookjs.Enabled("toolResult") {
		return nil
	}
	index := ir.IndexContent(policy.route, policy.body)
	if len(index.Text) == 0 {
		return nil
	}
	items := make([]map[string]string, len(index.Text))
	for position, item := range index.Text {
		items[position] = map[string]string{"model": policy.Model, "group": policy.Group, "text": item.Text}
	}
	actions, err := policy.batch("toolResult", items, len(items), "apply")
	if err != nil {
		return err
	}
	for position, decision := range actions {
		if decision.Action != "apply" {
			continue
		}
		policy.body, err = sjson.SetBytes(policy.body, index.Text[position].Path, decision.Text)
		if err != nil {
			return err
		}
	}
	return nil
}
