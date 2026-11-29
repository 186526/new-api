package controller

import (
	"errors"
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const oauthCredentialRequiredMessageKey = "Cannot enable {{provider}}. Enter the {{provider}} Client ID and Client Secret first."

type oauthProviderCase struct {
	provider    string
	enableKey   string
	clientIDKey string
	secretKey   string
	enabled     func() bool
}

// The enable check reads the stored Client ID, so each provider is exercised
// through the same three requests: credentials and the enable flag in one
// batch, the enable flag alone on an empty store, and the enable flag alone
// once credentials are stored.
func oauthProviderCases() []oauthProviderCase {
	return []oauthProviderCase{
		{
			provider:    "GitHub OAuth",
			enableKey:   "GitHubOAuthEnabled",
			clientIDKey: "GitHubClientId",
			secretKey:   "GitHubClientSecret",
			enabled:     func() bool { return common.GitHubOAuthEnabled },
		},
		{
			provider:    "Discord OAuth",
			enableKey:   "discord.enabled",
			clientIDKey: "discord.client_id",
			secretKey:   "discord.client_secret",
			enabled:     func() bool { return system_setting.GetDiscordSettings().Enabled },
		},
		{
			provider:    "OIDC",
			enableKey:   "oidc.enabled",
			clientIDKey: "oidc.client_id",
			secretKey:   "oidc.client_secret",
			enabled:     func() bool { return system_setting.GetOIDCSettings().Enabled },
		},
		{
			provider:    "LinuxDO OAuth",
			enableKey:   "LinuxDOOAuthEnabled",
			clientIDKey: "LinuxDOClientId",
			secretKey:   "LinuxDOClientSecret",
			enabled:     func() bool { return common.LinuxDOOAuthEnabled },
		},
	}
}

type optionResponse struct {
	Success       bool           `json:"success"`
	MessageKey    string         `json:"message_key"`
	MessageParams map[string]any `json:"message_params"`
}

func storedOptionValue(t *testing.T, key string) (string, bool) {
	t.Helper()
	var option model.Option
	err := model.DB.Where(&model.Option{Key: key}).First(&option).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", false
	}
	require.NoError(t, err, "read option %s", key)
	return option.Value, true
}

func resetOAuthProvider(t *testing.T, provider oauthProviderCase) {
	t.Helper()
	require.NoError(t, model.UpdateOption(provider.enableKey, "false"))
	require.NoError(t, model.UpdateOption(provider.clientIDKey, ""))
	require.NoError(t, model.UpdateOption(provider.secretKey, ""))
}

func preserveOAuthSettings(t *testing.T) {
	t.Helper()
	previousOIDC := *system_setting.GetOIDCSettings()
	previousDiscord := *system_setting.GetDiscordSettings()
	previousGitHubID, previousGitHubSecret := common.GitHubClientId, common.GitHubClientSecret
	previousLinuxDOID, previousLinuxDOSecret := common.LinuxDOClientId, common.LinuxDOClientSecret
	t.Cleanup(func() {
		*system_setting.GetOIDCSettings() = previousOIDC
		*system_setting.GetDiscordSettings() = previousDiscord
		common.GitHubClientId, common.GitHubClientSecret = previousGitHubID, previousGitHubSecret
		common.LinuxDOClientId, common.LinuxDOClientSecret = previousLinuxDOID, previousLinuxDOSecret
	})
}

