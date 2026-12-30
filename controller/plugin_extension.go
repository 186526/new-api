package controller

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/model"
	"github.com/186526/new-api/pkg/jsplugin"
	"github.com/186526/new-api/pluginkit"
	"github.com/186526/new-api/relay/channel/advancedcustom"
	"github.com/186526/new-api/relay/requestplugin"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"gorm.io/gorm"
)

type releaseRequest struct {
	Icon      string `json:"icon"`
	Remark    string `json:"remark" binding:"max=1024"`
	Key       string `json:"key" binding:"required,max=30"`
	Version   string `json:"version" binding:"required,max=64"`
	Kind      string `json:"kind" binding:"oneof=task provider request"`
	Source    string `json:"source" binding:"required"`
	Digest    string `json:"sourceSha256" binding:"required,len=64"`
	Confirmed bool   `json:"confirmed" binding:"required"`
}

func ExtensionCatalog(ctx *gin.Context) {
	ctx.Header("Cache-Control", "no-store")
	var releases []model.PluginRelease
	var bindings []model.PluginBinding
	db := model.DB.WithContext(ctx.Request.Context())
	if err := db.Omit("source").Order("id desc").Find(&releases).Error; err != nil {
		common.ApiError(ctx, err)
		return
	}
	if err := db.Omit("config").Order("id").Find(&bindings).Error; err != nil {
		common.ApiError(ctx, err)
		return
	}
	nodes, err := extensionNodes(db)
	if err != nil {
		common.ApiError(ctx, err)
		return
	}
	common.ApiSuccess(ctx, gin.H{"nodes": nodes, "releases": releases, "bindings": bindings, "revision": jsplugin.CurrentExtensions().Revision})
}

func extensionNodes(db *gorm.DB) ([]gin.H, error) {
	var online []model.SystemInstance
	if err := db.Select("node_name", "last_seen_at", "info").Where("last_seen_at >= ?", time.Now().Unix()-model.SystemInstanceStaleAfterSeconds).Order("node_name").Find(&online).Error; err != nil {
		return nil, err
	}
	nodes := make([]gin.H, 0, len(online))
	for _, node := range online {
		nodes = append(nodes, gin.H{"node_name": node.NodeName, "last_seen_at": node.LastSeenAt, "revision": gjson.Get(node.Info, "runtime.extension_revision").String()})
	}
	return nodes, nil
}

func InstallExtension(ctx *gin.Context) {
	ctx.Request.Body = http.MaxBytesReader(ctx.Writer, ctx.Request.Body, 2*maxTaskPluginSourceBytes)
	var request releaseRequest
	if ctx.ShouldBindJSON(&request) != nil || len(request.Source) > maxTaskPluginSourceBytes {
		common.ApiErrorT(ctx, "Invalid parameters")
		return
	}
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(request.Source)))
	if !strings.EqualFold(digest, request.Digest) {
		common.ApiErrorMsg(ctx, "plugin source sha256 mismatch")
		return
	}
	release := model.PluginRelease{PluginKey: request.Key, Version: request.Version, Kind: request.Kind, Digest: digest, Source: model.LongText(request.Source)}
	var err error
	if request.Kind == "task" {
		err = installTaskRelease(ctx.Request.Context(), release, request)
	} else {
		if _, err = compileRelease(release); err == nil {
			err = model.SavePluginRelease(ctx.Request.Context(), &release)
		}
	}
	if err != nil {
		common.ApiError(ctx, err)
		return
	}
	common.ApiSuccess(ctx, release)
}

func installTaskRelease(ctx context.Context, release model.PluginRelease, request releaseRequest) error {
	loaded, err := jsplugin.NewRegistry().Register(string(release.Source), jsplugin.Options{})
	if err != nil {
		return err
	}
	meta := loaded.Meta
	if meta.Key != release.PluginKey || meta.Version != release.Version {
		return errors.New("plugin identity mismatch")
	}
	if err := jsplugin.ValidateV1Meta(meta); err != nil {
		return err
	}
	if request.Icon != "" {
		if _, _, err := jsplugin.DecodeIconDataURI(request.Icon); err != nil {
			return err
		}
	}
	plugin := model.TaskPlugin{Icon: model.LongText(request.Icon), Remark: request.Remark, Key: meta.Key, Version: meta.Version, APIVersion: meta.APIVersion, Source: release.Source, SourceHash: release.Digest}
	return model.InstallInactiveTaskPlugin(ctx, plugin)
}

type bindingRequest struct {
	ID        int64           `json:"id" binding:"min=0"`
	ReleaseID int64           `json:"release_id" binding:"min=1"`
	Name      string          `json:"name" binding:"required,max=128"`
	ChannelID int             `json:"channel_id" binding:"min=0"`
	Model     string          `json:"model" binding:"max=255"`
	Config    json.RawMessage `json:"config"`
	Enabled   *bool           `json:"enabled" binding:"required"`
	Confirmed bool            `json:"confirmed" binding:"required"`
}

