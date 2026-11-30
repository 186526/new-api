package image_compress

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/tidwall/gjson"
)

func imageMarker(index int) string {
	return base64.StdEncoding.EncodeToString([]byte(fmt.Sprintf("image-payload-%04d", index)))
}

func evictBody(format types.RelayFormat, count int) []byte {
	images := make([]string, 0, count)
	for index := range count {
		marker := imageMarker(index)
		switch format {
		case types.RelayFormatOpenAI:
			images = append(images, fmt.Sprintf(`{"type":"image_url","image_url":{"url":"data:image/png;base64,%s"}}`, marker))
		case types.RelayFormatOpenAIResponses:
			images = append(images, fmt.Sprintf(`{"type":"input_image","image_url":"data:image/png;base64,%s"}`, marker))
		case types.RelayFormatClaude:
			images = append(images, fmt.Sprintf(`{"type":"image","source":{"type":"base64","media_type":"image/png","data":"%s"}}`, marker))
		case types.RelayFormatGemini:
			images = append(images, fmt.Sprintf(`{"inlineData":{"mimeType":"image/png","data":"%s"}}`, marker))
		}
	}
	parts := strings.Join(images, ",")
	switch format {
	case types.RelayFormatOpenAI:
		return []byte(fmt.Sprintf(`{"model":"m","messages":[{"role":"user","content":[{"type":"text","text":"read these"},%s]}]}`, parts))
	case types.RelayFormatOpenAIResponses:
		return []byte(fmt.Sprintf(`{"model":"m","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"read these"},%s]}]}`, parts))
	case types.RelayFormatClaude:
		return []byte(fmt.Sprintf(`{"model":"m","messages":[{"role":"user","content":[{"type":"text","text":"read these"},%s]}]}`, parts))
	default:
		return []byte(fmt.Sprintf(`{"contents":[{"role":"user","parts":[{"text":"read these"},%s]}]}`, parts))
	}
}

func countImages(t *testing.T, body []byte, format types.RelayFormat) int {
	t.Helper()
	count := 0
	collectSlots(gjson.ParseBytes(body), format, func(imageSlot) bool { count++; return true })
	return count
}

func assertPlaceholder(t *testing.T, body []byte) {
	t.Helper()
	if !bytes.Contains(body, []byte("image left out here")) || !json.Valid(body) {
		t.Fatalf("placeholder missing or body invalid: %s", body)
	}
}

func TestEvictFourFormats(t *testing.T) {
	for _, format := range []types.RelayFormat{
		types.RelayFormatOpenAI, types.RelayFormatOpenAIResponses,
		types.RelayFormatClaude, types.RelayFormatGemini,
	} {
		t.Run(string(format), func(t *testing.T) {
			raw := evictBody(format, 22)
			out, stats, err := Evict(context.Background(), EvictSettings{Limit: 20, KeepNewest: 2, LowWatermark: 100, Placeholder: DefaultEvictPlaceholder}, format, raw)
			if err != nil {
				t.Fatal(err)
			}
			if stats.Total != 22 || stats.Retired != 2 || stats.Kept != 20 {
				t.Fatalf("stats=%+v", stats)
			}
			if count := countImages(t, out, format); count != 20 {
				t.Fatalf("image count after eviction = %d", count)
			}
			assertPlaceholder(t, out)
			if replaced := bytes.Count(out, []byte("image left out here")); replaced != 2 {
				t.Fatalf("placeholder blocks = %d, want 2", replaced)
			}
			for index := 2; index < 22; index++ {
				if !bytes.Contains(out, []byte(imageMarker(index))) {
					t.Fatalf("image %d was removed", index)
				}
			}
			for index := range 2 {
				if bytes.Contains(out, []byte(imageMarker(index))) {
					t.Fatalf("image %d survived eviction", index)
				}
			}
		})
	}
}

func TestEvictLowWatermarkBatches(t *testing.T) {
	raw := evictBody(types.RelayFormatOpenAI, 21)
	out, stats, err := Evict(context.Background(), EvictSettings{Limit: 20, KeepNewest: 2, LowWatermark: 60, Placeholder: DefaultEvictPlaceholder}, types.RelayFormatOpenAI, raw)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Retired != 9 || stats.Kept != 12 {
		t.Fatalf("stats=%+v, want 9 retired and 12 kept", stats)
	}
	if count := countImages(t, out, types.RelayFormatOpenAI); count != 12 {
		t.Fatalf("image count after eviction = %d", count)
	}
	if bytes.Contains(out, []byte(imageMarker(8))) || !bytes.Contains(out, []byte(imageMarker(9))) {
		t.Fatal("eviction boundary did not land after the ninth image")
	}
}

