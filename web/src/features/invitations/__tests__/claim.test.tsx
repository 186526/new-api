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
import userEvent from '@testing-library/user-event'
import { StrictMode } from 'react'
import { afterEach, expect, it, vi } from 'vitest'

import { InvitePage } from '../invite-page'

vi.mock('@/features/auth/auth-layout', () => ({
  AuthLayout: ({ children }: { children: React.ReactNode }) => children,
}))
vi.mock('@/hooks/use-status', () => ({
  useStatus: () => ({
    status: { user_agreement_enabled: true, privacy_policy_enabled: true },
  }),
}))
afterEach(() => {
  vi.unstubAllGlobals()
  history.replaceState(null, '', '/')
})

function mount(mode: string) {
  window.history.replaceState(null, '', '/invite#test-secret')
  const request = vi.fn(async (path: string, init: RequestInit) => {
    expect(window.location.hash).toBe('')
    expect(init.credentials).toBe('omit')
    const responses: Record<string, unknown> = {
      '/api/invite/resolve': {
        ticket: 'resolved',
        mode,
        email_required: mode === 'email',
        approval: true,
      },
      '/api/invite/verify': { ticket: 'verified' },
      '/api/invite/claim': { status: 'pending', receipt: 'sample-receipt' },
      '/api/invite/status': { status: 'rejected', reason: 'apply again' },
    }
    return Response.json({ success: true, data: responses[path] })
  })
  vi.stubGlobal('fetch', request)
  const client = new QueryClient()
  render(
    <StrictMode>
      <QueryClientProvider client={client}>
        <InvitePage />
      </QueryClientProvider>
    </StrictMode>
  )
  return request
}

it('clears the link before resolving once, skips the personal key and queries a pending application', async () => {
  const user = userEvent.setup()
  const request = mount('single')
  await user.type(await screen.findByLabelText('Username'), 'student')
  expect(screen.queryByLabelText('Claim code')).not.toBeInTheDocument()
  await user.type(screen.getByLabelText('Password'), 'my test password')
  const submit = screen.getByRole('button', { name: 'Apply' })
  expect(submit).toBeDisabled()
  expect(screen.getByRole('checkbox')).toHaveAccessibleName(
    'I have read and agree to the User Agreement and Privacy Policy.'
  )
  await user.click(screen.getByRole('checkbox'))
  await user.click(submit)
  expect(await screen.findByDisplayValue('sample-receipt')).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'Check status' }))
  expect(await screen.findByText('apply again')).toBeVisible()
  expect(request.mock.calls.map(([url]) => url)).toEqual([
    '/api/invite/resolve',
    '/api/invite/verify',
    '/api/invite/claim',
    '/api/invite/status',
  ])
  expect(JSON.parse(String(request.mock.calls[2][1].body))).toMatchObject({
    ticket: 'verified',
    agreed: true,
  })
})

it('preserves leading zeroes in shared keys', async () => {
  const user = userEvent.setup()
  const request = mount('key')
  await user.type(await screen.findByLabelText('Verification key'), '001A')
  await user.click(screen.getByRole('button', { name: 'Verify' }))
  expect(await screen.findByLabelText('Username')).toBeVisible()
  expect(JSON.parse(String(request.mock.calls[1][1].body)).key).toBe('001A')
})
