package controller

import (
	"errors"
	"strings"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/model"
	"github.com/186526/new-api/relaykit/systemone"
	"github.com/186526/new-api/setting/decision_setting"
)

func decisionChannelType(kind int) bool {
	return kind == constant.ChannelTypeTypeSafe || kind == constant.ChannelTypeSystemOneCompatible
}

func decisionChannelTest(channel *model.Channel, name, endpoint string) bool {
	if decisionChannelType(channel.Type) {
		return true
	}
	switch constant.EndpointType(endpoint) {
	case constant.EndpointTypeSystemOne, constant.EndpointTypeOpenAIDecisions, constant.EndpointTypeGeminiDecisions:
		return true
	case "":
		_, ok := common.ResolveDecisionTarget(channel.Type, name, channel.GetSetting().Decision)
		return ok
	}
	return false
}

func validateDecisionChannel(channel *model.Channel) error {
	for _, name := range channel.GetModels() {
		if _, exists := decision_setting.Get().Aliases[name]; exists {
			return errors.New("channel model conflicts with a decision alias")
		}
	}
	settings := channel.GetSetting().Decision
	if settings != nil {
		if settings.Provider != "" && channel.Type != constant.ChannelTypeSystemOneCompatible && channel.Type != constant.ChannelTypeTypeSafe {
			return errors.New("decision provider preset requires a compatible channel")
		}
		if settings.AllowWeb && channel.Type != constant.ChannelTypePerplexity {
			return errors.New("web grounding requires a Perplexity channel")
		}
		if channel.Type == constant.ChannelTypeTypeSafe && (settings.Provider != "" && settings.Provider != "typesafe" || settings.Protocol != "" && settings.Protocol != "systemone") {
			return errors.New("TypeSafe requires System One")
		}
		if settings.Enabled != nil && !*settings.Enabled {
			return nil
		}
	}
	if channel.Type == constant.ChannelTypeSystemOneCompatible && strings.TrimSpace(channel.GetBaseURL()) == "" {
		target, ok := common.ResolveDecisionTarget(channel.Type, "", settings)
		if !ok || target.BaseURL == "" {
			return errors.New("decision channel requires a base URL")
		}
	}
	return nil
}

func validateChannelEdit(patch *model.Channel, original *model.Channel) error {
	kind := patch.Type
	if kind == 0 {
		kind = original.Type
	}
	if kind != original.Type && (kind == constant.ChannelTypeTypeSafe || original.Type == constant.ChannelTypeTypeSafe) {
		return common.NewMessage("Invalid parameters")
	}
	if !decisionChannelType(kind) {
		return validateChannel(patch, false)
	}
	// Validate omitted fields against the saved configuration without including
	// them in the update, which could overwrite a concurrent edit.
	merged := *patch
	merged.Type = kind
	if merged.Setting == nil {
		merged.Setting = original.Setting
	}
	if merged.BaseURL == nil {
		merged.BaseURL = original.BaseURL
	}
	return validateChannel(&merged, false)
}

func parseDecisionModelIDs(kind int, body []byte) ([]string, error) {
	var list systemone.ModelMetadataList
	if err := common.Unmarshal(body, &list); err != nil {
		return nil, err
	}
	if list.Models == nil && kind == constant.ChannelTypeSystemOneCompatible {
		return parseOpenAIModelIDs(body)
	}
	names := make([]string, 0, len(list.Models))
	for _, item := range list.Models {
		name := strings.TrimSpace(item.Name)
		if name == "" || len(name) > 255 || strings.ContainsAny(name, ",\r\n") {
			return nil, errors.New("invalid decision model name")
		}
		names = append(names, name)
	}
	if len(names) == 0 {
		return nil, errors.New("missing decision models")
	}
	return normalizeModelNames(names), nil
}
