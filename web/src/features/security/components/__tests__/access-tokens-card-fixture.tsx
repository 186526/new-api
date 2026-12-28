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
import type userEvent from '@testing-library/user-event'
import { Toaster, toast } from 'sonner'
import { afterEach, beforeEach, vi } from 'vitest'

import { api, type ApiRequestConfig } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import type {
  AccessTokenCatalog,
  AccessTokenItem,
  AccessTokenList,
} from '../../api'
import { AccessTokensCard } from '../access-tokens-card'

export const NOW = Math.floor(Date.now() / 1000)

export const catalog: AccessTokenCatalog = {
  groups: [
    {
      group: 'personal',
      resources: [
        {
          resource: 'tokens',
          label_key: 'API keys',
          actions: [
            {
              action: 'read',
              label_key: 'View',
              description_key: 'View API keys',
            },
            {
              action: 'write',
              label_key: 'Edit',
              description_key: 'Edit API keys',
            },
          ],
        },
      ],
    },
  ],
  max_tokens: 20,
  default_expiry_days: 30,
}

export function tokenItem(
  overrides: Partial<AccessTokenItem>
): AccessTokenItem {
  return {
    id: 1,
    name: 'deploy script',
    token_ref: 'a'.repeat(64),
    token_hint: 'Ab12',
    scopes: ['tokens:read'],
    expires_at: NOW + 30 * 24 * 60 * 60,
    last_used_at: 0,
    last_used_ip: '',
    created_at: NOW - 60,
    ...overrides,
  }
}

export let tokenServer: {
  list: AccessTokenList
  listFailure: Error | null
  catalogGate: Promise<void>
}

let proofCount: number

function passwordProof(scope: string) {
  proofCount += 1
  return {
    data: {
      success: true,
      data: {
        proof_token: `one-use-proof-${proofCount}`,
        scope,
        method: 'password',
        expires_at: Math.floor(Date.now() / 1000) + 60,
      },
    },
  }
}

export async function verifyPassword(user: ReturnType<typeof userEvent.setup>) {
  await user.type(
    await screen.findByLabelText('Password', { selector: 'input' }),
    'current-password'
  )
  await user.click(screen.getByRole('button', { name: 'Verify' }))
}

export function verifyCalls() {
  return vi
    .mocked(api.post)
    .mock.calls.filter(([url]) => url === '/api/verify')
    .map(([, data]) => data)
}

beforeEach(() => {
  proofCount = 0
  useAuthStore.getState().auth.setUser({ id: 1, username: 'admin', role: 100 })
  vi.stubGlobal('localStorage', {
    getItem: () => null,
    setItem: () => undefined,
    removeItem: () => undefined,
  })
  tokenServer = {
    list: { items: [], legacy: null },
    listFailure: null,
    catalogGate: Promise.resolve(),
  }
  vi.spyOn(api, 'get').mockImplementation(
    async (url, config?: ApiRequestConfig) => {
      if (url === '/api/audit/self') {
        return { data: { success: true, data: { items: [], total: 0 } } }
      }
      if (url === '/api/verify/methods') {
        return {
          data: {
            success: true,
            data: {
              scope: config?.params?.scope,
              methods: [{ method: 'password', available: true }],
              oauth_providers: [],
              password_encryption_enabled: false,
            },
          },
        }
      }
      if (url === '/api/user/access_tokens/catalog') {
        await tokenServer.catalogGate
        return { data: { success: true, data: catalog } }
      }
      if (url === '/api/user/access_tokens') {
        if (tokenServer.listFailure) throw tokenServer.listFailure
        return { data: { success: true, data: tokenServer.list } }
      }
      throw new Error(`Unexpected GET ${url}`)
    }
  )
  vi.spyOn(api, 'post').mockImplementation(async (url, data) => {
    if (url === '/api/verify') {
      return passwordProof((data as { scope: string }).scope)
    }
    throw new Error(`Unexpected POST ${url}`)
  })
  vi.spyOn(api, 'delete').mockResolvedValue({
    data: { success: true, data: null },
  })
})
afterEach(() => {
  cleanup()
  useAuthStore.getState().auth.reset()
  toast.dismiss()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})
export function renderCard() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  render(
    <QueryClientProvider client={client}>
      <AccessTokensCard />
      <Toaster />
    </QueryClientProvider>
  )
  return client
}
