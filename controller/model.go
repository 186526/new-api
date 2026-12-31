package controller

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/middleware"
	"github.com/186526/new-api/model"
	"github.com/186526/new-api/pkg/jsplugin"
	"github.com/186526/new-api/relay"
	"github.com/186526/new-api/relay/channel/ai360"
	"github.com/186526/new-api/relay/channel/lingyiwanwu"
	"github.com/186526/new-api/relay/channel/minimax"
	"github.com/186526/new-api/relay/channel/moonshot"
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/relay/helper"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/relaykit/types"
	"github.com/186526/new-api/service"
	"github.com/186526/new-api/setting/operation_setting"
	"github.com/186526/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/samber/lo"
)

// https://platform.openai.com/docs/api-reference/models/list

var openAIModels []dto.OpenAIModels
var openAIModelsMap map[string]dto.OpenAIModels
var channelId2Models map[int][]string

func init() {
	// https://platform.openai.com/docs/models/model-endpoint-compatibility
	for i := range constant.APITypeDummy {
		if i == constant.APITypeAIProxyLibrary {
			continue
		}
		adaptor := relay.GetAdaptor(i)
		channelName := adaptor.GetChannelName()
		modelNames := adaptor.GetModelList()
		for _, modelName := range modelNames {
			openAIModels = append(openAIModels, dto.OpenAIModels{
				Id:      modelName,
				Object:  "model",
				Created: 1626777600,
				OwnedBy: channelName,
			})
		}
	}
	for _, modelName := range ai360.ModelList {
		openAIModels = append(openAIModels, dto.OpenAIModels{
			Id:      modelName,
			Object:  "model",
			Created: 1626777600,
			OwnedBy: ai360.ChannelName,
		})
	}
	for _, modelName := range moonshot.ModelList {
		openAIModels = append(openAIModels, dto.OpenAIModels{
			Id:      modelName,
			Object:  "model",
			Created: 1626777600,
			OwnedBy: moonshot.ChannelName,
		})
	}
	for _, modelName := range lingyiwanwu.ModelList {
		openAIModels = append(openAIModels, dto.OpenAIModels{
			Id:      modelName,
			Object:  "model",
			Created: 1626777600,
			OwnedBy: lingyiwanwu.ChannelName,
		})
	}
	for _, modelName := range minimax.ModelList {
		openAIModels = append(openAIModels, dto.OpenAIModels{
			Id:      modelName,
			Object:  "model",
			Created: 1626777600,
			OwnedBy: minimax.ChannelName,
		})
	}
	for modelName, _ := range constant.MidjourneyModel2Action {
		openAIModels = append(openAIModels, dto.OpenAIModels{
			Id:      modelName,
			Object:  "model",
			Created: 1626777600,
			OwnedBy: "midjourney",
		})
	}
	openAIModelsMap = make(map[string]dto.OpenAIModels)
	for _, aiModel := range openAIModels {
		openAIModelsMap[aiModel.Id] = aiModel
	}
	channelId2Models = make(map[int][]string)
	for i := 1; i <= constant.ChannelTypeDummy; i++ {
		apiType, success := common.ChannelType2APIType(i)
		if !success || apiType == constant.APITypeAIProxyLibrary {
			continue
		}
		meta := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType: i,
		}}
		adaptor := relay.GetAdaptor(apiType)
		adaptor.Init(meta)
		channelId2Models[i] = adaptor.GetModelList()
	}
	openAIModels = lo.UniqBy(openAIModels, func(m dto.OpenAIModels) string {
		return m.Id
	})
}

func channelOwnerName(channelType int) string {
	apiType, success := common.ChannelType2APIType(channelType)
	if !success {
		return strings.ToLower(constant.GetChannelTypeName(channelType))
	}
	adaptor := relay.GetAdaptor(apiType)
	if adaptor == nil {
		return strings.ToLower(constant.GetChannelTypeName(channelType))
	}
	adaptor.Init(&relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{
		ChannelType: channelType,
	}})
	if name := strings.TrimSpace(adaptor.GetChannelName()); name != "" {
		return name
	}
	return strings.ToLower(constant.GetChannelTypeName(channelType))
}

