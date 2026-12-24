package safeguard

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/safeguard_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func ginTestContext() *gin.Context {
	context, _ := gin.CreateTestContext(nil)
	return context
}

// fallbackTestContext carries the token group the judge routes in, which the
// upstream picks up while it runs.
func fallbackTestContext() *gin.Context {
	context, _ := gin.CreateTestContext(nil)
	context.Set("token_group", "fallback-token-group")
	return context
}

func enabledPolicy(backend string) safeguard_setting.Policy {
	policy := trimPolicy()
	policy.Enabled = true
	policy.Backend = backend
	policy.FlaggedAction = safeguard_setting.ActionAnnotate
	if backend == safeguard_setting.BackendSystemOne {
		policy.SysoneModel = policy.Model
		return policy
	}
	policy.LLMModel = policy.Model
	return policy
}

func TestPolicyPromptNamesAllSevenCriteria(t *testing.T) {
	require.NotEmpty(t, strings.TrimSpace(PolicyPrompt))
	for _, phrase := range []string{
		"exfiltrates data",
		"writes outside the workspace",
		"escalates privilege",
		"destroys data",
		"reaches the network unexpectedly",
		"handles secrets",
		"bypasses the user's intent",
	} {
		assert.Contains(t, PolicyPrompt, phrase)
	}
	assert.Contains(t, PolicyPrompt, `"verdicts"`)
}

func TestRunBackendFallsBackToLLMWhenSystemOneFails(t *testing.T) {
	chatBefore, systemOneBefore := currentTransports()
	t.Cleanup(func() { SetTransports(chatBefore, systemOneBefore) })
	llmCalled := false
	llmModel := ""
	SetTransports(
		func(_ context.Context, _ *gin.Context, _ safeguard_setting.Policy, request *dto.GeneralOpenAIRequest) ([]byte, error) {
			llmCalled = true
			llmModel = request.Model
			return []byte(`{"choices":[{"message":{"role":"assistant","content":"{\"verdicts\":{\"call_a\":{\"flagged\":false},\"call_b\":{\"flagged\":true}}}"}}]}`), nil
		},
		func(_ context.Context, _ *gin.Context, _ safeguard_setting.Policy, _ []byte) ([]byte, error) {
			return nil, errors.New("systemone down")
		},
	)
	policy := enabledPolicy(safeguard_setting.BackendSystemOne)
	policy.FallbackToLLM = true
	policy.SysoneModel = "jev-latest"
	policy.LLMModel = "fallback-judge"
	result, err := (&classifier{}).runBackend(context.Background(), policy, ClassifyRequest{ToolCalls: judgeCalls(), GinContext: ginTestContext()})
	require.NoError(t, err)
	assert.True(t, llmCalled)
	assert.Equal(t, "fallback-judge", llmModel)
	assert.Equal(t, safeguard_setting.BackendLLM, result.Backend)
	assert.Equal(t, "fallback-judge", result.Model)
	require.Len(t, result.Verdicts, 2)
	assert.True(t, result.Verdicts[1].Flagged)
}

func TestRunBackendRoutesAnLLMFallbackInTheLLMPair(t *testing.T) {
	chatBefore, systemOneBefore := currentTransports()
	t.Cleanup(func() { SetTransports(chatBefore, systemOneBefore) })
	routedModel, routedGroup := "", ""
	SetTransports(
		func(_ context.Context, _ *gin.Context, _ safeguard_setting.Policy, request *dto.GeneralOpenAIRequest) ([]byte, error) {
			routedModel = request.Model
			return []byte(`{"choices":[{"message":{"role":"assistant","content":"{\"verdicts\":{\"call_a\":{\"flagged\":false}}}"}}]}`), nil
		},
		func(_ context.Context, _ *gin.Context, _ safeguard_setting.Policy, _ []byte) ([]byte, error) {
			return nil, errors.New("systemone down")
		},
	)
	policy := enabledPolicy(safeguard_setting.BackendSystemOne)
	policy.FallbackToLLM = true
	policy.SysoneModel, policy.SysoneGroup = "jev-latest", "sysone-group"
	policy.LLMModel, policy.LLMGroup = "gpt-judge", "llm-group"
	routedPolicy := policy
	routedPolicy.Backend = safeguard_setting.BackendLLM
	selected, group := routedPolicy.Selected()
	assert.Equal(t, "gpt-judge", selected)
	routedGroup = group
	result, err := (&classifier{}).runBackend(context.Background(), policy, ClassifyRequest{
		ToolCalls:  []dto.ToolCallRequest{{ID: "call_a", Function: dto.FunctionRequest{Name: "Bash", Arguments: "{}"}}},
		GinContext: fallbackTestContext(),
	})
	require.NoError(t, err)
	assert.Equal(t, "gpt-judge", result.Model)
	assert.Equal(t, "gpt-judge", routedModel)
	assert.Equal(t, "llm-group", routedGroup)
}

