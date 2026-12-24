package safeguard_setting

import (
	"strconv"
	"testing"

	"github.com/QuantumNous/new-api/setting/config"
	"github.com/stretchr/testify/require"
)

func validPolicy() Policy {
	return Policy{
		Enabled:         true,
		Backend:         BackendSystemOne,
		SysoneModel:     "jev-latest",
		SysoneGroup:     "default",
		Timeout:         30,
		AutoTimeout:     5,
		AutoRatePerMin:  20,
		MaxTokens:       4096,
		TranscriptChars: 24000,
		EntryChars:      2000,
		ToolResultChars: 500,
		FlaggedAction:   ActionAnnotate,
	}
}

func TestSelectedReadsTheBackendPair(t *testing.T) {
	policy := validPolicy()
	policy.LLMModel = "gpt-5-mini"
	policy.LLMGroup = "llm"

	model, group := policy.Selected()
	if model != "jev-latest" || group != "default" {
		t.Fatalf("systemone backend selected %q/%q", model, group)
	}

	policy.Backend = BackendLLM
	model, group = policy.Selected()
	if model != "gpt-5-mini" || group != "llm" {
		t.Fatalf("llm backend selected %q/%q", model, group)
	}
}

func TestSelectedFallsBackToTheLegacyPair(t *testing.T) {
	policy := validPolicy()
	policy.SysoneModel = ""
	policy.SysoneGroup = ""
	policy.Model = "jev-latest"
	policy.Group = "default"

	model, group := policy.Selected()
	if model != "jev-latest" || group != "default" {
		t.Fatalf("legacy pair answered %q/%q", model, group)
	}

	policy.Backend = BackendLLM
	policy.Model = "legacy-llm"
	policy.Group = "legacy"
	model, group = policy.Selected()
	if model != "legacy-llm" || group != "legacy" {
		t.Fatalf("llm backend legacy pair answered %q/%q", model, group)
	}
}

// A legacy pair belongs to the backend it judged before the split. Once the
// other backend has its own model, the legacy one must not be lent to it.
func TestSelectedNeverLendsTheLegacyPairToTheOtherBackend(t *testing.T) {
	policy := validPolicy()
	policy.Backend = BackendLLM
	policy.SysoneModel = "jev-latest"
	policy.SysoneGroup = "default"
	policy.LLMModel = ""
	policy.LLMGroup = ""
	policy.Model = "jev-latest"
	policy.Group = "default"

	model, group := policy.Selected()
	if model != "" || group != "" {
		t.Fatalf("llm backend borrowed %q/%q from the systemone pair", model, group)
	}
}

func TestSelectedNeverBorrowsTheLegacyGroupForASavedModel(t *testing.T) {
	policy := validPolicy()
	policy.Model = "jev-latest"
	policy.Group = "sysone-group"
	policy.SysoneModel = "jev-v2"
	policy.SysoneGroup = ""

	model, group := policy.Selected()
	if model != "jev-v2" || group != "" {
		t.Fatalf("saved model answered %q/%q, want jev-v2 with the token's own group", model, group)
	}

	policy.Backend = BackendLLM
	policy.LLMModel = "gpt-judge"
	policy.LLMGroup = ""
	model, group = policy.Selected()
	if model != "gpt-judge" || group != "" {
		t.Fatalf("llm backend answered %q/%q, want gpt-judge with the token's own group", model, group)
	}
}

func TestSelectedPrefersTheNewPairOverTheLegacyOne(t *testing.T) {
	policy := validPolicy()
	policy.Model = "legacy"
	policy.Group = "legacy"

	model, _ := policy.Selected()
	if model != "jev-latest" {
		t.Fatalf("new pair was overridden by the legacy pair: %q", model)
	}
}

func TestValidateRequiresTheSelectedModel(t *testing.T) {
	policy := validPolicy()
	policy.SysoneModel = ""
	if problem := Validate(policy); problem != "sysone_model is required for the systemone backend" {
		t.Fatalf("systemone without a model answered %q", problem)
	}

	policy = validPolicy()
	policy.Backend = BackendLLM
	if problem := Validate(policy); problem != "llm_model is required for the llm backend" {
		t.Fatalf("llm without a model answered %q", problem)
	}
}

func TestValidateAcceptsADisabledPolicyWithoutModels(t *testing.T) {
	policy := validPolicy()
	policy.Enabled = false
	policy.SysoneModel = ""
	policy.LLMModel = ""
	policy.Model = ""
	if problem := Validate(policy); problem != "" {
		t.Fatalf("a disabled policy without a model answered %q", problem)
	}
}

func TestToolResultCharsKeepsZero(t *testing.T) {
	previous := Get()
	t.Cleanup(func() {
		Activate(previous)
		require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{"safeguard_setting.tool_result_chars": strconv.Itoa(previous.ToolResultChars)}))
		UpdateAndSync()
	})
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		"safeguard_setting.enabled":           "true",
		"safeguard_setting.backend":           "systemone",
		"safeguard_setting.sysone_model":      "jev-latest",
		"safeguard_setting.sysone_group":      "default",
		"safeguard_setting.tool_result_chars": "0",
	}))
	UpdateAndSync()
	if kept := Get().ToolResultChars; kept != 0 {
		t.Fatalf("tool_result_chars 0 came back as %d", kept)
	}
}

func TestValidateAcceptsTheLegacyPairDuringUpgrade(t *testing.T) {
	policy := validPolicy()
	policy.SysoneModel = ""
	policy.Model = "jev-latest"
	if problem := Validate(policy); problem != "" {
		t.Fatalf("legacy pair refused: %q", problem)
	}
}

func TestValidateRejectsFallbackWithoutALlmModel(t *testing.T) {
	policy := validPolicy()
	policy.FallbackToLLM = true
	if problem := Validate(policy); problem != "llm_model is required when fallback_to_llm is on" {
		t.Fatalf("fallback without llm_model answered %q", problem)
	}

	policy.LLMModel = "gpt-5-mini"
	if problem := Validate(policy); problem != "" {
		t.Fatalf("configured fallback refused: %q", problem)
	}
}

func TestValidateRejectsAPromptOnSystemOne(t *testing.T) {
	policy := validPolicy()
	policy.Prompt = "judge this"
	if problem := Validate(policy); problem != "a custom prompt applies only to the llm backend" {
		t.Fatalf("systemone prompt answered %q", problem)
	}

	policy.Backend = BackendLLM
	policy.LLMModel = "gpt-5-mini"
	if problem := Validate(policy); problem != "" {
		t.Fatalf("llm prompt refused: %q", problem)
	}
}

// A save writes the new keys, and the next option reload must not restore the
// legacy pair over them.
func TestLegacyPairDoesNotOverrideSavedKeysOnReload(t *testing.T) {
	stored := map[string]string{}
	stored["sysone_model"] = "jev-latest"
	stored["sysone_group"] = "default"
	stored["model"] = "old-model"
	stored["group"] = "old-group"

	candidate := validPolicy()
	if err := config.UpdateConfigFromMap(&candidate, stored); err != nil {
		t.Fatalf("load stored options: %v", err)
	}
	if model, _ := candidate.Selected(); model != "jev-latest" {
		t.Fatalf("first load selected %q", model)
	}

	reloaded := validPolicy()
	if err := config.UpdateConfigFromMap(&reloaded, stored); err != nil {
		t.Fatalf("reload stored options: %v", err)
	}
	if model, _ := reloaded.Selected(); model != "jev-latest" {
		t.Fatalf("reload selected %q", model)
	}
}