func TestOAuthEnableChecksStoredOrBatchedCredentials(t *testing.T) {
	modelManagementDB(t, "sqlite", "")
	preserveOAuthSettings(t)

	for _, provider := range oauthProviderCases() {
		t.Run(provider.provider, func(t *testing.T) {
			t.Run("batch with credentials succeeds", func(t *testing.T) {
				resetOAuthProvider(t, provider)
				var response optionResponse
				modelManagementRequest(t, UpdateOptions, http.MethodPut, "/api/option/batch", OptionBatchUpdateRequest{
					// The enable flag comes first to prove the order no longer matters.
					Options: []OptionUpdateRequest{
						{Key: provider.enableKey, Value: true},
						{Key: provider.clientIDKey, Value: "batched-client"},
						{Key: provider.secretKey, Value: "batched-secret"},
					},
				}, &response)

				require.True(t, response.Success, response.MessageKey)
				assert.Equal(t, "true", mustStoredOption(t, provider.enableKey))
				assert.Equal(t, "batched-client", mustStoredOption(t, provider.clientIDKey))
				assert.Equal(t, "batched-secret", mustStoredOption(t, provider.secretKey))
				assert.True(t, provider.enabled())
			})

			t.Run("single enable without credentials is rejected", func(t *testing.T) {
				resetOAuthProvider(t, provider)
				var response optionResponse
				modelManagementRequest(t, UpdateOption, http.MethodPut, "/api/option/", OptionUpdateRequest{
					Key:   provider.enableKey,
					Value: true,
				}, &response)

				assert.False(t, response.Success)
				assert.Equal(t, oauthCredentialRequiredMessageKey, response.MessageKey)
				assert.Equal(t, provider.provider, response.MessageParams["provider"])
				assert.Equal(t, "false", mustStoredOption(t, provider.enableKey))
				assert.False(t, provider.enabled())
			})

			t.Run("batch without credentials is rejected and writes nothing", func(t *testing.T) {
				resetOAuthProvider(t, provider)
				var response optionResponse
				modelManagementRequest(t, UpdateOptions, http.MethodPut, "/api/option/batch", OptionBatchUpdateRequest{
					Options: []OptionUpdateRequest{
						{Key: provider.enableKey, Value: true},
						{Key: provider.clientIDKey, Value: ""},
					},
				}, &response)

				assert.False(t, response.Success)
				assert.Equal(t, oauthCredentialRequiredMessageKey, response.MessageKey)
				assert.Equal(t, "false", mustStoredOption(t, provider.enableKey))
				assert.Equal(t, "", mustStoredOption(t, provider.clientIDKey))
				assert.False(t, provider.enabled())
			})

			t.Run("single enable with stored credentials succeeds", func(t *testing.T) {
				resetOAuthProvider(t, provider)
				require.NoError(t, model.UpdateOption(provider.clientIDKey, "stored-client"))
				require.NoError(t, model.UpdateOption(provider.secretKey, "stored-secret"))

				var response optionResponse
				modelManagementRequest(t, UpdateOption, http.MethodPut, "/api/option/", OptionUpdateRequest{
					Key:   provider.enableKey,
					Value: true,
				}, &response)

				require.True(t, response.Success, response.MessageKey)
				assert.Equal(t, "true", mustStoredOption(t, provider.enableKey))
				assert.True(t, provider.enabled())
			})
		})
	}
}

func mustStoredOption(t *testing.T, key string) string {
	t.Helper()
	value, found := storedOptionValue(t, key)
	require.True(t, found, "option %s must be stored", key)
	return value
}

// The batch route writes through the generic option writer, so it must refuse
// the families that own their own locking and version checks.
func TestOptionBatchRejectsDedicatedOptionFamilies(t *testing.T) {
	modelManagementDB(t, "sqlite", "")

	for _, testCase := range []struct {
		name string
		key  string
	}{
		{name: "passkey domain", key: "passkey.rp_id"},
		{name: "model pricing", key: "ModelRatio"},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			var response optionResponse
			modelManagementRequest(t, UpdateOptions, http.MethodPut, "/api/option/batch", OptionBatchUpdateRequest{
				Options: []OptionUpdateRequest{
					{Key: "SystemName", Value: "batched name"},
					{Key: testCase.key, Value: "{}"},
				},
			}, &response)

			assert.False(t, response.Success)
			assert.Equal(t, testCase.key, response.MessageParams["key"])
			_, stored := storedOptionValue(t, "SystemName")
			assert.False(t, stored, "a rejected batch must write nothing")
		})
	}
}
