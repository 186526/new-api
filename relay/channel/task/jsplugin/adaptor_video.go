package jsplugin

import (
	"context"
	"fmt"
	"slices"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	pluginruntime "github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/service"
)

func (a *TaskAdaptor) ConvertToOpenAIVideo(task *model.Task) ([]byte, error) {
	if task == nil {
		return nil, fmt.Errorf("task is required")
	}
	claimed := slices.ContainsFunc(a.plugin.Meta.Protocols, func(claim pluginruntime.ProtocolClaim) bool {
		return claim.Name == "openai_video"
	})
	if !claimed {
		return nil, fmt.Errorf("plugin does not claim openai_video")
	}
	view, err := service.BuildTaskPluginView(task)
	if err != nil {
		return nil, err
	}
	encodedView, err := common.Marshal(view)
	if err != nil {
		return nil, err
	}
	// Decoding into any leaves only encoding failures to CallPathInto, so they
	// keep the codec's message.
	var value any
	err = a.plugin.Engine.CallPathInto(context.Background(), &value, "protocols", []string{"openai_video", "render"}, map[string]any{"protocol": "openai_video", "operation": "retrieve"}, pluginruntime.RawJSON(encodedView))
	if err != nil {
		return nil, err
	}
	rendered, _ := value.(map[string]any)
	if rendered == nil {
		return nil, fmt.Errorf("plugin returned an invalid OpenAI video object")
	}
	// Keep provider extensions intact while the host owns the public task's
	// identity and lifecycle, including completion timestamps after settlement.
	host := task.ToOpenAIVideo()
	rendered["id"] = host.ID
	rendered["object"] = host.Object
	delete(rendered, "task_id")
	rendered["status"] = host.Status
	rendered["progress"] = host.Progress
	rendered["created_at"] = host.CreatedAt
	rendered["model"] = host.Model
	if host.CompletedAt != 0 {
		rendered["completed_at"] = host.CompletedAt
	} else {
		delete(rendered, "completed_at")
	}
	return common.Marshal(rendered)
}
