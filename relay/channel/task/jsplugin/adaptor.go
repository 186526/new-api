package jsplugin

import (
	"encoding/json"

	pluginruntime "github.com/186526/new-api/pkg/jsplugin"
	"github.com/186526/new-api/relay/channel"
	relaycommon "github.com/186526/new-api/relay/common"
)

// maxTaskPluginPersistedJSONBytes is the shared ceiling for taskData and plugin state.
const maxTaskPluginPersistedJSONBytes = 1 << 20

type TaskAdaptor struct {
	plugin         *pluginruntime.LoadedPlugin
	info           *relaycommon.RelayInfo
	submit         *requestDescriptor
	routeRequest   *pluginruntime.RouteRequestContext
	requestHeaders map[string]string
	files          []map[string]any
	// hookRequestBody is hookRequestSource as hooks receive it.
	hookRequestSource map[string]any
	hookRequestBody   any
	// requestBodyText is the decoded requestBody as JSON text, which hooks
	// of a plugin that preserves JSON order receive instead.
	requestBodyText json.RawMessage
	// multipartContentType carries the boundary of the multipart body that
	// BuildRequestBody encoded, so BuildRequestHeader forwards it upstream.
	multipartContentType string
	// A native stream can stop after output but before reporting complete usage.
	keepReservation bool
}

func New(plugin *pluginruntime.LoadedPlugin) *TaskAdaptor { return &TaskAdaptor{plugin: plugin} }
func (a *TaskAdaptor) Init(info *relaycommon.RelayInfo)   { a.info = info }

func (a *TaskAdaptor) GetModelList() []string { return append([]string(nil), a.plugin.Meta.Models...) }
func (a *TaskAdaptor) GetChannelName() string { return a.plugin.Meta.Name }
func (a *TaskAdaptor) FetchMode() string      { return a.plugin.Meta.FetchMode }

var _ channel.TaskAdaptor = (*TaskAdaptor)(nil)
var _ channel.OpenAIVideoConverter = (*TaskAdaptor)(nil)
var _ channel.TaskArtifactProvider = (*TaskAdaptor)(nil)
var _ channel.TaskContentRequestProvider = (*TaskAdaptor)(nil)
var _ channel.TaskUsageFactsProvider = (*TaskAdaptor)(nil)
var _ channel.TaskValidatedBillingProvider = (*TaskAdaptor)(nil)
var _ channel.TaskValidatedUsageFactsProvider = (*TaskAdaptor)(nil)
