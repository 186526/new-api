package controller

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/i18n"
	"github.com/186526/new-api/logger"
	"github.com/186526/new-api/pkg/dubias"
	"github.com/186526/new-api/relaykit/types"
	lmfpd "github.com/Ikaleio/dubias/sdk/go"
	"github.com/gin-gonic/gin"
)

type dubiasRound struct {
	Group      string            `json:"group"`
	BuiltAt    string            `json:"built_at"`
	Challenges []lmfpd.Challenge `json:"challenges"`
}

type dubiasInputs struct {
	Outputs []struct {
		Text          *string `json:"text"`
		ExpectedCount int     `json:"expected_count"`
	} `json:"outputs"`
}

type dubiasResult struct {
	Group       string                 `json:"group"`
	BuiltAt     string                 `json:"built_at"`
	Decision    string                 `json:"decision"`
	UsedOutputs int                    `json:"used_outputs"`
	Results     []lmfpd.AnalysisResult `json:"results"`
}

func PlaygroundDubiasChallenges(c *gin.Context) {
	if !readDubiasRequest(c, &struct{}{}, 1024) {
		return
	}
	// Fail before the browser starts any billable chat calls.
	detector, err := dubias.Detector(c.Request.Context())
	if err != nil {
		dubiasUnavailable(c, err)
		return
	}
	challenges, err := lmfpd.GenerateChallenges(3)
	if err != nil {
		dubiasUnavailable(c, err)
		return
	}
	c.JSON(http.StatusOK, dubiasRound{
		Group:      common.GetContextKeyString(c, constant.ContextKeyUsingGroup),
		BuiltAt:    detector.BuiltAt(),
		Challenges: challenges,
	})
}

func PlaygroundDubiasAnalyze(c *gin.Context) {
	var inputs dubiasInputs
	if !readDubiasRequest(c, &inputs, 64<<10) {
		return
	}
	outputs, valid := inputs.samples()
	if !valid {
		dubiasInvalid(c, http.StatusBadRequest)
		return
	}
	detector, err := dubias.Detector(c.Request.Context())
	if err != nil {
		dubiasUnavailable(c, err)
		return
	}
	analysis, err := detector.Analyze(c.Request.Context(), outputs)
	if err != nil {
		dubiasUnavailable(c, err)
		return
	}
	c.JSON(http.StatusOK, dubiasResult{
		Group:       common.GetContextKeyString(c, constant.ContextKeyUsingGroup),
		BuiltAt:     detector.BuiltAt(),
		Decision:    analysis.Decision,
		UsedOutputs: analysis.UsedOutputs,
		Results:     analysis.Results[:min(3, len(analysis.Results))],
	})
}

func (inputs dubiasInputs) samples() ([]lmfpd.Output, bool) {
	if len(inputs.Outputs) == 0 || len(inputs.Outputs) > 3 {
		return nil, false
	}
	outputs := make([]lmfpd.Output, len(inputs.Outputs))
	for index, output := range inputs.Outputs {
		if output.Text == nil || len(*output.Text) > 16<<10 || output.ExpectedCount < 292 || output.ExpectedCount > 332 {
			return nil, false
		}
		outputs[index] = lmfpd.Output{Text: *output.Text, ExpectedCount: output.ExpectedCount}
	}
	return outputs, true
}

func readDubiasRequest(c *gin.Context, dest any, limit int64) bool {
	c.Header("Cache-Control", "no-store")
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, limit))
	if errors.As(err, new(*http.MaxBytesError)) {
		dubiasInvalid(c, http.StatusRequestEntityTooLarge)
		return false
	}
	body = bytes.TrimSpace(body)
	if err != nil || len(body) == 0 || body[0] != '{' {
		dubiasInvalid(c, http.StatusBadRequest)
		return false
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if decoder.Decode(dest) != nil || decoder.Decode(new(any)) != io.EOF {
		dubiasInvalid(c, http.StatusBadRequest)
		return false
	}
	return true
}

func dubiasInvalid(c *gin.Context, status int) {
	writePlaygroundError(c, types.NewErrorWithStatusCode(
		errors.New(i18n.T(c, i18n.MsgDubiasInvalid)), types.ErrorCodeInvalidRequest, status))
}

func dubiasUnavailable(c *gin.Context, err error) {
	if c.Request.Context().Err() != nil {
		return
	}
	logger.LogError(c, common.LogText("Dubias analysis unavailable: %s", err.Error()))
	writePlaygroundError(c, types.NewErrorWithStatusCode(
		errors.New(i18n.T(c, i18n.MsgDubiasUnavailable)), "dubias_unavailable", http.StatusServiceUnavailable))
}
