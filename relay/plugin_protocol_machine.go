package relay

import (
	"errors"
	"maps"
	"strings"

	"github.com/QuantumNous/new-api/dto"
)

// PluginResponsesMachine owns the Responses wire state for one durable task.
// It contains no IO and is intentionally independent of plugin runtimes.
type PluginResponsesMachine struct {
	taskID           string
	responseID       string
	model            string
	createdAt        int64
	limits           PluginProtocolLimits
	nextSequence     int
	started          bool
	terminal         bool
	status           string
	metadata         map[string]string
	outputs          []dto.PluginResponsesOutput
	totalOutputBytes int
	usage            *dto.PluginResponsesUsage
	background       bool
}

func NewPluginResponsesMachine(taskID, model string, createdAt int64, limits PluginProtocolLimits) *PluginResponsesMachine {
	taskID = strings.TrimSpace(taskID)
	responseID := "resp_" + strings.TrimPrefix(taskID, "task_")
	return &PluginResponsesMachine{
		taskID:     taskID,
		responseID: responseID,
		model:      model,
		createdAt:  createdAt,
		limits:     limits.withDefaults(),
		status:     pluginResponseStatusInProgress,
		metadata: map[string]string{
			"task_id":        taskID,
			"task_status":    pluginResponseStatusQueued,
			"retrieval_path": "/v1/responses/" + responseID,
		},
		outputs: make([]dto.PluginResponsesOutput, 0),
	}
}

func (m *PluginResponsesMachine) SetBackground(background bool) {
	m.background = background
}

// PendingResponse is the host-synthesized non-terminal Responses snapshot.
// Callers must pass a non-terminal task status; completed/failed/incomplete
// inputs are mapped to in_progress so the wire status stays queued|in_progress.
func (m *PluginResponsesMachine) PendingResponse(taskStatus string) map[string]any {
	status := pluginTaskStatus(taskStatus)
	if status != pluginResponseStatusQueued && status != pluginResponseStatusInProgress {
		status = pluginResponseStatusInProgress
	}
	return map[string]any{
		"id":                 m.responseID,
		"object":             "response",
		"created_at":         m.createdAt,
		"status":             status,
		"background":         m.background,
		"completed_at":       nil,
		"error":              nil,
		"incomplete_details": nil,
		"model":              m.model,
		"output":             []any{},
		"usage":              nil,
		"metadata": map[string]string{
			"task_id":        m.taskID,
			"task_status":    status,
			"retrieval_path": "/v1/responses/" + m.responseID,
		},
	}
}

func (m *PluginResponsesMachine) CreatedEvent() (dto.PluginResponsesStreamEvent, error) {
	if m.started {
		return dto.PluginResponsesStreamEvent{}, errors.New("response.created was already emitted")
	}
	if m.terminal {
		return dto.PluginResponsesStreamEvent{}, errors.New("response is already terminal")
	}
	m.started = true
	return m.responseEvent("response.created"), nil
}

func (m *PluginResponsesMachine) responseEvent(eventType string) dto.PluginResponsesStreamEvent {
	return m.event(dto.PluginResponsesStreamEvent{
		Type:     eventType,
		Response: m.responseSnapshot(nil),
	})
}

func (m *PluginResponsesMachine) progressEvent() dto.PluginResponsesStreamEvent {
	response := m.responseSnapshot(nil)
	// Progress events carry task metadata, while output content is already
	// represented by its own item/content events and the eventual terminal
	// snapshot. Keeping this list empty prevents repeated 1 MiB snapshots.
	response.Output = []dto.PluginResponsesOutput{}
	return m.event(dto.PluginResponsesStreamEvent{
		Type:     "response.in_progress",
		Response: response,
	})
}

func (m *PluginResponsesMachine) event(event dto.PluginResponsesStreamEvent) dto.PluginResponsesStreamEvent {
	event.SequenceNumber = m.nextSequence
	m.nextSequence++
	return event
}

func (m *PluginResponsesMachine) responseSnapshot(responseError *dto.PluginResponsesError) *dto.PluginResponsesResponse {
	metadata := make(map[string]string, len(m.metadata))
	maps.Copy(metadata, m.metadata)
	outputs := make([]dto.PluginResponsesOutput, len(m.outputs))
	for index, output := range m.outputs {
		outputs[index] = output
		outputs[index].Content = append([]dto.PluginResponsesContent(nil), output.Content...)
	}
	return &dto.PluginResponsesResponse{
		ID:                m.responseID,
		Object:            "response",
		CreatedAt:         m.createdAt,
		Status:            m.status,
		Error:             responseError,
		IncompleteDetails: nil,
		Instructions:      nil,
		Model:             m.model,
		Output:            outputs,
		ParallelToolCalls: true,
		Temperature:       1,
		ToolChoice:        "auto",
		Tools:             []any{},
		TopP:              1,
		Metadata:          metadata,
		Usage:             m.usage,
	}
}

func (m *PluginResponsesMachine) setPersistedTaskStatus(taskStatus []string) {
	if len(taskStatus) == 0 {
		return
	}
	status := pluginTaskStatus(taskStatus[0])
	if status != "" {
		m.metadata["task_status"] = status
	}
}

func pluginTaskStatus(taskStatus string) string {
	switch strings.ToUpper(strings.TrimSpace(taskStatus)) {
	case "SUCCESS":
		return pluginResponseStatusCompleted
	case "FAILURE":
		return pluginResponseStatusFailed
	case "IN_PROGRESS":
		return pluginResponseStatusInProgress
	case "NOT_START", "SUBMITTED", "QUEUED", "UNKNOWN", "":
		return pluginResponseStatusQueued
	default:
		return pluginResponseStatusQueued
	}
}

func zeroPluginResponsesUsage() *dto.PluginResponsesUsage {
	return &dto.PluginResponsesUsage{}
}
