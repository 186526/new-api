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
import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { expect, test, vi } from 'vitest'

import { api } from '@/lib/api'

import {
  requests,
  priorityServer,
  mount,
  orderInView,
} from './priority-order-fixture'

test.each(['table', 'card'] as const)(
  '%s view opens the matching tutorial without enabling drag mode',
  async (view) => {
    await mount(view, false)
    const user = userEvent.setup()
    await user.click(screen.getByRole('button', { name: 'Drag mode help' }))
    const guide = within(await screen.findByRole('dialog'))
    expect(
      guide.getByRole('list', {
        name: view === 'card' ? 'Card view' : 'Table view',
      })
    ).toBeVisible()
    await user.click(guide.getByRole('button', { name: 'Got it' }))
    await waitFor(() =>
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    )
    expect(screen.getByRole('button', { name: 'Drag mode' })).toHaveAttribute(
      'aria-pressed',
      'false'
    )
    expect(requests).toEqual([])
  }
)

test.each(['table', 'card'] as const)(
  '%s keyboard reorder saves priority and undo restores it',
  async (view) => {
    await mount(view)
    const user = userEvent.setup()
    fireEvent.keyDown(
      screen.getByRole('button', { name: 'Reorder channel 3' }),
      { key: 'ArrowUp' }
    )
    await screen.findByRole('button', { name: 'Undo' })
    await waitFor(() =>
      expect(orderInView()).toEqual(['channel:1', 'channel:3', 'channel:2'])
    )
    expect(requests.filter((request) => !request.preview)).toEqual([
      { id: 3, target_id: 2, position: 'before', revision: 'initial' },
    ])
    await user.click(screen.getByRole('button', { name: 'Undo' }))
    await waitFor(() =>
      expect(orderInView()).toEqual(['channel:1', 'channel:2', 'channel:3'])
    )
    expect(requests.at(-1)).toEqual({
      revision: 'applied',
      restore: [{ id: 3, previous: 90, priority: 0 }],
    })
  }
)

test('switching sort exits reorder mode without automatically reopening it', async () => {
  await mount()
  const user = userEvent.setup()
  await user.click(screen.getByRole('combobox', { name: 'Sort channels by' }))
  await user.click(await screen.findByRole('option', { name: /^ID$/ }))
  await waitFor(() =>
    expect(screen.getByRole('button', { name: 'Drag mode' })).toBeDisabled()
  )
  expect(
    screen.queryByRole('button', { name: 'Reorder channel 3' })
  ).not.toBeInTheDocument()
  await user.click(screen.getByRole('combobox', { name: 'Sort channels by' }))
  await user.click(await screen.findByRole('option', { name: /^Priority$/ }))
  await waitFor(() =>
    expect(screen.getByRole('button', { name: 'Drag mode' })).toBeEnabled()
  )
  expect(
    screen.queryByRole('button', { name: 'Reorder channel 3' })
  ).not.toBeInTheDocument()
  expect(requests).toEqual([])
})

test('failed save restores the visible order and does not offer undo', async () => {
  priorityServer.failSave = true
  await mount()
  fireEvent.keyDown(screen.getByRole('button', { name: 'Reorder channel 3' }), {
    key: 'ArrowUp',
  })
  await waitFor(() => expect(requests).toHaveLength(1))
  await waitFor(() =>
    expect(
      screen.getByRole('button', { name: 'Reorder channel 3' })
    ).toBeEnabled()
  )
  expect(orderInView()).toEqual(['channel:1', 'channel:2', 'channel:3'])
  expect(screen.queryByRole('button', { name: 'Undo' })).not.toBeInTheDocument()
})

test('card and table views share the saved order', async () => {
  await mount()
  const user = userEvent.setup()
  fireEvent.keyDown(screen.getByRole('button', { name: 'Reorder channel 3' }), {
    key: 'ArrowUp',
  })
  await screen.findByRole('button', { name: 'Undo' })
  const views = within(screen.getByRole('group', { name: 'View mode' }))
  views.getByRole('button', { name: 'Card view' }).focus()
  await user.tab()
  expect(views.getByRole('button', { name: 'Table view' })).toHaveFocus()
  await user.keyboard('{Enter}')
  await screen.findByRole('table')
  expect(views.getByRole('button', { name: 'Table view' })).toHaveAttribute(
    'aria-pressed',
    'true'
  )
  expect(views.getByRole('button', { name: 'Card view' })).toHaveAttribute(
    'aria-pressed',
    'false'
  )
  expect(orderInView()).toEqual(['channel:1', 'channel:3', 'channel:2'])
})

test('mobile view controls stay available with the filter panel collapsed', async () => {
  const original = window.matchMedia
  vi.spyOn(window, 'matchMedia').mockImplementation((query) => ({
    ...original(query),
    matches: query === '(max-width: 640px)',
  }))
  await mount('card', false)
  const user = userEvent.setup()
  await user.click(screen.getByRole('button', { name: 'Collapse' }))
  expect(
    screen.queryByPlaceholderText('Filter by name, ID, or key...')
  ).not.toBeInTheDocument()
  expect(screen.getByRole('button', { name: 'Refresh' })).toBeVisible()
  expect(screen.getByRole('button', { name: 'Drag mode' })).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'Table view' }))
  expect(await screen.findByRole('table')).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'View' }))
  expect(
    await screen.findByRole('menuitemcheckbox', { name: 'Weight' })
  ).toBeVisible()
})

