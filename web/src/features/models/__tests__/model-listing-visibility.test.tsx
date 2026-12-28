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
import { screen, waitFor, act } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import i18n from 'i18next'
import { expect, it, vi } from 'vitest'

import { metadata, channel, renderList } from './model-listing-fixture'

it('uses backend square states for success, warning, hidden, and partial rows including models without metadata', async () => {
  const activeChannels = [{ name: 'Active', type: 1 }]
  await renderList([
    { ...metadata, model_name: 'catalog-only' },
    {
      ...metadata,
      id: 8,
      model_name: 'enabled-model',
      square_state: 'visible',
      configured_channel_count: 1,
      bound_channels: activeChannels,
    },
    {
      ...metadata,
      id: 9,
      model_name: 'hidden-model',
      status: 0,
      square_state: 'hidden',
      configured_channel_count: 1,
      bound_channels: activeChannels,
    },
    {
      ...metadata,
      id: 10,
      model_name: 'partial-rule-',
      name_rule: 1,
      square_state: 'partial',
      configured_channel_count: 2,
      bound_channels: activeChannels,
    },
    {
      ...channel,
      model_name: 'bare-visible',
      square_state: 'visible',
      bound_channels: activeChannels,
    },
    {
      ...channel,
      model_name: 'bare-hidden-by-rule',
      square_state: 'hidden',
      bound_channels: activeChannels,
    },
  ])
  expect(screen.getByRole('button', { name: 'Display policy' })).toBeVisible()
  for (const label of ['Unavailable', 'Partly shown']) {
    const badge = screen.getByText(label).closest('[data-slot="status-badge"]')
    expect(badge).toHaveClass('text-warning')
    expect(badge?.querySelector('svg')).toBeInTheDocument()
    expect(badge).not.toHaveClass('text-success')
  }
  const displayed = screen.getAllByText('Displayed')
  expect(displayed).toHaveLength(2)
  for (const label of displayed) {
    expect(label.closest('[data-slot="status-badge"]')).toHaveClass(
      'text-success'
    )
  }
  const hidden = screen.getAllByText('Listing hidden')
  expect(hidden).toHaveLength(2)
  for (const label of hidden) {
    expect(label.closest('[data-slot="status-badge"]')).toHaveClass(
      'text-muted-foreground'
    )
  }
  await act(async () => {
    await i18n.changeLanguage('zhCN')
  })
  expect(screen.getByText('无法展示')).toBeVisible()
  expect(screen.getByText('部分展示')).toBeVisible()
  expect(screen.getAllByText('正常展示')).toHaveLength(2)
  expect(screen.getAllByText('已隐藏')).toHaveLength(2)
  for (const label of ['无法展示', '部分展示']) {
    expect(screen.getByText(label)).toHaveClass('truncate')
  }
})

it.each(['{Enter}', ' '])(
  'opens the reason with %s and returns focus to the status after Escape',
  async (key) => {
    await renderList([metadata])
    const user = userEvent.setup()
    const trigger = screen.getByRole('button', {
      name: 'Unavailable',
    })
    act(() => trigger.focus())
    await user.keyboard(key)
    expect(
      await screen.findByRole('dialog', { name: 'Unavailable' })
    ).toHaveTextContent('No channel is configured.')
    await user.keyboard('{Escape}')
    await waitFor(() =>
      expect(trigger).toHaveAttribute('aria-expanded', 'false')
    )
    expect(trigger).toHaveFocus()
  }
)

it('opens the warning icon’s own model reason and closes it on an outside click without selecting the row', async () => {
  await renderList([metadata, channel])
  const user = userEvent.setup()
  const triggers = screen.getAllByRole('button', {
    name: 'Unavailable',
  })
  const icon = triggers[1].querySelector('svg')
  expect(icon).not.toBeNull()
  await user.click(icon as SVGElement)
  const popup = await screen.findByRole('dialog', { name: 'Unavailable' })
  expect(popup).toHaveTextContent('No channel is currently available.')
  expect(popup).not.toHaveTextContent('No channel is configured.')
  expect(
    screen.getByRole('checkbox', { name: 'Select channel-only' })
  ).not.toBeChecked()
  await user.click(screen.getByPlaceholderText('Filter by model name...'))
  await waitFor(() =>
    expect(
      screen.queryByRole('dialog', { name: 'Unavailable' })
    ).not.toBeInTheDocument()
  )
  expect(triggers[1]).toHaveAttribute('aria-expanded', 'false')
  await user.click(triggers[0])
  expect(
    await screen.findByRole('dialog', { name: 'Unavailable' })
  ).toHaveTextContent('No channel is configured.')
})

it('opens a long translated reason by touch in the mobile card without requiring the detail drawer', async () => {
  const originalMatchMedia = window.matchMedia
  vi.spyOn(window, 'matchMedia').mockImplementation((query) => ({
    ...originalMatchMedia(query),
    matches: query === '(max-width: 640px)',
  }))
  await renderList([metadata])
  await act(async () => {
    await i18n.changeLanguage('fr')
  })
  const user = userEvent.setup()
  const trigger = screen.getByRole('button', {
    name: i18n.t('Unavailable'),
  })
  await user.pointer([
    { keys: '[TouchA>]', target: trigger },
    { keys: '[/TouchA]' },
  ])
  const popup = await screen.findByRole('dialog', {
    name: i18n.t('Unavailable'),
  })
  expect(popup).toHaveTextContent(
    i18n.t(
      'No channel is configured. This model will not appear in the model square.'
    )
  )
  expect(popup).toHaveClass('whitespace-normal', 'break-words')
  expect(popup).toHaveClass('max-w-[calc(100vw-2rem)]')
  expect(
    screen.queryByRole('dialog', { name: metadata.model_name })
  ).not.toBeInTheDocument()
})
