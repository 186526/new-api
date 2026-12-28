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
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, vi } from 'vitest'

import type { ApiKey } from '../../types'

const { createInstance } = await import('i18next')
const { I18nextProvider, initReactI18next } = await import('react-i18next')
const { QueryClient, QueryClientProvider } =
  await import('@tanstack/react-query')
const { api } = await import('@/lib/api')
const { ApiKeysProvider } = await import('../api-keys-provider')
const { ApiKeysMutateDrawer } = await import('../api-keys-mutate-drawer')

const i18n = createInstance()
await i18n.use(initReactI18next).init({
  lng: 'en',
  resources: { en: { translation: {} } },
})

export type ApiMethod = (
  url: string,
  data?: unknown
) => Promise<{ data: unknown }>
type MockableApi = {
  get: ApiMethod
  post: ApiMethod
}
export const apiClient = api as unknown as MockableApi
const originalGet = apiClient.get
const originalPost = apiClient.post

let activeClient: InstanceType<typeof QueryClient> | undefined

export function createDrawerClient() {
  activeClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  return activeClient
}

export function keyDrawer(props: {
  client: InstanceType<typeof QueryClient>
  currentRow?: ApiKey
  open: boolean
  onOpenChange: (open: boolean) => void
}) {
  return (
    <QueryClientProvider client={props.client}>
      <I18nextProvider i18n={i18n}>
        <ApiKeysProvider>
          <ApiKeysMutateDrawer
            open={props.open}
            onOpenChange={props.onOpenChange}
            currentRow={props.currentRow}
          />
        </ApiKeysProvider>
      </I18nextProvider>
    </QueryClientProvider>
  )
}

export function installApiFixtures(
  createdPayloads: Array<Record<string, unknown>>,
  fixtures: { models?: string[]; currentRow?: ApiKey } = {}
): void {
  apiClient.get = async (url) => {
    if (fixtures.currentRow && url === `/api/token/${fixtures.currentRow.id}`) {
      return { data: { success: true, data: fixtures.currentRow } }
    }
    switch (url) {
      case '/api/status':
        return { data: { data: { default_use_auto_group: true } } }
      case '/api/user/models':
        return { data: { success: true, data: fixtures.models ?? [] } }
      case '/api/user/self/groups':
        return {
          data: {
            success: true,
            data: {
              auto: { desc: 'Automatic routing', ratio: 'auto' },
              default: { desc: 'Standard access', ratio: 1 },
              vip: { desc: 'Priority access', ratio: 2 },
            },
          },
        }
      case '/api/token/auto-groups':
        return {
          data: {
            success: true,
            data: { groups: ['vip', 'default'], max_count: 3 },
          },
        }
      case '/api/user/hooks/guardrails':
        return {
          data: {
            success: true,
            data: {
              available: true,
              max_scripts: 10,
              max_script_bytes: 32768,
              timeout_ms: 500,
              allow_model_rewrite: false,
              allow_respond: false,
              allow_routing_hints: false,
              runtime_bundled: true,
            },
          },
        }
      case '/api/user/hooks':
        return {
          data: {
            success: true,
            data: {
              hooks: [
                {
                  id: 4,
                  name: 'Policy guard',
                  description: 'Checks requests',
                  mode: 'gateway',
                  enabled: true,
                  revision: 1,
                  bound_tokens: 0,
                  created_time: 1,
                  updated_time: 1,
                },
                {
                  id: 5,
                  name: 'Redaction rules',
                  description: '',
                  mode: 'redact',
                  enabled: true,
                  revision: 1,
                  bound_tokens: 0,
                  created_time: 1,
                  updated_time: 1,
                },
              ],
            },
          },
        }
      default:
        throw new Error(`Unexpected GET ${url}`)
    }
  }
  apiClient.post = async (url, data) => {
    expect(url).toBe('/api/token/')
    expect(data && typeof data === 'object').toBeTruthy()
    const payload = data as Record<string, unknown>
    createdPayloads.push(payload)
    return {
      data: {
        success: true,
        data: { created: payload.count, redaction_enabled: false },
      },
    }
  }
}

export async function renderKeyDrawer(
  onOpenChange = vi.fn(),
  currentRow?: ApiKey
): Promise<void> {
  const queryClient = createDrawerClient()
  const freshAt = Date.now() + 60_000
  queryClient.setQueryData(
    ['status'],
    { default_use_auto_group: true },
    { updatedAt: freshAt }
  )

  render(
    keyDrawer({ client: queryClient, open: true, onOpenChange, currentRow })
  )
  await waitFor(
    () => {
      const saveButton = findButton('Save changes', false)
      expect(saveButton).toBeEnabled()
    },
    { timeout: 1500 }
  )
}

export function findButton(text: string, required: true): HTMLButtonElement
export function findButton(
  text: string,
  required: false
): HTMLButtonElement | null
export function findButton(
  text: string,
  required = true
): HTMLButtonElement | null {
  const button = screen
    .queryAllByRole<HTMLButtonElement>('button')
    .find((candidate) => candidate.textContent?.includes(text))
  if (required && !button) {
    throw new Error(`Expected button containing "${text}"`)
  }
  return button ?? null
}

export function getControlByLabel(
  labelText: 'Name' | 'Quantity'
): HTMLInputElement
export function getControlByLabel(labelText: 'Group'): HTMLButtonElement
export function getControlByLabel(labelText: 'Auto group order'): HTMLElement
export function getControlByLabel(labelText: string): HTMLElement {
  const label = [...document.querySelectorAll<HTMLLabelElement>('label')].find(
    (candidate) => candidate.textContent?.trim() === labelText
  )
  if (!label) {
    throw new Error(`Expected label "${labelText}"`)
  }

  const control =
    label.control ??
    label
      .closest('[data-slot="form-item"]')
      ?.querySelector<HTMLElement>(
        '[data-slot="form-control"], input, textarea, button[role="combobox"], [role="group"]'
      )
  if (!control) {
    throw new Error(`Expected control for label "${labelText}"`)
  }
  return control
}

export function changeInput(input: HTMLInputElement, value: string): void {
  fireEvent.input(input, { target: { value } })
}

export function selectComboboxOption(
  trigger: HTMLButtonElement,
  optionDescription: string
): void {
  fireEvent.click(trigger)
  const option = [
    ...document.querySelectorAll<HTMLElement>('[data-slot="command-item"]'),
  ].find((candidate) => candidate.textContent?.includes(optionDescription))
  if (!option) {
    throw new Error(`Expected option containing "${optionDescription}"`)
  }
  fireEvent.click(option)
}

afterEach(() => {
  vi.restoreAllMocks()
  apiClient.get = originalGet
  apiClient.post = originalPost
  localStorage.clear()
  activeClient?.clear()
  activeClient = undefined
})
