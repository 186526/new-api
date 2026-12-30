package controller

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/model"
	"github.com/186526/new-api/pkg/hookjs"
	"github.com/186526/new-api/pkg/jsplugin"
	"github.com/186526/new-api/pluginkit"
	"gorm.io/gorm"
)

var extensionLock sync.Mutex

func verifyRelease(release model.PluginRelease) error {
	if fmt.Sprintf("%x", sha256.Sum256([]byte(release.Source))) != release.Digest {
		return errors.New("plugin integrity check failed")
	}
	return nil
}

func compileRelease(release model.PluginRelease) (*pluginkit.LoadedPlugin, error) {
	return resolveRelease(release, nil)
}

func resolveRelease(release model.PluginRelease, cached *pluginkit.LoadedPlugin) (*pluginkit.LoadedPlugin, error) {
	if err := verifyRelease(release); err != nil {
		return nil, err
	}
	loaded := cached
	var err error
	if loaded == nil || loaded.Engine.Sandboxed() != (hookjs.PluginEngine() == "quickjs_worker") {
		loaded, err = pluginkit.CompilePlugin(string(release.Source), pluginkit.Options{})
	}
	if err != nil {
		return nil, err
	}
	meta := loaded.Meta
	if (release.Kind != "request" && release.Kind != "provider") || meta.Key != release.PluginKey || meta.Version != release.Version ||
		release.Kind == "request" && !meta.HasTransformPart() || release.Kind == "provider" && !meta.HasProviderPart() {
		return nil, errors.New("plugin identity mismatch")
	}
	return loaded, nil
}

func compileBindings(tx *gorm.DB) (*jsplugin.Extensions, error) {
	var rows []model.PluginBinding
	if err := tx.Where("enabled = ?", true).Order("id").Find(&rows).Error; err != nil {
		return nil, err
	}
	next := &jsplugin.Extensions{}
	hash := sha256.New()
	engines := map[string]*pluginkit.LoadedPlugin{}
	for _, instance := range jsplugin.CurrentExtensions().Instances {
		engines[instance.Digest] = instance.Plugin
	}
	providers := map[int]bool{}
	for _, row := range rows {
		var release model.PluginRelease
		if err := tx.First(&release, row.ReleaseID).Error; err != nil {
			return nil, err
		}
		if release.Kind == "provider" {
			if providers[row.ChannelID] || row.ChannelID == 0 {
				return nil, errors.New("provider channel binding conflict")
			}
			providers[row.ChannelID] = true
		}
		instance, err := loadInstance(row, release, engines)
		if err != nil {
			return nil, err
		}
		next.Instances = append(next.Instances, instance)
		if err := json.NewEncoder(hash).Encode([]any{row.ID, row.Name, row.ChannelID, row.ModelName, release.Kind, release.Digest, instance.Config}); err != nil {
			return nil, err
		}
	}
	next.Revision = common.GenerateHMAC(fmt.Sprintf("extension:%x", hash.Sum(nil)))
	return next, nil
}

func loadInstance(row model.PluginBinding, release model.PluginRelease, engines map[string]*pluginkit.LoadedPlugin) (jsplugin.Instance, error) {
	instance := jsplugin.Instance{ID: row.ID, Name: row.Name, Model: row.ModelName, ChannelID: row.ChannelID, Kind: release.Kind, Digest: release.Digest}
	plugin, err := resolveRelease(release, engines[release.Digest])
	if err != nil {
		return instance, err
	}
	engines[release.Digest] = plugin
	instance.Plugin = plugin
	if release.Kind == "provider" {
		instance.Config, err = plugin.ValidateChannelConfig(json.RawMessage(row.Config))
	} else {
		instance.Config, err = plugin.ValidateConfig(json.RawMessage(row.Config))
	}
	return instance, err
}

func syncExtensions() error {
	extensionLock.Lock()
	defer extensionLock.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	next, err := compileBindings(model.DB.WithContext(ctx))
	if err != nil {
		return err
	}
	jsplugin.PublishExtensions(next)
	return nil
}
