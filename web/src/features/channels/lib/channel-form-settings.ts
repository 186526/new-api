/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import {
  CHANNEL_TYPE_ANTIGRAVITY,
  CHANNEL_TYPE_MISTRAL,
  CHANNEL_TYPE_NEW_API,
  CHANNEL_TYPE_OLLAMA,
  CHANNEL_TYPE_TASK_PLUGIN,
  CLAUDE_FIELD_PASSTHROUGH_TYPES,
  FIELD_PASSTHROUGH_TYPES,
  MODEL_FETCHABLE_TYPES,
  OPENAI_FIELD_PASSTHROUGH_TYPES,
} from '../constants'
import {
  CHANNEL_TYPE_ADVANCED_CUSTOM,
  parseAdvancedCustomConfig,
} from './advanced-custom'
import type { ChannelFormValues } from './channel-form-schema'
import {
  HTTP_PROTOCOL_HTTP1,
  normalizeHttp2ConnectionShards,
  normalizeHttpProtocol,
  readAntigravityImpersonationLevel,
  readChannelImageLimit,
  readMistralAffinityMode,
  readOptionalAmount,
  readWebSearchProvider,
} from './channel-form-values'
import { decisionChannelTypes } from './decision-settings'
import { parseModelsString } from './model-mapping-validation'
import { supportsResponsesCompactionMode } from './responses-compaction'
import { supportsResponsesWebSocket } from './responses-websocket'
import {
  getChannelToolAvailability,
  isToolModel,
  type ChannelToolCatalog,
} from './websearch-setting'

/**
 * Build the setting JSON string from form extra settings
 */
export function buildSettingJSON(
  formData: ChannelFormValues,
  catalog?: ChannelToolCatalog
): string {
  const settingObj: Record<string, unknown> = {
    task_plugin_key:
      formData.type === CHANNEL_TYPE_TASK_PLUGIN
        ? formData.task_plugin_key?.trim() || ''
        : undefined,
    task_extend_plugin_keys:
      formData.type === CHANNEL_TYPE_NEW_API &&
      formData.task_extend_plugin_keys?.length
        ? formData.task_extend_plugin_keys
        : undefined,
    force_format: formData.force_format || false,
    thinking_to_content: formData.thinking_to_content || false,
    proxy: formData.proxy?.trim() || '',
    pass_through_body_enabled: formData.pass_through_body_enabled === true,
    responses_websocket_enabled:
      supportsResponsesWebSocket(formData.type) &&
      formData.responses_websocket_enabled === true,
    responses_compaction:
      supportsResponsesCompactionMode(formData.type) &&
      formData.responses_compaction === 'chat'
        ? 'chat'
        : undefined,
    system_prompt: formData.system_prompt || '',
    system_prompt_override: formData.system_prompt_override || false,
  }

  if (
    (formData.decision ||
      (formData.decisionModels?.trim() &&
        formData.decisionModels.trim() !== '{}')) &&
    decisionChannelTypes.has(formData.type)
  ) {
    const models: unknown = JSON.parse(formData.decisionModels?.trim() || '{}')
    settingObj.decision = { ...formData.decision, models }
  }
  if (formData.type === 1) {
    settingObj.balance_source =
      formData.balance_source === 'commandcode' ? 'commandcode' : ''
  }

  const protocol = normalizeHttpProtocol(formData.http_protocol)
  const shards =
    protocol === HTTP_PROTOCOL_HTTP1
      ? 1
      : normalizeHttp2ConnectionShards(formData.http2_connection_shards)

  // Omit defaults so unchanged channels keep equivalent JSON.
  if (protocol === HTTP_PROTOCOL_HTTP1) {
    settingObj.http_protocol = HTTP_PROTOCOL_HTTP1
  } else if (shards > 1) {
    settingObj.http2_connection_shards = shards
  }
  if (formData.tls_insecure_skip_verify === true) {
    settingObj.tls_insecure_skip_verify = true
  }
  if (
    formData.type !== CHANNEL_TYPE_TASK_PLUGIN &&
    formData.no_charge_empty_failure === true
  ) {
    settingObj.no_charge_empty_failure = true
  }
  if (formData.prefer_ipv4 === true) {
    settingObj.prefer_ipv4 = true
  }
  const imageLimit = readChannelImageLimit(formData.max_images_per_request)
  if (imageLimit !== undefined) {
    settingObj.max_images_per_request = imageLimit
  }

  // Only a Mistral channel decides which allowance its plan key draws from.
  // The older boolean is written alongside the ledger so a rollback to the
  // previous build reads the same choice, and so an auto channel keeps
  // starting on the Vibe allowance as it did before the selector existed.
  if (formData.type === CHANNEL_TYPE_MISTRAL) {
    const ledger = formData.mistral_billing_ledger ?? 'auto'
    settingObj.mistral_billing_ledger = ledger
    settingObj.mistral_vibe_attribution = ledger !== 'api'
    const monthlyLimit = readOptionalAmount(formData.mistral_monthly_limit_usd)
    if (monthlyLimit !== undefined) {
      settingObj.mistral_monthly_limit_usd = monthlyLimit
    }
    // Session is the default, so an untouched selector still states it.
    settingObj.mistral_affinity_mode =
      readMistralAffinityMode(formData.mistral_affinity_mode) ?? 'session'
  }

  // Only an Antigravity channel reproduces the CLI's request shape; level 0
  // leaves the request as it is, so it stores nothing.
  if (formData.type === CHANNEL_TYPE_ANTIGRAVITY) {
    const level = readAntigravityImpersonationLevel(
      formData.antigravity_client_impersonation
    )
    if (level > 0) {
      settingObj.antigravity_client_impersonation = level
    }
  }

  // Web search and fetch settings are opt-in; omit them so the backend keeps
  // its defaults (provider from channel type, built-in cache TTLs). Only a
  // channel whose type can search or fetch stores them.
  if (
    !catalog ||
    getChannelToolAvailability(formData.type, catalog).canConfigure ||
    parseModelsString(formData.models).some(isToolModel)
  ) {
    const webSearchProvider = readWebSearchProvider(formData.websearch_provider)
    if (webSearchProvider) {
      settingObj.websearch_provider = webSearchProvider
    }
    const antigravityWebSearchModel =
      formData.antigravity_web_search_model?.trim()
    if (antigravityWebSearchModel) {
      settingObj.antigravity_web_search_model = antigravityWebSearchModel
    }
    if (formData.websearch_cache_ttl_seconds != null) {
      settingObj.websearch_cache_ttl_seconds =
        formData.websearch_cache_ttl_seconds
    }
    if (formData.websearch_fetch_cache_ttl_seconds != null) {
      settingObj.websearch_fetch_cache_ttl_seconds =
        formData.websearch_fetch_cache_ttl_seconds
    }
  }

  return JSON.stringify(settingObj)
}

