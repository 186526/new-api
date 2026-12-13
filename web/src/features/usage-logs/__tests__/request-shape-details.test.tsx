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
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen } from '@testing-library/react'
import { createInstance } from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { describe, expect, test } from 'vitest'

import en from '@/i18n/locales/en.json'
import fr from '@/i18n/locales/fr.json'
import ja from '@/i18n/locales/ja.json'
import ru from '@/i18n/locales/ru.json'
import vi from '@/i18n/locales/vi.json'
import zhTW from '@/i18n/locales/zh-TW.json'
import zhCN from '@/i18n/locales/zh.json'

import { DetailsDialog } from '../components/dialogs/details-dialog'
import { RequestShapeDetails } from '../components/dialogs/request-shape-details'
import type { UsageLog } from '../data/schema'
import type { LogOtherData, RequestShapeInfo } from '../types'

// The closed set RequestShapeReason.String emits, paired with the key the
// section renders for each name.
const REASONS = [
  ['passthrough', 'Original body forwarded'],
  ['protocol-bridge', 'Converted to the channel protocol'],
  ['cross-protocol', 'A protocol hop rewrote the body'],
  ['model-rewritten', 'Model name changed'],
  ['reasoning-intent', 'Reasoning intent written'],
  ['param-override', 'Parameter override applied'],
  ['disabled-fields', 'Disabled fields removed'],
  ['adaptor-finalizer', 'Adaptor rewrote the body'],
  ['preprocessed', 'Body preprocessed'],
  ['server-search', 'Server search rebuilt the body'],
  ['stream-options', 'Stream options rewritten'],
  ['system-prompt', 'System prompt inserted'],
  ['adaptor-bytes', 'Converter produced the body'],
  ['serialized', 'Request serialized'],
] as const

// The two RequestShapePlan values, with the label and the explanation each one
// renders next to it.
const PLANS = [
  [
    'full-conversion',
    'Full conversion',
    'Rebuilt and re-serialized before sending.',
  ],
  [
    'local-rewrite',
    'Local rewrite',
    'Sent as written, with small field edits.',
  ],
] as const

// ClassifyRequestShape records pass-through as full-conversion, so the plan
// label and explanation come from the reason set instead.
const PASS_THROUGH = {
  plan: 'full-conversion',
  reason: 'passthrough',
  label: 'Pass-through',
  explanation: 'The client body was forwarded to the channel unchanged.',
} as const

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

async function i18nFor(locale: LocaleEntry) {
  const instance = createInstance()
  await instance.init({
    lng: locale.code,
    fallbackLng: 'en',
    nsSeparator: false,
    resources: { [locale.code]: { translation: locale.translation } },
  })
  return instance
}

function fixture(shape: RequestShapeInfo): LogOtherData {
  return { admin_info: { request_shape: shape } }
}

function renderShape(other: LogOtherData, isAdmin = true) {
  render(<RequestShapeDetails other={other} isAdmin={isAdmin} />)
}

function makeLog(other: LogOtherData): UsageLog {
  return {
    id: 1,
    user_id: 1,
    created_at: 1,
    type: 2,
    content: '',
    username: 'user',
    token_name: 'token',
    model_name: 'gpt-test',
    quota: 0,
    prompt_tokens: 0,
    completion_tokens: 0,
    use_time: 0,
    is_stream: false,
    channel: 1,
    channel_name: 'channel',
    token_id: 1,
    group: 'default',
    ip: '',
    other: JSON.stringify(other),
    request_id: 'req-1',
    upstream_request_id: '',
  }
}

function renderDetails(other: LogOtherData, isAdmin: boolean) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  const freshAt = Date.now() + 60_000
  client.setQueryData(['status'], {}, { updatedAt: freshAt })
  client.setQueryData(
    ['pricing'],
    { data: [], vendors: [] },
    { updatedAt: freshAt }
  )

  render(
    <QueryClientProvider client={client}>
      <DetailsDialog
        log={makeLog(other)}
        isAdmin={isAdmin}
        isRoot={false}
        open
        onOpenChange={() => undefined}
      />
    </QueryClientProvider>
  )
  return client
}

describe('request shape section', () => {
  test('renders the plan label, its explanation and every recorded reason', () => {
    renderShape(
      fixture({
        plan: 'full-conversion',
        reasons: ['protocol-bridge', 'model-rewritten'],
      })
    )

    expect(screen.getByText('Request shape')).toBeInTheDocument()
    expect(screen.getByText('Full conversion')).toBeInTheDocument()
    expect(
      screen.getByText('Rebuilt and re-serialized before sending.')
    ).toBeInTheDocument()
    expect(
      screen.getByText('Converted to the channel protocol, Model name changed')
    ).toBeInTheDocument()
  })

  test('omits the section when admin_info carries no request_shape', () => {
    renderShape({ admin_info: { reject_reason: 'blocked' } })

    expect(screen.queryByText('Request shape')).toBeNull()
  })

  test('omits the section for a non-admin viewer even when the payload is present', () => {
    renderShape(
      fixture({ plan: 'local-rewrite', reasons: ['serialized'] }),
      false
    )

    expect(screen.queryByText('Request shape')).toBeNull()
    expect(screen.queryByText('Local rewrite')).toBeNull()
  })
})

