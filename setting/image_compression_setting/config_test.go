package image_compression_setting

import (
	"strings"
	"testing"
)

func TestCompressionScopeExclusionsTakePrecedence(t *testing.T) {
	settings, err := DecodeOptions(map[string]string{
		Prefix + "enabled":                "true",
		Prefix + "channel_ids":            "12, 14",
		Prefix + "model_patterns":         "gpt-*",
		Prefix + "exclude_channel_ids":    "14",
		Prefix + "exclude_model_patterns": "mapped-private-*",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !settings.ThresholdEnabled {
		t.Fatal("legacy settings must retain the threshold")
	}
	if !settings.Applies(12, "gpt-public") || settings.Applies(15, "gpt-public") || settings.Applies(12, "other-model") {
		t.Fatal("inclusion must still require both channel and model to match")
	}
	if settings.Applies(14, "gpt-public") || settings.Applies(12, "gpt-public", "mapped-private-model") {
		t.Fatal("an excluded channel or model name must override inclusion")
	}
}

func TestCompressionScopeRejectsInvalidExclusions(t *testing.T) {
	for key, invalid := range map[string]string{
		"exclude_channel_ids":    "0",
		"exclude_model_patterns": "model-[",
	} {
		t.Run(key, func(t *testing.T) {
			if _, err := DecodeOptions(map[string]string{Prefix + key: invalid}); err == nil {
				t.Fatalf("accepted %q in %s", invalid, key)
			}
		})
	}
}

func TestDraftAllowsTargetAboveDisabledDimensionThreshold(t *testing.T) {
	settings, err := DecodeDraft([]byte(`{"threshold_enabled":false,"max_dimension":4096}`))
	if err != nil || settings.ThresholdEnabled {
		t.Fatalf("settings=%+v, err=%v", settings, err)
	}
}

func TestEvictionSettingsDecodeFromOptions(t *testing.T) {
	settings, err := DecodeOptions(map[string]string{
		Prefix + "evict_enabled":               "true",
		Prefix + "evict_max_images":            "20",
		Prefix + "evict_keep_newest":           "4",
		Prefix + "evict_low_watermark_percent": "75",
		Prefix + "evict_placeholder":           "[evicted]",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !settings.EvictEnabled || settings.EvictMaxImages != 20 || settings.EvictKeepNewest != 4 ||
		settings.EvictLowWatermarkPercent != 75 || settings.EvictPlaceholder != "[evicted]" {
		t.Fatalf("settings=%+v", settings)
	}
	defaults := Defaults()
	if defaults.EvictEnabled || defaults.EvictMaxImages != 0 || defaults.EvictKeepNewest != 2 ||
		defaults.EvictLowWatermarkPercent != 60 || defaults.EvictPlaceholder != "" {
		t.Fatalf("defaults=%+v", defaults)
	}
	if DefaultEvictPlaceholder == "" {
		t.Fatal("a default eviction placeholder is required")
	}
}

func TestEvictionSettingsRejectOutOfRangeValues(t *testing.T) {
	for key, invalid := range map[string]string{
		"evict_max_images":            "257",
		"evict_keep_newest":           "65",
		"evict_low_watermark_percent": "9",
	} {
		t.Run(key, func(t *testing.T) {
			if _, err := DecodeOptions(map[string]string{Prefix + key: invalid}); err == nil {
				t.Fatalf("accepted %q in %s", invalid, key)
			}
		})
	}
	if _, err := DecodeOptions(map[string]string{Prefix + "evict_placeholder": strings.Repeat("x", 1025)}); err == nil {
		t.Fatal("accepted a placeholder longer than 1024 bytes")
	}
	if _, err := DecodeOptions(map[string]string{Prefix + "evict_placeholder": strings.Repeat("x", 1024)}); err != nil {
		t.Fatalf("rejected a 1024-byte placeholder: %v", err)
	}
}
