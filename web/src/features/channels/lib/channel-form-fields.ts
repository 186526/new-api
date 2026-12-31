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
import { z } from 'zod'

import { ERROR_MESSAGES } from '../constants'
import {
  isOptionalJsonObject,
  isOptionalModelMapping,
  isOptionalProxyURL,
  isOptionalStatusCodeMapping,
} from './channel-form-values'
import { decisionSettings, validDecisionModels } from './decision-settings'

// The shape every channel shares. Each channel group adds its own rules in
// `channel-form-schema.ts`; nothing here may depend on a group's refine.
export const baseChannelFormSchema = z.object({
  name: z.string().min(1, ERROR_MESSAGES.REQUIRED_NAME),
  type: z.number().min(0, ERROR_MESSAGES.REQUIRED_TYPE),
  base_url: z.string().optional(),
  task_plugin_key: z.string().optional(),
  task_extend_plugin_keys: z.array(z.string()).optional(),
  key: z.string(),
  openai_organization: z.string().optional(),
  models: z.string().min(1, ERROR_MESSAGES.REQUIRED_MODELS),
  group: z.array(z.string()).min(1, ERROR_MESSAGES.REQUIRED_GROUP),
  model_mapping: z
    .string()
    .optional()
    .refine(
      isOptionalModelMapping,
      'Model mapping must be a JSON object with string values'
    ),
  priority: z.number().optional(),
  weight: z.number().optional(),
  test_model: z.string().optional(),
  auto_ban: z.number().optional(),
  status: z.number(),
  status_code_mapping: z
    .string()
    .optional()
    .refine(
      isOptionalStatusCodeMapping,
      'Status code mapping must use valid HTTP status codes'
    ),
  tag: z.string().optional(),
  remark: z
    .string()
    .max(255, 'Remark must be less than 255 characters')
    .optional(),
  setting: z
    .string()
    .optional()
    .refine(isOptionalJsonObject, ERROR_MESSAGES.INVALID_JSON),
  param_override: z
    .string()
    .optional()
    .refine(isOptionalJsonObject, ERROR_MESSAGES.INVALID_JSON),
  header_override: z
    .string()
    .optional()
    .refine(isOptionalJsonObject, ERROR_MESSAGES.INVALID_JSON),
  settings: z
    .string()
    .optional()
    .refine(isOptionalJsonObject, ERROR_MESSAGES.INVALID_JSON),
  advanced_custom: z.string().optional(),
  other: z.string().optional(),
  // Multi-key options (not sent to backend directly)
  multi_key_mode: z.enum(['single', 'batch', 'multi_to_single']).optional(),
  multi_key_type: z.enum(['random', 'polling']).optional(),
  batch_add_set_key_prefix_2_name: z.boolean().optional(),
  key_mode: z.enum(['append', 'replace']).optional(), // For editing multi-key channels
  // Channel extra settings (stored in setting JSON, not sent directly)
  decision: decisionSettings.optional(),
  decisionModels: z
    .string()
    .optional()
    .refine(validDecisionModels, ERROR_MESSAGES.INVALID_JSON),
  force_format: z.boolean().optional(),
  no_charge_empty_failure: z.boolean().optional(),
  thinking_to_content: z.boolean().optional(),
  balance_source: z.enum(['openai', 'commandcode']).optional(),
  proxy: z
    .string()
    .optional()
    .refine(isOptionalProxyURL, ERROR_MESSAGES.INVALID_PROXY),
  http_protocol: z.enum(['auto', 'http1']).optional(),
  http2_connection_shards: z.number().int().optional(),
  response_header_timeout_seconds: z.number().int().optional(),
  response_header_timeout_retry_seconds: z.number().int().optional(),
  max_images_per_request: z.number().int().optional(),
  tls_insecure_skip_verify: z.boolean().optional(),
  prefer_ipv4: z.boolean().optional(),
  pass_through_body_enabled: z.boolean().optional(),
  responses_websocket_enabled: z.boolean().optional(),
  responses_compaction: z.enum(['native', 'chat']).optional(),
  system_prompt: z.string().optional(),
  system_prompt_override: z.boolean().optional(),
  // Type-specific settings (stored in settings JSON)
  is_enterprise_account: z.boolean().optional(), // OpenRouter specific
  vertex_key_type: z.enum(['json', 'api_key']).optional(), // Vertex AI specific
  vertex_project_id: z.string().optional(), // Vertex AI specific (api_key mode only)
  vertex_api_version: z.enum(['v1', 'v1beta1']).optional(), // Vertex AI Google model (Gemini, Imagen) path version
  aws_key_type: z.enum(['ak_sk', 'api_key']).optional(), // AWS specific
  aws_api_type: z.enum(['invoke_model', 'mantle']).optional(),
  azure_responses_version: z.string().optional(), // Azure specific
  // Field passthrough controls (stored in settings JSON)
  allow_service_tier: z.boolean().optional(), // OpenAI/Anthropic
  disable_store: z.boolean().optional(), // OpenAI only
  allow_safety_identifier: z.boolean().optional(), // OpenAI only
  allow_include_obfuscation: z.boolean().optional(), // OpenAI: include usage obfuscation
  allow_inference_geo: z.boolean().optional(), // OpenAI/Anthropic: inference geography
  allow_speed: z.boolean().optional(), // Anthropic: speed mode control
  claude_beta_query: z.boolean().optional(), // Anthropic: beta query passthrough
  ollama_openai_chat: z.boolean().optional(), // Ollama: OpenAI-compatible /v1/chat/completions instead of native /api/chat
  disable_task_polling_sleep: z.boolean().optional(),
  mistral_billing_ledger: z.enum(['auto', 'vibe', 'api']).optional(), // Mistral: the allowance a request draws from
  mistral_monthly_limit_usd: z.number().min(0).optional(), // Mistral: plan amount used when the ledger reports none
  mistral_affinity_mode: z.enum(['token', 'session']).optional(), // Mistral: how the upstream cache route is derived
  antigravity_client_impersonation: z
    .union([z.literal(0), z.literal(1), z.literal(2), z.literal(3)])
    .optional(), // Antigravity: how much of the CLI request shape to reproduce
  // Search and fetch settings shared by /moonshot.service/v1, /v1/tools/* and
  // /v1/alpha/search. The backend accepts a TTL of -1 (cache disabled) or more.
  websearch_provider: z
    .enum(['antigravity', 'deepseek', 'exa', 'local'])
    .optional(),
  antigravity_web_search_model: z.string().optional(),
  websearch_cache_ttl_seconds: z.number().int().min(-1).optional(),
  websearch_fetch_cache_ttl_seconds: z.number().int().min(-1).optional(),
  // Upstream model update settings (stored in settings JSON)
  upstream_model_update_check_enabled: z.boolean().optional(),
  upstream_model_update_auto_sync_enabled: z.boolean().optional(),
  upstream_model_update_ignored_models: z.string().optional(),
})

export type ChannelFormBaseValues = z.infer<typeof baseChannelFormSchema>
