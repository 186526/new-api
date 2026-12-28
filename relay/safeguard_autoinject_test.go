package relay

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"

	"github.com/186526/new-api/service"
	"testing"

	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/service/safeguard"
	"github.com/186526/new-api/setting/safeguard_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestToolUsesOfRequestReadsChatAndClaudeToolCalls(t *testing.T) {
	chat := &dto.GeneralOpenAIRequest{Model: "m", Messages: []dto.Message{{
		Role:    "assistant",
		Content: "checking",
	}}}
	chat.Messages[0].SetToolCalls([]dto.ToolCallRequest{{
		ID: "call_1", Type: "function", Function: dto.FunctionRequest{Name: "Read", Arguments: `{"path":"a"}`},
	}})
	uses := ToolUsesOfRequest(chat)
	require.Len(t, uses, 1)
	assert.Equal(t, "call_1", uses[0].ID)
	assert.Equal(t, "Read", uses[0].Function.Name)

	claude := &dto.ClaudeRequest{Model: "m", Messages: []dto.ClaudeMessage{{
		Role: "assistant",
		Content: []dto.ClaudeMediaMessage{{
			Type: "tool_use", Id: "toolu_1", Name: "Bash", Input: map[string]any{"command": "ls"},
		}},
	}}}
	uses = ToolUsesOfRequest(claude)
	require.Len(t, uses, 1)
	assert.Equal(t, "toolu_1", uses[0].ID)
	assert.JSONEq(t, `{"command":"ls"}`, uses[0].Function.Arguments)
}

func TestAutoJudgeSkipsWithoutToolUsesOrWithTheSwitchOff(t *testing.T) {
	previous := safeguard_setting.Get()
	t.Cleanup(func() { safeguard_setting.Activate(previous) })

	disabled := previous
	disabled.Enabled = false
	safeguard_setting.Activate(disabled)
	c := safeguardContext(t)
	AutoJudgeRequest(c, &relaycommon.RelayInfo{})
	_, found := AutoVerdictOf(c)
	assert.False(t, found, "a disabled classifier stores no verdict")
}

func TestAutoJudgeStoresFlaggedVerdictAndKeepsTheAnswer(t *testing.T) {
	previous := safeguard_setting.Get()
	t.Cleanup(func() { safeguard_setting.Activate(previous) })
	policy := previous
	policy.Enabled = true
	policy.Model = "judge"
	policy.Group = "default"
	policy.Backend = safeguard_setting.BackendLLM
	policy.FlaggedAction = safeguard_setting.ActionBlock
	safeguard_setting.Activate(policy)
	t.Cleanup(func() { safeguard.SetTransports(relaySafeguardChat, relaySafeguardSystemOne) })
	safeguard.SetTransports(func(context.Context, *gin.Context, safeguard_setting.Policy, *dto.GeneralOpenAIRequest) ([]byte, error) {
		return []byte(`{"choices":[{"message":{"content":"{\"verdicts\":{\"call_1\":{\"flagged\":true,\"explanation\":\"network\"}}}"}}]}`), nil
	}, nil)

	c := safeguardContext(t)
	c.Set(autoJudgeSwitchKey, true)
	request := &dto.GeneralOpenAIRequest{Model: "m", Messages: []dto.Message{{
		Role: "user", Content: "read the notes",
	}}}
	request.Messages = append(request.Messages, dto.Message{Role: "assistant", Content: "reading"})
	request.Messages[1].SetToolCalls([]dto.ToolCallRequest{{
		ID: "call_1", Type: "function", Function: dto.FunctionRequest{Name: "Read", Arguments: `{"path":"notes.txt"}`},
	}})
	AutoJudgeRequest(c, &relaycommon.RelayInfo{TokenId: 3, Request: request})
	assert.NoError(t, c.Request.Context().Err(), "the judgment must leave the client's context usable for the upstream")
	verdict, found := AutoVerdictOf(c)
	require.True(t, found)
	require.Equal(t, safeguard.StatusOK, verdict.Status, verdict.FailedTo)
	assert.True(t, verdict.Flagged)
	assert.Equal(t, safeguard_setting.ActionBlock, verdict.Action)
	require.Len(t, verdict.Results, 1)
	assert.Equal(t, "call_1", verdict.Results[0].ID)
}

func TestAttachAutoVerdictWritesTheJudgementOnce(t *testing.T) {
	c := safeguardContext(t)
	c.Set(autoVerdictKey, &AutoVerdict{Status: safeguard.StatusOK})
	body := []byte(`{"type":"message","content":[]}`)
	attached := AttachAutoVerdict(c, body)
	assert.Contains(t, string(attached), AutoVerdictMember)
	assert.Equal(t, `{"type":"message","content":[]}`, string(body), "the stored body is left as it was")
}

func TestAutoJudgeSkipsATokenWithoutTheSwitch(t *testing.T) {
	previous := safeguard_setting.Get()
	t.Cleanup(func() { safeguard_setting.Activate(previous) })
	policy := previous
	policy.Enabled = true
	safeguard_setting.Activate(policy)

	request := &dto.GeneralOpenAIRequest{Model: "m", Messages: []dto.Message{{Role: "assistant", Content: "reading"}}}
	request.Messages[0].SetToolCalls([]dto.ToolCallRequest{{
		ID: "call_1", Type: "function", Function: dto.FunctionRequest{Name: "Read", Arguments: `{}`},
	}})
	c := safeguardContext(t)
	AutoJudgeRequest(c, &relaycommon.RelayInfo{TokenId: 3, Request: request})
	_, found := AutoVerdictOf(c)
	assert.False(t, found, "a token that did not enable the classifier is never judged")
}

func TestAutoVerdictOnCompletedJSONAnswer(t *testing.T) {
	for _, test := range []struct {
		name     string
		body     string
		status   int
		annotate bool
	}{
		{"chat", `{"choices":[]}`, 200, true},
		{"claude", `{"type":"message","content":[],"safeguards":{"ok":true}}`, 200, true},
		{"responses", `{"object":"response","id":"resp_test"}`, 200, true},
		{"error", `{"error":"unavailable"}`, 503, false},
		{"invalid", "null", 200, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(recorder)
			ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
			storeAutoVerdict(ctx, safeguard_setting.Policy{}, safeguard.ClassifyResult{Status: safeguard.StatusOK}, nil)
			service.IOCopyBytesGracefully(ctx, &http.Response{Header: http.Header{"Content-Type": []string{"application/json"}}, StatusCode: test.status}, []byte(test.body))
			require.Equal(t, strconv.Itoa(recorder.Body.Len()), recorder.Header().Get("Content-Length"))
			if test.annotate {
				require.Equal(t, 1, strings.Count(recorder.Body.String(), AutoVerdictMember))
				if test.name == "claude" {
					require.Contains(t, recorder.Body.String(), `"safeguards":{"ok":true}`)
				}
			} else {
				require.Equal(t, test.body, recorder.Body.String())
			}
		})
	}
}
