package controller

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/hookjs"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/console_setting"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/setting/safeguard_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"

	"github.com/gin-gonic/gin"
)

var completionRatioMetaOptionKeys = []string{
	"ModelPrice",
	"ModelRatio",
	"CompletionRatio",
	"CacheRatio",
	"CreateCacheRatio",
	"ImageRatio",
	"AudioRatio",
	"AudioCompletionRatio",
}

func isPaymentComplianceOptionKey(key string) bool {
	return strings.HasPrefix(key, "payment_setting.compliance_")
}

func isPositiveOptionValue(value string) bool {
	intValue, err := strconv.Atoi(strings.TrimSpace(value))
	if err == nil {
		return intValue > 0
	}
	floatValue, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
	return err == nil && floatValue > 0
}

func collectModelNamesFromOptionValue(raw string, modelNames map[string]struct{}) {
	if strings.TrimSpace(raw) == "" {
		return
	}

	var parsed map[string]any
	if err := common.UnmarshalJsonStr(raw, &parsed); err != nil {
		return
	}

	for modelName := range parsed {
		modelNames[modelName] = struct{}{}
	}
}

func buildCompletionRatioMetaValue(optionValues map[string]string) string {
	modelNames := make(map[string]struct{})
	for _, key := range completionRatioMetaOptionKeys {
		collectModelNamesFromOptionValue(optionValues[key], modelNames)
	}

	meta := make(map[string]ratio_setting.CompletionRatioInfo, len(modelNames))
	for modelName := range modelNames {
		meta[modelName] = ratio_setting.GetCompletionRatioInfo(modelName)
	}

	jsonBytes, err := common.Marshal(meta)
	if err != nil {
		return "{}"
	}
	return string(jsonBytes)
}

func GetOptions(c *gin.Context) {
	var options []*model.Option
	optionValues := make(map[string]string)
	common.OptionMapRWMutex.Lock()
	for k, v := range common.OptionMap {
		if k == "theme.frontend" || k == "billing_setting.billing_mode" || k == "billing_setting.billing_expr" || k == "ResendKeyConfigured" {
			continue
		}
		value := common.Interface2String(v)
		isSensitiveKey := strings.HasSuffix(k, "Token") ||
			strings.HasSuffix(k, "Secret") ||
			strings.HasSuffix(k, "Key") ||
			strings.HasSuffix(k, "secret") ||
			strings.HasSuffix(k, "api_key")
		if isSensitiveKey {
			continue
		}
		options = append(options, &model.Option{
			Key:   k,
			Value: value,
		})
		if slices.Contains(completionRatioMetaOptionKeys, k) {
			optionValues[k] = value
		}
	}
	options = append(options, &model.Option{
		Key: "ResendKeyConfigured", Value: strconv.FormatBool(strings.TrimSpace(common.OptionMap["ResendApiKey"]) != ""),
	})
	options = append(options, &model.Option{
		Key:   "ExaKeyConfigured",
		Value: strconv.FormatBool(strings.TrimSpace(common.Interface2String(common.OptionMap["websearch_setting.exa_api_key"])) != ""),
	})
	common.OptionMapRWMutex.Unlock()
	// Display the same effective expressions used by pricing and settlement,
	// including built-in defaults absent from persisted administrator options.
	for key, values := range map[string]map[string]string{
		"billing_setting.billing_mode": billing_setting.GetBillingModeCopy(),
		"billing_setting.billing_expr": billing_setting.GetBillingExprCopy(),
	} {
		encoded, err := common.Marshal(values)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": err.Error()})
			return
		}
		options = append(options, &model.Option{Key: key, Value: string(encoded)})
	}
	options = append(options, &model.Option{
		Key:   "CompletionRatioMeta",
		Value: buildCompletionRatioMetaValue(optionValues),
	})
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    options,
	})
}

type OptionUpdateRequest struct {
	Key   string `json:"key"`
	Value any    `json:"value"`
}

