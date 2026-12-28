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
// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { StrictMode } from 'react'
import { afterEach, beforeEach, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { PlaygroundSystemOne } from '../playground-systemone'

export const fetchRequest = vi.fn<typeof fetch>()
const initialAuth = useAuthStore.getState().auth

function signedIn() {
  useAuthStore.setState({
    auth: {
      ...initialAuth,
      accessToken: 'session-token',
      accessExpiresAt: Math.floor(Date.now() / 1000) + 3600,
    },
  })
}

function groupsResponse(groups: string[]) {
  return {
    data: {
      success: true,
      data: Object.fromEntries(
        groups.map((group) => [group, { desc: group, ratio: 1 }])
      ),
    },
  }
}

function modelList(...names: string[]): Response {
  return Response.json({
    models: names.map((name) => ({ name, description: '', release_date: '' })),
  })
}

export function submissions() {
  return fetchRequest.mock.calls.filter(
    ([url]) => url === '/pg/systemone/v1/systemone'
  )
}

export function lastBody(): FormData | string {
  const call = submissions().at(-1)
  const body = call?.[1]?.body
  if (typeof body === 'string' || body instanceof FormData) return body
  throw new Error('The request carried no body')
}

export function show(options: { strict?: boolean } = {}) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, gcTime: 0 } },
  })
  const tree = (
    <QueryClientProvider client={client}>
      <PlaygroundSystemOne userId={7} group='trial' />
    </QueryClientProvider>
  )
  render(options.strict ? <StrictMode>{tree}</StrictMode> : tree)
  return userEvent.setup()
}

export async function ready() {
  return screen.findByRole('option', { name: 'jev-stable' })
}

export function runButton(): HTMLElement {
  return screen.getByRole('button', { name: 'Run' })
}

beforeEach(() => {
  signedIn()
  vi.spyOn(api, 'get').mockResolvedValue(groupsResponse(['trial', 'standard']))
  fetchRequest.mockResolvedValue(modelList('jev-stable', 'jev-preview'))
  vi.stubGlobal('fetch', fetchRequest)
  vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:preview')
  vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => undefined)
})

afterEach(() => {
  cleanup()
  useAuthStore.setState({ auth: initialAuth })
  fetchRequest.mockReset()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})
