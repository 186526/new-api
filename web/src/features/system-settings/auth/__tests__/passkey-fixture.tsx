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
import { createInstance, type i18n } from 'i18next'
import { beforeEach, vi } from 'vitest'

import zh from '@/i18n/locales/zh.json'
import { api } from '@/lib/api'

import type { PasskeyDomainChange } from '../../types'

export const defaults = {
  'passkey.enabled': true,
  'passkey.rp_display_name': 'Example',
  'passkey.rp_id': '',
  'passkey.origins': 'https://example.com,https://api.example.com',
  'passkey.allow_insecure_origin': false,
  'passkey.user_verification': 'preferred' as const,
  'passkey.attachment_preference': '' as const,
}

export function domainResponse(overrides: Partial<PasskeyDomainChange> = {}) {
  return {
    data: {
      success: true,
      data: {
        rp_id: 'example.com',
        legacy_rp_ids: window.location.hostname,
        origins: defaults['passkey.origins'],
        previous_rp_id: window.location.hostname,
        effective_rp_id: 'example.com',
        removed_rp_ids: [],
        affected_credentials: 0,
        unknown_credentials: 0,
        confirmation_required: false,
        removal_confirmation: 'reviewed-domains',
        ...overrides,
      },
    },
  }
}

export let testI18n: i18n

beforeEach(async () => {
  testI18n = createInstance()
  await testI18n.init({
    lng: 'en',
    fallbackLng: 'en',
    resources: { en: { translation: {} }, zh },
    interpolation: { escapeValue: false },
  })
  localStorage.clear()
  vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, data: { passkey_rp_id: window.location.hostname } },
  })
})
