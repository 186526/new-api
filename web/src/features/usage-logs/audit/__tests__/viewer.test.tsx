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
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { AxiosError, type AxiosResponse } from 'axios'
import { expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { AuditLogs } from '..'
import { AuditLogViewer } from '../components/audit-log-viewer'
import { renderViewer } from './viewer-fixture'

it('filters own access history by result, generation and time and resets pagination', async () => {
  const get = vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, data: { items: [], total: 45 } },
  })
  renderViewer()
  const user = userEvent.setup()
  await waitFor(() =>
    expect(
      screen.getByRole('button', { name: 'Go to next page' })
    ).toBeEnabled()
  )
  await user.click(screen.getByRole('button', { name: 'Go to next page' }))
  await waitFor(() =>
    expect(get).toHaveBeenLastCalledWith('/api/audit/self', {
      params: expect.objectContaining({ p: 2, category: 'access_token' }),
    })
  )
  await user.click(screen.getByRole('combobox', { name: 'Result' }))
  await user.click(await screen.findByRole('option', { name: 'Failed' }))
  await user.click(screen.getByRole('combobox', { name: 'Token scope' }))
  await user.click(
    await screen.findByRole('option', { name: 'Historical tokens' })
  )
  await user.click(screen.getByRole('button', { name: 'Date Range' }))
  fireEvent.change(screen.getByLabelText('Start Time'), {
    target: { value: '2026-09-01T12:00' },
  })
  await user.click(screen.getByRole('button', { name: 'Confirm' }))
  await waitFor(() =>
    expect(get).toHaveBeenLastCalledWith('/api/audit/self', {
      params: expect.objectContaining({
        p: 1,
        success: 'false',
        exclude_token_ref: 'a'.repeat(64),
        start_timestamp: expect.any(Number),
      }),
    })
  )
  await user.click(screen.getByRole('combobox', { name: 'Token scope' }))
  await user.click(await screen.findByRole('option', { name: 'Current token' }))
  await waitFor(() =>
    expect(get).toHaveBeenLastCalledWith('/api/audit/self', {
      params: expect.objectContaining({ token_ref: 'a'.repeat(64) }),
    })
  )
  expect(screen.queryByLabelText('Username')).not.toBeInTheDocument()
  expect(screen.getByRole('table').style.minWidth).toMatch(/max\(100%, \d+px\)/)
})

it('opens on the current token when asked and resets back to it', async () => {
  const get = vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, data: { items: [], total: 0 } },
  })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  render(
    <QueryClientProvider client={client}>
      <AuditLogViewer
        scope='self'
        accessOnly
        currentTokenRef={'a'.repeat(64)}
        defaultTokenScope='current'
      />
    </QueryClientProvider>
  )
  const user = userEvent.setup()
  await waitFor(() => expect(get).toHaveBeenCalled())
  expect(get.mock.calls[0]).toEqual([
    '/api/audit/self',
    {
      params: expect.objectContaining({
        category: 'access_token',
        token_ref: 'a'.repeat(64),
      }),
    },
  ])
  const reset = screen.getByRole('button', { name: 'Reset' })
  expect(reset).toBeDisabled()
  await user.click(screen.getByRole('combobox', { name: 'Token scope' }))
  await user.click(await screen.findByRole('option', { name: 'All tokens' }))
  await waitFor(() =>
    expect(get.mock.lastCall?.[1]?.params).not.toHaveProperty('token_ref')
  )
  await user.click(screen.getByRole('combobox', { name: 'Result' }))
  await user.click(await screen.findByRole('option', { name: 'Failed' }))
  await waitFor(() =>
    expect(get).toHaveBeenLastCalledWith('/api/audit/self', {
      params: expect.objectContaining({ success: 'false' }),
    })
  )
  await user.click(reset)
  await waitFor(() =>
    expect(get).toHaveBeenLastCalledWith('/api/audit/self', {
      params: expect.objectContaining({ token_ref: 'a'.repeat(64) }),
    })
  )
  expect(get.mock.lastCall?.[1]?.params).not.toHaveProperty('success')
  expect(screen.getByRole('combobox', { name: 'Token scope' })).toHaveValue(
    'Current token'
  )
  expect(reset).toBeDisabled()
})

