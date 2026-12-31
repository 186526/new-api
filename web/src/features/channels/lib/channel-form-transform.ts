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
import type { Channel } from '../types'
import { stringifyAdvancedCustomConfig } from './advanced-custom'
import { parseGroups } from './channel-form-parsers'
import type { ChannelFormValues } from './channel-form-schema'
import {
  HTTP_PROTOCOL_AUTO,
  HTTP_PROTOCOL_HTTP1,
  normalizeHttp2ConnectionShards,
  normalizeHttpProtocol,
  readAntigravityImpersonationLevel,
  readChannelImageLimit,
  readMistralAffinityMode,
  readMistralBillingLedger,
  readOptionalAmount,
  readOptionalInteger,
  readWebSearchProvider,
  type AntigravityImpersonationLevel,
  type MistralAffinityMode,
} from './channel-form-values'
import { readTaskExtendPluginKeys } from './channel-plugin-extensions'

/**
 * Transform Channel from API to Form default values
 */
export function transformChannelToFormDefaults(
  channel: Channel
): ChannelFormValues {
  // Parse channel extra settings from setting field
  let extraSettings: Partial<ChannelFormValues> = {
    task_plugin_key: '',
    task_extend_plugin_keys: [] as string[],
    force_format: false,
    no_charge_empty_failure: false,
    thinking_to_content: false,
    balance_source: 'openai' as 'openai' | 'commandcode',
    proxy: '',
    http_protocol: HTTP_PROTOCOL_AUTO as 'auto' | 'http1',
    http2_connection_shards: 1,
    max_images_per_request: undefined as number | undefined,
    tls_insecure_skip_verify: false,
    prefer_ipv4: false,
    pass_through_body_enabled: false,
    responses_websocket_enabled: false,
    responses_compaction: 'native' as 'native' | 'chat',
    system_prompt: '',
    system_prompt_override: false,
    websearch_provider: undefined as
      | 'antigravity'
      | 'deepseek'
      | 'exa'
      | 'local'
      | undefined,
    antigravity_web_search_model: '',
    websearch_cache_ttl_seconds: undefined as number | undefined,
    websearch_fetch_cache_ttl_seconds: undefined as number | undefined,
    mistral_monthly_limit_usd: undefined as number | undefined,
    mistral_affinity_mode: 'session' as MistralAffinityMode,
    antigravity_client_impersonation: 0 as AntigravityImpersonationLevel,
  }

  let mistralVibeAttribution: unknown
  let mistralBillingLedgerValue: unknown

  if (channel.setting) {
    try {
      const parsed = JSON.parse(channel.setting)
      mistralBillingLedgerValue = parsed.mistral_billing_ledger
      mistralVibeAttribution = parsed.mistral_vibe_attribution
      const protocol = normalizeHttpProtocol(parsed.http_protocol)
      const shards = normalizeHttp2ConnectionShards(
        parsed.http2_connection_shards
      )
      extraSettings = {
        decision: parsed.decision,
        decisionModels: JSON.stringify(parsed.decision?.models ?? {}, null, 2),
        task_plugin_key: parsed.task_plugin_key || '',
        task_extend_plugin_keys: readTaskExtendPluginKeys(channel.type, parsed),
        force_format: parsed.force_format || false,
        no_charge_empty_failure: parsed.no_charge_empty_failure === true,
        thinking_to_content: parsed.thinking_to_content || false,
        balance_source:
          channel.type === 1 && parsed.balance_source === 'commandcode'
            ? 'commandcode'
            : 'openai',
        proxy: parsed.proxy || '',
        http_protocol: protocol,
        http2_connection_shards: protocol === HTTP_PROTOCOL_HTTP1 ? 1 : shards,
        max_images_per_request: readChannelImageLimit(
          parsed.max_images_per_request
        ),
        tls_insecure_skip_verify: parsed.tls_insecure_skip_verify === true,
        prefer_ipv4: parsed.prefer_ipv4 === true,
        pass_through_body_enabled: parsed.pass_through_body_enabled || false,
        responses_websocket_enabled:
          parsed.responses_websocket_enabled === true,
        responses_compaction:
          parsed.responses_compaction === 'chat' ? 'chat' : 'native',
        system_prompt: parsed.system_prompt || '',
        system_prompt_override: parsed.system_prompt_override || false,
        websearch_provider: readWebSearchProvider(parsed.websearch_provider),
        antigravity_web_search_model: parsed.antigravity_web_search_model || '',
        websearch_cache_ttl_seconds: readOptionalInteger(
          parsed.websearch_cache_ttl_seconds
        ),
        websearch_fetch_cache_ttl_seconds: readOptionalInteger(
          parsed.websearch_fetch_cache_ttl_seconds
        ),
        mistral_monthly_limit_usd: readOptionalAmount(
          parsed.mistral_monthly_limit_usd
        ),
        mistral_affinity_mode:
          readMistralAffinityMode(parsed.mistral_affinity_mode) ?? 'session',
        antigravity_client_impersonation: readAntigravityImpersonationLevel(
          parsed.antigravity_client_impersonation
        ),
      }
    } catch (error) {
      // eslint-disable-next-line no-console
      console.error('Failed to parse channel setting:', error)
    }
  }

  // Parse type-specific settings from settings field
  let vertexKeyType: 'json' | 'api_key' = 'json'
  let vertexProjectId = ''
  let vertexApiVersion: 'v1' | 'v1beta1' = 'v1'
  let azureResponsesVersion = ''
  let isEnterpriseAccount = false
  let awsKeyType: 'ak_sk' | 'api_key' = 'ak_sk'
  let awsApiType: 'invoke_model' | 'mantle' = 'invoke_model'
  let allowServiceTier = false
  let disableStore = false
  let allowSafetyIdentifier = false
  let allowIncludeObfuscation = false
  let allowInferenceGeo = false
  let allowSpeed = false
  let claudeBetaQuery = false
  let ollamaOpenAIChat = false
  let disableTaskPollingSleep = false
  let upstreamModelUpdateCheckEnabled = false
  let upstreamModelUpdateAutoSyncEnabled = false
  let upstreamModelUpdateIgnoredModels = ''
  let advancedCustom = ''

  if (channel.settings) {
    try {
      const parsed = JSON.parse(channel.settings)
      vertexKeyType = parsed.vertex_key_type || 'json'
      vertexProjectId = parsed.vertex_project_id || ''
      vertexApiVersion =
        parsed.vertex_api_version === 'v1beta1' ? 'v1beta1' : 'v1'
      azureResponsesVersion = parsed.azure_responses_version || ''
      isEnterpriseAccount = parsed.openrouter_enterprise === true
      awsKeyType = parsed.aws_key_type || 'ak_sk'
      awsApiType = parsed.aws_api_type || 'invoke_model'
      allowServiceTier = parsed.allow_service_tier === true
      disableStore = parsed.disable_store === true
      allowSafetyIdentifier = parsed.allow_safety_identifier === true
      allowIncludeObfuscation = parsed.allow_include_obfuscation === true
      allowInferenceGeo = parsed.allow_inference_geo === true
      allowSpeed = parsed.allow_speed === true
      claudeBetaQuery = parsed.claude_beta_query === true
      ollamaOpenAIChat = parsed.ollama_openai_chat === true
      disableTaskPollingSleep = parsed.disable_task_polling_sleep === true
      // The settings column carried these keys for a while, though the backend
      // only reads them from the setting column; a channel saved by that build
      // keeps its choice through this fallback.
      if (mistralBillingLedgerValue === undefined) {
        mistralBillingLedgerValue = parsed.mistral_billing_ledger
      }
      if (mistralVibeAttribution === undefined) {
        mistralVibeAttribution = parsed.mistral_vibe_attribution
      }
      upstreamModelUpdateCheckEnabled =
        parsed.upstream_model_update_check_enabled === true
      upstreamModelUpdateAutoSyncEnabled =
        parsed.upstream_model_update_auto_sync_enabled === true
      upstreamModelUpdateIgnoredModels = Array.isArray(
        parsed.upstream_model_update_ignored_models
      )
        ? parsed.upstream_model_update_ignored_models.join(',')
        : ''
      if (parsed.advanced_custom) {
        advancedCustom = stringifyAdvancedCustomConfig(parsed.advanced_custom)
      }
    } catch (error) {
      // eslint-disable-next-line no-console
      console.error('Failed to parse channel settings:', error)
    }
  }

  return {
    name: channel.name || '',
    type: channel.type,
    base_url: channel.base_url || '',
    key: '', // Never populate key from backend for security
    openai_organization: channel.openai_organization || '',
    models: channel.models || '',
    group: parseGroups(channel.group || 'default'),
    model_mapping: channel.model_mapping || '',
    priority: channel.priority || 0,
    weight: channel.weight || 0,
    test_model: channel.test_model || '',
    auto_ban: channel.auto_ban ?? 1,
    status: channel.status,
    status_code_mapping: channel.status_code_mapping || '',
    tag: channel.tag || '',
    remark: channel.remark || '',
    setting: channel.setting || '',
    param_override: channel.param_override || '',
    header_override: channel.header_override || '',
    settings: channel.settings || '{}',
    other: channel.other || '',
    multi_key_mode: 'single',
    multi_key_type: channel.channel_info.multi_key_mode || 'random',
    batch_add_set_key_prefix_2_name: false,
    key_mode: 'append', // Default to append mode for editing multi-key channels
    // Channel extra settings
    ...extraSettings,
    // Type-specific settings
    is_enterprise_account: isEnterpriseAccount,
    vertex_key_type: vertexKeyType,
    vertex_project_id: vertexProjectId,
    vertex_api_version: vertexApiVersion,
    azure_responses_version: azureResponsesVersion,
    aws_key_type: awsKeyType,
    aws_api_type: awsApiType,
    allow_service_tier: allowServiceTier,
    disable_store: disableStore,
    allow_include_obfuscation: allowIncludeObfuscation,
    allow_inference_geo: allowInferenceGeo,
    allow_speed: allowSpeed,
    claude_beta_query: claudeBetaQuery,
    ollama_openai_chat: ollamaOpenAIChat,
    disable_task_polling_sleep: disableTaskPollingSleep,
    mistral_billing_ledger: readMistralBillingLedger(
      mistralBillingLedgerValue,
      mistralVibeAttribution
    ),
    allow_safety_identifier: allowSafetyIdentifier,
    upstream_model_update_check_enabled: upstreamModelUpdateCheckEnabled,
    upstream_model_update_auto_sync_enabled: upstreamModelUpdateAutoSyncEnabled,
    upstream_model_update_ignored_models: upstreamModelUpdateIgnoredModels,
    advanced_custom: advancedCustom,
  }
}