func UpdatePasskeyDomains(c *gin.Context) {
	var request struct {
		RPID                *string `json:"rp_id"`
		LegacyRPIDs         *string `json:"legacy_rp_ids"`
		Origins             *string `json:"origins"`
		Preview             bool    `json:"preview"`
		RemovalConfirmation string  `json:"removal_confirmation"`
	}
	if err := common.DecodeJson(c.Request.Body, &request); err != nil || request.RPID == nil || request.LegacyRPIDs == nil || request.Origins == nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	change, err := model.UpdatePasskeyDomainOptions(map[string]string{
		"passkey.rp_id": *request.RPID, "passkey.legacy_rp_ids": *request.LegacyRPIDs, "passkey.origins": *request.Origins,
	}, request.Preview, request.RemovalConfirmation)
	if err != nil {
		writePasskeyDomainSettingsError(c, err)
		if !request.Preview {
			recordPasskeyDomainAudit(c, change, request.RemovalConfirmation != "", err)
		}
		return
	}
	if !request.Preview {
		recordPasskeyDomainAudit(c, change, request.RemovalConfirmation != "", nil)
	}
	common.ApiSuccess(c, change)
}

func writePasskeyDomainSettingsError(c *gin.Context, err error) {
	var removal *model.PasskeyDomainRemovalError
	if errors.As(err, &removal) {
		common.ApiErrorStatus(c, http.StatusConflict, common.NewMessage("Review the affected Passkeys and confirm the domain removal. If the settings or impact have changed, confirmation is required again."), gin.H{
			"code": "PASSKEY_RP_ID_REMOVAL_CONFIRMATION_REQUIRED",
			"data": removal.Change,
		})
		return
	}
	if errors.Is(err, system_setting.ErrPasskeyRPIDInvalid) {
		writeSecurityOperationError(c, err)
		return
	}
	common.ApiError(c, err)
}

// optionValueString renders a decoded option value the way the settings form
// sends it: booleans and numbers as their decimal text, everything else as %v.
func optionValueString(value any) string {
	switch typed := value.(type) {
	case bool, float64, int:
		return common.Interface2String(typed)
	}
	return fmt.Sprintf("%v", value)
}

// pendingCredential returns the value a request would leave stored: the pending
// value when the batch carries the key, otherwise the stored one. A pending
// empty string therefore clears a stored value instead of being ignored.
func pendingCredential(stored string, pending map[string]string, key string) string {
	if value, present := pending[key]; present {
		return value
	}
	return stored
}

// clientIDPresent reports whether the provider has a Client ID once the request
// is applied, stored or arriving in the same batch. Only the ID is required,
// which is what the enable check has always demanded; the Client Secret is not
// consulted, so the single-key route keeps accepting a stored ID alone.
func clientIDPresent(storedID string, pending map[string]string, idKey string) bool {
	return strings.TrimSpace(pendingCredential(storedID, pending, idKey)) != ""
}

// telegramConfigured mirrors TelegramSettings.IsConfigured against a batch.
// Telegram authenticates with both values, so a pending Client ID alone is not
// enough when neither a secret is stored nor one arrives in the same batch.
func telegramConfigured(pending map[string]string) bool {
	settings := system_setting.GetTelegramSettings()
	clientID := pendingCredential(settings.ClientID, pending, "telegram.client_id")
	clientSecret := pendingCredential(settings.ClientSecret, pending, "telegram.client_secret")
	return strings.TrimSpace(clientID) != "" && strings.TrimSpace(clientSecret) != ""
}