it('a failed history query exposes retry and no empty history claim', async () => {
  vi.spyOn(api, 'get')
    .mockRejectedValueOnce(new Error('offline'))
    .mockResolvedValue({
      data: { success: true, data: { items: [], total: 0 } },
    })
  renderViewer()
  expect(await screen.findByRole('alert')).toHaveTextContent(
    'Failed to load audit records'
  )
  expect(screen.queryByText('No records')).not.toBeInTheDocument()
  await userEvent.click(screen.getByRole('button', { name: 'Retry' }))
  expect(await screen.findByText('No records')).toBeVisible()
})

it('administrator scope uses the admin endpoint and exposes the username filter', async () => {
  const get = vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, data: { items: [], total: 0 } },
  })
  renderViewer('all')
  await userEvent.click(screen.getByRole('button', { name: 'Expand' }))
  fireEvent.change(screen.getByLabelText('Username'), {
    target: { value: 'alice' },
  })
  await waitFor(() =>
    expect(get).toHaveBeenLastCalledWith('/api/audit', {
      params: expect.objectContaining({ username: 'alice' }),
    })
  )
})

it('changing rows per page resets pagination and sends the selected page size', async () => {
  const get = vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, data: { items: [], total: 80 } },
  })
  renderViewer()
  const user = userEvent.setup()
  await waitFor(() =>
    expect(
      screen.getByRole('button', { name: 'Go to next page' })
    ).toBeEnabled()
  )
  await user.click(screen.getByRole('button', { name: 'Go to next page' }))
  await waitFor(() =>
    expect(get).toHaveBeenLastCalledWith('/api/audit/self', {
      params: expect.objectContaining({ p: 2 }),
    })
  )
  await user.click(screen.getByRole('combobox', { name: '' }))
  await user.click(await screen.findByRole('option', { name: '50' }))
  await waitFor(() =>
    expect(get).toHaveBeenLastCalledWith('/api/audit/self', {
      params: expect.objectContaining({ p: 1, page_size: 50 }),
    })
  )
})

it.each([10, 100])(
  'role %i defaults to all audit records and can switch both ways',
  async (role) => {
    useAuthStore.getState().auth.setUser({
      id: 1,
      username: 'admin',
      role,
      permissions: { admin_permissions: { audit: { read: role === 10 } } },
    })
    const get = vi.spyOn(api, 'get').mockResolvedValue({
      data: { success: true, data: { items: [], total: 0 } },
    })
    const client = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    })
    render(
      <QueryClientProvider client={client}>
        <AuditLogs />
      </QueryClientProvider>
    )
    expect(screen.getByRole('tab', { name: 'All' })).toHaveAttribute(
      'aria-selected',
      'true'
    )
    await waitFor(() =>
      expect(get).toHaveBeenCalledWith('/api/audit', expect.anything())
    )
    expect(get).not.toHaveBeenCalledWith('/api/audit/self', expect.anything())
    await userEvent.click(screen.getByRole('tab', { name: 'Only Mine' }))
    await waitFor(() =>
      expect(get).toHaveBeenLastCalledWith('/api/audit/self', expect.anything())
    )
    expect(screen.getByRole('tab', { name: 'Only Mine' })).toHaveAttribute(
      'aria-selected',
      'true'
    )
    await userEvent.click(screen.getByRole('tab', { name: 'All' }))
    await waitFor(() =>
      expect(get).toHaveBeenLastCalledWith('/api/audit', expect.anything())
    )
    expect(screen.getByRole('tab', { name: 'All' })).toHaveAttribute(
      'aria-selected',
      'true'
    )
  }
)

it.each([1, 10])(
  'role %i without an audit grant queries only its own records without scope tabs',
  async (role) => {
    useAuthStore.getState().auth.setUser({ id: 2, username: 'alice', role })
    const get = vi.spyOn(api, 'get').mockResolvedValue({
      data: { success: true, data: { items: [], total: 0 } },
    })
    const client = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    })
    render(
      <QueryClientProvider client={client}>
        <AuditLogs />
      </QueryClientProvider>
    )
    await waitFor(() =>
      expect(get).toHaveBeenCalledWith('/api/audit/self', expect.anything())
    )
    expect(get).not.toHaveBeenCalledWith('/api/audit', expect.anything())
    expect(
      screen.queryByRole('tablist', { name: 'View scope' })
    ).not.toBeInTheDocument()
    expect(screen.queryByRole('tab', { name: 'All' })).not.toBeInTheDocument()
  }
)

