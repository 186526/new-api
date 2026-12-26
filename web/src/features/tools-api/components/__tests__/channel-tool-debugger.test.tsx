// @vitest-environment jsdom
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
  waitFor,
} from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { fetchTokenKey, getApiKeys } from '@/features/keys/api'

import { ChannelToolDebugger } from '../ChannelToolDebugger'

vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (key: string) => key }),
}))

vi.mock('@/features/keys/api', () => ({
  fetchTokenKey: vi.fn(),
  getApiKeys: vi.fn(),
}))

const testSecret = 'mock-playground-key-material'
const request = vi.fn<typeof fetch>()

beforeEach(() => {
  // One enabled key, shown as `Trial key · trial` by the picker.
  vi.mocked(getApiKeys).mockResolvedValue({
    success: true,
    data: {
      items: [{ id: 17, name: 'Trial key', group: 'trial', status: 1 }],
      page: 1,
      page_size: 100,
      total: 1,
    },
  } as Awaited<ReturnType<typeof getApiKeys>>)
  vi.mocked(fetchTokenKey).mockResolvedValue({
    success: true,
    data: { key: testSecret },
  })
  vi.stubGlobal('fetch', request)
})

afterEach(() => {
  cleanup()
  request.mockReset()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

function show(
  fixedChannelId?: number,
  endpoint: 'moonshot/search' | 'tools/fetch' = 'moonshot/search'
) {
  const client = new QueryClient({ defaultOptions: { queries: { gcTime: 0 } } })
  render(
    <QueryClientProvider client={client}>
      <ChannelToolDebugger
        userId={7}
        endpoint={endpoint}
        group='trial'
        fixedChannelId={fixedChannelId}
      />
    </QueryClientProvider>
  )
}

async function selectTrialKey() {
  await screen.findByRole('option', { name: 'Trial key · trial' })
  fireEvent.change(screen.getByLabelText('API Key'), {
    target: { value: '17' },
  })
}

function answer(body: string, status = 200) {
  request.mockResolvedValue(
    new Response(body, {
      status,
      headers: { 'Content-Type': 'application/json' },
    })
  )
}

describe('Channel Tools debugger', () => {
  it('omits paging for summaries in a manual channel test', async () => {
    show(42, 'tools/fetch')
    await selectTrialKey()
    fireEvent.change(screen.getByLabelText('URL'), {
      target: { value: 'https://example.test/' },
    })
    fireEvent.change(screen.getByLabelText('Offset'), {
      target: { value: '120' },
    })
    fireEvent.click(screen.getByLabelText('Summarize page'))
    expect(screen.getByLabelText('Offset')).toBeDisabled()
    answer('{"content":"Short answer"}')
    fireEvent.click(screen.getByRole('button', { name: 'Send request' }))
    await screen.findByText('HTTP 200')
    expect(request.mock.calls[0][1]?.body).toBe(
      JSON.stringify({
        url: 'https://example.test/',
        summary: true,
        include_links: false,
      })
    )
  })
  it('pins an explicit saved-channel test only after the user sends it', async () => {
    show(42)
    await selectTrialKey()
    // Nothing is fetched or spent until the administrator sends the test.
    expect(fetchTokenKey).not.toHaveBeenCalled()
    expect(request).not.toHaveBeenCalled()

    fireEvent.change(screen.getByLabelText('Search query'), {
      target: { value: 'example query' },
    })
    answer('{"search_results":[]}')
    fireEvent.click(screen.getByRole('button', { name: 'Send request' }))
    await screen.findByText('HTTP 200')

    expect(fetchTokenKey).toHaveBeenCalledWith(17)
    expect(request).toHaveBeenCalledExactlyOnceWith(
      '/moonshot.service/v1/search',
      expect.objectContaining({
        method: 'POST',
        credentials: 'omit',
        headers: {
          // The `-42` suffix is what pins the call to the saved channel.
          Authorization: `Bearer sk-${testSecret}-42`,
          'Content-Type': 'application/json',
        },
        body: JSON.stringify({ text_query: 'example query' }),
      })
    )
  })

  it('shows a group rejection and masks an echoed bearer without retrying', async () => {
    show()
    await selectTrialKey()
    fireEvent.change(screen.getByLabelText('Search query'), {
      target: { value: 'example query' },
    })
    // The upstream echoes the key in all three forms the debugger sent or read,
    // so each redaction has something to remove.
    const echoed = [testSecret, `sk-${testSecret}`, `sk-${testSecret}-42`]
    answer(
      JSON.stringify({
        error: {
          code: 'websearch_group_disabled',
          message: `Denied ${echoed.join(', ')}`,
        },
      }),
      403
    )
    fireEvent.click(screen.getByRole('button', { name: 'Send request' }))
    await screen.findByText('HTTP 403')

    const shown = screen.getByText(/Denied/)
    expect(shown.textContent).toContain(
      'Denied [REDACTED], [REDACTED], [REDACTED]'
    )
    expect(shown.textContent).not.toContain(testSecret)
    expect(shown.textContent).not.toContain('sk-')
    expect(screen.getByText('Request failed')).toBeTruthy()
    expect(request).toHaveBeenCalledTimes(1)
  })

  it('validates a fetch input before reading the key', async () => {
    show(undefined, 'tools/fetch')
    await selectTrialKey()
    fireEvent.change(screen.getByLabelText('URL'), {
      target: { value: 'ftp://example.test/' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Send request' }))

    await waitFor(() =>
      expect(screen.getByLabelText('URL').getAttribute('aria-invalid')).toBe(
        'true'
      )
    )
    expect(fetchTokenKey).not.toHaveBeenCalled()
    expect(request).not.toHaveBeenCalled()
  })
})
