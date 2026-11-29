package controller

import (
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// channelEndpointSupport is the read-only answer of GET
// /api/channel/endpoint-support: which inbound protocols the channel's adaptor
// converts. There is no switch behind it; an operator cannot change a cell.
type channelEndpointSupport struct {
	ChannelID   int  `json:"channel_id"`
	ChannelType int  `json:"channel_type"`
	Chat        bool `json:"chat"`
	Responses   bool `json:"responses"`
	Claude      bool `json:"claude"`
	Gemini      bool `json:"gemini"`
}

// GetChannelEndpointSupport reports the inbound protocols one channel accepts.
// The cells come straight from common.EndpointSupportFor, the same table the
// relay handlers consult to reject an entry before the converter runs.
func GetChannelEndpointSupport(ctx *gin.Context) {
	channelID, err := strconv.Atoi(strings.TrimSpace(ctx.Query("channelId")))
	if err != nil || channelID <= 0 {
		common.ApiErrorT(ctx, "Invalid channel ID")
		return
	}
	channel, err := model.GetChannelById(channelID, false)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		common.ApiErrorStatus(ctx, http.StatusNotFound, common.NewMessage("Channel does not exist"))
		return
	}
	if err != nil {
		common.ApiErrorStatus(ctx, http.StatusInternalServerError, err)
		return
	}
	support := common.EndpointSupportFor(channel.Type)
	common.ApiSuccess(ctx, channelEndpointSupport{
		ChannelID:   channel.Id,
		ChannelType: channel.Type,
		Chat:        support.Chat,
		Responses:   support.Responses,
		Claude:      support.Claude,
		Gemini:      support.Gemini,
	})
}

// chatResponsesCoverageDraft is the policy a settings form is editing. Every
// field is a pointer so an absent field keeps the saved value instead of
// replacing it with the zero value.
type chatResponsesCoverageDraft struct {
	Enabled       *bool     `json:"enabled"`
	AllChannels   *bool     `json:"all_channels"`
	ChannelIDs    *[]int    `json:"channel_ids"`
	ChannelTypes  *[]int    `json:"channel_types"`
	ModelPatterns *[]string `json:"model_patterns"`
}

// policyOf overlays the draft on the saved policy, so a form that only carries
// the toggles it edited is counted against the settings it left untouched.
func (draft chatResponsesCoverageDraft) policyOf(saved model_setting.ChatCompletionsToResponsesPolicy) model_setting.ChatCompletionsToResponsesPolicy {
	if draft.Enabled != nil {
		saved.Enabled = *draft.Enabled
	}
	if draft.AllChannels != nil {
		saved.AllChannels = *draft.AllChannels
	}
	if draft.ChannelIDs != nil {
		saved.ChannelIDs = *draft.ChannelIDs
	}
	if draft.ChannelTypes != nil {
		saved.ChannelTypes = *draft.ChannelTypes
	}
	if draft.ModelPatterns != nil {
		saved.ModelPatterns = *draft.ModelPatterns
	}
	return saved
}

// CountChatResponsesCoverage reports how many channels the policy selects, split
// by whether their type serves the Responses protocol. It reads the policy from
// the request body so an unsaved draft is counted, and answers with the saved
// policy when the body is absent or carries no field.
func CountChatResponsesCoverage(ctx *gin.Context) {
	var draft chatResponsesCoverageDraft
	if err := ctx.ShouldBindJSON(&draft); err != nil && !errors.Is(err, io.EOF) {
		common.ApiErrorT(ctx, "Invalid parameters")
		return
	}
	channels, err := channelCoverageInputs()
	if err != nil {
		common.ApiErrorStatus(ctx, http.StatusInternalServerError, err)
		return
	}
	policy := draft.policyOf(model_setting.GetGlobalSettings().ChatCompletionsToResponsesPolicy)
	common.ApiSuccess(ctx, service.ChatResponsesCoverageOf(policy, channels, relay.IsChatResponsesUpgradeChannelType))
}

// channelCoverageInputs lists the enabled channels with the two fields the
// coverage count reads. A disabled channel serves no request, so it is outside
// both the matched and the skipped count.
func channelCoverageInputs() ([]service.ChatResponsesCoverageChannel, error) {
	var channels []model.Channel
	err := model.DB.
		Select("id", "type", "models").
		Where("status = ?", common.ChannelStatusEnabled).
		Find(&channels).Error
	if err != nil {
		return nil, err
	}
	inputs := make([]service.ChatResponsesCoverageChannel, 0, len(channels))
	for _, channel := range channels {
		inputs = append(inputs, service.ChatResponsesCoverageChannel{
			ID:     channel.Id,
			Type:   channel.Type,
			Models: channel.GetModels(),
		})
	}
	return inputs, nil
}