it('clears global records and open details on revocation, falls back to self, and refreshes permissions', async () => {
  const admin = {
    id: 1,
    username: 'admin',
    role: 10,
    permissions: { admin_permissions: { audit: { read: true } } },
  }
  useAuthStore.getState().auth.setUser(admin)
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  const forbidden = new AxiosError(
    'Forbidden',
    'ERR_BAD_REQUEST',
    undefined,
    undefined,
    { status: 403 } as AxiosResponse
  )
  let revoked = false
  const get = vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/user/self') {
      return {
        data: {
          success: true,
          data: {
            ...admin,
            permissions: { admin_permissions: { audit: { read: false } } },
          },
        },
      }
    }
    if (url === '/api/audit' && revoked) throw forbidden
    return {
      data: {
        success: true,
        data: {
          total: url === '/api/audit' ? 1 : 0,
          items:
            url === '/api/audit'
              ? [
                  {
                    event_id: 'private-event',
                    user_id: 2,
                    username: 'other-account',
                    actor_role: 10,
                    created_at: 1788600600,
                    category: 'operation',
                    action: 'channel.update',
                    content: 'Private operation',
                    other: {},
                    request_id: 'private-request',
                    token_ref: '',
                    user_agent: '',
                    method: 'PUT',
                    route: '/api/channel/',
                    ip: '',
                    status: 200,
                    success: true,
                  },
                ]
              : [],
        },
      },
    }
  })
  client.setQueryData(['audit', 99, 'all'], { items: ['separate-session'] })
  render(
    <QueryClientProvider client={client}>
      <AuditLogs />
    </QueryClientProvider>
  )
  await screen.findByText('other-account')
  await userEvent.click(screen.getByRole('button', { name: 'Details' }))
  expect(
    await screen.findByRole('dialog', { name: 'Log Details' })
  ).toBeVisible()
  revoked = true
  await client.invalidateQueries({ queryKey: ['audit', 1, 'all'] })
  await waitFor(() =>
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  )
  await waitFor(() =>
    expect(get).toHaveBeenCalledWith('/api/audit/self', expect.anything())
  )
  await waitFor(() => expect(get).toHaveBeenCalledWith('/api/user/self'))
  expect(screen.queryByText('other-account')).not.toBeInTheDocument()
  expect(screen.queryByRole('tab', { name: 'All' })).not.toBeInTheDocument()
  expect(client.getQueriesData({ queryKey: ['audit', 1, 'all'] })).toHaveLength(
    0
  )
  expect(client.getQueryData(['audit', 99, 'all'])).toEqual({
    items: ['separate-session'],
  })
  expect(
    useAuthStore.getState().auth.user?.permissions?.admin_permissions?.audit
      .read
  ).toBe(false)
})

it('mobile access history keeps pagination visible and puts result filters in a drawer', async () => {
  const pointerCapture = Object.getOwnPropertyDescriptor(
    HTMLElement.prototype,
    'setPointerCapture'
  )
  // JSDOM does not implement the pointer-capture API used by the mobile drawer.
  Object.defineProperty(HTMLElement.prototype, 'setPointerCapture', {
    configurable: true,
    value: () => undefined,
  })
  try {
    const matchMedia = window.matchMedia.bind(window)
    vi.spyOn(window, 'matchMedia').mockImplementation((query) => ({
      ...matchMedia(query),
      matches: query === '(max-width: 640px)',
    }))
    const get = vi.spyOn(api, 'get').mockResolvedValue({
      data: { success: true, data: { items: [], total: 0 } },
    })
    renderViewer()
    const user = userEvent.setup()
    expect(
      screen.getByRole('button', { name: 'Go to next page' })
    ).toBeVisible()
    expect(
      screen.queryByRole('combobox', { name: 'Result' })
    ).not.toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Filter' }))
    const drawer = await screen.findByRole('dialog', { name: 'Filter' })
    await user.click(within(drawer).getByRole('combobox', { name: 'Result' }))
    await user.click(await screen.findByRole('option', { name: 'Failed' }))
    await waitFor(() =>
      expect(get).toHaveBeenLastCalledWith('/api/audit/self', {
        params: expect.objectContaining({ success: 'false', p: 1 }),
      })
    )
    await user.click(within(drawer).getByRole('button', { name: 'Search' }))
    await waitFor(() =>
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    )
    expect(
      screen.getByRole('button', { name: 'Go to next page' })
    ).toBeVisible()
  } finally {
    if (pointerCapture) {
      Object.defineProperty(
        HTMLElement.prototype,
        'setPointerCapture',
        pointerCapture
      )
    } else {
      Reflect.deleteProperty(HTMLElement.prototype, 'setPointerCapture')
    }
  }
})
