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
import { afterEach, expect, test, vi } from 'vitest'

import { updateSystemOption } from '../../api'
import { AnnouncementsSection } from '../announcements-section'
import { ApiInfoSection } from '../api-info-section'
import { FAQSection } from '../faq-section'
import { UptimeKumaSection } from '../uptime-kuma-section'

vi.mock('../../api', () => ({ updateSystemOption: vi.fn() }))
afterEach(() => vi.resetAllMocks())

test.each([
  {
    Section: FAQSection,
    key: 'faq',
    setting: 'faq',
    entry: { question: 'Who?', answer: 'Me' },
  },
  {
    Section: UptimeKumaSection,
    key: 'uptime_kuma_groups',
    setting: 'uptime_kuma',
    entry: { categoryName: 'Site', url: 'https://example.com', slug: 'status' },
  },
  {
    Section: AnnouncementsSection,
    key: 'announcements',
    setting: 'announcements',
    entry: {
      content: 'Welcome',
      type: 'default',
      publishDate: '2026-10-11T00:00:00Z',
    },
  },
  {
    Section: ApiInfoSection,
    key: 'api_info',
    setting: 'api_info',
    entry: {
      url: 'https://example.com',
      route: '/v1',
      color: 'blue',
      description: 'API',
    },
  },
])(
  '$key toggles the correct option and saves deletions only after confirmation',
  async ({ Section, key, setting, entry }) => {
    vi.mocked(updateSystemOption).mockResolvedValue({
      success: true,
      message: '',
    })
    render(
      <QueryClientProvider client={new QueryClient()}>
        <Section
          data={JSON.stringify([entry, { ...entry, id: 2 }])}
          enabled={false}
        />
      </QueryClientProvider>
    )
    const toggle = screen.getByRole('switch', { name: 'Enabled' })
    fireEvent.click(toggle)
    await waitFor(() => expect(toggle).toBeChecked())
    expect(updateSystemOption).toHaveBeenCalledWith({
      key: `console_setting.${setting}_enabled`,
      value: true,
    })
    fireEvent.click(screen.getByRole('checkbox', { name: 'Select all' }))
    const remove = screen.getByRole('button', { name: 'Delete (2)' })
    fireEvent.click(remove)
    const dialog = await screen.findByRole('alertdialog')
    fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
    await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
    expect(
      screen.getAllByRole('checkbox', { name: 'Select row' })
    ).toHaveLength(2)
    fireEvent.click(remove)
    fireEvent.click(
      within(await screen.findByRole('alertdialog')).getByRole('button', {
        name: 'Delete',
      })
    )
    await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
    expect(screen.queryByRole('checkbox', { name: 'Select row' })).toBeNull()
    expect(updateSystemOption).toHaveBeenCalledTimes(1)
    fireEvent.click(screen.getByRole('button', { name: 'Save Settings' }))
    await waitFor(() =>
      expect(updateSystemOption).toHaveBeenCalledWith({
        key: `console_setting.${key}`,
        value: '[]',
      })
    )
    await waitFor(() =>
      expect(
        screen.getByRole('button', { name: 'Save Settings' })
      ).toBeDisabled()
    )
  }
)

test('a rejected save keeps the remaining FAQ and its original ID for retry', async () => {
  const second = { id: 8, question: 'Second', answer: 'Answer' }
  vi.mocked(updateSystemOption)
    .mockResolvedValueOnce({ success: false, message: 'unavailable' })
    .mockResolvedValueOnce({ success: true, message: '' })
  render(
    <QueryClientProvider client={new QueryClient()}>
      <FAQSection
        enabled
        data={JSON.stringify([{ question: 'First', answer: 'Answer' }, second])}
      />
    </QueryClientProvider>
  )
  fireEvent.click(screen.getAllByRole('checkbox', { name: 'Select row' })[0])
  fireEvent.click(screen.getByRole('button', { name: 'Delete (1)' }))
  fireEvent.click(
    within(await screen.findByRole('alertdialog')).getByRole('button', {
      name: 'Delete',
    })
  )
  await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
  fireEvent.click(screen.getByRole('button', { name: 'Save Settings' }))
  await waitFor(() => expect(updateSystemOption).toHaveBeenCalledTimes(1))
  const retry = await screen.findByRole('button', { name: 'Save Settings' })
  expect(retry).toBeEnabled()
  expect(screen.queryByText('First')).toBeNull()
  expect(screen.getByText('Second')).toBeInTheDocument()
  fireEvent.click(retry)
  await waitFor(() => expect(updateSystemOption).toHaveBeenCalledTimes(2))
  expect(updateSystemOption).toHaveBeenLastCalledWith({
    key: 'console_setting.faq',
    value: JSON.stringify([second]),
  })
})
