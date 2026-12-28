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
import * as z from 'zod'

import type { ProviderSummary } from '@/features/tools-api/lib/admin'
import {
  parseProviderOrder,
  supportsToolContract,
} from '@/features/tools-api/lib/group-policies'

export const createToolsProxySchema = (
  t: (key: string) => string,
  directory?: ProviderSummary[]
) =>
  z.object({
    websearch_setting: z.object({
      candidate_order: z.string().superRefine((value, ctx) => {
        const providers = parseProviderOrder(value)
        const unknown = providers.find(
          (provider) => !supportsToolContract(provider, undefined, directory)
        )
        if (unknown) {
          ctx.addIssue({
            code: 'custom',
            message: `${t('Unknown provider')}: ${unknown}`,
          })
        } else if (new Set(providers).size !== providers.length) {
          ctx.addIssue({
            code: 'custom',
            message: t('Provider order cannot contain duplicates'),
          })
        }
      }),
      fallback_enabled: z.boolean().optional(),
      local_fetch_max_bytes: z
        .number()
        .int()
        .min(1)
        .max(8 * 1024 * 1024)
        .optional(),
      native_first: z.boolean(),
      builtin_fallback_enabled: z.boolean(),
      search_cache_ttl_seconds: z.number().int().min(-1),
      fetch_cache_ttl_seconds: z.number().int().min(-1),
      redirect_cache_ttl_seconds: z.number().int().min(-1),
      response_header_timeout_seconds: z.number().int().min(0),
      retry_attempts: z.number().int().min(0).max(5),
      retry_base_delay_milliseconds: z.number().int().min(0),
      exa_base_url: z.string().refine((value) => {
        const trimmed = value.trim()
        if (!trimmed) return true
        return /^https?:\/\//.test(trimmed)
      }, t('Provide a valid URL starting with http:// or https://')),
      exa_api_key: z.string(),
      antigravity_search_model: z.string(),
    }),
  })

export type ToolsProxyFormValues = z.infer<
  ReturnType<typeof createToolsProxySchema>
>

// Flat keys as the option API stores them. The form works on the nested shape
// above and these three helpers translate between the two.
export type FlatToolsProxySettings = {
  'websearch_setting.candidate_order': string
  'websearch_setting.native_first': boolean
  'websearch_setting.builtin_fallback_enabled': boolean
  'websearch_setting.search_cache_ttl_seconds': number
  'websearch_setting.fetch_cache_ttl_seconds': number
  'websearch_setting.redirect_cache_ttl_seconds': number
  'websearch_setting.response_header_timeout_seconds': number
  'websearch_setting.retry_attempts': number
  'websearch_setting.retry_base_delay_milliseconds': number
  'websearch_setting.exa_base_url': string
  'websearch_setting.exa_api_key': string
  'websearch_setting.antigravity_search_model': string
}

type ToolsProxySectionDefaults = FlatToolsProxySettings & {
  // The option API never returns exa_api_key; it reports whether one is stored.
  ExaKeyConfigured?: boolean
}

export type ToolsProxySettingsSectionProps = {
  defaultValues: ToolsProxySectionDefaults
}

export const buildFormDefaults = (
  defaults: ToolsProxySettingsSectionProps['defaultValues']
): ToolsProxyFormValues => ({
  websearch_setting: {
    candidate_order: defaults['websearch_setting.candidate_order'] ?? '',
    native_first: defaults['websearch_setting.native_first'] ?? true,
    builtin_fallback_enabled:
      defaults['websearch_setting.builtin_fallback_enabled'] ?? false,
    search_cache_ttl_seconds:
      defaults['websearch_setting.search_cache_ttl_seconds'] ?? 600,
    fetch_cache_ttl_seconds:
      defaults['websearch_setting.fetch_cache_ttl_seconds'] ?? 3600,
    redirect_cache_ttl_seconds:
      defaults['websearch_setting.redirect_cache_ttl_seconds'] ?? 86400,
    response_header_timeout_seconds:
      defaults['websearch_setting.response_header_timeout_seconds'] ?? 25,
    retry_attempts: defaults['websearch_setting.retry_attempts'] ?? 3,
    retry_base_delay_milliseconds:
      defaults['websearch_setting.retry_base_delay_milliseconds'] ?? 500,
    exa_base_url: defaults['websearch_setting.exa_base_url'] ?? '',
    exa_api_key: '',
    antigravity_search_model:
      defaults['websearch_setting.antigravity_search_model'] ?? '',
  },
})

export const normalizeDefaults = (
  defaults: ToolsProxySettingsSectionProps['defaultValues']
): FlatToolsProxySettings => ({
  'websearch_setting.candidate_order':
    defaults['websearch_setting.candidate_order'] ?? '',
  'websearch_setting.native_first':
    defaults['websearch_setting.native_first'] ?? true,
  'websearch_setting.builtin_fallback_enabled':
    defaults['websearch_setting.builtin_fallback_enabled'] ?? false,
  'websearch_setting.search_cache_ttl_seconds':
    defaults['websearch_setting.search_cache_ttl_seconds'] ?? 600,
  'websearch_setting.fetch_cache_ttl_seconds':
    defaults['websearch_setting.fetch_cache_ttl_seconds'] ?? 3600,
  'websearch_setting.redirect_cache_ttl_seconds':
    defaults['websearch_setting.redirect_cache_ttl_seconds'] ?? 86400,
  'websearch_setting.response_header_timeout_seconds':
    defaults['websearch_setting.response_header_timeout_seconds'] ?? 25,
  'websearch_setting.retry_attempts':
    defaults['websearch_setting.retry_attempts'] ?? 3,
  'websearch_setting.retry_base_delay_milliseconds':
    defaults['websearch_setting.retry_base_delay_milliseconds'] ?? 500,
  'websearch_setting.exa_base_url':
    defaults['websearch_setting.exa_base_url'] ?? '',
  // The stored key is never readable from here, so the baseline is empty and a
  // newly typed key always counts as a change.
  'websearch_setting.exa_api_key': '',
  'websearch_setting.antigravity_search_model':
    defaults['websearch_setting.antigravity_search_model'] ?? '',
})

export const normalizeFormValues = (
  values: ToolsProxyFormValues
): FlatToolsProxySettings => ({
  'websearch_setting.candidate_order':
    values.websearch_setting.candidate_order.trim(),
  'websearch_setting.native_first': values.websearch_setting.native_first,
  'websearch_setting.builtin_fallback_enabled':
    values.websearch_setting.builtin_fallback_enabled,
  'websearch_setting.search_cache_ttl_seconds':
    values.websearch_setting.search_cache_ttl_seconds,
  'websearch_setting.fetch_cache_ttl_seconds':
    values.websearch_setting.fetch_cache_ttl_seconds,
  'websearch_setting.redirect_cache_ttl_seconds':
    values.websearch_setting.redirect_cache_ttl_seconds,
  'websearch_setting.response_header_timeout_seconds':
    values.websearch_setting.response_header_timeout_seconds,
  'websearch_setting.retry_attempts': values.websearch_setting.retry_attempts,
  'websearch_setting.retry_base_delay_milliseconds':
    values.websearch_setting.retry_base_delay_milliseconds,
  'websearch_setting.exa_base_url':
    values.websearch_setting.exa_base_url.trim(),
  'websearch_setting.exa_api_key': values.websearch_setting.exa_api_key.trim(),
  'websearch_setting.antigravity_search_model':
    values.websearch_setting.antigravity_search_model.trim(),
})