func BindExtension(ctx *gin.Context) {
	ctx.Request.Body = http.MaxBytesReader(ctx.Writer, ctx.Request.Body, 1<<20)
	var request bindingRequest
	if ctx.ShouldBindJSON(&request) != nil || strings.TrimSpace(request.Name) == "" {
		common.ApiErrorT(ctx, "Invalid parameters")
		return
	}
	binding := model.PluginBinding{ID: request.ID, Name: request.Name, ChannelID: request.ChannelID, ModelName: strings.TrimSpace(request.Model),
		Config: model.LongText(request.Config), ReleaseID: request.ReleaseID, Enabled: *request.Enabled}
	if binding.Enabled && binding.ModelName == "" && binding.ChannelID == 0 {
		common.ApiErrorT(ctx, "Invalid parameters")
		return
	}
	extensionLock.Lock()
	defer extensionLock.Unlock()
	var next *jsplugin.Extensions
	err := model.DB.WithContext(ctx.Request.Context()).Transaction(func(tx *gorm.DB) error {
		if err := saveBinding(tx, &binding); err != nil {
			return err
		}
		snapshot, err := compileBindings(tx)
		next = snapshot
		return err
	})
	if err != nil {
		common.ApiError(ctx, err)
		return
	}
	jsplugin.PublishExtensions(next)
	common.ApiSuccess(ctx, binding)
}

func saveBinding(tx *gorm.DB, binding *model.PluginBinding) error {
	var release model.PluginRelease
	if err := tx.First(&release, binding.ReleaseID).Error; err != nil {
		return err
	}
	if binding.Enabled && release.Kind == "provider" && binding.ChannelID == 0 {
		return errors.New("provider channel is required")
	}
	if binding.ChannelID > 0 {
		var channel model.Channel
		if err := tx.Select("id", "type").First(&channel, binding.ChannelID).Error; err != nil {
			return err
		}
		if binding.Enabled && release.Kind == "provider" && channel.Type != constant.ChannelTypeAdvancedCustom {
			return errors.New("provider requires an advanced custom channel")
		}
	}
	if binding.Config == "null" {
		binding.Config = ""
	}
	if binding.ID == 0 {
		if binding.Config == "" {
			binding.Config = "{}"
		}
		return tx.Create(binding).Error
	}
	var prior model.PluginBinding
	if err := tx.First(&prior, binding.ID).Error; err != nil {
		return err
	}
	if binding.Config == "" {
		binding.Config = prior.Config
	}
	if prior.ReleaseID != binding.ReleaseID {
		var previous model.PluginRelease
		if err := tx.First(&previous, prior.ReleaseID).Error; err != nil {
			return err
		}
		if previous.Kind != release.Kind || previous.PluginKey != release.PluginKey {
			return errors.New("plugin identity mismatch")
		}
	}
	return tx.Model(&prior).Select("ReleaseID", "Name", "ChannelID", "ModelName", "Config", "Enabled", "UpdatedAt").Updates(binding).Error
}

func TestExtensionSample(ctx *gin.Context) {
	ctx.Request.Body = http.MaxBytesReader(ctx.Writer, ctx.Request.Body, 1<<20)
	var input struct {
		ReleaseID int64           `json:"release_id" binding:"min=1"`
		Stage     string          `json:"stage"`
		Body      json.RawMessage `json:"body"`
		Config    json.RawMessage `json:"config"`
	}
	if ctx.ShouldBindJSON(&input) != nil {
		common.ApiErrorT(ctx, "Invalid parameters")
		return
	}
	var release model.PluginRelease
	if err := model.DB.WithContext(ctx.Request.Context()).First(&release, input.ReleaseID).Error; err != nil {
		common.ApiError(ctx, err)
		return
	}
	plugin, err := compileRelease(release)
	if err != nil {
		common.ApiError(ctx, err)
		return
	}
	if release.Kind == "provider" {
		sampleProvider(ctx, plugin, input.Config, input.Body)
		return
	}
	config, err := plugin.ValidateConfig(input.Config)
	if err != nil {
		common.ApiError(ctx, err)
		return
	}
	sample, cancel := context.WithTimeout(ctx.Request.Context(), 3*time.Second)
	defer cancel()
	stage := pluginkit.TransformContext{Stage: input.Stage, Config: config, Instance: pluginkit.TransformInstance{Name: "preview"}}
	result, err := sampleExtension(sample, plugin, stage, input.Body)
	if err != nil {
		common.ApiError(ctx, err)
		return
	}
	common.ApiSuccess(ctx, result)
}

func sampleProvider(ctx *gin.Context, plugin *pluginkit.LoadedPlugin, config, body json.RawMessage) {
	validated, err := plugin.ValidateChannelConfig(config)
	if err != nil {
		common.ApiError(ctx, err)
		return
	}
	sample := gjson.ParseBytes(body)
	if len(body) == 0 || sample.IsObject() && len(sample.Map()) == 0 {
		common.ApiSuccess(ctx, plugin.Meta.Relay)
		return
	}
	converted, valid := advancedcustom.PreviewProvider(ctx.Request.Context(), plugin, validated, body)
	if !valid {
		common.ApiErrorT(ctx, "Invalid parameters")
		return
	}
	common.ApiSuccess(ctx, gin.H{"body": converted})
}

func sampleExtension(ctx context.Context, plugin *pluginkit.LoadedPlugin, stage pluginkit.TransformContext, body json.RawMessage) (any, error) {
	switch stage.Stage {
	case "report":
		return true, plugin.CallReport(ctx, stage, body)
	case "reply":
		return plugin.CallReply(ctx, stage, false, []pluginkit.ReplyOutput{{Text: string(body), Final: true}})
	default:
		request, media := requestplugin.TransformRequest(body)
		stage.Media = media
		return plugin.CallTransform(ctx, stage, request)
	}
}