func getPreferredModelOwners(modelNames []string, groups []string) map[string]string {
	channelTypes, err := model.GetPreferredModelOwnerChannelTypes(modelNames, groups)
	if err != nil {
		common.SysLog(common.LogText("GetPreferredModelOwnerChannelTypes error: %v", err))
		return map[string]string{}
	}

	ownerByChannelType := make(map[int]string)
	owners := make(map[string]string, len(channelTypes))
	for modelName, channelType := range channelTypes {
		owner, ok := ownerByChannelType[channelType]
		if !ok {
			owner = channelOwnerName(channelType)
			ownerByChannelType[channelType] = owner
		}
		if owner != "" {
			owners[modelName] = owner
		}
	}
	return owners
}

func buildOpenAIModel(modelName string, ownerByModel map[string]string, endpoints []constant.EndpointType) dto.OpenAIModels {
	var oaiModel dto.OpenAIModels
	if staticModel, ok := openAIModelsMap[modelName]; ok {
		oaiModel = staticModel
	} else {
		oaiModel = dto.OpenAIModels{
			Id:      modelName,
			Object:  "model",
			Created: 1626777600,
			OwnedBy: "custom",
		}
	}
	if owner, ok := ownerByModel[modelName]; ok && owner != "" {
		oaiModel.OwnedBy = owner
	}
	oaiModel.SupportedEndpointTypes = endpoints
	return oaiModel
}

// geminiGenerationMethodsFor lists the Gemini methods the gateway answers for a
// model under /v1beta. An embedding model is answered by :embedContent or
// :batchEmbedContents, and every other model by :generateContent, or
// :streamGenerateContent when the client streams.
//
// An Imagen model answers no method here and gets an empty list, because the
// gateway serves it on no /v1beta path. Its only entry is POST
// /v1/images/generations, which ConvertImageRequest turns into a predict body;
// the /v1beta predict path never reaches the upstream, since
// GetAndValidateGeminiRequest refuses the request for carrying no contents.
// Naming predict here would describe the OpenAI images route in a list of
// Gemini methods. generateContent is no answer either: GetRequestURL rewrites
// every Imagen request to :predict before it looks at the action, so the body
// and the action would disagree.
//
// countTokens is absent for the same reason. router/relay-router.go answers
// every :countTokens path with controller.RelayNotFound, so advertising it
// would promise a method the gateway does not serve.
//
// The adaptor routes on the upstream model name after model_mapping; this list
// carries the downstream names the client asked for, so a mapped alias is
// described by the shape its own name implies.
func geminiGenerationMethodsFor(modelName string) []any {
	lowered := strings.ToLower(modelName)
	switch {
	case strings.HasPrefix(lowered, "imagen"):
		return []any{}
	case strings.HasPrefix(lowered, "text-embedding"),
		strings.HasPrefix(lowered, "embedding"),
		strings.HasPrefix(lowered, "gemini-embedding"):
		return []any{"embedContent", "batchEmbedContents"}
	}
	return []any{"generateContent", "streamGenerateContent"}
}

type modelListGroups struct {
	userGroup   string
	tokenGroup  string
	ownerGroups []string
}

func getModelListGroups(c *gin.Context) (modelListGroups, error) {
	tokenGroup := common.GetContextKeyString(c, constant.ContextKeyTokenGroup)
	userGroup := common.GetContextKeyString(c, constant.ContextKeyUserGroup)
	if userGroup == "" && (tokenGroup == "" || tokenGroup == "auto") {
		var err error
		userGroup, err = model.GetUserGroup(c.GetInt("id"), false)
		if err != nil {
			return modelListGroups{}, err
		}
	}

	if tokenGroup == "auto" {
		return modelListGroups{
			userGroup:   userGroup,
			tokenGroup:  tokenGroup,
			ownerGroups: service.GetRequestAutoGroups(c, userGroup),
		}, nil
	}

	group := userGroup
	if tokenGroup != "" {
		group = tokenGroup
	}
	return modelListGroups{
		userGroup:   userGroup,
		tokenGroup:  tokenGroup,
		ownerGroups: []string{group},
	}, nil
}