// validateOptionUpdate rejects a value the settings API may not store. It
// writes the error response itself and reports whether the update may proceed.
// pending carries the other values of a batch; the single-key path passes nil.
func validateOptionUpdate(c *gin.Context, key string, value string, pending map[string]string) bool {
	switch key {
	case "QuotaForInviter", "QuotaForInvitee":
		if isPositiveOptionValue(value) && !operation_setting.IsPaymentComplianceConfirmed() {
			common.ApiErrorT(c, "Payment, redemption, subscription, and invitation reward features are disabled. The administrator must confirm compliance terms before enabling them.")
			return false
		}
	default:
		if isPaymentComplianceOptionKey(key) {
			common.ApiErrorT(c, "Compliance confirmation fields cannot be changed through the general settings API")
			return false
		}
	}
	if key == "TaskPublicAddress" && value != "" {
		if err := service.ValidateTaskArtifactBaseURL(value); err != nil {
			common.ApiError(c, err)
			return false
		}
	}
	if strings.HasPrefix(key, "safeguard_setting.") {
		// The policy is checked as one set, with the pending value in place, so
		// switching to the LLM backend and naming its model can be saved either
		// in one batch or one key after another.
		candidate, err := safeguardCandidate(key, value, pending)
		if err != nil {
			common.ApiErrorStatus(c, http.StatusBadRequest, err)
			return false
		}
		if problem := safeguard_setting.Validate(candidate); problem != "" {
			common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage(problem))
			return false
		}
	}
	if key == "global.hookjs" {
		// The Hook setting is compiled before it is stored, so a syntax error
		// names the script and the author's line instead of reaching a request.
		sources, err := hookjs.ParseScripts(value)
		if err != nil {
			common.ApiErrorStatus(c, http.StatusBadRequest, err)
			return false
		}
		if err := hookjs.Compile(sources); err != nil {
			common.ApiErrorStatus(c, http.StatusBadRequest, err)
			return false
		}
	}
	var err error
	switch key {
	case "GitHubOAuthEnabled":
		if value == "true" && !clientIDPresent(common.GitHubClientId, pending, "GitHubClientId") {
			common.ApiErrorT(c, "Cannot enable {{provider}}. Enter the {{provider}} Client ID and Client Secret first.", map[string]any{"provider": "GitHub OAuth"})
			return false
		}
	case "discord.enabled":
		if value == "true" && !clientIDPresent(system_setting.GetDiscordSettings().ClientId, pending, "discord.client_id") {
			common.ApiErrorT(c, "Cannot enable {{provider}}. Enter the {{provider}} Client ID and Client Secret first.", map[string]any{"provider": "Discord OAuth"})
			return false
		}
	case "oidc.enabled":
		if value == "true" && !clientIDPresent(system_setting.GetOIDCSettings().ClientId, pending, "oidc.client_id") {
			common.ApiErrorT(c, "Cannot enable {{provider}}. Enter the {{provider}} Client ID and Client Secret first.", map[string]any{"provider": "OIDC"})
			return false
		}
	case "LinuxDOOAuthEnabled":
		if value == "true" && !clientIDPresent(common.LinuxDOClientId, pending, "LinuxDOClientId") {
			common.ApiErrorT(c, "Cannot enable {{provider}}. Enter the {{provider}} Client ID and Client Secret first.", map[string]any{"provider": "LinuxDO OAuth"})
			return false
		}
	case "EmailDomainRestrictionEnabled":
		if value == "true" && len(common.EmailDomainWhitelist) == 0 {
			common.ApiErrorT(c, "Cannot enable the email domain restriction. Enter the allowed email domains first.")
			return false
		}
	case "WeChatAuthEnabled":
		if value == "true" && common.WeChatServerAddress == "" {
			common.ApiErrorT(c, "Cannot enable WeChat login. Enter the WeChat login settings first.")
			return false
		}
	case "TurnstileCheckEnabled":
		if value == "true" && common.TurnstileSiteKey == "" {
			common.ApiErrorT(c, "Cannot enable Turnstile verification. Enter the Turnstile settings first.")
			return false
		}
	case "TelegramOAuthEnabled":
		if value == "true" && !telegramConfigured(pending) {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"code":    "TELEGRAM_OAUTH_NOT_CONFIGURED",
				"message": "Telegram OAuth is not configured or enabled. Please contact your administrator.",
			})
			return false
		}
	case "theme.frontend":
		if value != "default" {
			common.ApiErrorT(c, "The Classic frontend has been removed. The theme can only be set to default")
			return false
		}
	case "GroupRatio":
		err = ratio_setting.CheckGroupRatio(value)
		if err != nil {
			common.ApiError(c, err)
			return false
		}
	case "gemini.safety_settings":
		err = model_setting.ValidateGeminiSafetySettings(value)
		if err != nil {
			common.ApiError(c, err)
			return false
		}
	case "claude.default_max_tokens":
		err = model_setting.ValidateClaudeDefaultMaxTokens(value)
		if err != nil {
			common.ApiError(c, err)
			return false
		}
	case operation_setting.ToolPriceOptionKey:
		err = operation_setting.ValidateToolPricesJSON(value)
		if err != nil {
			common.ApiError(c, err)
			return false
		}
	case "ImageRatio":
		var ratios map[string]float64
		if err = common.UnmarshalJsonStr(value, &ratios); err != nil {
			common.ApiErrorT(c, "Failed to set the image ratio: {{error}}", map[string]any{"error": err.Error()})
			return false
		}
	case "AudioRatio":
		var ratios map[string]float64
		if err = common.UnmarshalJsonStr(value, &ratios); err != nil {
			common.ApiErrorT(c, "Failed to set the audio ratio: {{error}}", map[string]any{"error": err.Error()})
			return false
		}
	case "AudioCompletionRatio":
		var ratios map[string]float64
		if err = common.UnmarshalJsonStr(value, &ratios); err != nil {
			common.ApiErrorT(c, "Failed to set the audio completion ratio: {{error}}", map[string]any{"error": err.Error()})
			return false
		}
	case "CreateCacheRatio":
		var ratios map[string]float64
		if err = common.UnmarshalJsonStr(value, &ratios); err != nil {
			common.ApiErrorT(c, "Failed to set the cache creation ratio: {{error}}", map[string]any{"error": err.Error()})
			return false
		}
	case "ModelRequestRateLimitGroup":
		err = setting.CheckModelRequestRateLimitGroup(value)
		if err != nil {
			common.ApiError(c, err)
			return false
		}
	case "AutomaticDisableStatusCodes":
		_, err = operation_setting.ParseHTTPStatusCodeRanges(value)
		if err != nil {
			common.ApiError(c, err)
			return false
		}
	case "AutomaticRetryStatusCodes":
		_, err = operation_setting.ParseHTTPStatusCodeRanges(value)
		if err != nil {
			common.ApiError(c, err)
			return false
		}
	case "billing_setting.billing_expr":
		expressions := make(map[string]string)
		if err = common.UnmarshalJsonStr(value, &expressions); err != nil {
			common.ApiErrorT(c, "Billing expressions must be a JSON object mapping models to expressions: {{error}}", map[string]any{"error": err.Error()})
			return false
		}
		models := make([]string, 0, len(expressions))
		for modelName := range expressions {
			models = append(models, modelName)
		}
		sort.Strings(models)
		storedVariants := billing_setting.GetPluginBillingExprCopy()
		for _, modelName := range models {
			variants := make(map[string]any)
			for variantKey, expression := range storedVariants {
				if plugin, name, ok := billing_setting.SplitPluginBillingExprKey(variantKey); ok && name == modelName {
					variants[plugin] = expression
				}
			}
			err = model.ValidateModelPricing(modelName, model.PricingValues{
				"billing_setting.billing_expr":          expressions[modelName],
				billing_setting.PluginBillingExprOption: variants,
			})
			if err != nil {
				common.ApiErrorT(c, "Invalid billing expression for model {{model}}: {{error}}", map[string]any{"model": modelName, "error": err.Error()})
				return false
			}
		}
	case billing_setting.PluginBillingExprOption:
		var expressions map[string]string
		if err = common.UnmarshalJsonStr(value, &expressions); err != nil || expressions == nil {
			common.ApiErrorMsg(c, "plugin billing expressions must be a JSON object")
			return false
		}
		for expressionKey, expression := range expressions {
			plugin, name, valid := billing_setting.SplitPluginBillingExprKey(expressionKey)
			if !valid {
				common.ApiErrorMsg(c, "invalid plugin billing expression key: "+expressionKey)
				return false
			}
			if err = model.ValidateModelPricing(name, model.PricingValues{
				billing_setting.PluginBillingExprOption: map[string]any{plugin: expression},
			}); err != nil {
				common.ApiError(c, err)
				return false
			}
		}
	case "console_setting.api_info":
		err = console_setting.ValidateConsoleSettings(value, "ApiInfo")
		if err != nil {
			common.ApiError(c, err)
			return false
		}
	case "console_setting.announcements":
		err = console_setting.ValidateConsoleSettings(value, "Announcements")
		if err != nil {
			common.ApiError(c, err)
			return false
		}
	case "console_setting.faq":
		err = console_setting.ValidateConsoleSettings(value, "FAQ")
		if err != nil {
			common.ApiError(c, err)
			return false
		}
	case "console_setting.uptime_kuma_groups":
		err = console_setting.ValidateConsoleSettings(value, "UptimeKumaGroups")
		if err != nil {
			common.ApiError(c, err)
			return false
		}
	}
	return true
}

