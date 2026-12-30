package model

import (
	"encoding/json"

	"github.com/186526/new-api/pkg/hookjs"
	"github.com/gin-gonic/gin"
)

// A finish hook may only annotate a settled request. No result can change
// usage, abort the response or force a second settlement.
func (params *RecordConsumeLogParams) annotateFinish(ctx *gin.Context) {
	if hookjs.Enabled("finish") {
		input := gin.H{"model": params.ModelName, "group": params.Group, "usage": gin.H{
			"promptTokens": params.PromptTokens, "completionTokens": params.CompletionTokens, "quota": params.Quota,
		}}
		var decision struct{ Action, Note string }
		apply, err := hookjs.Decide(ctx, "finish", input, func(raw json.RawMessage) error {
			if err := json.Unmarshal(raw, &decision); err != nil {
				return err
			}
			if decision.Action == "skip" || decision.Action == "default" || decision.Action == "apply" && len(decision.Note) <= 1024 {
				return nil
			}
			return hookjs.ErrInvalidResult
		})
		if apply && err == nil && decision.Action == "apply" && decision.Note != "" {
			if params.Other == nil {
				params.Other = NewLogOther()
			}
			params.Other.SetAdmin("hook_finish", decision.Note)
		}
	}
	if records, ok := ctx.Get(hookjs.LifecycleLogKey); ok {
		if params.Other == nil {
			params.Other = NewLogOther()
		}
		params.Other.SetAdmin("hook_lifecycle", records)
	}
}
