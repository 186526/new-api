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
import type { z } from 'zod'

import { CHANNEL_STATUS } from '../constants'
import { refineConnectionRequirements } from './channel-form-connection'
import { refineCredentialFormat } from './channel-form-credentials'
import { baseChannelFormSchema } from './channel-form-fields'
import { refineToolModelMapping } from './channel-form-tools'
import { refineTransportLimits } from './channel-form-transport'
import {
  HTTP_PROTOCOL_AUTO,
  type MistralAffinityMode,
} from './channel-form-values'
import type { ChannelToolCatalog } from './websearch-setting'

// Each group's rules run in the order the original single refine listed them,
// so a form with several problems reports them in the same order as before.
const channelFormSchemaBase = baseChannelFormSchema
  .superRefine(refineConnectionRequirements)
  .superRefine(refineCredentialFormat)
  .superRefine(refineTransportLimits)

export const createChannelFormSchema = (catalog?: ChannelToolCatalog) =>
  channelFormSchemaBase.superRefine((data, ctx) => {
    refineToolModelMapping(data, ctx, catalog)
  })

export const channelFormSchema = createChannelFormSchema()
export type ChannelFormValues = z.infer<typeof channelFormSchema>

export const CHANNEL_FORM_DEFAULT_VALUES: ChannelFormValues = {
  name: '',
  type: 1,
  base_url: '',
  task_plugin_key: '',
  task_extend_plugin_keys: [],
  key: '',
  openai_organization: '',
  models: '',
  group: ['default'],
  model_mapping: '',
  priority: 0,
  weight: 0,
  test_model: '',
  auto_ban: 1,
  status: CHANNEL_STATUS.ENABLED,
  status_code_mapping: '',
  tag: '',
  remark: '',
  setting: '',
  param_override: '',
  header_override: '',
  settings: '{}',
  other: '',
  multi_key_mode: 'single',
  multi_key_type: 'random',
  batch_add_set_key_prefix_2_name: false,
  key_mode: 'append',
  // Channel extra settings
  force_format: false,
  no_charge_empty_failure: false,
  thinking_to_content: false,
  balance_source: 'openai',
  proxy: '',
  http_protocol: HTTP_PROTOCOL_AUTO,
  http2_connection_shards: 1,
  max_images_per_request: undefined,
  tls_insecure_skip_verify: false,
  prefer_ipv4: false,
  pass_through_body_enabled: false,
  responses_websocket_enabled: false,
  responses_compaction: 'native' as 'native' | 'chat',
  system_prompt: '',
  system_prompt_override: false,
  // Type-specific settings
  is_enterprise_account: false,
  vertex_key_type: 'json',
  vertex_project_id: '',
  vertex_api_version: 'v1',
  aws_key_type: 'ak_sk',
  aws_api_type: 'invoke_model',
  azure_responses_version: '',
  // Field passthrough controls
  allow_service_tier: false,
  disable_store: false,
  allow_safety_identifier: false,
  allow_include_obfuscation: false,
  allow_inference_geo: false,
  allow_speed: false,
  claude_beta_query: false,
  ollama_openai_chat: false,
  disable_task_polling_sleep: false,
  mistral_billing_ledger: 'auto' as 'auto' | 'vibe' | 'api',
  mistral_monthly_limit_usd: undefined,
  mistral_affinity_mode: 'session' as MistralAffinityMode,
  antigravity_client_impersonation: 0,
  websearch_provider: undefined,
  antigravity_web_search_model: '',
  websearch_cache_ttl_seconds: undefined,
  websearch_fetch_cache_ttl_seconds: undefined,
  upstream_model_update_check_enabled: false,
  upstream_model_update_auto_sync_enabled: false,
  upstream_model_update_ignored_models: '',
  advanced_custom: '',
}