// UpdateOption persists one option through the settings API.
func UpdateOption(c *gin.Context) {
	var option OptionUpdateRequest
	err := common.DecodeJson(c.Request.Body, &option)
	if err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
		return
	}
	commitOptionUpdate(c, option.Key, optionValueString(option.Value))
}

// commitOptionUpdate validates and stores one value, then answers the request.
// It is shared by the single-key route and each item of a batch, so both paths
// accept exactly the same values and report the same errors.
func commitOptionUpdate(c *gin.Context, key string, value string) {
	if !validateOptionUpdate(c, key, value, nil) {
		return
	}
	if model.IsPasskeyDomainOption(key) {
		change, updateErr := model.UpdatePasskeyDomainOptions(map[string]string{key: value}, false, "")
		if updateErr != nil {
			writePasskeyDomainSettingsError(c, updateErr)
			recordPasskeyDomainAudit(c, change, false, updateErr)
			return
		}
		recordPasskeyDomainAudit(c, change, false, nil)
		common.ApiSuccess(c, change)
		return
	}
	err := model.UpdateOption(key, value)
	if err != nil {
		if errors.Is(err, system_setting.ErrPasskeyRPIDInvalid) {
			writeSecurityOperationError(c, err)
		} else {
			common.ApiError(c, err)
		}
		return
	}
	// 出于安全考虑只记录被修改的配置项名称，不记录配置值（可能含密钥等敏感信息）。
	recordManageAudit(c, "option.update", map[string]any{
		"key": key,
	})
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
	})
}

