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
import { cleanup, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createInstance } from 'i18next'
import { useForm } from 'react-hook-form'
import { I18nextProvider, initReactI18next } from 'react-i18next'
import { afterEach, expect, test, vi } from 'vitest'

import en from '@/i18n/locales/en.json'
import { api } from '@/lib/api'

import { UserHooksTestPanel } from '../components/user-hooks-test-panel'
import { buildHookTestRequest, getUserHookSchema } from '../lib'
import type { UserHookFormValues } from '../types'

const i18n = createInstance()
await i18n.use(initReactI18next).init({
  lng: 'en',
  resources: { en: { translation: en.translation } },
})

const draft = {
  name: '',
  script: 'function requestHook(input) { return { action: "pass" } }',
  mode: 'gateway',
  enabled: true,
  description: '',
} satisfies UserHookFormValues

function DraftPanel() {
  const form = useForm<UserHookFormValues>({
    defaultValues: draft,
  })
  return (
    <I18nextProvider i18n={i18n}>
      <UserHooksTestPanel
        form={form}
        dirty
        timeoutMs={15000}
        onReset={vi.fn()}
        onErrorLine={vi.fn()}
      />
    </I18nextProvider>
  )
}

afterEach(() => {
  vi.restoreAllMocks()
  cleanup()
})

test('tests an unsaved draft without saving it', async () => {
  const post = vi.spyOn(api, 'post').mockResolvedValue({
    data: {
      success: true,
      data: { status: 'ok', action: 'pass', elapsed_ms: 10 },
    },
  })
  const user = userEvent.setup()
  render(<DraftPanel />)
  await user.click(screen.getByRole('button', { name: 'Test script' }))
  expect(screen.getByRole('button', { name: 'Discard' })).toBeVisible()
  expect(screen.queryByRole('button', { name: 'Save' })).toBeNull()
  await user.click(screen.getByRole('button', { name: 'Test' }))
  expect(await screen.findByText(/"action": "pass"/)).toBeVisible()
  expect(post).toHaveBeenCalledTimes(1)
  expect(post).toHaveBeenCalledWith(
    '/api/user/hooks/test',
    expect.objectContaining({
      script: draft.script,
      mode: 'request',
      model: 'gpt-4o-mini',
    }),
    expect.anything()
  )
})

test('does not parse an unrelated request draft for built-in samples', () => {
  for (const mode of ['redact', 'response'] as const) {
    expect(buildHookTestRequest(draft.script, mode, '{')).toEqual({
      mode,
      script: draft.script,
      body: {},
    })
  }
})

test('checks UTF-8 name bytes and rejects whitespace-only sources', () => {
  const schema = getUserHookSchema(i18n.t, 32768)
  const valid = { ...draft, name: `${'界'.repeat(42)}ab` }
  expect(schema.safeParse(valid).success).toBe(true)
  expect(schema.safeParse({ ...valid, name: `${valid.name}c` }).success).toBe(
    false
  )
  expect(schema.safeParse({ ...valid, script: ' \n ' }).success).toBe(false)
})
