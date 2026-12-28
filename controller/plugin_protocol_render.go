package controller

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/dto"
	"github.com/186526/new-api/model"
	pluginruntime "github.com/186526/new-api/pkg/jsplugin"
	"github.com/186526/new-api/relay"
	taskjsplugin "github.com/186526/new-api/relay/channel/task/jsplugin"
	"github.com/186526/new-api/service"
)

func renderTaskPluginProtocolFinalResponse(
	ctx context.Context,
	pinned pluginruntime.PinnedEndpoint,
	protocolRequest pluginruntime.ProtocolRequestContext,
	task *model.Task,
	machine *relay.PluginResponsesMachine,
	deps pluginProtocolBridgeDeps,
) (map[string]any, time.Duration, error) {
	view, err := service.BuildTaskPluginView(task)
	if err != nil {
		return nil, 0, err
	}
	viewValue, err := taskPluginProtocolJSONValue(view)
	if err != nil {
		return nil, 0, err
	}
	rendererContext, err := taskPluginRenderer{plugin: pinned.Plugin, url: deps.artifactContentURL}.context(ctx, protocolRequest, task)
	if err != nil {
		return nil, 0, err
	}
	hookStarted := deps.now()
	payload, err := pinned.Plugin.Engine.CallPathWithAdmissionTimeout(
		ctx,
		deps.admissionTimeout,
		"protocols",
		[]string{pinned.Protocol, "renderFinal"},
		rendererContext,
		viewValue,
	)
	hookElapsed := deps.now().Sub(hookStarted)
	if err != nil {
		return nil, hookElapsed, err
	}
	response, err := machine.FinalResponse(payload, string(task.Status))
	if err != nil {
		return nil, hookElapsed, err
	}
	return response, hookElapsed, nil
}

func renderTaskPluginProtocolEventsResponse(
	ctx context.Context,
	pinned pluginruntime.PinnedEndpoint,
	protocolRequest pluginruntime.ProtocolRequestContext,
	task *model.Task,
	machine *relay.PluginResponsesMachine,
	deps pluginProtocolBridgeDeps,
) (map[string]any, time.Duration, error) {
	view, err := service.BuildTaskPluginView(task)
	if err != nil {
		return nil, 0, err
	}
	viewValue, err := taskPluginProtocolJSONValue(view)
	if err != nil {
		return nil, 0, err
	}
	rendererContext, err := taskPluginRenderer{plugin: pinned.Plugin, url: deps.artifactContentURL}.context(ctx, protocolRequest, task)
	if err != nil {
		return nil, 0, err
	}
	hookStarted := deps.now()
	value, err := pinned.Plugin.Engine.CallPathWithAdmissionTimeout(
		ctx,
		deps.admissionTimeout,
		"protocols",
		[]string{pinned.Protocol, "renderEvents"},
		rendererContext,
		viewValue,
	)
	hookElapsed := deps.now().Sub(hookStarted)
	if err != nil {
		return nil, hookElapsed, err
	}
	result, err := relay.DecodePluginProtocolEventResult(value, deps.protocolLimits)
	if err != nil {
		return nil, hookElapsed, err
	}
	response, err := machine.FinalFromEvents(result, string(task.Status))
	if err != nil {
		return nil, hookElapsed, err
	}
	return response, hookElapsed, nil
}

// taskPluginProtocolJSONValue encodes a task view for a hook, which receives
// it parsed from the text.
func taskPluginProtocolJSONValue(view dto.TaskView) (any, error) {
	encoded, err := common.Marshal(view)
	if err != nil {
		return nil, err
	}
	return pluginruntime.RawJSON(encoded), nil
}

func TaskPluginQueryArtifacts(ctx context.Context, plugin *pluginruntime.LoadedPlugin, task *model.Task) (map[string]any, error) {
	return taskPluginRenderer{plugin: plugin, url: service.BuildTaskArtifactContentURL}.artifacts(ctx, task)
}

type taskPluginRenderer struct {
	plugin *pluginruntime.LoadedPlugin
	url    func(taskID, artifactKey string) (string, error)
}

func (renderer taskPluginRenderer) context(ctx context.Context, request pluginruntime.ProtocolRequestContext, task *model.Task) (map[string]any, error) {
	artifacts, err := renderer.artifacts(ctx, task)
	if err != nil {
		return nil, err
	}
	arguments := request.JSValue()
	if artifacts != nil {
		arguments["artifacts"] = artifacts
	}
	return arguments, nil
}

func (renderer taskPluginRenderer) artifacts(ctx context.Context, task *model.Task) (map[string]any, error) {
	if task == nil || task.Status != model.TaskStatusSuccess {
		return nil, nil
	}
	if renderer.plugin == nil {
		return nil, errors.New("task artifact projection is unavailable")
	}

	artifacts, err := taskjsplugin.New(renderer.plugin).ListArtifactsContext(ctx, task)
	if err != nil {
		return nil, fmt.Errorf("project task artifacts: %w", err)
	}
	artifacts, err = validateProjectedTaskArtifacts(artifacts)
	if err != nil {
		return nil, err
	}
	if len(artifacts) > 0 && renderer.url == nil {
		return nil, errors.New("task artifact projection is unavailable")
	}

	rendererArtifacts := make(map[string]any, len(artifacts))
	for _, artifact := range artifacts {
		contentURL, buildErr := renderer.url(task.TaskID, artifact.Key)
		if buildErr != nil {
			return nil, fmt.Errorf("build task artifact content URL: %w", buildErr)
		}
		item := map[string]any{
			"key":  artifact.Key,
			"type": artifact.Type,
			"url":  contentURL,
		}
		if artifact.MimeType != "" {
			item["mimeType"] = artifact.MimeType
		}
		rendererArtifacts[artifact.Key] = item
	}
	return rendererArtifacts, nil
}
