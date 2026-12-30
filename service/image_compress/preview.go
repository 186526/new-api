package image_compress

import (
	"encoding/json"

	"github.com/186526/new-api/pkg/hookjs"
	"github.com/186526/new-api/setting/image_compression_setting"
)

// PreviewPolicy uses the live validation and settings merge but never opens an image.
func PreviewPolicy(name string, raw, decision json.RawMessage) (any, error) {
	input := policyInput{Policy: &Policy{Config: image_compression_setting.Defaults()}}
	if err := json.Unmarshal(raw, &input); err != nil {
		return nil, err
	}
	if input.Policy == nil {
		return nil, hookjs.ErrInvalidResult
	}
	if name == "imageEviction" {
		plan := evictionPlan{input: input}
		return decision, plan.decode(decision)
	}
	plan := compressionPlan{input: input, positions: make(map[string]int)}
	for position, item := range input.Images {
		if item.ID == "" {
			return nil, hookjs.ErrInvalidResult
		}
		plan.positions[item.ID] = position
	}
	if err := plan.decode(decision); err != nil {
		return nil, err
	}
	if plan.action != "" {
		return decision, nil
	}
	effective := map[string]any{}
	for id, position := range plan.positions {
		settings, ok := plan.overrides[position]
		if !ok {
			settings = input.Config
		}
		effective[id] = settings
	}
	return effective, nil
}