func tokenModelLimitForList(c *gin.Context) (map[string]bool, bool) {
	if !common.GetContextKeyBool(c, constant.ContextKeyTokenModelLimitEnabled) {
		return nil, false
	}
	value, _ := common.GetContextKey(c, constant.ContextKeyTokenModelLimit)
	limit, _ := value.(map[string]bool)
	return limit, true
}

func ListModels(c *gin.Context, modelType int) {
	acceptUnsetRatioModel := operation_setting.SelfUseModeEnabled
	if !acceptUnsetRatioModel {
		userId := c.GetInt("id")
		if userId > 0 {
			userSettings, _ := model.GetUserSetting(userId, false)
			if userSettings.AcceptUnsetRatioModel {
				acceptUnsetRatioModel = true
			}
		}
	}

	userModelNames := make([]string, 0)
	groups, err := getModelListGroups(c)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "get user group failed",
		})
		return
	}
	ownerGroups := groups.ownerGroups
	tokenModelLimit, modelLimitEnable := tokenModelLimitForList(c)
	models := service.GetGroupsEnabledModels(ownerGroups)
	for _, modelName := range models {
		if constant.IsInternalCapabilityModel(modelName) {
			continue
		}
		if modelLimitEnable {
			matchingName := ratio_setting.RoutingMatchModelName(modelName)
			if !tokenModelLimit[modelName] && !tokenModelLimit[matchingName] {
				continue
			}
		}
		if !acceptUnsetRatioModel && !helper.HasModelBillingConfig(modelName) {
			continue
		}
		userModelNames = append(userModelNames, modelName)
	}

	decisionNames := middleware.DecisionNames(c, ownerGroups, models)
	decisionModels := map[string]bool{}
	for _, name := range decisionNames {
		decisionModels[name] = true
		if helper.HasPriceOrRatioEntry("decisions/"+name) || !lo.Contains(models, name) {
			userModelNames = append(userModelNames, name)
		}
	}
	userModelNames = lo.Uniq(append(userModelNames, middleware.VirtualModels(c, ownerGroups)...))
	ownerByModel := map[string]string{}
	if len(ownerGroups) > 0 {
		ownerByModel = getPreferredModelOwners(userModelNames, ownerGroups)
	}
	userOpenAiModels := make([]dto.OpenAIModels, 0, len(userModelNames))
	catalog := model.GetPricingSnapshot()
	for _, modelName := range userModelNames {
		endpoints := catalog.EndpointTypes(modelName)
		if decisionModels[modelName] {
			endpoints = lo.Uniq(append(append([]constant.EndpointType{}, endpoints...), constant.EndpointTypeOpenAIDecisions, constant.EndpointTypeSystemOne, constant.EndpointTypeGeminiDecisions))
		}
		userOpenAiModels = append(userOpenAiModels, buildOpenAIModel(modelName, ownerByModel, endpoints))
	}

	switch modelType {
	case constant.ChannelTypeAnthropic:
		useranthropicModels := make([]dto.AnthropicModel, len(userOpenAiModels))
		for i, model := range userOpenAiModels {
			useranthropicModels[i] = dto.AnthropicModel{
				ID:          model.Id,
				CreatedAt:   time.Unix(int64(model.Created), 0).UTC().Format(time.RFC3339),
				DisplayName: model.Id,
				Type:        "model",
			}
		}
		firstID := ""
		lastID := ""
		if len(useranthropicModels) > 0 {
			firstID = useranthropicModels[0].ID
			lastID = useranthropicModels[len(useranthropicModels)-1].ID
		}
		c.JSON(200, gin.H{
			"data":     useranthropicModels,
			"first_id": firstID,
			"has_more": false,
			"last_id":  lastID,
		})
	case constant.ChannelTypeGemini:
		userGeminiModels := make([]dto.GeminiModel, len(userOpenAiModels))
		for i, model := range userOpenAiModels {
			// inputTokenLimit and outputTokenLimit stay null on purpose. The
			// gateway holds no per-model context or output ceiling: nothing in
			// the settings, the model metadata or the pricing cache records
			// one. A client reads these fields to size its context window, so
			// publishing a number this gateway does not know would make it
			// truncate short or overflow the upstream. A null sends the client
			// to its own default until an operator can supply the real value.
			userGeminiModels[i] = dto.GeminiModel{
				Name:                       model.Id,
				DisplayName:                model.Id,
				SupportedGenerationMethods: geminiGenerationMethodsFor(model.Id),
			}
		}
		c.JSON(200, gin.H{
			"models":        userGeminiModels,
			"nextPageToken": nil,
		})
	default:
		c.JSON(200, gin.H{
			"success": true,
			"data":    userOpenAiModels,
			"object":  "list",
		})
	}
}

