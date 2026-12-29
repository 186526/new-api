package dubias

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestProbePreflight(t *testing.T) {
	texts, err := ProbeTexts()
	require.NoError(t, err)
	require.Len(t, texts, 22)
	require.Equal(t, "Reply with OK.\n<<<\n\n>>>", texts[0])
	require.Equal(t, texts[0], texts[21])
	require.NotEqual(t, texts[0], texts[1])
	texts[0] = "mutated"
	next, err := ProbeTexts()
	require.NoError(t, err)
	require.Equal(t, texts[21], next[0])
}

func TestProbeMissingBaseline(t *testing.T) {
	var requests atomic.Int32
	result := Probe(t.Context(), "gpt-5", 3, func(context.Context, string) ProbeUsage {
		requests.Add(1)
		return ProbeUsage{}
	})
	require.Equal(t, "insufficient", result.Status)
	require.EqualValues(t, 1, requests.Load())
}

// These observations and confidences come from running the pinned
// tokenizer-posterior.ts with the first control alone and batches of three.
func TestProbeUpstreamVectors(t *testing.T) {
	bank, err := offlineBank()
	require.NoError(t, err)
	expected := map[string]int{
		"my-prose": 39, "ko-casual": 29, "pa-prose": 38,
		"bo-prose": 58, "te-prose": 27, "th-prose": 37,
		"zh-chemistry": 53, "gen-han-3": 48, "zh-rare-chars": 41,
		"emoji-hearts": 35, "zh-surnames": 35, "hu-prose": 45,
	}
	observed := map[string]int{bank.text(-1): 13}
	for index, probe := range bank.Probes {
		if tokens, ok := expected[probe.ID]; ok {
			observed[bank.text(index)] = tokens
		}
	}
	var lock sync.Mutex
	var requests []string
	result := Probe(t.Context(), "openai/gpt-5:flex", 3, func(_ context.Context, text string) ProbeUsage {
		lock.Lock()
		requests = append(requests, text)
		lock.Unlock()
		tokens, ok := observed[text]
		if !ok {
			return ProbeUsage{}
		}
		return ProbeUsage{Input: &tokens}
	})
	require.Len(t, requests, 14)
	require.Equal(t, requests[0], requests[13])
	require.Equal(t, "shared", result.Status)
	require.Equal(t, []string{"o200k_base"}, result.Models)
	require.InDelta(t, 0.9937237744742434, result.Confidence, 1e-12)
}

func TestProbeClassifier(t *testing.T) {
	bank, err := offlineBank()
	require.NoError(t, err)
	for _, fixture := range []struct {
		name, model, status string
		calls               int
		confidence          float64
	}{
		{"different class", "qwen3-32b", "mismatch", 14, 0.9937237744742434},
		{"relative", "gpt-5", "insufficient", 22, 0.8099151997958963},
		{"alien", "claude-4", "unknown", 8, 0.9999974909580955},
		{"single", "phi-2", "match", 14, 0.9936607914782273},
		{"drift", "gpt-5", "drift", 14, 0},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			counts := map[string]int{}
			for index := range bank.Probes {
				count := bank.Classes[0].Counts[index]
				switch fixture.name {
				case "alien":
					count = bank.Classes[(index*17)%len(bank.Classes)].Counts[index]
				case "relative":
					if index%3 == 0 {
						count += 2
					}
				case "single":
					count = bank.Classes[4].Counts[index]
				}
				counts[bank.text(index)] = count
			}
			var requests atomic.Int32
			result := Probe(t.Context(), fixture.model, 3, func(_ context.Context, text string) ProbeUsage {
				attempt := requests.Add(1)
				tokens := 13 + counts[text]
				if fixture.name == "drift" && attempt > 1 && text == bank.text(-1) {
					tokens++
				}
				return ProbeUsage{Input: &tokens}
			})
			require.Equal(t, fixture.status, result.Status)
			require.InDelta(t, fixture.confidence, result.Confidence, 1e-12)
			require.EqualValues(t, fixture.calls, requests.Load())
		})
	}
}

func TestProbeStopsOnChangedEvidence(t *testing.T) {
	for _, scenario := range []string{"model", "protocol", "canceled", "missing", "negative"} {
		t.Run(scenario, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			calls := 0
			expected := "inconsistent"
			result := Probe(ctx, "gpt-5", 1, func(context.Context, string) ProbeUsage {
				calls++
				usage := ProbeUsage{Model: "gpt-5", Protocol: "chat", Input: new(13)}
				if calls == 1 {
					return usage
				}
				switch scenario {
				case "model":
					usage.Model = "other"
				case "protocol":
					usage.Protocol = "responses"
				case "canceled":
					cancel()
					expected = "insufficient"
				case "missing":
					usage.Input = nil
					expected = "insufficient"
				case "negative":
					usage.Input = new(-1)
					expected = "insufficient"
				}
				return usage
			})
			require.Equal(t, 2, calls)
			require.Equal(t, expected, result.Status)
		})
	}
}

func TestProbeAliasesAndStopConditions(t *testing.T) {
	_, err := loadTokenizerBank(tokenizerData[:100])
	require.ErrorContains(t, err, "checksum")
	bank, err := offlineBank()
	require.NoError(t, err)
	for model, expected := range map[string][]string{
		"deepseek-r1-distill":        nil,
		"deepseek-r1":                {"deepseek-v3"},
		"google/gemini-2.5-pro:free": {"gemma3"},
		"GLM-4.7-flash":              {"glm-5"},
		"GLM-4.5":                    {"glm-4"},
	} {
		classes, _ := bank.expected(model)
		require.Equal(t, expected, classes)
	}
	result := posterior{classes: []classScore{{exact: 0.99}}}
	require.False(t, result.done(3))
	require.True(t, result.done(4))
	result.classes[0].exact = 0.989
	require.False(t, result.done(19))
	require.True(t, result.done(20))
}

func TestProbeBatchWaitsForControlAndStopsOnMissingEvidence(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var entered atomic.Int32
	var started atomic.Bool
	ready := make(chan struct{})
	result := Probe(ctx, "gpt-5", 8, func(ctx context.Context, text string) ProbeUsage {
		if text == "Reply with OK.\n<<<\n\n>>>" {
			started.Store(true)
			return ProbeUsage{Input: new(13)}
		}
		if !started.Load() {
			t.Error("sent before control")
		}
		if entered.Add(1) == 3 {
			close(ready)
		}
		select {
		case <-ready:
		case <-ctx.Done():
		}
		return ProbeUsage{}
	})
	require.NoError(t, ctx.Err())
	require.EqualValues(t, 3, entered.Load())
	require.Equal(t, "insufficient", result.Status)
}
