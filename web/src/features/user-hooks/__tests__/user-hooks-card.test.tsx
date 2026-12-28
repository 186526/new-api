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

import en from '@/i18n/locales/en.json'
import { api } from '@/lib/api'

import { UserHooksCard } from '..'

const i18n = createInstance()
await i18n.use(initReactI18next).init({
  lng: 'en',
  resources: { en: { translation: en.translation } },
})

const guardrailsValue = {
  available: true,
  max_scripts: 10,
  max_script_bytes: 32768,
  timeout_ms: 500,
  allow_model_rewrite: false,
  allow_respond: false,
  allow_routing_hints: false,
  runtime_bundled: true,
}

function renderCard(guardrails?: typeof guardrailsValue): void {
  render(
    <QueryClientProvider
      client={
        new QueryClient({ defaultOptions: { queries: { retry: false } } })
      }
    >
      <I18nextProvider i18n={i18n}>
        <UserHooksCard guardrails={guardrails} />
        <Toaster />
      </I18nextProvider>
    </QueryClientProvider>
  )
}

afterEach(() => {
  vi.restoreAllMocks()
  cleanup()
})

test('opens and focuses the first draft before saving, then refreshes the list', async () => {
  const user = userEvent.setup()
  const saved = {
    name: 'First',
    id: 1,
    mode: 'gateway',
    enabled: true,
    description: '',
    revision: 1,
    bound_tokens: 0,
    script: 'request.on().addHook(() => ({ action: "pass" }))',
  }
  vi.spyOn(api, 'get')
    .mockResolvedValueOnce({ data: { success: true, data: { hooks: [] } } })
    .mockResolvedValue({ data: { success: true, data: { hooks: [saved] } } })
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ data: { success: true, data: saved } })
  renderCard(guardrailsValue)
  await user.click(await screen.findByRole('button', { name: 'New script' }))
  const name = await screen.findByRole('textbox', { name: 'Name' })
  expect(name).toHaveFocus()
  expect(post).not.toHaveBeenCalled()
  await user.type(name, saved.name)
  await user.click(screen.getByRole('button', { name: 'Save' }))
  expect(await screen.findByText('1 / 10')).toBeVisible()
  expect(post).toHaveBeenCalledTimes(1)
  expect(screen.getByRole('button', { name: /First/ })).toHaveAttribute(
    'aria-pressed',
    'true'
  )
})

test('refreshes toggles, rejects failed deletes and can recreate the last script', async () => {
  const user = userEvent.setup()
  let hook = {
    name: 'First',
    id: 1,
    mode: 'gateway',
    enabled: true,
    description: '',
    revision: 1,
    bound_tokens: 0,
    script: 'export default {}',
  }
  let deleted = false
  vi.spyOn(api, 'get').mockImplementation(async (url) => ({
    data: {
      success: true,
      data: url === '/api/user/hooks' ? { hooks: deleted ? [] : [hook] } : hook,
    },
  }))
  vi.spyOn(api, 'put').mockImplementation(async () => {
    hook = { ...hook, enabled: false, revision: 2 }
    return { data: { success: true, data: hook } }
  })
  vi.spyOn(api, 'delete')
    .mockResolvedValueOnce({
      data: { success: false, message: 'Write failed' },
    })
    .mockImplementation(async () => {
      deleted = true
      return { data: { success: true } }
    })
  renderCard(guardrailsValue)
  await user.click(await screen.findByRole('switch', { name: 'Enable First' }))
  await waitFor(() =>
    expect(
      screen.getByRole('switch', { name: 'Enable First' })
    ).not.toBeChecked()
  )
  await user.click(screen.getByRole('button', { name: /First/ }))
  async function confirmDelete() {
    await user.click(screen.getByRole('button', { name: 'Delete' }))
    await user.click(
      within(await screen.findByRole('alertdialog')).getByRole('button', {
        name: 'Delete',
      })
    )
    await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
  }
  await confirmDelete()
  expect(screen.getByRole('textbox', { name: 'Name' })).toHaveValue('First')
  await confirmDelete()
  await waitFor(() => expect(screen.queryByText('First')).toBeNull())
  await user.click(screen.getByRole('button', { name: 'New script' }))
  expect(await screen.findByRole('textbox', { name: 'Name' })).toHaveFocus()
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
      return { data: { success: true, data: guardrailsValue } }
    }
    if (url === '/api/user/hooks') {
      return { data: { success: true, data: { hooks } } }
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
  const editor = await screen.findByRole('textbox', { name: 'Request script' })
  expect(editor).toHaveValue('export default {}')
  expect(editor.closest('[data-slot="card"]')).toHaveAttribute(
    'data-card-hover',
    'false'
  )
  expect(screen.getByText('1 / 10')).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'New script' }))
  await waitFor(() => {
    const nameInputs = screen.getAllByRole('textbox', { name: 'Name' })
    expect(nameInputs[0]).toHaveValue('')
  })
  await user.type(screen.getByRole('textbox', { name: 'Name' }), 'New guard')
  await user.click(screen.getAllByRole('button', { name: 'Save' })[0])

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
      data: { ...guardrailsValue, available: false },
    },
  })

  renderCard()

  await waitFor(() => expect(get).toHaveBeenCalled())
  expect(
    screen.queryByRole('heading', { name: 'Hook scripts' })
  ).not.toBeInTheDocument()
  expect(get).toHaveBeenCalledTimes(1)
})

test('opens the API key page from the empty script list', async () => {
  const user = userEvent.setup()
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/user/hooks') {
      return { data: { success: true, data: { hooks: [] } } }
    }
    throw new Error(`unexpected request ${url}`)
  })
  const assign = vi.fn()
  Object.defineProperty(window, 'location', {
    configurable: true,
    value: { ...window.location, assign },
  })

  renderCard(guardrailsValue)

  await user.click(
    await screen.findByRole('button', { name: 'Go to API Keys' })
  )
  expect(assign).toHaveBeenCalledWith('/keys')
})

test('uses the guardrails passed by the page without fetching them twice', async () => {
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
  const get = vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/user/hooks') {
      return { data: { success: true, data: { hooks: [hook] } } }
    }
    throw new Error(`unexpected request ${url}`)
  })

  renderCard(guardrailsValue)

  expect(await screen.findByText('Policy guard')).toBeVisible()
  expect(get).toHaveBeenCalledTimes(1)
  expect(get).toHaveBeenCalledWith('/api/user/hooks')
})

test('shows the editor for a new draft when scripts exist', async () => {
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
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/user/hooks') {
      return { data: { success: true, data: { hooks: [hook] } } }
    }
    return { data: { success: true, data: hook } }
  })

  renderCard(guardrailsValue)

  expect(await screen.findByText('Policy guard')).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'New script' }))
  expect(await screen.findByRole('textbox', { name: 'Name' })).toHaveValue('')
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
      return { data: { success: true, data: guardrailsValue } }
    }
    if (url === '/api/user/hooks') {
      return { data: { success: true, data: { hooks: [hook] } } }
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
  await user.click(screen.getByRole('button', { name: 'Save' }))

  await waitFor(() =>
    expect(put).toHaveBeenCalledWith(
      '/api/user/hooks/7',
      expect.objectContaining({ revision: 4 }),
      expect.anything()
    )
  )
})
