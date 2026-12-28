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
import { afterEach, it, expect, vi } from 'vitest'

import { hasPermission } from '@/lib/admin-permissions'
import { api } from '@/lib/api'

import { ImportPanel } from '../import-panel'
import { IssuePanel } from '../issue-panel'
import { ReviewPanel } from '../review-panel'

afterEach(() => {
  vi.restoreAllMocks()
})

it('keeps invitation management separate from the user directory', () => {
  const user = { id: 2, username: 'manager', role: 10 }
  expect(hasPermission(user, 'invitation', 'write')).toBe(false)
  expect(
    hasPermission(
      {
        ...user,
        permissions: { admin_permissions: { invitation: { write: true } } },
      },
      'invitation',
      'write'
    )
  ).toBe(true)
})

it('issues a shared link for selected accounts and exposes the one-time export', async () => {
  const user = userEvent.setup()
  vi.spyOn(api, 'get').mockImplementation(async (url) => ({
    data: {
      success: true,
      data:
        url === '/api/pre-registrations'
          ? [
              { user_id: 1, version_id: 5, batch_id: 12 },
              { user_id: 2, version_id: 5, batch_id: 12 },
            ]
          : [],
    },
  }))
  const request = vi.spyOn(api, 'post').mockResolvedValue({
    data: {
      success: true,
      data: { id: 1, secret: 'once', codes: { 1: 'one', 2: 'two' } },
    },
  })
  mount(
    <IssuePanel
      batch={12}
      versions={[
        {
          id: 5,
          template_id: 3,
          final_group: 'default',
          policy: {
            name: 'test',
            description: '',
            note: '',
            quota: 10,
            group: 'default',
            language: '',
            sidebar_modules: '',
            billing_preference: '',
            plan_ids: [],
          },
        },
      ]}
    />
  )
  await user.click(await screen.findByRole('checkbox', { name: 'Select all' }))
  await user.click(screen.getByRole('button', { name: 'Issue links' }))
  expect(
    await screen.findByRole('button', { name: 'Export CSV' })
  ).toBeVisible()
  expect(request.mock.calls[0][1]).toMatchObject({
    user_ids: [1, 2],
    mode: 'code',
  })
  expect(screen.getAllByText(/invite#once/)).toHaveLength(2)
})
function mount(node: React.ReactNode) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  render(<QueryClientProvider client={client}>{node}</QueryClientProvider>)
}
it('shows CSV row errors and prevents creating accounts until a clean preview', async () => {
  const user = userEvent.setup()
  const post = vi.spyOn(api, 'post').mockResolvedValueOnce({
    data: {
      success: true,
      data: {
        count: 2,
        wallet: '20',
        subscriptions: 0,
        final_group: 'default',
        errors: { 2: 'email' },
      },
    },
  })
  mount(<ImportPanel versionId={17} onBatch={() => undefined} />)
  await user.type(
    screen.getByLabelText('CSV'),
    'name,external_id,email,key,display_name,note\nA,001,,012,,'
  )
  await user.click(screen.getByRole('button', { name: 'Preview' }))
  expect(await screen.findByText(/2 · email/)).toBeVisible()
  expect(
    screen.queryByRole('button', { name: 'Create accounts' })
  ).not.toBeInTheDocument()
  expect(post.mock.calls[0][1]).toMatchObject({ version_id: 17, preview: true })
})
it('only submits selected pending users after confirmation', async () => {
  const user = userEvent.setup()
  vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: [
        {
          id: 1,
          user_id: 32,
          ip: '192.0.2.1',
          version_id: 7,
          status: 'pending',
        },
        {
          id: 2,
          user_id: 44,
          ip: '192.0.2.3',
          version_id: 7,
          status: 'approved',
        },
      ],
    },
  })
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ data: { success: true } })
  mount(<ReviewPanel versions={[]} />)
  await user.click(await screen.findByRole('checkbox', { name: /32/ }))
  expect(screen.queryByRole('checkbox', { name: /44/ })).not.toBeInTheDocument()
  await user.click(screen.getByRole('button', { name: 'Approve' }))
  expect(post).not.toHaveBeenCalled()
  await user.click(await screen.findByRole('button', { name: 'Continue' }))
  expect(post.mock.calls[0][1]).toEqual({ ids: [1], approve: true, reason: '' })
})
