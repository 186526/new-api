package image_compress

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"io"
	"strconv"
	"strings"

	"github.com/186526/new-api/pkg/hookjs"
	"github.com/186526/new-api/relaykit/types"
	s "github.com/186526/new-api/setting/image_compression_setting"
	"github.com/tidwall/gjson"
)

// Policy is attached only when the selected channel permits processing.
// Decisions are computed from metadata, never the original image or URL.
type Policy struct {
	Context     context.Context `json:"-"`
	Model       string          `json:"model"`
	MappedModel string          `json:"mappedModel"`
	Group       string          `json:"group"`
	ChannelID   int             `json:"channelId"`
	Limit       int             `json:"limit"`
	Config      s.Settings      `json:"config"`
}

type policyInput struct {
	*Policy
	Images          []policyImage `json:"images"`
	DefaultDecision any           `json:"defaultDecision"`
}

type policyImage struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	Source    string `json:"source"`
	MimeType  string `json:"mimeType,omitempty"`
	Bytes     int    `json:"bytes"`
	Width     int    `json:"width,omitempty"`
	Height    int    `json:"height,omitempty"`
	ToolName  string `json:"toolName,omitempty"`
	TurnIndex int    `json:"turnIndex"`
	IsRemote  bool   `json:"isRemote"`
}

func (slot imageSlot) describe(index int) policyImage {
	item := policyImage{ID: "image-" + strconv.Itoa(index+1), Kind: "image", Source: slot.origin.source,
		MimeType: slot.mime(), ToolName: slot.origin.tool, TurnIndex: slot.origin.turn, IsRemote: slot.remote()}
	if slot.origin.kind == "tool" {
		item.Source = "tool_result"
	}
	if item.Source == "" {
		item.Source = "user"
	}
	if item.IsRemote {
		return item
	}
	payload := base64Payload(slot.value.Str)
	item.Bytes = len(payload)*3/4 - strings.Count(payload[max(0, len(payload)-2):], "=")
	reader := base64.NewDecoder(base64.StdEncoding, strings.NewReader(payload))
	if header, _, err := image.DecodeConfig(io.LimitReader(reader, 64<<10)); err == nil {
		item.Width, item.Height = header.Width, header.Height
	}
	return item
}

func decodePolicy(raw json.RawMessage, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	return decoder.Decode(target)
}

type compressionAction struct {
	ID           string  `json:"id"`
	Action       string  `json:"action"`
	MaxDimension *int    `json:"maxDimension"`
	Quality      *int    `json:"quality"`
	Format       *string `json:"format"`
	MinBytesKB   *int    `json:"minBytesKB"`
	MinDimension *int    `json:"minDimension"`
}

func (action compressionAction) settings(settings s.Settings) (s.Settings, error) {
	if action.Action != "compress" {
		if action.Action != "skip" && action.Action != "default" || action.MaxDimension != nil || action.Quality != nil || action.Format != nil || action.MinBytesKB != nil || action.MinDimension != nil {
			return settings, hookjs.ErrInvalidResult
		}
		settings.Enabled = action.Action != "skip"
		return settings, nil
	}
	settings.ThresholdEnabled = action.MinBytesKB != nil || action.MinDimension != nil
	if action.MaxDimension != nil {
		settings.MaxDimension = *action.MaxDimension
	}
	if action.Quality != nil {
		settings.JPEGQuality = *action.Quality
	}
	if action.MinBytesKB != nil {
		settings.MinBytesKB = *action.MinBytesKB
	}
	if action.MinDimension != nil {
		settings.MinDimension = *action.MinDimension
	}
	if action.Format != nil {
		settings.TargetFormat = *action.Format
		if settings.TargetFormat == "auto" {
			settings.TargetFormat = "auto_keep_alpha"
		}
	}
	return settings, settings.Validate()
}

type compressionPlan struct {
	input     policyInput
	positions map[string]int
	overrides map[int]s.Settings
	action    string
}

