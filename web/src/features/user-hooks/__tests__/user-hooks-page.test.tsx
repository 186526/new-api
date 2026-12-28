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
import {
  createMemoryHistory,
  createRootRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import { cleanup, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createInstance } from 'i18next'
import { I18nextProvider, initReactI18next } from 'react-i18next'
import { afterEach, expect, test, vi } from 'vitest'

import en from '@/i18n/locales/en.json'
import { api } from '@/lib/api'
import { createAppQueryClient } from '@/lib/query-client'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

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

async function renderPage(
  role: number = ROLE.USER,
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
) {
  useAuthStore.getState().auth.setUser({ id: 1, username: 'tester', role })
  const router = createRouter({
    routeTree: createRootRoute({ component: UserHooksPage }),
    history: createMemoryHistory({ initialEntries: ['/'] }),
  })
  await router.load()
  render(
    <QueryClientProvider client={client}>
      <I18nextProvider i18n={i18n}>
        <RouterProvider router={router} />
      </I18nextProvider>
    </QueryClientProvider>
  )
}

afterEach(() => {
  vi.restoreAllMocks()
  cleanup()
  useAuthStore.setState(useAuthStore.getInitialState(), true)
})

test('retries a failed settings request without suggesting an access issue', async () => {
  vi.spyOn(api, 'get')
    .mockRejectedValueOnce(new Error('offline'))
    .mockResolvedValueOnce({ data: { success: true, data: guardrails } })
    .mockResolvedValueOnce({ data: { success: true, data: { hooks: [hook] } } })

  await renderPage(ROLE.SUPER_ADMIN)

  expect(await screen.findByText('Failed to load settings')).toBeVisible()
  expect(screen.queryByText('User Hook is unavailable')).toBeNull()
  expect(screen.queryByRole('link', { name: 'Go to settings' })).toBeNull()
  await userEvent.click(screen.getByRole('button', { name: 'Retry' }))
  expect(await screen.findByText('Policy guard')).toBeVisible()
  expect(screen.queryByText('Failed to load settings')).toBeNull()
})

test('keeps HTTP 500 errors on the page for manual retry', async () => {
  const redirect = vi.fn()
  const client = createAppQueryClient(redirect)
  client.setDefaultOptions({ queries: { retry: 1, retryDelay: 0 } })
  const get = vi
    .spyOn(api, 'get')
    .mockRejectedValue({ response: { status: 500 } })

  await renderPage(ROLE.USER, client)

  expect(await screen.findByText('Failed to load settings')).toBeVisible()
  expect(redirect).not.toHaveBeenCalled()
  expect(get).toHaveBeenCalledTimes(1)
})

test.each([{ success: false }, { success: true }])(
  'shows a load error for a response without settings (%j)',
  async (data) => {
    const get = vi.spyOn(api, 'get').mockResolvedValue({ data })

    await renderPage()

    expect(await screen.findByText('Failed to load settings')).toBeVisible()
    expect(screen.getByRole('button', { name: 'Retry' })).toBeVisible()
    expect(get).toHaveBeenCalledTimes(1)
  }
)

test('reuses the guardrails and scripts cached by the API key editor', async () => {
  const client = createAppQueryClient()
  client.setQueryData(['user-hook-guardrails'], guardrails)
  client.setQueryData(['user-hooks'], { hooks: [hook] })
  const get = vi.spyOn(api, 'get')

  await renderPage(ROLE.USER, client)

  expect(await screen.findByText('Policy guard')).toBeVisible()
  expect(get).not.toHaveBeenCalled()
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

  await renderPage()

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

test.each([
  { enabled: false, title: 'User Hook is disabled', role: ROLE.ADMIN },
  {
    enabled: true,
    title: 'User Hook is unavailable for your group',
    role: ROLE.USER,
  },
  { enabled: undefined, title: 'User Hook is unavailable', role: ROLE.USER },
])(
  'explains unavailable access without fetching scripts: $title',
  async ({ enabled, title, role }) => {
    const get = vi.spyOn(api, 'get').mockResolvedValue({
      data: {
        success: true,
        data: { ...guardrails, available: false, enabled },
      },
    })

    await renderPage(role)

    expect(await screen.findByText(title)).toBeVisible()
    expect(
      screen.getByText('Contact a super administrator for access.')
    ).toBeVisible()
    expect(screen.queryByRole('link', { name: 'Go to settings' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Retry' })).toBeNull()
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
  }
)

test('links super administrators directly to the User Hook settings', async () => {
  vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: { ...guardrails, available: false, enabled: false },
    },
  })

  await renderPage(ROLE.SUPER_ADMIN)

  expect(
    await screen.findByRole('link', { name: 'Go to settings' })
  ).toHaveAttribute('href', '/system-settings/hooks/user-hooks')
  expect(
    screen.queryByText('Contact a super administrator for access.')
  ).toBeNull()
})
