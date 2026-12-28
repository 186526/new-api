package dto

import (
	"encoding/json"
	"testing"
)

func TestUsageCacheReadRoundTrip(t *testing.T) {
	for _, raw := range []string{`{}`, `{"cached_tokens":null}`, `{"cached_tokens":0}`, `{"cached_tokens":12}`} {
		var original, decoded InputTokenDetails
		if err := json.Unmarshal([]byte(raw), &original); err != nil {
			t.Fatal(err)
		}
		encoded, err := json.Marshal(original)
		if err != nil {
			t.Fatal(err)
		}
		if err = json.Unmarshal(encoded, &decoded); err != nil {
			t.Fatal(err)
		}
		if original != decoded {
			t.Errorf("%s round trip changed cache evidence: %s", raw, encoded)
		}
	}
}

func TestStreamUsageExplicitMiss(t *testing.T) {
	for _, name := range []string{"prompt_tokens_details", "input_tokens_details"} {
		t.Run(name, func(t *testing.T) {
			var incoming Usage
			if err := json.Unmarshal([]byte(`{"prompt_tokens":100,"`+name+`":{"cached_tokens":0}}`), &incoming); err != nil {
				t.Fatal(err)
			}
			merged := MergeUsageNonZero(nil, &incoming)
			if !merged.PromptTokensDetails.CacheReadReported && (merged.InputTokensDetails == nil || !merged.InputTokensDetails.CacheReadReported) {
				t.Fatal("merged usage lacks explicit cache miss")
			}
		})
	}
}
