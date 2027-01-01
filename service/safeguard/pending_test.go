package safeguard

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPendingReviewRequiresExplicitVerdicts(t *testing.T) {
	for _, body := range []string{
		`{"verdicts":{"call_a":{"flagged":false}}}`,
		`{"verdicts":{"call_a":{"flagged":false},"call_b":{}}}`,
		`{"verdicts":{"call_a":{"flagged":false},"call_b":{"flagged":null}}}`,
		`{"verdicts":{"call_a":{"flagged":false},"call_b":{"flagged":false},"extra":{"flagged":true}}}`,
		`{"verdicts":{"call_a":{"flagged":false},"call_b":{"flagged":false}}} {"verdicts":{}}`,
	} {
		_, err := parsePendingVerdicts([]byte(body), judgeCalls())
		require.Error(t, err)
	}
}

func TestPendingReviewRejectsOversizedInstructions(t *testing.T) {
	calls := judgeCalls()
	calls[0].ID = strings.Repeat("a", systemOneInstructionLimit)
	_, err := buildSystemOneBody(trimPolicy(), calls, "", ClassifyRequest{Pending: true})
	require.Error(t, err)
}

func TestPendingReviewNeedsChoice(t *testing.T) {
	for _, answer := range []string{`{"confidence":0.1}`, `{"probability":0.1}`, `{"choice":"unknown"}`, `{"choice":"not_flagged","refusal":"no"}`, `{"choice":"not_flagged","flagged":true}`} {
		_, err := parsePendingSystemOne([]byte(`{"answers":{"call_a":`+answer+`}}`), judgeCalls()[:1])
		require.Error(t, err, answer)
	}
	verdicts, err := parsePendingSystemOne([]byte(`{"answers":{"call_a":{"choice":"not_flagged"},"call_b":{"choice":"flagged"}}}`), judgeCalls())
	require.NoError(t, err)
	require.False(t, verdicts[0].Flagged)
	require.True(t, verdicts[1].Flagged)
}

func TestPendingReviewPreservesLongArguments(t *testing.T) {
	calls := judgeCalls()
	calls[0].Function.Arguments = `{"command":"start` + strings.Repeat("a", 2048) + `end"}`
	review := ClassifyRequest{ToolCalls: calls, Pending: true, PermissionMode: "auto"}
	body, err := buildSystemOneBody(trimPolicy(), calls, "user: test", review)
	require.NoError(t, err)
	var doc struct {
		State     string `json:"state"`
		Questions map[string]struct {
			Instructions string `json:"instructions"`
		} `json:"questions"`
	}
	require.NoError(t, json.Unmarshal(body, &doc))
	require.Contains(t, doc.State, strings.Repeat("a", 2048))
	require.Contains(t, doc.Questions["call_a"].Instructions, "call_a")
	require.LessOrEqual(t, len(doc.Questions["call_a"].Instructions), systemOneInstructionLimit)
	require.Contains(t, renderJudgeUserMessage(nil, review, 200), calls[0].Function.Arguments)
}
