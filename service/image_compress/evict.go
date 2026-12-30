package image_compress

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/186526/new-api/relaykit/types"
	s "github.com/186526/new-api/setting/image_compression_setting"
	"github.com/tidwall/gjson"
)

// DefaultEvictPlaceholder is the template substituted for an image the relay
// dropped to stay under the upstream image count. Its placeholders name the
// file the tool wrote, so the model can read the image again rather than
// trusting a stale description of it.
const DefaultEvictPlaceholder = s.DefaultEvictPlaceholder

// DefaultEvictPlaceholderWithoutPath is the built-in wording used when the
// request carried no path for the evicted image.
const DefaultEvictPlaceholderWithoutPath = s.DefaultEvictPlaceholderWithoutPath

var (
	ErrEvictFormat   = errors.New("image eviction does not support this relay format")
	ErrEvictSettings = errors.New("invalid image eviction settings")
	ErrEvictData     = errors.New("request body cannot be evicted")
)

// EvictSettings describes one eviction pass. Limit is the upstream cap on image
// occurrences per request; LowWatermark is the percentage of that cap kept after
// a pass, so the boundary does not move on every new image and invalidate the
// upstream prompt cache prefix. KeepNewest protects the newest images even when
// it exceeds the low watermark target. Placeholder is the replacement template;
// empty selects the built-in wording.
type EvictSettings struct {
	Limit        int
	KeepNewest   int
	LowWatermark int
	Placeholder  string
}

type EvictStats struct {
	Total   int `json:"total"`
	Retired int `json:"retired"`
	Kept    int `json:"kept"`
}

// Evict replaces the earliest images of a request with a text placeholder when
// the request carries more images than the upstream accepts. A nil body means
// the request already fits and can be reused unchanged.
func Evict(ctx context.Context, settings EvictSettings, format types.RelayFormat, raw []byte) ([]byte, EvictStats, error) {
	return (*Policy)(nil).Evict(ctx, settings, format, raw)
}

func (policy *Policy) Evict(ctx context.Context, settings EvictSettings, format types.RelayFormat, raw []byte) ([]byte, EvictStats, error) {
	if err := ctx.Err(); err != nil {
		return nil, EvictStats{}, err
	}
	if err := settings.validate(policy != nil); err != nil {
		return nil, EvictStats{}, err
	}
	if !evictableFormat(format) {
		return nil, EvictStats{}, ErrEvictFormat
	}
	if !gjson.ValidBytes(raw) {
		return nil, EvictStats{}, ErrEvictData
	}
	root := gjson.ParseBytes(raw)
	if !root.IsObject() {
		return nil, EvictStats{}, ErrEvictData
	}
	located := collectLocatedSlots(root, format, policy != nil)
	stats := EvictStats{Total: len(located)}
	// The low watermark only shapes a pass that the limit already forces; below
	// the limit no image is retired, so a request that fits stays untouched.
	retire := 0
	if settings.Limit > 0 && len(located) > settings.Limit {
		target := max(settings.KeepNewest, settings.Limit*settings.LowWatermark/100)
		retire = max(0, len(located)-target)
	}
	removed, placeholder, err := policy.eviction(located, settings, retire)
	if err != nil {
		return nil, stats, err
	}
	retire = len(removed)
	if retire == 0 {
		stats.Kept = len(located)
		return nil, stats, nil
	}
	patches := make([]replacement, 0, retire)
	remaining := int64(len(raw))
	for _, slot := range removed {
		if err := ctx.Err(); err != nil {
			return nil, EvictStats{}, err
		}
		if slot.node.Index < 0 || slot.node.Raw == "" {
			return nil, EvictStats{}, ErrEvictData
		}
		value, err := evictReplacement(format, placeholderText(placeholder, slot.imageSlot))
		if err != nil {
			return nil, EvictStats{}, err
		}
		patches = append(patches, replacement{start: slot.node.Index, end: slot.node.Index + len(slot.node.Raw), value: value})
		remaining += int64(len(value) - len(slot.node.Raw))
	}
	out, err := applyPatches(ctx, raw, patches, remaining)
	if err != nil {
		return nil, EvictStats{}, err
	}
	stats.Retired, stats.Kept = retire, len(located)-retire
	return out, stats, nil
}

func (settings EvictSettings) validate(allowUnlimited bool) error {
	if settings.Limit < 0 || settings.Limit == 0 && !allowUnlimited {
		return fmt.Errorf("%w: limit must be positive", ErrEvictSettings)
	}
	if settings.KeepNewest < 0 {
		return fmt.Errorf("%w: keep_newest must not be negative", ErrEvictSettings)
	}
	if settings.LowWatermark <= 0 || settings.LowWatermark > 100 {
		return fmt.Errorf("%w: low_watermark must be between 1 and 100", ErrEvictSettings)
	}
	return nil
}

func evictableFormat(format types.RelayFormat) bool {
	switch format {
	case types.RelayFormatOpenAI, types.RelayFormatOpenAIResponses, types.RelayFormatClaude, types.RelayFormatGemini:
		return true
	default:
		return false
	}
}

func evictReplacement(format types.RelayFormat, placeholder string) ([]byte, error) {
	var part any
	switch format {
	case types.RelayFormatOpenAIResponses:
		part = map[string]string{"type": "input_text", "text": placeholder}
	case types.RelayFormatGemini:
		part = map[string]string{"text": placeholder}
	default:
		part = map[string]string{"type": "text", "text": placeholder}
	}
	return json.Marshal(part)
}