func (plan *compressionPlan) decode(raw json.RawMessage) error {
	if !gjson.ParseBytes(raw).IsArray() {
		var result struct {
			Action string `json:"action"`
		}
		if err := decodePolicy(raw, &result); err != nil {
			return err
		}
		switch result.Action {
		case "skip", "reject", "default":
			plan.action = result.Action
			return nil
		}
		return hookjs.ErrInvalidResult
	}
	var actions []compressionAction
	if err := decodePolicy(raw, &actions); err != nil {
		return err
	}
	plan.overrides = make(map[int]s.Settings, len(actions))
	for _, action := range actions {
		position, known := plan.positions[action.ID]
		if _, duplicate := plan.overrides[position]; !known || duplicate {
			return hookjs.ErrInvalidResult
		}
		settings, err := action.settings(plan.input.Config)
		if err != nil {
			return err
		}
		plan.overrides[position] = settings
	}
	return nil
}

func (policy *Policy) compression(root gjson.Result, format types.RelayFormat) (map[int]s.Settings, bool, error) {
	if policy == nil || !hookjs.Enabled("imageCompression") {
		return nil, false, nil
	}
	plan := compressionPlan{input: policyInput{Policy: policy, DefaultDecision: policy.Config}, positions: make(map[string]int)}
	walkSlots(root, format, slotIndex{tools: indexToolCalls(root, format), metadata: true}, func(slot locatedSlot) bool {
		if slot.remote() && !policy.Config.CompressRemoteURLs {
			return true
		}
		item := slot.describe(len(plan.input.Images))
		plan.positions[item.ID] = slot.value.Index
		plan.input.Images = append(plan.input.Images, item)
		return len(plan.input.Images) < policy.Config.MaxProcessImages
	})
	if len(plan.positions) == 0 {
		return nil, false, nil
	}
	apply, err := hookjs.Decide(policy.Context, "imageCompression", plan.input, plan.decode)
	if err != nil || !apply {
		return nil, false, err
	}
	if plan.action == "reject" {
		return nil, false, hookjs.ErrRejected
	}
	return plan.overrides, plan.action == "skip", nil
}

type evictionPlan struct {
	input       policyInput
	action      string
	placeholder string
	keep        map[string]bool
}

func (plan *evictionPlan) decode(raw json.RawMessage) error {
	var result struct {
		Action      string   `json:"action"`
		Keep        []string `json:"keep"`
		Placeholder *string  `json:"placeholder"`
	}
	if err := decodePolicy(raw, &result); err != nil {
		return err
	}
	plan.action = result.Action
	switch result.Action {
	case "reject", "skip", "default":
		if result.Keep != nil || result.Placeholder != nil {
			return hookjs.ErrInvalidResult
		}
		return nil
	case "apply":
		if result.Keep == nil || plan.input.Limit > 0 && len(result.Keep) > plan.input.Limit {
			return errors.New("invalid image retention count")
		}
	default:
		return hookjs.ErrInvalidResult
	}
	if result.Placeholder != nil {
		if len(*result.Placeholder) > 1024 {
			return hookjs.ErrInvalidResult
		}
		plan.placeholder = *result.Placeholder
	}
	plan.keep = make(map[string]bool, len(plan.input.Images))
	for _, item := range plan.input.Images {
		plan.keep[item.ID] = false
	}
	for _, id := range result.Keep {
		if kept, valid := plan.keep[id]; !valid || kept {
			return hookjs.ErrInvalidResult
		}
		plan.keep[id] = true
	}
	return nil
}

func (policy *Policy) eviction(slots []locatedSlot, settings EvictSettings, retire int) ([]locatedSlot, string, error) {
	native := slots[:retire]
	if policy == nil || !hookjs.Enabled("imageEviction") || len(slots) == 0 {
		return native, settings.Placeholder, nil
	}
	plan := evictionPlan{input: policyInput{Policy: policy}, placeholder: settings.Placeholder}
	keep := make([]string, 0, len(slots)-retire)
	for index, slot := range slots {
		item := slot.describe(index)
		plan.input.Images = append(plan.input.Images, item)
		if index >= retire {
			keep = append(keep, item.ID)
		}
	}
	plan.input.DefaultDecision = map[string][]string{"keep": keep}
	apply, err := hookjs.Decide(policy.Context, "imageEviction", plan.input, plan.decode)
	if !apply || err != nil {
		return native, settings.Placeholder, err
	}
	switch plan.action {
	case "reject":
		return nil, "", hookjs.ErrRejected
	case "skip":
		return nil, "", nil
	}
	var remove []locatedSlot
	for index, item := range plan.input.Images {
		if !plan.keep[item.ID] {
			remove = append(remove, slots[index])
		}
	}
	return remove, plan.placeholder, nil
}
