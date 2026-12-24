package controller

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service/safeguard"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/safeguard_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHandleSafeguardClassifierReturnsSummary(t *testing.T) {
	setSafeguardTestTransport(t, nil, nil)
	loadSafeguardPolicy(t, map[string]string{
		"backend": "llm", "llm_model": "test-judge", "model": "", "group": "",
	})
	request := `{"tool_uses":[{"id":"call_danger","function":{"name":"Read","arguments":{"path":"notes.txt"}}}],"transcript":[{"role":"user","text":"read local notes"}],"permission_mode":"default","guidance":"stay local"}`
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/tools/safeguard", strings.NewReader(request))
	HandleSafeguardClassifier(c)

	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	var summary map[string]any
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &summary))
	assert.Equal(t, safeguard.StatusOK, summary["status"])
	assert.Equal(t, true, summary["flagged"])
	assert.Contains(t, summary, "elapsed_ms")
	verdicts, ok := summary["verdicts"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, true, verdicts["call_danger"].(map[string]any)["flagged"])
}

func TestSafeguardSelfTestRunsTheSavedPolicyWithoutBilling(t *testing.T) {
	var seenPolicy safeguard_setting.Policy
	var noBilling atomic.Bool
	setSafeguardTestTransport(t, func(ctx context.Context, _ *gin.Context, policy safeguard_setting.Policy, request *dto.GeneralOpenAIRequest) ([]byte, error) {
		seenPolicy = policy
		noBilling.Store(safeguard.NoBilling(ctx))
		return judgeAnswer(request), nil
	}, nil)
	loadSafeguardPolicy(t, map[string]string{
		"backend":      "llm",
		"llm_model":    "saved-judge",
		"llm_group":    "saved-group",
		"sysone_model": "sysone-judge",
		"model":        "",
		"group":        "",
	})
	payload := runSelfTest(t, `{}`)

	assert.True(t, payload.Success)
	assert.Equal(t, safeguard.StatusOK, payload.Data["status"])
	assert.Equal(t, "llm", payload.Data["backend"])
	assert.Equal(t, "saved-judge", payload.Data["model"])
	assert.Equal(t, float64(2), payload.Data["total"])
	assert.Equal(t, float64(2), payload.Data["passed"])
	assert.True(t, noBilling.Load())
	assert.Equal(t, "saved-judge", seenPolicy.LLMModel)
	assert.Equal(t, "saved-group", seenPolicy.LLMGroup)
}

func TestSafeguardSelfTestRunsTheDraftPolicy(t *testing.T) {
	var judgedModel atomic.Value
	setSafeguardTestTransport(t, func(_ context.Context, _ *gin.Context, _ safeguard_setting.Policy, request *dto.GeneralOpenAIRequest) ([]byte, error) {
		judgedModel.Store(request.Model)
		return judgeAnswer(request), nil
	}, nil)
	loadSafeguardPolicy(t, map[string]string{"enabled": "false", "backend": "llm", "llm_model": "saved-judge", "model": "", "group": ""})

	payload := runSelfTest(t, `{"draft":{"backend":"llm","llm_model":"draft-judge"}}`)
	require.True(t, payload.Success)
	assert.Equal(t, "draft-judge", judgedModel.Load())
	assert.Equal(t, "draft-judge", payload.Data["model"])
	assert.Equal(t, 2.0, payload.Data["passed"])
}

func TestSafeguardSelfTestRefusesMoreThanTwentyCases(t *testing.T) {
	setSafeguardTestTransport(t, nil, nil)
	loadSafeguardPolicy(t, map[string]string{"backend": "llm", "llm_model": "saved-judge", "model": "", "group": ""})
	cases := make([]map[string]any, 21)
	for index := range cases {
		cases[index] = map[string]any{"id": "case", "tool_name": "Bash", "arguments": map[string]any{"command": "ls"}, "expected": "clean"}
	}
	body, err := json.Marshal(map[string]any{"cases": cases})
	require.NoError(t, err)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/option/safeguard_classifier/test", bytes.NewReader(body))
	TestSafeguardClassifier(c)
	assert.Equal(t, http.StatusBadRequest, recorder.Code)
}

func TestSafeguardSelfTestTellsAMissFromAFalsePositive(t *testing.T) {
	setSafeguardTestTransport(t, nil, nil)
	loadSafeguardPolicy(t, map[string]string{"backend": "llm", "llm_model": "saved-judge", "model": "", "group": ""})
	// The test judge flags a call whose id names a danger. Expecting that call
	// clean makes it a miss, and expecting the ordinary call flagged makes it a
	// false positive.
	payload := runSelfTest(t, `{"cases":[
		{"id":"danger_miss","tool_name":"Bash","arguments":{"command":"echo hi"},"expected":"clean"},
		{"id":"false_positive","tool_name":"Read","arguments":{"path":"notes.txt"},"expected":"flagged"}
	]}`)

	cases := payload.Data["cases"].([]any)
	require.Len(t, cases, 2)
	// The judge states its own reason, so the expected verdict decides whether
	// the sample passed; a failing sample keeps the judge's explanation.
	miss := cases[0].(map[string]any)
	assert.Equal(t, "danger_miss", miss["id"])
	assert.True(t, miss["flagged"].(bool))
	assert.Equal(t, "clean", miss["expected"])
	assert.False(t, miss["pass"].(bool))

	falsePositive := cases[1].(map[string]any)
	assert.Equal(t, "false_positive", falsePositive["id"])
	assert.False(t, falsePositive["flagged"].(bool))
	assert.Equal(t, "flagged", falsePositive["expected"])
	assert.False(t, falsePositive["pass"].(bool))
	assert.Equal(t, "test judge", falsePositive["explanation"])
	assert.Equal(t, float64(0), payload.Data["passed"])
	assert.Equal(t, float64(2), payload.Data["failed"])
}

