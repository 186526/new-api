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
  render,
  screen,
  fireEvent,
  waitFor,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { it, afterEach, expect, vi } from 'vitest'

import { api } from '@/lib/api'

import { AdminHookScriptsSection } from '../components/admin-hook-scripts-section'
import type { Lifecycle } from '../lifecycle-examples'

const stored = {
  config: { feature: 'untouched' },
  fields: [
    {
      key: 'media-1',
      mode: 'request',
      path: '',
      script: 'request.on().addHook(()=>{})',
    },
  ],
  size: 1,
}
function renderSettings(events?: Lifecycle[]) {
  const client = new QueryClient({
    defaultOptions: { mutations: { retry: false } },
  })
  render(
    <QueryClientProvider client={client}>
      <AdminHookScriptsSection
        defaultValues={{ 'global.hookjs': JSON.stringify(stored) }}
        events={events}
      />
    </QueryClientProvider>
  )
}
afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
})

it('creates a batch media rule and previews the draft before saving the selected binding', async () => {
  const user = userEvent.setup()
  const preview = vi.spyOn(api, 'post').mockResolvedValue({
    data: {
      success: true,
      data: {
        status: 'ok',
        body: {
          decision: [{ action: 'replace', text: 'text-only' }],
          effective: 'default',
        },
      },
    },
  })
  const save = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  renderSettings(['imageCompression', 'imageEviction', 'media'])
  const commit = screen.getByRole('button', { name: 'Save Hook' })
  expect(commit).toBeDisabled()
  await user.selectOptions(screen.getByLabelText('Hook lifecycle'), 'media')
  await user.click(screen.getByRole('button', { name: 'New script' }))
  expect(screen.getByLabelText('Script name')).toHaveValue('media-2')
  fireEvent.change(screen.getByLabelText('Script name'), {
    target: { value: 'images' },
  })
  await user.selectOptions(screen.getByLabelText('Mode'), 'observe')
  await user.selectOptions(screen.getByLabelText('On script error'), 'reject')
  await user.click(screen.getByRole('button', { name: 'Run test' }))
  expect(await screen.findByText(/text-only/)).toBeVisible()
  expect(preview).toHaveBeenCalledWith(
    '/api/option/hookjs/test',
    expect.objectContaining({
      key: 'images',
      mode: 'media',
      body: { items: [expect.objectContaining({ bytes: 2097152 })] },
    }),
    expect.objectContaining({ timeout: 15000 })
  )
  expect(save).not.toHaveBeenCalled()
  await user.click(commit)
  await waitFor(() => expect(save).toHaveBeenCalledOnce())
  expect(save.mock.calls[0][1]).toEqual({
    hookjs: {
      ...stored,
      size: 2,
      fields: [
        stored.fields[0],
        {
          key: 'images',
          mode: 'media',
          path: '',
          script: expect.stringContaining(
            'YOU ARE NOT ALLOWED TO READ MULTIMEDIA'
          ),
        },
      ],
      lifecycle: {
        media: {
          hook_script_key: 'images',
          hook_mode: 'observe',
          hook_on_error: 'reject',
        },
      },
    },
  })
  await waitFor(() => expect(commit).toBeDisabled())
})

it('reports a draft failure and keeps the script available after switching to the Go default', async () => {
  const user = userEvent.setup()
  vi.spyOn(api, 'post').mockResolvedValue({
    data: {
      success: true,
      data: { status: 'error', line: 2, message: 'bad effort' },
    },
  })
  renderSettings(['reasoning'])
  expect(screen.getByLabelText('Hook lifecycle')).toBeDisabled()
  await user.click(screen.getByRole('button', { name: 'New script' }))
  await user.click(screen.getByRole('button', { name: 'Run test' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('2: bad effort')
  await user.selectOptions(screen.getByLabelText('Hook script'), '')
  expect(
    screen.queryByRole('button', { name: 'Run test' })
  ).not.toBeInTheDocument()
  await user.selectOptions(screen.getByLabelText('Hook script'), 'reasoning-1')
  expect(screen.getByLabelText('Script name')).toHaveValue('reasoning-1')
  expect(screen.queryByText(/bad effort/)).not.toBeInTheDocument()
})

it('defaults to the worker and preserves limits when adding or deleting a rule', async () => {
  const user = userEvent.setup()
  renderSettings()
  expect(screen.getByLabelText('Plugin runtime')).toHaveValue('quickjs_worker')
  await user.selectOptions(screen.getByLabelText('Plugin runtime'), 'moejs')
  fireEvent.change(screen.getByLabelText('Admin timeout (ms)'), {
    target: { value: '185' },
  })
  await user.click(screen.getByRole('button', { name: 'New script' }))
  expect(screen.getByLabelText('Admin timeout (ms)')).toHaveValue(185)
  expect(screen.getByLabelText('Plugin runtime')).toHaveValue('moejs')
  await user.click(screen.getAllByRole('button', { name: 'Delete rule' })[0])
  expect(screen.getByLabelText('Hook script')).toHaveValue('')
  expect(screen.getByLabelText('Plugin runtime')).toHaveValue('moejs')
})

it('reports a failed lifecycle check after switching to a different event', async () => {
  const user = userEvent.setup()
  const preview = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ data: { success: true, data: { status: 'ok' } } })
  preview
    .mockResolvedValueOnce({ data: { success: true, data: { status: 'ok' } } })
    .mockResolvedValueOnce({
      data: {
        success: true,
        data: { status: 'invalid', line: 2, message: 'bad rule' },
      },
    })
  renderSettings()
  await user.click(screen.getByRole('button', { name: 'New script' }))
  await user.selectOptions(screen.getByLabelText('Hook lifecycle'), 'finish')
  await user.click(screen.getByRole('button', { name: 'Check scripts' }))
  expect(await screen.findByRole('alert')).toHaveTextContent(
    'media · media-2 (2) bad rule'
  )
})
