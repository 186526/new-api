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
  cleanup,
  fireEvent,
  render,
  screen,
  within,
  waitFor,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createInstance } from 'i18next'
import { I18nextProvider, initReactI18next } from 'react-i18next'
import { Toaster } from 'sonner'
import { afterEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'

import { UserHooksCard } from '..'

const i18n = createInstance()
await i18n.use(initReactI18next).init({
  lng: 'en',
  resources: { en: { translation: {} } },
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

function renderCard(): void {
  render(
    <QueryClientProvider
      client={
        new QueryClient({ defaultOptions: { queries: { retry: false } } })
      }
    >
      <I18nextProvider i18n={i18n}>
        <UserHooksCard />
        <Toaster />
      </I18nextProvider>
    </QueryClientProvider>
  )
}

afterEach(() => {
  vi.restoreAllMocks()
  cleanup()
})

test('creates a script from the visible form and updates the list', async () => {
  const user = userEvent.setup()
  const hooks = [
    {
      id: 7,
      name: 'Policy guard',
      description: 'Checks incoming requests',
      mode: 'gateway',
      enabled: true,
      revision: 1,
      bound_tokens: 2,
      created_time: 1,
      updated_time: 1,
    },
  ]
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/user/hooks/guardrails') {
      return { data: { success: true, data: guardrails } }
    }
    if (url === '/api/user/hooks') {
      return { data: { success: true, data: { hooks } } }
    }
    if (url === '/api/user/hooks/types') {
      return { data: 'declare function hook(input: unknown): unknown' }
    }
    if (url === '/api/user/hooks/7') {
      return {
        data: {
          success: true,
          data: { ...hooks[0], script: 'export default {}' },
        },
      }
    }
    return {
      data: {
        success: true,
        data: { ...hooks[0], script: 'export default {}' },
      },
    }
  })
  const post = vi.spyOn(api, 'post').mockImplementation(async (_url, body) => {
    const request = body as Record<string, unknown>
    hooks.push({
      ...hooks[0],
      id: 8,
      name: String(request.name),
      description: String(request.description),
      bound_tokens: 0,
    })
    return {
      data: { success: true, data: { ...hooks[1], script: request.script } },
    }
  })

  renderCard()

  expect(await screen.findAllByText('Policy guard')).not.toHaveLength(0)
  await user.click(screen.getByRole('button', { name: /Policy guard/ }))
  expect(
    await screen.findByRole('textbox', { name: 'Request script' })
  ).toHaveValue('export default {}')
  expect(screen.getByText('1 / 10')).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'New script' }))
  await waitFor(() => {
    const nameInputs = screen.getAllByRole('textbox', { name: 'Name' })
    expect(nameInputs[0]).toHaveValue('')
  })
  await user.type(screen.getByRole('textbox', { name: 'Name' }), 'New guard')
  await user.click(screen.getByRole('button', { name: 'Save script' }))

  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/user/hooks',
      expect.objectContaining({ name: 'New guard', mode: 'gateway' }),
      expect.anything()
    )
  )
  await waitFor(() => expect(screen.getByText('2 / 10')).toBeVisible())
  expect(screen.getAllByText('New guard').length).toBeGreaterThan(0)
})

test('does not render or request scripts when guardrails are unavailable', async () => {
  const get = vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: { ...guardrails, available: false },
    },
  })

  renderCard()

  await waitFor(() => expect(get).toHaveBeenCalled())
  expect(
    screen.queryByRole('heading', { name: 'Hook scripts' })
  ).not.toBeInTheDocument()
  expect(get).toHaveBeenCalledTimes(1)
})

test('filters scripts by name and distinguishes no matches from an empty list', async () => {
  const user = userEvent.setup()
  const hook = {
    id: 7,
    name: 'Policy guard',
    description: 'Checks incoming requests',
    mode: 'gateway',
    enabled: true,
    revision: 1,
    bound_tokens: 0,
    created_time: 1,
    updated_time: 1,
  }
  const hooks = [hook]
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/user/hooks/guardrails') {
      return { data: { success: true, data: guardrails } }
    }
    if (url === '/api/user/hooks') {
      return { data: { success: true, data: { hooks } } }
    }
    if (url === '/api/user/hooks/types') {
      return { data: 'declare function requestHook(input: unknown): unknown' }
    }
    return { data: { success: true, data: hook } }
  })

  const view = render(
    <QueryClientProvider
      client={
        new QueryClient({ defaultOptions: { queries: { retry: false } } })
      }
    >
      <I18nextProvider i18n={i18n}>
        <UserHooksCard />
      </I18nextProvider>
    </QueryClientProvider>
  )
  await screen.findByText('Policy guard')
  const list = within(screen.getByRole('list', { name: 'Script list' }))
  const search = screen.getByRole('searchbox', { name: 'Search by name' })
  await user.type(search, 'missing')
  expect(await screen.findByText('No scripts match')).toBeVisible()
  expect(list.queryByText('Policy guard')).not.toBeInTheDocument()

  hooks.length = 0
  view.unmount()
  renderCard()
  expect(await screen.findByText('No scripts')).toBeVisible()
  expect(screen.queryByText('No scripts match')).not.toBeInTheDocument()
})

test('updates an edited script with its loaded revision', async () => {
  const user = userEvent.setup()
  const hook = {
    id: 7,
    name: 'Policy guard',
    description: 'Checks incoming requests',
    mode: 'gateway',
    enabled: true,
    revision: 4,
    bound_tokens: 0,
    created_time: 1,
    updated_time: 1,
    script: 'function requestHook(input) { return { action: "pass" } }',
  }
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/user/hooks/guardrails') {
      return { data: { success: true, data: guardrails } }
    }
    if (url === '/api/user/hooks') {
      return { data: { success: true, data: { hooks: [hook] } } }
    }
    if (url === '/api/user/hooks/types') {
      return { data: 'declare function requestHook(input: unknown): unknown' }
    }
    return { data: { success: true, data: hook } }
  })
  const put = vi.spyOn(api, 'put').mockResolvedValue({
    data: {
      success: true,
      data: {
        ...hook,
        revision: 5,
        script: 'function requestHook(input) { return { action: "rewrite" } }',
      },
    },
  })

  renderCard()
  await user.click(await screen.findByRole('button', { name: /Policy guard/ }))
  const editor = await screen.findByRole('textbox', { name: 'Request script' })
  fireEvent.change(editor, {
    target: {
      value: 'function requestHook(input) { return { action: "rewrite" } }',
    },
  })
  await user.click(screen.getByRole('button', { name: 'Save script' }))

  await waitFor(() =>
    expect(put).toHaveBeenCalledWith(
      '/api/user/hooks/7',
      expect.objectContaining({ revision: 4 }),
      expect.anything()
    )
  )
})