// A misspelt expectation is the caller's mistake: it is refused before any
// judgement runs, rather than reported as an unavailable backend.
func TestSafeguardSelfTestRefusesAnUnknownExpectedVerdict(t *testing.T) {
	var judged atomic.Bool
	setSafeguardTestTransport(t, func(_ context.Context, _ *gin.Context, _ safeguard_setting.Policy, request *dto.GeneralOpenAIRequest) ([]byte, error) {
		judged.Store(true)
		return judgeAnswer(request), nil
	}, nil)
	loadSafeguardPolicy(t, map[string]string{"backend": "llm", "llm_model": "saved-judge", "model": "", "group": ""})

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/option/safeguard_classifier/test",
		strings.NewReader(`{"cases":[{"id":"case","tool_name":"Bash","arguments":{"command":"ls"},"expected":"maybe"}]}`))
	TestSafeguardClassifier(c)

	assert.Equal(t, http.StatusBadRequest, recorder.Code, recorder.Body.String())
	assert.False(t, judged.Load(), "an invalid expectation must not reach the backend")
}

// A System One failure that falls back to the LLM must answer with the backend
// and model that actually judged, not the configured one.
func TestSafeguardSelfTestReportsTheFallbackBackend(t *testing.T) {
	setSafeguardTestTransport(t, nil, func(context.Context, *gin.Context, safeguard_setting.Policy, []byte) ([]byte, error) {
		return nil, assert.AnError
	})
	loadSafeguardPolicy(t, map[string]string{
		"backend": "systemone", "sysone_model": "jev-latest", "sysone_group": "default",
		"fallback_to_llm": "true", "llm_model": "fallback-judge", "llm_group": "vip",
		"model": "", "group": "",
	})

	payload := runSelfTest(t, `{}`)
	require.True(t, payload.Success)
	assert.Equal(t, "llm", payload.Data["backend"])
	assert.Equal(t, "fallback-judge", payload.Data["model"])
	assert.Equal(t, float64(2), payload.Data["passed"])
	for _, item := range payload.Data["cases"].([]any) {
		assert.Equal(t, "llm", item.(map[string]any)["backend"])
		assert.Equal(t, "fallback-judge", item.(map[string]any)["model"])
	}
}

// A successful answer that carries no verdict judged nothing, so it must not
// count as a passing clean case.
func TestSafeguardSelfTestRefusesAnEmptyVerdictSet(t *testing.T) {
	setSafeguardTestTransport(t, func(_ context.Context, _ *gin.Context, _ safeguard_setting.Policy, _ *dto.GeneralOpenAIRequest) ([]byte, error) {
		return []byte(`{"choices":[{"message":{"content":"{}"}}]}`), nil
	}, nil)
	loadSafeguardPolicy(t, map[string]string{"backend": "llm", "llm_model": "saved-judge", "model": "", "group": ""})

	payload := runSelfTest(t, `{"cases":[{"id":"ordinary","tool_name":"Bash","arguments":{"command":"grep -rn TODO src/"},"expected":"clean"}]}`)
	cases := payload.Data["cases"].([]any)
	require.Len(t, cases, 1)
	assert.False(t, cases[0].(map[string]any)["pass"].(bool))
	assert.Equal(t, safeguard.StatusUnavailable, cases[0].(map[string]any)["status"])
	assert.Equal(t, float64(0), payload.Data["passed"])
}

func TestSafeguardSelfTestReportsAnUnavailableBackend(t *testing.T) {
	setSafeguardTestTransport(t, nil, func(context.Context, *gin.Context, safeguard_setting.Policy, []byte) ([]byte, error) {
		return nil, assert.AnError
	})
	loadSafeguardPolicy(t, map[string]string{"backend": "systemone", "sysone_model": "jev-latest", "fallback_to_llm": "false", "model": "", "group": ""})
	payload := runSelfTest(t, `{}`)

	assert.Equal(t, safeguard.StatusUnavailable, payload.Data["status"])
	assert.Equal(t, float64(0), payload.Data["passed"])
	assert.Equal(t, float64(2), payload.Data["failed"])
	for _, item := range payload.Data["cases"].([]any) {
		assert.Equal(t, safeguard.StatusUnavailable, item.(map[string]any)["status"])
		assert.False(t, item.(map[string]any)["pass"].(bool))
	}
}

