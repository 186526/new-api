package claude

import (
	"strings"

	"github.com/QuantumNous/new-api/relaykit/types"
)

// StopSequenceResolution is how one OpenAI answer maps onto the Claude
// stop_reason, the sequence that ended it, and the answer text the client
// reads.
type StopSequenceResolution struct {
	StopReason   string
	StopSequence *string
	Text         string
	// Applied is false when the answer is not a stop the requested sequences
	// could have caused. The caller keeps its ordinary finish_reason mapping
	// then, so a max_tokens or tool_calls ending is never relabelled.
	Applied bool
}

// ResolveStopSequence resolves a complete OpenAI answer against the
// stop_sequences the client requested. It returns Applied=false unless the
// answer ended with finish_reason "stop" while sequences were active.
//
// The order matters, and it is the difference between measuring a hit and
// inferring one:
//
//  1. Text that still ends with a requested sequence was not stripped by the
//     upstream. The match is measured, and the sequence is named. A model that
//     writes the string as its own final tokens, without any stop having fired,
//     lands here too; that attribution is the lesser error, because the client
//     asked the upstream to stop on that string and the trimmed text with the
//     named sequence is the outcome it asked for.
//  2. No sequence ends the text, and exactly one was requested: the upstream
//     strips the matched text, so the gateway cannot tell a hit from a natural
//     end. It reports the hit because the client's stop strings were active for
//     the whole generation, and end_turn would erase that fact. Naming the
//     sequence is exact here because there is only one candidate.
//  3. No sequence ends the text and several were requested: the stop_reason is
//     reported for the same reason, and stop_sequence stays nil because naming
//     one of several would be a fabrication.
//  4. Any other finish_reason keeps the ordinary mapping.
func ResolveStopSequence(finishReason string, requested []string, text string) StopSequenceResolution {
	if len(requested) == 0 || !strings.EqualFold(strings.TrimSpace(finishReason), types.FinishReasonStop) {
		return StopSequenceResolution{}
	}
	if matched, stripped, found := trailingStopSequence(text, requested); found {
		return StopSequenceResolution{
			Applied:      true,
			StopReason:   "stop_sequence",
			StopSequence: &matched,
			Text:         stripped,
		}
	}
	if len(requested) == 1 {
		sequence := requested[0]
		return StopSequenceResolution{
			Applied:      true,
			StopReason:   "stop_sequence",
			StopSequence: &sequence,
			Text:         text,
		}
	}
	return StopSequenceResolution{Applied: true, StopReason: "stop_sequence", Text: text}
}

// ResolveStopSequenceWithoutText is ResolveStopSequence for a streamed answer,
// whose text was delivered incrementally and is not held anywhere. Only the
// measured step is unavailable, because a suffix match needs the whole answer;
// the result is case 2, case 3 or no override.
func ResolveStopSequenceWithoutText(finishReason string, requested []string) StopSequenceResolution {
	return ResolveStopSequence(finishReason, requested, "")
}

// trailingStopSequence reports the requested sequence text ends with, and text
// without it. The longest match wins: when both "END" and "###END" end the
// text, the upstream stopped at the earlier position, which is the longer one.
// An empty entry never matches, because every string ends with it.
func trailingStopSequence(text string, requested []string) (string, string, bool) {
	if text == "" {
		return "", text, false
	}
	matched := ""
	for _, sequence := range requested {
		if sequence == "" || len(sequence) <= len(matched) {
			continue
		}
		if strings.HasSuffix(text, sequence) {
			matched = sequence
		}
	}
	if matched == "" {
		return "", text, false
	}
	return matched, strings.TrimSuffix(text, matched), true
}