func TestEvictWithinLimit(t *testing.T) {
	raw := evictBody(types.RelayFormatOpenAI, 5)
	out, stats, err := Evict(context.Background(), EvictSettings{Limit: 20, KeepNewest: 2, LowWatermark: 60, Placeholder: DefaultEvictPlaceholder}, types.RelayFormatOpenAI, raw)
	if err != nil {
		t.Fatal(err)
	}
	if out != nil || stats.Total != 5 || stats.Retired != 0 || stats.Kept != 5 {
		t.Fatalf("out=%q stats=%+v", out, stats)
	}
}

func TestEvictNestedImages(t *testing.T) {
	first, second := imageMarker(0), imageMarker(1)
	for _, tc := range []struct {
		name   string
		format types.RelayFormat
		body   string
	}{
		{"claude tool_result", types.RelayFormatClaude, `{"messages":[{"role":"user","content":[{"type":"tool_result","tool_use_id":"t","content":[{"type":"text","text":"shot"},{"type":"image","source":{"type":"base64","media_type":"image/png","data":"FIRST"}}]},{"type":"tool_result","tool_use_id":"u","content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"SECOND"}}]}]}]}`},
		{"gemini functionResponse", types.RelayFormatGemini, `{"contents":[{"role":"user","parts":[{"functionResponse":{"name":"shot","response":{},"parts":[{"inlineData":{"mimeType":"image/png","data":"FIRST"}}]}},{"functionResponse":{"name":"shot","response":{},"parts":[{"inlineData":{"mimeType":"image/png","data":"SECOND"}}]}}]}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := []byte(strings.ReplaceAll(strings.ReplaceAll(tc.body, "FIRST", first), "SECOND", second))
			out, stats, err := Evict(context.Background(), EvictSettings{Limit: 1, KeepNewest: 1, LowWatermark: 100, Placeholder: DefaultEvictPlaceholder}, tc.format, raw)
			if err != nil {
				t.Fatal(err)
			}
			if stats.Total != 2 || stats.Retired != 1 || stats.Kept != 1 {
				t.Fatalf("stats=%+v", stats)
			}
			if bytes.Contains(out, []byte(first)) || !bytes.Contains(out, []byte(second)) {
				t.Fatalf("wrong image retired: %s", out)
			}
			assertPlaceholder(t, out)
		})
	}
}

func TestEvictRejectsInvalidInput(t *testing.T) {
	settings := EvictSettings{Limit: 20, KeepNewest: 2, LowWatermark: 60, Placeholder: DefaultEvictPlaceholder}
	for _, tc := range []struct {
		name   string
		format types.RelayFormat
		body   []byte
		want   error
	}{
		{"malformed json", types.RelayFormatOpenAI, []byte(`{"messages":`), ErrEvictData},
		{"array root", types.RelayFormatOpenAI, []byte(`[1,2,3]`), ErrEvictData},
		{"unsupported format", types.RelayFormatRerank, []byte(`{}`), ErrEvictFormat},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := Evict(context.Background(), settings, tc.format, tc.body); !errors.Is(err, tc.want) {
				t.Fatalf("err=%v, want %v", err, tc.want)
			}
		})
	}
	for _, invalid := range []EvictSettings{
		{Limit: 0, LowWatermark: 60, Placeholder: DefaultEvictPlaceholder},
		{Limit: 20, LowWatermark: 0, Placeholder: DefaultEvictPlaceholder},
		{Limit: 20, LowWatermark: 101, Placeholder: DefaultEvictPlaceholder},
		{Limit: 20, KeepNewest: -1, LowWatermark: 60, Placeholder: DefaultEvictPlaceholder},
	} {
		if _, _, err := Evict(context.Background(), invalid, types.RelayFormatOpenAI, evictBody(types.RelayFormatOpenAI, 1)); !errors.Is(err, ErrEvictSettings) {
			t.Fatalf("settings %+v: err=%v", invalid, err)
		}
	}
}
