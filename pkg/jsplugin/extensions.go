package jsplugin

import (
	"encoding/json"
	"slices"
	"sync/atomic"

	"github.com/186526/new-api/pluginkit"
)

// Instance and its compiled engine are immutable for an entire request.
type Instance struct {
	ID        int64
	Name      string
	Kind      string
	ChannelID int
	Model     string
	Digest    string
	Config    json.RawMessage
	Plugin    *pluginkit.LoadedPlugin
}

type Extensions struct {
	Instances []Instance
	Revision  string
}

var extensions atomic.Pointer[Extensions]

func PublishExtensions(snapshot *Extensions) { extensions.Store(snapshot) }
func CurrentExtensions() *Extensions {
	if !DefaultRegistry.Enabled() {
		return &Extensions{}
	}
	if current := extensions.Load(); current != nil {
		return current
	}
	return &Extensions{}
}

func (instance Instance) Matches(model string, channelID, channelType int) bool {
	if instance.Model != "" && instance.Model != model || instance.ChannelID > 0 && instance.ChannelID != channelID {
		return false
	}
	scope := instance.Plugin.Meta.Scope
	if scope == nil {
		return true
	}
	return (len(scope.Models) == 0 || slices.Contains(scope.Models, model)) &&
		(len(scope.ChannelTypes) == 0 || slices.Contains(scope.ChannelTypes, channelType))
}