func ChannelListModels(c *gin.Context) {
	c.JSON(200, gin.H{
		"success": true,
		"data":    openAIModels,
	})
}

func dashboardModelsByChannel(generation *jsplugin.RoutingGeneration) map[int][]string {
	modelsByChannel := make(map[int][]string, len(channelId2Models))
	for channelType, models := range channelId2Models {
		modelsByChannel[channelType] = append([]string(nil), models...)
	}
	for channelType := 1; channelType <= constant.ChannelTypeDummy; channelType++ {
		var models []string
		for _, plugin := range generation.PluginsByChannelType(channelType) {
			models = append(models, plugin.Meta.Models...)
		}
		if len(models) > 0 {
			modelsByChannel[channelType] = lo.Uniq(models)
		}
	}
	return modelsByChannel
}

func DashboardListModels(c *gin.Context) {
	c.JSON(200, gin.H{
		"success": true,
		"data":    dashboardModelsByChannel(jsplugin.DefaultRegistry.Generation()),
	})
}

func EnabledListModels(c *gin.Context) {
	c.JSON(200, gin.H{
		"success": true,
		"data":    model.GetEnabledModels(),
	})
}

func RetrieveModel(c *gin.Context, modelType int) {
	modelId := c.Param("model")
	aiModel, ok := openAIModelsMap[modelId]
	if !ok {
		if groups, err := getModelListGroups(c); err == nil && lo.Contains(middleware.VirtualModels(c, groups.ownerGroups), modelId) {
			aiModel = buildOpenAIModel(modelId, map[string]string{modelId: "gateway"}, model.GetModelSupportEndpointTypes(modelId))
			ok = true
		}
	}
	if ok {
		switch modelType {
		case constant.ChannelTypeAnthropic:
			c.JSON(200, dto.AnthropicModel{
				ID:          aiModel.Id,
				CreatedAt:   time.Unix(int64(aiModel.Created), 0).UTC().Format(time.RFC3339),
				DisplayName: aiModel.Id,
				Type:        "model",
			})
		default:
			c.JSON(200, aiModel)
		}
		return
	}
	// A model this gateway does not serve is a client mistake, not an answer:
	// 404 tells a retrying client to stop, where 200 with an error document
	// looks like a successful read of a model with no fields.
	if common.AnswersInTypeSafeShape(c) {
		common.WriteTypeSafeError(c, http.StatusNotFound, fmt.Sprintf("The model '%s' does not exist", modelId))
		return
	}
	openAIError := types.OpenAIError{
		Message: fmt.Sprintf("The model '%s' does not exist", modelId),
		Type:    "invalid_request_error",
		Param:   "model",
		Code:    "model_not_found",
	}
	c.JSON(http.StatusNotFound, gin.H{
		"error": openAIError,
	})
}