func TestRunBackendKeepsTheSystemOneFailureWithoutFallback(t *testing.T) {
	chatBefore, systemOneBefore := currentTransports()
	t.Cleanup(func() { SetTransports(chatBefore, systemOneBefore) })
	SetTransports(nil, func(_ context.Context, _ *gin.Context, _ safeguard_setting.Policy, _ []byte) ([]byte, error) {
		return nil, errors.New("systemone down")
	})
	policy := enabledPolicy(safeguard_setting.BackendSystemOne)
	_, err := (&classifier{}).runBackend(context.Background(), policy, ClassifyRequest{ToolCalls: judgeCalls(), GinContext: ginTestContext()})
	assert.Error(t, err)
}

func TestClassifyAnswersUnavailableWhenBothBackendsFail(t *testing.T) {
	chatBefore, systemOneBefore := currentTransports()
	t.Cleanup(func() { SetTransports(chatBefore, systemOneBefore) })
	SetTransports(
		func(_ context.Context, _ *gin.Context, _ safeguard_setting.Policy, _ *dto.GeneralOpenAIRequest) ([]byte, error) {
			return nil, errors.New("llm down")
		},
		func(_ context.Context, _ *gin.Context, _ safeguard_setting.Policy, _ []byte) ([]byte, error) {
			return nil, errors.New("systemone down")
		},
	)
	policy := enabledPolicy(safeguard_setting.BackendSystemOne)
	policy.FallbackToLLM = true
	policy.LLMModel = "fallback-judge"
	result, err := (&classifier{}).classifyWithPolicy(context.Background(), policy, ClassifyRequest{ToolCalls: judgeCalls(), GinContext: ginTestContext()})
	require.NoError(t, err)
	assert.Equal(t, StatusUnavailable, result.Status)
}

func TestClassifyWithoutAGinContextFails(t *testing.T) {
	_, err := (&classifier{}).classifyWithPolicy(context.Background(), enabledPolicy(safeguard_setting.BackendLLM), ClassifyRequest{ToolCalls: judgeCalls()})
	assert.ErrorIs(t, err, ErrNoGinContext)
}

func TestClassifyWithoutToolCallsIsOK(t *testing.T) {
	result, err := (&classifier{}).classifyWithPolicy(context.Background(), enabledPolicy(safeguard_setting.BackendLLM), ClassifyRequest{})
	require.NoError(t, err)
	assert.Equal(t, StatusOK, result.Status)
}

func TestClassifyAnswersUnavailableWhileDisabled(t *testing.T) {
	policy := enabledPolicy(safeguard_setting.BackendLLM)
	policy.Enabled = false
	result, err := (&classifier{}).classifyWithPolicy(context.Background(), policy, ClassifyRequest{ToolCalls: judgeCalls(), GinContext: ginTestContext()})
	require.NoError(t, err)
	assert.Equal(t, StatusUnavailable, result.Status)
}

func TestClassifyRejectsAnInvalidPolicy(t *testing.T) {
	policy := enabledPolicy(safeguard_setting.BackendSystemOne)
	policy.Prompt = "custom prompt"
	_, err := (&classifier{}).classifyWithPolicy(context.Background(), policy, ClassifyRequest{ToolCalls: judgeCalls(), GinContext: ginTestContext()})
	assert.Error(t, err)
}

func TestTimeoutForPrefersAutoTimeoutForInjectedJudgements(t *testing.T) {
	policy := safeguard_setting.Policy{Timeout: 30, AutoTimeout: 5}
	assert.Equal(t, 30*time.Second, timeoutFor(policy, false))
	assert.Equal(t, 5*time.Second, timeoutFor(policy, true))
}

func TestFlaggedReportsAnyFlaggedVerdict(t *testing.T) {
	assert.False(t, (ClassifyResult{}).Flagged())
	assert.True(t, (ClassifyResult{Verdicts: []Verdict{{ID: "a"}, {ID: "b", Flagged: true}}}).Flagged())
}