test('tag grouping disables reorder mode', async () => {
  localStorage.setItem('enable-tag-mode', 'true')
  await mount('card', false)
  expect(
    screen.getByRole('button', {
      name: 'Drag mode',
    })
  ).toBeDisabled()
  expect(requests).toEqual([])
})

test.each(['table', 'card'] as const)(
  '%s drag handles are hidden by default',
  async (view) => {
    await mount(view, false)
    expect(
      screen.queryByRole('button', { name: 'Reorder channel 3' })
    ).not.toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Drag mode' })).toHaveAttribute(
      'aria-pressed',
      'false'
    )
  }
)

test.each(['table', 'card'] as const)(
  '%s reordering can be explicitly enabled and finished',
  async (view) => {
    await mount(view, false)
    const user = userEvent.setup()
    screen.getByRole('button', { name: 'Drag mode' }).focus()
    await user.keyboard('{Enter}')
    expect(
      screen.getByRole('button', { name: 'Reorder channel 3' })
    ).toBeEnabled()
    expect(
      screen.getByRole('button', { name: 'Finish reordering' })
    ).toHaveAttribute('aria-pressed', 'true')
    await user.click(screen.getByRole('button', { name: 'Finish reordering' }))
    expect(
      screen.queryByRole('button', { name: 'Reorder channel 3' })
    ).not.toBeInTheDocument()
    expect(requests).toEqual([])
    expect(api.get).not.toHaveBeenCalledWith('/api/channel/priority/order')
  }
)

test('the page header provides the single sorting control without an ID switch', async () => {
  await mount('card', false)
  expect(
    screen.queryByRole('switch', { name: 'Sort by ID' })
  ).not.toBeInTheDocument()
  expect(
    screen.getAllByRole('combobox', { name: 'Sort channels by' })
  ).toHaveLength(1)
  expect(
    within(screen.getByRole('banner')).getByRole('combobox', {
      name: 'Sort channels by',
    })
  ).toBeEnabled()
  expect(
    within(screen.getByRole('region', { name: 'Channels' })).queryByRole(
      'combobox',
      { name: 'Sort channels by' }
    )
  ).not.toBeInTheDocument()
})

test('the header places reorder before batch mode while shared display controls stay in the table toolbar', async () => {
  await mount('card', false)
  const user = userEvent.setup()
  const header = within(screen.getByRole('banner'))
  const toolbar = within(screen.getByRole('region', { name: 'Channels' }))
  const reorder = header.getByRole('button', { name: 'Drag mode' })
  reorder.focus()
  await user.tab()
  expect(header.getByRole('button', { name: 'Drag mode help' })).toHaveFocus()
  await user.tab()
  expect(header.getByRole('switch', { name: 'Batch Operations' })).toHaveFocus()
  expect(
    toolbar.queryByRole('button', { name: 'Drag mode' })
  ).not.toBeInTheDocument()
  expect(toolbar.getByRole('button', { name: 'Hide' })).toBeVisible()
  expect(toolbar.getByRole('group', { name: 'View mode' })).toBeVisible()
})

test('the header honors the saved ID preference and changes the shared sort direction', async () => {
  localStorage.setItem('channels-id-sort', 'true')
  await mount('card', false)
  const header = within(screen.getByRole('banner'))
  expect(
    header.getByRole('combobox', { name: 'Sort channels by' })
  ).toHaveTextContent('ID')
  await waitFor(() =>
    expect(orderInView()).toEqual(['channel:3', 'channel:2', 'channel:1'])
  )
  const sort = within(header.getByRole('group', { name: 'Sort channels by' }))
  sort.getByRole('combobox', { name: 'Sort channels by' }).focus()
  const user = userEvent.setup()
  await user.tab()
  expect(sort.getByRole('button', { name: 'Descending' })).toHaveFocus()
  await user.keyboard('{Enter}')
  await waitFor(() =>
    expect(orderInView()).toEqual(['channel:1', 'channel:2', 'channel:3'])
  )
  expect(header.getByRole('button', { name: 'Ascending' })).toBeEnabled()
  expect(screen.getByRole('button', { name: 'Drag mode' })).toBeDisabled()
})

test('the compact more-actions button opens by keyboard and restores focus on Escape', async () => {
  await mount('card', false)
  const user = userEvent.setup()
  const more = within(screen.getByRole('banner')).getByRole('button', {
    name: 'More actions',
  })
  more.focus()
  await user.keyboard('{Enter}')
  expect(more).toHaveAttribute('aria-expanded', 'true')
  expect(
    await screen.findByRole('menuitem', { name: 'Test All Channels' })
  ).toBeVisible()
  await user.keyboard('{Escape}')
  await waitFor(() => expect(more).toHaveFocus())
  expect(more).toHaveAttribute('aria-expanded', 'false')
})

test('sorting a table column updates the header selection and remains active in card view', async () => {
  await mount('table', false)
  const user = userEvent.setup()
  await user.click(
    within(screen.getByRole('table')).getByRole('button', {
      name: 'Name',
    })
  )
  await user.click(await screen.findByRole('menuitem', { name: 'Asc' }))
  const header = within(screen.getByRole('banner'))
  expect(
    header.getByRole('combobox', { name: 'Sort channels by' })
  ).toHaveTextContent('Name')
  expect(header.getByRole('button', { name: 'Ascending' })).toBeEnabled()
  await user.click(screen.getByRole('button', { name: 'Card view' }))
  expect(
    header.getByRole('combobox', { name: 'Sort channels by' })
  ).toHaveTextContent('Name')
  expect(screen.getByRole('button', { name: 'Drag mode' })).toBeDisabled()
})
