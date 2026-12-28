package requestplugin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/186526/new-api/pkg/hookjs"
	relaycommon "github.com/186526/new-api/relay/common"
	requestpatch "github.com/186526/new-api/relay/requestplugin/patch"
	"github.com/186526/new-api/relaykit/types"
	"github.com/186526/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

var errUnsafeEffect = errors.New("request plugin effect cannot preserve the request policy")

func (current *plan) apply(ctx context.Context, stage string, raw, encoded []byte) ([]byte, error) {
	var allowed []string
	switch stage {
	case "ingress":
		allowed = []string{requestpatch.EffectJSONPatch, requestpatch.EffectMediaText}
	case "request":
		allowed = []string{requestpatch.EffectReasoningSet}
	case "outbound":
		allowed = []string{requestpatch.EffectJSONPatch, requestpatch.EffectHeaderPatch, requestpatch.EffectMediaText, requestpatch.EffectMediaReencode}
	}
	effects, err := requestpatch.DecodeTransformEffects(encoded, allowed...)
	if err != nil {
		return nil, err
	}
	if len(effects) == 0 {
		return raw, nil
	}
	if stage == "request" {
		return raw, current.reasoning(raw, effects)
	}
	var edits, media []requestpatch.Effect
	for _, effect := range effects {
		switch effect.Type {
		case requestpatch.EffectMediaText, requestpatch.EffectMediaReencode:
			media = append(media, effect)
		default:
			for _, operation := range effect.Ops {
				if bytes.Contains(operation.Value, []byte("[media:")) {
					return nil, errUnsafeEffect
				}
			}
			edits = append(edits, effect)
		}
	}
	patched, headers, err := requestpatch.Apply(raw, current.headers, edits, protectedHeader)
	if err != nil {
		return nil, err
	}
	if int64(len(patched)) > requestpatch.MaxBodyBytes() || !gjson.ParseBytes(patched).IsObject() {
		return nil, errUnsafeEffect
	}
	if current.root == nil {
		if !sameRouting(raw, patched) {
			return nil, errUnsafeEffect
		}
	} else if !bytes.Equal(raw, patched) && !SafeAfterBilling(current.root, raw, patched) {
		return nil, errUnsafeEffect
	}
	if len(media) > 0 {
		if current.root != nil && current.root.TieredBillingSnapshot != nil {
			return nil, errUnsafeEffect
		}
		patched, err = current.replaceMedia(ctx, raw, patched, media)
		if err != nil {
			return nil, err
		}
	}
	current.headers = headers
	return patched, nil
}

func protectedHeader(name string) bool {
	lower := strings.ToLower(name)
	return !strings.HasPrefix(lower, "x-") || hookjs.IsCredentialHeader(lower) ||
		strings.Contains(lower, "key") || strings.Contains(lower, "token") || strings.Contains(lower, "auth") ||
		strings.Contains(lower, "secret") || strings.HasPrefix(lower, "x-forwarded-") || strings.HasPrefix(lower, "x-amz-")
}

// JSON decoding into Go structs accepts case aliases. Require canonical,
// unambiguous routing fields so a second spelling cannot change the model.
func sameRouting(before, after []byte) bool {
	for _, document := range [][]byte{before, after} {
		seen := make(map[string]bool)
		valid := true
		gjson.ParseBytes(document).ForEach(func(key, value gjson.Result) bool {
			normalized := strings.ToLower(key.String())
			if normalized == "model" || normalized == "stream" {
				valid = key.String() == normalized && !seen[normalized]
				seen[normalized] = true
			}
			return valid
		})
		if !valid {
			return false
		}
	}
	return gjson.GetBytes(before, "model").Raw == gjson.GetBytes(after, "model").Raw &&
		gjson.GetBytes(before, "stream").Raw == gjson.GetBytes(after, "stream").Raw
}

