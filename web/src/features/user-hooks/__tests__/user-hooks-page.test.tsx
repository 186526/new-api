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
import { cleanup, render, screen } from '@testing-library/react'
import { createInstance } from 'i18next'
import { I18nextProvider, initReactI18next } from 'react-i18next'
import { afterEach, expect, test, vi } from 'vitest'

import en from '@/i18n/locales/en.json'
import { api } from '@/lib/api'

import { UserHooksPage } from '..'

const i18n = createInstance()
await i18n.use(initReactI18next).init({
  lng: 'en',
  resources: { en: { translation: en.translation } },
})

const guardrails = {
  available: true,
  max_scripts: 10,
  max_script_bytes: 32768,
  timeout_ms: 500,
  allow_model_rewrite: false,
  allow_respond: false,
  allow_routing_hints: false,
  runtime_bundled: true,
}

const hook = {
  id: 7,
  name: 'Policy guard',
  description: '',
  mode: 'gateway',
  enabled: true,
  revision: 1,
  bound_tokens: 0,
  created_time: 1,
  updated_time: 1,
}

function renderPage() {
  render(
    <QueryClientProvider
      client={
        new QueryClient({ defaultOptions: { queries: { retry: false } } })
      }
    >
      <I18nextProvider i18n={i18n}>
        <UserHooksPage />
      </I18nextProvider>
    </QueryClientProvider>
  )
}

const originalLocation = window.location

afterEach(() => {
  vi.restoreAllMocks()
  cleanup()
  Object.defineProperty(window, 'location', { value: originalLocation })
})

test('shows the administrator path when User Hook fails to load', async () => {
  vi.spyOn(api, 'get').mockRejectedValue(new Error('offline'))

  renderPage()

  expect(await screen.findByText('User Hook is unavailable')).toBeVisible()
  expect(
    screen.getByText('Console → Admin → Gateway Hook → User Hook')
  ).toBeVisible()
})

test('renders User Hook with the API key entry and the loaded script list', async () => {
  const get = vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/user/hooks/guardrails') {
      return { data: { success: true, data: guardrails } }
    }
    if (url === '/api/user/hooks') {
      return { data: { success: true, data: { hooks: [hook] } } }
    }
    throw new Error(`unexpected request ${url}`)
  })

  renderPage()

  expect(
    await screen.findByRole('heading', { level: 1, name: 'User Hook' })
  ).toBeVisible()
  expect(await screen.findByText('Policy guard')).toBeVisible()
  expect(screen.getByRole('button', { name: 'Go to API Keys' })).toBeVisible()
  expect(
    screen.getByText(
      'After you create a script, bind it to an API key before it takes effect.'
    )
  ).toBeVisible()
  expect(
    get.mock.calls.filter(([url]) => url === '/api/user/hooks/guardrails')
  ).toHaveLength(1)
})

test('shows the empty state and no script requests when User Hook is unavailable', async () => {
  const get = vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/user/hooks/guardrails') {
      return {
        data: { success: true, data: { ...guardrails, available: false } },
      }
    }
    throw new Error(`unexpected request ${url}`)
  })

  renderPage()

  expect(await screen.findByText('User Hook is unavailable')).toBeVisible()
  expect(
    screen.getByText(
      'Ask an administrator to enable user Hook at Console → Admin → Gateway Hook → User Hook.'
    )
  ).toBeVisible()
  expect(
    screen.getByText('Console → Admin → Gateway Hook → User Hook')
  ).toBeVisible()
  expect(
    screen.queryByRole('heading', { name: 'Hook scripts' })
  ).not.toBeInTheDocument()
  expect(
    screen.queryByText(
      'After you create a script, bind it to an API key before it takes effect.'
    )
  ).toBeNull()
  expect(get).toHaveBeenCalledTimes(1)
  expect(get).toHaveBeenCalledWith('/api/user/hooks/guardrails')
})
