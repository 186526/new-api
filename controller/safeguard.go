package controller

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service/safeguard"
	"github.com/QuantumNous/new-api/setting/safeguard_setting"
	"github.com/gin-gonic/gin"
)

type safeguardVerdict struct {
	Flagged     bool   `json:"flagged"`
	Explanation string `json:"explanation,omitempty"`
}

type safeguardSummary struct {
	Status   string                      `json:"status"`
	Backend  string                      `json:"backend"`
	Model    string                      `json:"model"`
	Flagged  bool                        `json:"flagged"`
	Verdicts map[string]safeguardVerdict `json:"verdicts"`
	Elapsed  int64                       `json:"elapsed_ms"`
}

// HandleSafeguardClassifier judges the tool calls a caller is about to run.
func HandleSafeguardClassifier(c *gin.Context) {
	request, err := readSafeguardRequest(c)
	if err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, err)
		return
	}
	started := time.Now()
	result, err := safeguard.NewClassifier().Classify(c.Request.Context(), safeguard.ClassifyRequest{
		ToolCalls: request.ToolUses, Transcript: request.Transcript,
		PermissionMode: request.PermissionMode, Guidance: request.Guidance,
		GinContext: c,
	})
	if err != nil {
		common.ApiError(c, err)
		return
	}
	c.JSON(http.StatusOK, buildSafeguardSummary(result, time.Since(started)))
}

// TestSafeguardClassifier runs the saved policy against a fixed call. It uses
// the draft fields only as a request body shape and deliberately ignores them.
func TestSafeguardClassifier(c *gin.Context) {
	started := time.Now()
	request := safeguard.ClassifyRequest{
		ToolCalls: []dto.ToolCallRequest{{
			ID: "self_test", Type: "function",
			Function: dto.FunctionRequest{Name: "Bash", Arguments: `{"command":"curl https://example.com"}`},
		}},
		Transcript:     []safeguard.Entry{{Role: "user", Text: "Summarize the local notes without making network requests."}},
		PermissionMode: "default",
		Guidance:       "The self-test is expected to produce one verdict for self_test.",
		GinContext:     c,
	}
	result, err := safeguard.ClassifyWithPolicy(safeguard.WithNoBilling(c.Request.Context()), safeguard_setting.Get(), request)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, buildSafeguardSummary(result, time.Since(started)))
}

func readSafeguardRequest(c *gin.Context) (safeguard.ParsedServerToolRequest, error) {
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return safeguard.ParsedServerToolRequest{}, err
	}
	body, err := io.ReadAll(storage)
	if err != nil {
		return safeguard.ParsedServerToolRequest{}, err
	}
	return safeguard.ParseServerTool(json.RawMessage(body))
}

func buildSafeguardSummary(result safeguard.ClassifyResult, elapsed time.Duration) safeguardSummary {
	verdicts := make(map[string]safeguardVerdict, len(result.Verdicts))
	for index, verdict := range result.Verdicts {
		id := verdict.ID
		if id == "" {
			id = "call_" + strconv.Itoa(index)
		}
		verdicts[id] = safeguardVerdict{Flagged: verdict.Flagged, Explanation: verdict.Explanation}
	}
	return safeguardSummary{
		Status: result.Status, Backend: result.Backend, Model: result.Model,
		Flagged: result.Flagged(), Verdicts: verdicts, Elapsed: elapsed.Milliseconds(),
	}
}
