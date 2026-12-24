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
import { RateLimitSection } from '../request-limits/rate-limit-section'
import { SSRFSection } from '../request-limits/ssrf-section'
import { TokenLimitSection } from '../request-limits/token-limit-section'
import type { SecuritySettings } from '../types'
import { createSectionRegistry } from '../utils/section-registry'
import type { SafeguardClassifierDefaults } from './safeguard-classifier-defaults'
import { SafeguardClassifierSection } from './safeguard-classifier-section'

const SECURITY_SECTIONS = [
  {
    id: 'rate-limit',
    titleKey: 'Rate Limiting',
    build: (settings: SecuritySettings) => (
      <RateLimitSection
        defaultValues={{
          ModelRequestRateLimitEnabled: settings.ModelRequestRateLimitEnabled,
          ModelRequestRateLimitCount: settings.ModelRequestRateLimitCount,
          ModelRequestRateLimitSuccessCount:
            settings.ModelRequestRateLimitSuccessCount,
          ModelRequestRateLimitDurationMinutes:
            settings.ModelRequestRateLimitDurationMinutes,
          ModelRequestRateLimitGroup: settings.ModelRequestRateLimitGroup,
        }}
      />
    ),
  },

  {
    id: 'ssrf',
    titleKey: 'SSRF Protection',
    build: (settings: SecuritySettings) => (
      <SSRFSection
        defaultValues={{
          'fetch_setting.enable_ssrf_protection':
            settings['fetch_setting.enable_ssrf_protection'],
          'fetch_setting.allow_private_ip':
            settings['fetch_setting.allow_private_ip'],
          'fetch_setting.domain_filter_mode':
            settings['fetch_setting.domain_filter_mode'],
          'fetch_setting.ip_filter_mode':
            settings['fetch_setting.ip_filter_mode'],
          'fetch_setting.domain_list': settings['fetch_setting.domain_list'],
          'fetch_setting.ip_list': settings['fetch_setting.ip_list'],
          'fetch_setting.allowed_ports':
            settings['fetch_setting.allowed_ports'],
          'fetch_setting.apply_ip_filter_for_domain':
            settings['fetch_setting.apply_ip_filter_for_domain'],
        }}
      />
    ),
  },
  {
    id: 'safeguard-classifier',
    titleKey: 'Safeguard classifier',
    build: (settings: SecuritySettings) => (
      <SafeguardClassifierSection defaultValues={safeguardDefaults(settings)} />
    ),
  },
  {
    id: 'token-limits',
    titleKey: 'Token Limits',
    build: (settings: SecuritySettings) => (
      <TokenLimitSection
        defaultValues={{
          'token_setting.max_user_tokens':
            settings['token_setting.max_user_tokens'],
        }}
      />
    ),
  },
] as const

function safeguardDefaults(
  settings: SecuritySettings
): SafeguardClassifierDefaults {
  return {
    'safeguard_setting.enabled': settings['safeguard_setting.enabled'],
    'safeguard_setting.backend': settings['safeguard_setting.backend'],
    'safeguard_setting.fallback_to_llm':
      settings['safeguard_setting.fallback_to_llm'],
    'safeguard_setting.sysone_model':
      settings['safeguard_setting.sysone_model'],
    'safeguard_setting.sysone_group':
      settings['safeguard_setting.sysone_group'],
    'safeguard_setting.llm_model': settings['safeguard_setting.llm_model'],
    'safeguard_setting.llm_group': settings['safeguard_setting.llm_group'],
    'safeguard_setting.model': settings['safeguard_setting.model'],
    'safeguard_setting.group': settings['safeguard_setting.group'],
    'safeguard_setting.timeout_seconds':
      settings['safeguard_setting.timeout_seconds'],
    'safeguard_setting.auto_timeout_seconds':
      settings['safeguard_setting.auto_timeout_seconds'],
    'safeguard_setting.auto_rate_per_min':
      settings['safeguard_setting.auto_rate_per_min'],
    'safeguard_setting.max_tokens': settings['safeguard_setting.max_tokens'],
    'safeguard_setting.prompt': settings['safeguard_setting.prompt'],
    'safeguard_setting.transcript_chars':
      settings['safeguard_setting.transcript_chars'],
    'safeguard_setting.entry_chars': settings['safeguard_setting.entry_chars'],
    'safeguard_setting.tool_result_chars':
      settings['safeguard_setting.tool_result_chars'],
    'safeguard_setting.flagged_action':
      settings['safeguard_setting.flagged_action'],
  }
}

export type SecuritySectionId = (typeof SECURITY_SECTIONS)[number]['id']

const securityRegistry = createSectionRegistry<
  SecuritySectionId,
  SecuritySettings
>({
  sections: SECURITY_SECTIONS,
  defaultSection: 'rate-limit',
  basePath: '/system-settings/security',
  urlStyle: 'path',
})

export const SECURITY_SECTION_IDS = securityRegistry.sectionIds
export const SECURITY_DEFAULT_SECTION = securityRegistry.defaultSection
export const getSecuritySectionNavItems = securityRegistry.getSectionNavItems
export const getSecuritySectionContent = securityRegistry.getSectionContent
export const getSecuritySectionMeta = securityRegistry.getSectionMeta