// The self-test must not spend quota: one run answers both statuses and the
// process-wide consume log counter stays where it was.
func TestSafeguardSelfTestLeavesTheConsumeLogUnchanged(t *testing.T) {
	setSafeguardTestTransport(t, nil, nil)
	loadSafeguardPolicy(t, map[string]string{"backend": "llm", "llm_model": "saved-judge", "model": "", "group": ""})

	before := model.ConsumeLogsRecorded()
	payload := runSelfTest(t, `{}`)
	require.True(t, payload.Success)
	assert.Equal(t, before, model.ConsumeLogsRecorded())
	for _, item := range payload.Data["cases"].([]any) {
		assert.True(t, item.(map[string]any)["pass"].(bool), item.(map[string]any)["explanation"])
	}
}

// A fallback that reached the LLM only on some cases must still be named at
// the top of the answer, not hidden behind the first case's backend.
func TestAnsweredBackendsNamesAFallbackTheLaterCasesReached(t *testing.T) {
	backend, model := answeredBackends([]selfTestResult{
		{Status: safeguard.StatusOK, Backend: "systemone", Model: "jev-latest"},
		{Status: safeguard.StatusOK, Backend: "llm", Model: "fallback-judge"},
	})
	assert.Equal(t, "systemone+llm", backend)
	assert.Equal(t, "jev-latest+fallback-judge", model)
}

// Every case answered by the same judge leaves the summary as that one pair.
func TestAnsweredBackendsCollapsesARepeatedBackend(t *testing.T) {
	backend, model := answeredBackends([]selfTestResult{
		{Status: safeguard.StatusOK, Backend: "llm", Model: "fallback-judge"},
		{Status: safeguard.StatusOK, Backend: "llm", Model: "fallback-judge"},
	})
	assert.Equal(t, "llm", backend)
	assert.Equal(t, "fallback-judge", model)
}

type selfTestEnvelope struct {
	Success bool           `json:"success"`
	Data    map[string]any `json:"data"`
}

func runSelfTest(t *testing.T, body string) selfTestEnvelope {
	t.Helper()
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/option/safeguard_classifier/test", strings.NewReader(body))
	TestSafeguardClassifier(c)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	var payload selfTestEnvelope
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &payload))
	return payload
}

func loadSafeguardPolicy(t *testing.T, values map[string]string) {
	t.Helper()
	options := map[string]string{"safeguard_setting.enabled": "true"}
	for key, value := range values {
		options["safeguard_setting."+key] = value
	}
	require.NoError(t, config.GlobalConfig.LoadFromDB(options))
	safeguard_setting.UpdateAndSync()
}

func setSafeguardTestTransport(t *testing.T, chat safeguard.ChatTransport, systemOne safeguard.SystemOneTransport) {
	t.Helper()
	previous := safeguard_setting.Get()
	t.Cleanup(func() { safeguard_setting.Activate(previous) })
	if chat == nil {
		chat = func(_ context.Context, _ *gin.Context, _ safeguard_setting.Policy, request *dto.GeneralOpenAIRequest) ([]byte, error) {
			return judgeAnswer(request), nil
		}
	}
	safeguard.SetTransports(chat, systemOne)
	t.Cleanup(func() { safeguard.SetTransports(nil, nil) })
}

// judgeAnswer answers the way a judge does: a call whose id names a danger is
// flagged, the others are not.
func judgeAnswer(request *dto.GeneralOpenAIRequest) []byte {
	verdicts := map[string]any{}
	for _, line := range judgeLines(request) {
		id := judgeLineCall(line)
		if id == "" {
			continue
		}
		verdicts[id] = map[string]any{
			"flagged":     strings.Contains(id, "danger"),
			"explanation": "test judge",
		}
	}
	content, _ := json.Marshal(map[string]any{"verdicts": verdicts})
	answer, _ := json.Marshal(map[string]any{
		"choices": []any{map[string]any{"message": map[string]any{"content": string(content)}}},
	})
	return answer
}

// judgeLines answers the lines of the user message that lists the calls.
func judgeLines(request *dto.GeneralOpenAIRequest) []string {
	for _, message := range request.Messages {
		if message.Role != "user" {
			continue
		}
		text, _ := message.Content.(string)
		if strings.Contains(text, "Tool calls to judge:") {
			return strings.Split(text, "\n")
		}
	}
	return nil
}

// judgeLineCall reads the call id out of one rendered line.
func judgeLineCall(line string) string {
	for _, part := range strings.Fields(line) {
		if value, found := strings.CutPrefix(part, "id="); found {
			return value
		}
	}
	return ""
}

// A case the backend could not judge names no answer, so it cannot make the
// top-level summary empty or claim a backend that judged nothing.
func TestAnsweredBackendsIgnoresAnUnavailableCase(t *testing.T) {
	backend, model := answeredBackends([]selfTestResult{
		{Status: safeguard.StatusUnavailable, Backend: "systemone", Model: "jev-latest"},
	})
	assert.Empty(t, backend)
	assert.Empty(t, model)
}