// OptionBatchUpdateRequest stores several settings in one request, so related
// values reach the server together and are checked as one set.
type OptionBatchUpdateRequest struct {
	Options []OptionUpdateRequest `json:"options"`
}

// UpdateOptions stores a batch of settings atomically. Every value is validated
// against the whole batch before anything is written, so an enable flag and the
// credentials it requires may arrive in the same request; then one transaction
// writes them and syncs the in-memory settings.
func UpdateOptions(c *gin.Context) {
	var request OptionBatchUpdateRequest
	if err := common.DecodeJson(c.Request.Body, &request); err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
		return
	}
	values := make(map[string]string, len(request.Options))
	for _, option := range request.Options {
		if model.IsPasskeyDomainOption(option.Key) {
			common.ApiErrorT(c, "Save {{key}} through the Passkey domain settings, not a general settings batch.", map[string]any{"key": option.Key})
			return
		}
		if model.IsModelPricingOption(option.Key) {
			common.ApiErrorT(c, "Save {{key}} through the model pricing settings, which checks it against the stored version.", map[string]any{"key": option.Key})
			return
		}
		values[option.Key] = optionValueString(option.Value)
	}
	for _, option := range request.Options {
		if !validateOptionUpdate(c, option.Key, values[option.Key], values) {
			return
		}
	}
	if len(values) == 0 {
		c.JSON(http.StatusOK, gin.H{
			"success": true,
			"message": "",
		})
		return
	}
	if err := model.UpdateOptionsBulk(values); err != nil {
		common.ApiError(c, err)
		return
	}
	for key := range values {
		// 出于安全考虑只记录被修改的配置项名称，不记录配置值（可能含密钥等敏感信息）。
		recordManageAudit(c, "option.update", map[string]any{
			"key": key,
		})
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
	})
}

// safeguardCandidate builds the policy a save would leave active: the stored
// one with the pending batch values, then this key's value, applied on top.
func safeguardCandidate(key, value string, pending map[string]string) (safeguard_setting.Policy, error) {
	candidate := safeguard_setting.Get()
	fields := make(map[string]string, len(pending)+1)
	for name, pendingValue := range pending {
		if !strings.HasPrefix(name, "safeguard_setting.") {
			continue
		}
		fields[strings.TrimPrefix(name, "safeguard_setting.")] = pendingValue
	}
	fields[strings.TrimPrefix(key, "safeguard_setting.")] = value
	if err := config.UpdateConfigFromMap(&candidate, fields); err != nil {
		return candidate, err
	}
	return candidate, nil
}
