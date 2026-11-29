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
	// rejectionCode is set for a provider that answers with a stable code
	// instead of the shared message_key envelope.
	rejectionCode string
	// requiresSecret marks a provider that cannot authenticate with the Client
	// ID alone, so a batch must carry both values.
	requiresSecret bool
}

// Each provider is exercised through the same requests: credentials and the
// enable flag in one batch, the enable flag alone on an empty store, a single
// pending Client Secret with no Client ID, and the enable flag alone once
// credentials are stored.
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
		{
			provider:       "Telegram OAuth",
			enableKey:      "TelegramOAuthEnabled",
			clientIDKey:    "telegram.client_id",
			secretKey:      "telegram.client_secret",
			enabled:        func() bool { return common.TelegramOAuthEnabled },
			rejectionCode:  "TELEGRAM_OAUTH_NOT_CONFIGURED",
			requiresSecret: true,
		},
	}
}

type optionResponse struct {
	Success       bool           `json:"success"`
	Code          string         `json:"code"`
	MessageKey    string         `json:"message_key"`
	MessageParams map[string]any `json:"message_params"`
}

// assertEnableRejected checks the provider's own rejection envelope: the shared
// message_key for the OAuth providers, a stable code for Telegram.
func assertEnableRejected(t *testing.T, provider oauthProviderCase, response optionResponse) {
	t.Helper()
	assert.False(t, response.Success)
	if provider.rejectionCode != "" {
		assert.Equal(t, provider.rejectionCode, response.Code)
		assert.Empty(t, response.MessageKey)
		return
	}
	assert.Equal(t, oauthCredentialRequiredMessageKey, response.MessageKey)
	assert.Equal(t, provider.provider, response.MessageParams["provider"])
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
	require.False(t, provider.enabled())
}

func preserveOAuthSettings(t *testing.T) {
	t.Helper()
	previousOIDC := *system_setting.GetOIDCSettings()
	previousDiscord := *system_setting.GetDiscordSettings()
	previousTelegram := *system_setting.GetTelegramSettings()
	previousGitHubID, previousGitHubSecret := common.GitHubClientId, common.GitHubClientSecret
	previousLinuxDOID, previousLinuxDOSecret := common.LinuxDOClientId, common.LinuxDOClientSecret
	previousTelegramEnabled := common.TelegramOAuthEnabled
	previousGitHubEnabled, previousLinuxDOEnabled := common.GitHubOAuthEnabled, common.LinuxDOOAuthEnabled
	t.Cleanup(func() {
		*system_setting.GetOIDCSettings() = previousOIDC
		*system_setting.GetDiscordSettings() = previousDiscord
		*system_setting.GetTelegramSettings() = previousTelegram
		common.GitHubClientId, common.GitHubClientSecret = previousGitHubID, previousGitHubSecret
		common.LinuxDOClientId, common.LinuxDOClientSecret = previousLinuxDOID, previousLinuxDOSecret
		common.TelegramOAuthEnabled = previousTelegramEnabled
		common.GitHubOAuthEnabled, common.LinuxDOOAuthEnabled = previousGitHubEnabled, previousLinuxDOEnabled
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

				assertEnableRejected(t, provider, response)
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

				assertEnableRejected(t, provider, response)
				assert.Equal(t, "false", mustStoredOption(t, provider.enableKey))
				assert.Equal(t, "", mustStoredOption(t, provider.clientIDKey))
				assert.False(t, provider.enabled())
			})

			t.Run("batch with only the Client Secret is rejected", func(t *testing.T) {
				resetOAuthProvider(t, provider)
				var response optionResponse
				modelManagementRequest(t, UpdateOptions, http.MethodPut, "/api/option/batch", OptionBatchUpdateRequest{
					Options: []OptionUpdateRequest{
						{Key: provider.enableKey, Value: true},
						{Key: provider.secretKey, Value: "secret-only"},
					},
				}, &response)

				assertEnableRejected(t, provider, response)
				assert.Equal(t, "false", mustStoredOption(t, provider.enableKey))
				assert.Equal(t, "", mustStoredOption(t, provider.clientIDKey))
				assert.False(t, provider.enabled())
			})

			t.Run("batch with only the Client ID", func(t *testing.T) {
				resetOAuthProvider(t, provider)
				var response optionResponse
				modelManagementRequest(t, UpdateOptions, http.MethodPut, "/api/option/batch", OptionBatchUpdateRequest{
					Options: []OptionUpdateRequest{
						{Key: provider.enableKey, Value: true},
						{Key: provider.clientIDKey, Value: "id-only"},
					},
				}, &response)

				if provider.requiresSecret {
					// Telegram authenticates with both values.
					assertEnableRejected(t, provider, response)
					assert.Equal(t, "false", mustStoredOption(t, provider.enableKey))
					assert.False(t, provider.enabled())
					return
				}
				// The enable check only ever required the Client ID.
				require.True(t, response.Success, response.MessageKey)
				assert.Equal(t, "true", mustStoredOption(t, provider.enableKey))
				assert.True(t, provider.enabled())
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

			t.Run("single enable with a stored Client ID alone still succeeds", func(t *testing.T) {
				// The single-key route has always accepted a stored Client ID
				// without a secret; the batch work must not tighten that.
				resetOAuthProvider(t, provider)
				require.NoError(t, model.UpdateOption(provider.clientIDKey, "stored-client"))
				if provider.requiresSecret {
					// Telegram reports itself unconfigured without both values.
					var rejected optionResponse
					modelManagementRequest(t, UpdateOption, http.MethodPut, "/api/option/", OptionUpdateRequest{
						Key:   provider.enableKey,
						Value: true,
					}, &rejected)
					assertEnableRejected(t, provider, rejected)
					assert.False(t, provider.enabled())
					return
				}

				var response optionResponse
				modelManagementRequest(t, UpdateOption, http.MethodPut, "/api/option/", OptionUpdateRequest{
					Key:   provider.enableKey,
					Value: true,
				}, &response)

				require.True(t, response.Success, response.MessageKey)
				assert.True(t, provider.enabled())
			})
		})
	}
}

// A batch must not clear a stored credential by sending the key empty: the
// pending value replaces the stored one, so the enable check sees the intent.
func TestOAuthEnableRejectsBatchThatClearsStoredCredential(t *testing.T) {
	modelManagementDB(t, "sqlite", "")
	preserveOAuthSettings(t)

	for _, provider := range oauthProviderCases() {
		t.Run(provider.provider, func(t *testing.T) {
			resetOAuthProvider(t, provider)
			require.NoError(t, model.UpdateOption(provider.clientIDKey, "stored-client"))
			require.NoError(t, model.UpdateOption(provider.secretKey, "stored-secret"))

			var response optionResponse
			modelManagementRequest(t, UpdateOptions, http.MethodPut, "/api/option/batch", OptionBatchUpdateRequest{
				Options: []OptionUpdateRequest{
					{Key: provider.enableKey, Value: true},
					{Key: provider.clientIDKey, Value: ""},
				},
			}, &response)

			assertEnableRejected(t, provider, response)
			assert.Equal(t, "false", mustStoredOption(t, provider.enableKey))
			assert.Equal(t, "stored-client", mustStoredOption(t, provider.clientIDKey))
			assert.False(t, provider.enabled())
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