describe('request shape plan explanation', () => {
  const CANDIDATE_PLANS = [
    ...PLANS.map(([, label, explanation]) => ({ label, explanation })),
    { label: PASS_THROUGH.label, explanation: PASS_THROUGH.explanation },
  ]

  test.each([
    {
      name: 'reports a pass-through attempt as pass-through, not full conversion',
      shape: { plan: PASS_THROUGH.plan, reasons: [PASS_THROUGH.reason] },
      label: PASS_THROUGH.label,
      explanation: PASS_THROUGH.explanation,
    },
    {
      name: 'keeps the full-conversion explanation when nothing was forwarded',
      shape: { plan: 'full-conversion', reasons: ['protocol-bridge'] },
      label: 'Full conversion',
      explanation: 'Rebuilt and re-serialized before sending.',
    },
    {
      name: 'keeps the local-rewrite explanation unchanged',
      shape: { plan: 'local-rewrite', reasons: ['serialized'] },
      label: 'Local rewrite',
      explanation: 'Sent as written, with small field edits.',
    },
  ])('$name', ({ shape, label, explanation }) => {
    renderShape(fixture(shape))

    expect(screen.getByText(label)).toBeInTheDocument()
    expect(screen.getByText(explanation)).toBeInTheDocument()
    for (const candidate of CANDIDATE_PLANS) {
      if (candidate.label === label) continue
      expect(screen.queryByText(candidate.label)).toBeNull()
      expect(screen.queryByText(candidate.explanation)).toBeNull()
    }
  })
})

describe('request shape in the log detail view', () => {
  test('renders inside the details dialog for an admin', () => {
    renderDetails(
      fixture({ plan: 'full-conversion', reasons: ['protocol-bridge'] }),
      true
    )

    expect(screen.getByText('Request shape')).toBeInTheDocument()
    expect(screen.getByText('Full conversion')).toBeInTheDocument()
  })

  test('stays out of the details dialog for a non-admin viewer', () => {
    renderDetails(
      fixture({ plan: 'full-conversion', reasons: ['protocol-bridge'] }),
      false
    )

    expect(screen.queryByText('Request shape')).toBeNull()
  })
})

describe('request shape labels', () => {
  test('every locale defines a label for both plans and all fourteen reasons', () => {
    const keys: Array<keyof LocaleEntry['translation']> = [
      'Request shape',
      'Build plan',
      'Reasons',
      ...PLANS.flatMap(([, label, explanation]) => [label, explanation]),
      PASS_THROUGH.label,
      PASS_THROUGH.explanation,
      ...REASONS.map(([, key]) => key),
    ]

    const missing = LOCALES.flatMap((locale) =>
      keys
        .filter((key) => {
          const value = locale.translation[key]
          return typeof value !== 'string' || value.trim() === ''
        })
        .map((key) => `${locale.code}: ${key}`)
    )

    expect(missing).toEqual([])
  })

  test.each(LOCALES)(
    '$code renders its own label for every plan and reason',
    async (locale) => {
      const i18n = await i18nFor(locale)
      // passthrough is excluded here because it switches the section to the
      // pass-through plan, which the plan-explanation tests cover.
      const rewriteReasons = REASONS.map(([reason]) => reason).filter(
        (reason) => reason !== PASS_THROUGH.reason
      )

      render(
        <I18nextProvider i18n={i18n}>
          <RequestShapeDetails
            other={fixture({
              plan: 'full-conversion',
              reasons: rewriteReasons,
            })}
            isAdmin
          />
        </I18nextProvider>
      )

      const [, planLabel, planExplanation] = PLANS[0]
      expect(
        screen.getByText(locale.translation[planLabel])
      ).toBeInTheDocument()
      expect(
        screen.getByText(locale.translation[planExplanation])
      ).toBeInTheDocument()
      const translatedReasons = REASONS.filter(
        ([reason]) => reason !== PASS_THROUGH.reason
      ).map(([, key]) => locale.translation[key])
      expect(screen.getByText(translatedReasons.join(', '))).toBeInTheDocument()
      for (const [reason] of REASONS) {
        expect(screen.queryByText(reason)).toBeNull()
      }
    }
  )

  test.each(LOCALES)(
    '$code renders the pass-through plan in its own words',
    async (locale) => {
      const i18n = await i18nFor(locale)

      render(
        <I18nextProvider i18n={i18n}>
          <RequestShapeDetails
            other={fixture({
              plan: PASS_THROUGH.plan,
              reasons: [PASS_THROUGH.reason],
            })}
            isAdmin
          />
        </I18nextProvider>
      )

      expect(
        screen.getByText(locale.translation[PASS_THROUGH.label])
      ).toBeInTheDocument()
      expect(
        screen.getByText(locale.translation[PASS_THROUGH.explanation])
      ).toBeInTheDocument()
      expect(screen.queryByText(locale.translation[PLANS[0][2]])).toBeNull()
    }
  )
})
