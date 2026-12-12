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
import { createInstance } from 'i18next'
import { describe, expect, test } from 'vitest'

import en from '@/i18n/locales/en.json'
import fr from '@/i18n/locales/fr.json'
import ja from '@/i18n/locales/ja.json'
import ru from '@/i18n/locales/ru.json'
import vi from '@/i18n/locales/vi.json'
import zhTW from '@/i18n/locales/zh-TW.json'
import zhCN from '@/i18n/locales/zh.json'

import { policyLabel } from '../policy-label'

// The three stop reasons DecideRelayRetry writes when the client is already
// gone, when the attempt already reached the client, and when a server tool
// already ran for the request.
const STOP_REASONS = [
  { reason: 'client_canceled', key: 'Client closed the request' },
  { reason: 'response_committed', key: 'Response already sent' },
  { reason: 'server_search_executed', key: 'Server tool already ran' },
] as const

const LOCALES = [
  { code: 'en', translation: en.translation },
  { code: 'zhCN', translation: zhCN.translation },
  { code: 'zhTW', translation: zhTW.translation },
  { code: 'fr', translation: fr.translation },
  { code: 'ja', translation: ja.translation },
  { code: 'ru', translation: ru.translation },
  { code: 'vi', translation: vi.translation },
] as const

type LocaleEntry = (typeof LOCALES)[number]

async function translatorFor(locale: LocaleEntry) {
  const i18n = createInstance()
  await i18n.init({
    lng: locale.code,
    fallbackLng: 'en',
    nsSeparator: false,
    resources: { [locale.code]: { translation: locale.translation } },
  })
  return i18n.t
}

describe('policy label retry stop reasons', () => {
  test.each(STOP_REASONS)(
    '$reason renders a sentence instead of the identifier',
    async ({ reason, key }) => {
      const t = await translatorFor(LOCALES[0])

      expect(policyLabel(t, reason)).not.toBe(reason)
      expect(policyLabel(t, reason)).toBe(en.translation[key])
    }
  )

  test('every locale defines the three reasons, so none falls back to English', () => {
    const missing = LOCALES.flatMap((locale) =>
      STOP_REASONS.filter(({ key }) => {
        const value = locale.translation[key]
        return typeof value !== 'string' || value.trim() === ''
      }).map(({ key }) => `${locale.code}: ${key}`)
    )

    expect(missing).toEqual([])
  })

  test.each(LOCALES)(
    '$code resolves the reasons from its own locale',
    async (locale) => {
      const t = await translatorFor(locale)

      for (const { reason, key } of STOP_REASONS) {
        expect(policyLabel(t, reason)).toBe(locale.translation[key])
      }
    }
  )
})