// Before precharge, ingress changes go through normal validation, pricing,
// image checks and reservation. Once priced, only sampling controls may
// differ. All image-bearing fields, tool definitions, quantities and model
// names must stay identical, including fields unknown to this gateway.
func SafeAfterBilling(info *relaycommon.RelayInfo, before, after []byte) bool {
	if !gjson.ValidBytes(before) || !gjson.ValidBytes(after) || !gjson.ParseBytes(before).IsObject() || !gjson.ParseBytes(after).IsObject() {
		return false
	}
	if !sameRouting(before, after) || info.TieredBillingSnapshot != nil {
		return false
	}
	fixed := func(document []byte) (map[string]string, bool) {
		fields := map[string]string{}
		seen := map[string]bool{}
		valid := true
		gjson.ParseBytes(document).ForEach(func(key, value gjson.Result) bool {
			name := key.String()
			if seen[name] {
				valid = false
				return false
			}
			seen[name] = true
			switch name {
			case "temperature", "top_p", "frequency_penalty", "presence_penalty", "seed":
				valid = value.Type == gjson.Number || value.Type == gjson.Null
			default:
				var compact bytes.Buffer
				if err := json.Compact(&compact, []byte(value.Raw)); err != nil {
					valid = false
					return false
				}
				fields[name] = compact.String()
			}
			return valid
		})
		return fields, valid
	}
	previous, valid := fixed(before)
	if !valid {
		return false
	}
	next, valid := fixed(after)
	return valid && maps.Equal(previous, next)
}

func (current *plan) reasoning(raw []byte, effects []requestpatch.Effect) error {
	info := current.root
	original := info.UpstreamModelName
	explicit := info.GetReasoningEffort() != "" || strings.Contains(original, "@effort:") || strings.Contains(info.OriginModelName, "@effort:")
	for _, path := range []string{"reasoning_effort", "reasoning.effort", "thinking", "generationConfig.thinkingConfig"} {
		explicit = explicit || gjson.GetBytes(raw, path).Exists()
	}
	model := original
	for _, effect := range effects {
		if !slices.Contains([]string{"none", "minimal", "low", "medium", "high", "xhigh", "max"}, effect.Effort) {
			return errUnsafeEffect
		}
		if explicit && !effect.Override {
			continue
		}
		if info.TieredBillingSnapshot != nil || info.ChannelSetting.PassThroughBodyEnabled {
			return errUnsafeEffect
		}
		parts := strings.Split(original, "@")
		parts = slices.DeleteFunc(parts, func(part string) bool { return strings.HasPrefix(part, "effort:") })
		model = strings.Join(parts, "@") + "@effort:" + effect.Effort
		explicit = true
	}
	info.UpstreamModelName = model
	return nil
}

func Request(ctx *gin.Context, info *relaycommon.RelayInfo) *types.NewAPIError {
	current := of(ctx)
	if current == nil || current.root != info || len(current.selectHooks("request")) == 0 {
		return nil
	}
	raw, err := readClient(ctx)
	if err != nil {
		return failure(ctx, false)
	}
	_, apiErr := current.transform(ctx, "request", raw)
	return apiErr
}

func Outbound(ctx *gin.Context, info *relaycommon.RelayInfo, raw []byte) ([]byte, *types.NewAPIError) {
	current := of(ctx)
	if current == nil || current.root != info {
		return raw, nil
	}
	next, apiErr := current.transform(ctx, "ingress", raw)
	if apiErr != nil {
		return nil, apiErr
	}
	next, apiErr = current.transform(ctx, "outbound", next)
	if apiErr != nil {
		return nil, apiErr
	}
	if !bytes.Equal(next, raw) {
		before := service.GatewayTarget{Path: ctx.Request.URL.Path, Body: raw}
		after := service.GatewayTarget{Path: ctx.Request.URL.Path, Body: next}
		if refusal := service.GuardGatewayHookModel(ctx, info, before, after); refusal != nil {
			return nil, refusal
		}
	}
	return next, nil
}

func ApplyHeaders(ctx *gin.Context, info *relaycommon.RelayInfo, headers http.Header) {
	if current := of(ctx); current != nil && current.root == info {
		for name := range current.headers {
			if headers.Get(name) == "" {
				headers.Set(name, current.headers.Get(name))
			}
		}
	}
}

// Egress reads a separate cursor after all channel overrides and HookJS
// repairs. The budget guard inspects the same request immediately afterwards.
func Egress(ctx *gin.Context, info *relaycommon.RelayInfo, req *http.Request) *types.NewAPIError {
	current := of(ctx)
	if current == nil || current.root != info || len(current.selectHooks("egress")) == 0 {
		return nil
	}
	if req.GetBody == nil || req.Header.Get("Content-Encoding") != "" {
		return failure(ctx, false)
	}
	cursor, err := req.GetBody()
	if err != nil {
		return failure(ctx, false)
	}
	defer cursor.Close()
	raw, err := io.ReadAll(io.LimitReader(cursor, requestpatch.MaxBodyBytes()+1))
	if err != nil || int64(len(raw)) > requestpatch.MaxBodyBytes() || !gjson.ValidBytes(raw) {
		return failure(ctx, false)
	}
	_, apiErr := current.transform(ctx, "egress", raw)
	return apiErr
}