/**
 * Build the settings JSON string (for type-specific config like vertex_key_type)
 */
export function buildSettingsJSON(formData: ChannelFormValues): string {
  let settingsObj: Record<string, unknown> = {}

  // Try to parse existing settings first
  if (formData.settings && formData.settings !== '{}') {
    try {
      settingsObj = JSON.parse(formData.settings)
    } catch (error) {
      // eslint-disable-next-line no-console
      console.error('Failed to parse existing settings:', error)
    }
  }

  // Add vertex_key_type for Vertex AI channels (type 41)
  if (formData.type === 41) {
    settingsObj.vertex_key_type = formData.vertex_key_type || 'json'
    const vertexProjectId = formData.vertex_project_id?.trim()
    if (settingsObj.vertex_key_type === 'api_key' && vertexProjectId) {
      settingsObj.vertex_project_id = vertexProjectId
    } else {
      delete settingsObj.vertex_project_id
    }
    settingsObj.vertex_api_version = formData.vertex_api_version || 'v1'
  } else {
    delete settingsObj.vertex_key_type
    delete settingsObj.vertex_project_id
    delete settingsObj.vertex_api_version
  }

  // Add azure_responses_version for Azure channels (type 3)
  if (formData.type === 3 && formData.azure_responses_version) {
    settingsObj.azure_responses_version = formData.azure_responses_version
  } else if ('azure_responses_version' in settingsObj) {
    delete settingsObj.azure_responses_version
  }

  // Add enterprise account setting for OpenRouter (type 20)
  if (formData.type === 20) {
    settingsObj.openrouter_enterprise = formData.is_enterprise_account === true
  } else if ('openrouter_enterprise' in settingsObj) {
    delete settingsObj.openrouter_enterprise
  }

  // AWS interface selection is opt-in; existing channels retain InvokeModel.
  if (formData.type === 33) {
    settingsObj.aws_key_type = formData.aws_key_type || 'ak_sk'
    settingsObj.aws_api_type = formData.aws_api_type || 'invoke_model'
  } else {
    delete settingsObj.aws_key_type
    delete settingsObj.aws_api_type
  }

  // Field passthrough controls:
  // - OpenAI, Anthropic, Codex, and New API: allow_service_tier
  // - OpenAI request fields: OpenAI, Codex, and New API
  // - Claude request fields: Anthropic and New API
  if (FIELD_PASSTHROUGH_TYPES.has(formData.type)) {
    settingsObj.allow_service_tier = formData.allow_service_tier === true
  } else if ('allow_service_tier' in settingsObj) {
    delete settingsObj.allow_service_tier
  }

  if (OPENAI_FIELD_PASSTHROUGH_TYPES.has(formData.type)) {
    settingsObj.disable_store = formData.disable_store === true
    settingsObj.allow_safety_identifier =
      formData.allow_safety_identifier === true
    settingsObj.allow_include_obfuscation =
      formData.allow_include_obfuscation === true
  } else {
    if ('disable_store' in settingsObj) {
      delete settingsObj.disable_store
    }
    if ('allow_safety_identifier' in settingsObj) {
      delete settingsObj.allow_safety_identifier
    }
    if ('allow_include_obfuscation' in settingsObj) {
      delete settingsObj.allow_include_obfuscation
    }
  }

  if (
    OPENAI_FIELD_PASSTHROUGH_TYPES.has(formData.type) ||
    CLAUDE_FIELD_PASSTHROUGH_TYPES.has(formData.type)
  ) {
    settingsObj.allow_inference_geo = formData.allow_inference_geo === true
  } else if ('allow_inference_geo' in settingsObj) {
    delete settingsObj.allow_inference_geo
  }

  if (CLAUDE_FIELD_PASSTHROUGH_TYPES.has(formData.type)) {
    settingsObj.allow_speed = formData.allow_speed === true
  } else if ('allow_speed' in settingsObj) {
    delete settingsObj.allow_speed
  }

  // Only the Anthropic adaptor supports forcing the Claude beta query.
  if (formData.type === 14) {
    settingsObj.claude_beta_query = formData.claude_beta_query === true
  } else if ('claude_beta_query' in settingsObj) {
    delete settingsObj.claude_beta_query
  }

  // Only the Ollama adaptor can switch chat completions to the OpenAI-compatible endpoint.
  if (formData.type === CHANNEL_TYPE_OLLAMA) {
    settingsObj.ollama_openai_chat = formData.ollama_openai_chat === true
  } else if ('ollama_openai_chat' in settingsObj) {
    delete settingsObj.ollama_openai_chat
  }

  settingsObj.disable_task_polling_sleep =
    formData.disable_task_polling_sleep === true

  // Only a Mistral channel decides which allowance its plan key draws from.
  // The ledger lives in setting (see buildSettingJSON); the older boolean is
  // kept here too so a build that still reads this column sees the same choice.
  if (formData.type === CHANNEL_TYPE_MISTRAL) {
    settingsObj.mistral_vibe_attribution =
      (formData.mistral_billing_ledger ?? 'auto') !== 'api'
  } else {
    delete settingsObj.mistral_vibe_attribution
    // The ledger belongs to setting only; a settings column that still
    // carries it came from a hand-edited row or an older build.
    delete settingsObj.mistral_billing_ledger
    delete settingsObj.mistral_monthly_limit_usd
  }
  // The impersonation level belongs to setting only.
  delete settingsObj.antigravity_client_impersonation
  // The affinity mode belongs to setting only.
  delete settingsObj.mistral_affinity_mode

  // Upstream model update settings (for model-fetchable channel types)
  if (MODEL_FETCHABLE_TYPES.has(formData.type)) {
    settingsObj.upstream_model_update_check_enabled =
      formData.upstream_model_update_check_enabled === true
    settingsObj.upstream_model_update_auto_sync_enabled =
      settingsObj.upstream_model_update_check_enabled === true &&
      formData.upstream_model_update_auto_sync_enabled === true
    settingsObj.upstream_model_update_ignored_models = [
      ...new Set(
        String(formData.upstream_model_update_ignored_models || '')
          .split(',')
          .map((model) => model.trim())
          .filter(Boolean)
      ),
    ]
    if (
      !Array.isArray(settingsObj.upstream_model_update_last_detected_models) ||
      settingsObj.upstream_model_update_check_enabled !== true
    ) {
      settingsObj.upstream_model_update_last_detected_models = []
    }
    if (typeof settingsObj.upstream_model_update_last_check_time !== 'number') {
      settingsObj.upstream_model_update_last_check_time = 0
    }
  }

  if (formData.type === CHANNEL_TYPE_ADVANCED_CUSTOM) {
    const advancedCustomConfig = parseAdvancedCustomConfig(
      formData.advanced_custom
    )
    if (advancedCustomConfig) {
      settingsObj.advanced_custom = advancedCustomConfig
    }
  } else if ('advanced_custom' in settingsObj) {
    delete settingsObj.advanced_custom
  }

  return JSON.stringify(settingsObj)
}
