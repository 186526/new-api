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
import { fireEvent, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { expect, test, vi } from 'vitest'

import { requests, mount, orderInView } from './priority-order-fixture'

function pointerGeometry(cardColumns = 3) {
  class TestPointerEvent extends MouseEvent {
    pointerId: number
    constructor(type: string, init: PointerEventInit) {
      super(type, init)
      this.pointerId = init.pointerId ?? 1
    }
  }
  vi.stubGlobal('PointerEvent', TestPointerEvent)
  vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(
    function (this: HTMLElement) {
      if (this.dataset.sortableId) {
        const index = [
          ...document.querySelectorAll('[data-sortable-id]'),
        ].indexOf(this)
        if (this.tagName === 'TR') {
          return new DOMRect(0, 100 + index * 60, 1000, 60)
        }
        return new DOMRect(
          (index % cardColumns) * 320,
          100 + Math.floor(index / cardColumns) * 220,
          300,
          200
        )
      }
      return new DOMRect(0, 0, 1200, 800)
    }
  )
  for (const name of [
    'setPointerCapture',
    'releasePointerCapture',
    'hasPointerCapture',
  ]) {
    Object.defineProperty(HTMLElement.prototype, name, {
      configurable: true,
      value: () => false,
    })
  }
}

test.each([
  {
    startY: 174,
    jitterY: 169,
    position: 'same',
    hint: 'Release to join priority 80',
  },
  {
    startY: 165,
    jitterY: 171,
    position: 'before',
    hint: 'Release to insert a new priority tier',
  },
] as const)(
  'table preserves $position mode through small pointer movements',
  async ({ startY, jitterY, position, hint }) => {
    await mount('table')
    pointerGeometry()
    const scope = screen.getByRole('region', { name: 'Channels' })
    fireEvent.pointerDown(
      screen.getByRole('button', { name: 'Reorder channel 3' }),
      { pointerId: 1, button: 0, clientX: 20, clientY: 250 }
    )
    fireEvent.pointerMove(scope, { pointerId: 1, clientX: 20, clientY: startY })
    await screen.findByText(hint)
    fireEvent.pointerMove(scope, {
      pointerId: 1,
      clientX: 20,
      clientY: jitterY,
    })
    fireEvent.pointerUp(scope, { pointerId: 1, clientX: 20, clientY: jitterY })
    await screen.findByRole('button', { name: 'Undo' })
    expect(requests.filter((request) => !request.preview)).toEqual([
      { id: 3, target_id: 2, position, revision: 'initial' },
    ])
  }
)

test('the compact table preview respects masked channel names', async () => {
  await mount('table')
  await userEvent.setup().click(screen.getByRole('button', { name: /^Hide$/ }))
  pointerGeometry()
  const scope = screen.getByRole('region', { name: 'Channels' })
  fireEvent.pointerDown(
    screen.getByRole('button', { name: 'Reorder channel 3' }),
    { pointerId: 1, button: 0, clientX: 20, clientY: 250 }
  )
  fireEvent.pointerMove(scope, { pointerId: 1, clientX: 20, clientY: 190 })
  await screen.findByText('Release to join priority 80')
  const ghost = document.querySelector('[data-origin-x]')
  expect(ghost).not.toHaveTextContent('Channel 3')
  expect(ghost).toHaveTextContent('••••')
  fireEvent.keyDown(window, { key: 'Escape' })
  expect(requests.filter((request) => !request.preview)).toEqual([])
})

test('table targets stay in place and the compact preview leaves the target rows visible', async () => {
  await mount('table')
  pointerGeometry()
  const scope = screen.getByRole('region', { name: 'Channels' })
  fireEvent.pointerDown(
    screen.getByRole('button', { name: 'Reorder channel 3' }),
    { pointerId: 1, button: 0, clientX: 20, clientY: 250 }
  )
  fireEvent.pointerMove(scope, { pointerId: 1, clientX: 20, clientY: 105 })
  await screen.findByText('Release to insert a new priority tier')
  for (const row of document.querySelectorAll<HTMLElement>(
    '[data-sortable-id]'
  )) {
    expect(row.style.transform).toBe('')
  }
  const ghost = document.querySelector<HTMLElement>('[data-origin-x]')
  expect(ghost?.querySelector('tr')).toBeNull()
  expect(
    Number.parseFloat(ghost?.style.width ?? 'Infinity')
  ).toBeLessThanOrEqual(320)
  expect(ghost).toHaveTextContent('Channel 3')
  fireEvent.pointerMove(scope, { pointerId: 1, clientX: 20, clientY: 190 })
  await screen.findByText('Release to join priority 80')
  fireEvent.pointerUp(scope, { pointerId: 1, clientX: 20, clientY: 190 })
  await screen.findByRole('button', { name: 'Undo' })
  expect(requests.filter((request) => !request.preview)).toEqual([
    { id: 3, target_id: 2, position: 'same', revision: 'initial' },
  ])
  for (const row of document.querySelectorAll<HTMLElement>(
    '[data-sortable-id]'
  )) {
    expect(row.style.transform).toBe('')
  }
})

test('dropping below the table rows cancels instead of selecting a distant row', async () => {
  await mount('table')
  pointerGeometry()
  const scope = screen.getByRole('region', { name: 'Channels' })
  fireEvent.pointerDown(
    screen.getByRole('button', { name: 'Reorder channel 3' }),
    { pointerId: 1, button: 0, clientX: 20, clientY: 250 }
  )
  fireEvent.pointerMove(scope, { pointerId: 1, clientX: 20, clientY: 190 })
  await screen.findByText('Release to join priority 80')
  fireEvent.pointerMove(scope, { pointerId: 1, clientX: 20, clientY: 400 })
  await waitFor(() =>
    expect(
      screen.queryByText('Release to join priority 80')
    ).not.toBeInTheDocument()
  )
  fireEvent.pointerUp(scope, { pointerId: 1, clientX: 20, clientY: 400 })
  await waitFor(() =>
    expect(document.querySelector('[data-origin-x]')).not.toBeInTheDocument()
  )
  expect(requests.filter((request) => !request.preview)).toEqual([])
})

test('a card alone on the last grid row still uses horizontal edge targets', async () => {
  await mount()
  pointerGeometry(2)
  const scope = screen.getByRole('region', { name: 'Channels' })
  fireEvent.pointerDown(
    screen.getByRole('button', { name: 'Reorder channel 3' }),
    { pointerId: 1, button: 0, clientX: 20, clientY: 350 }
  )
  fireEvent.pointerMove(scope, { pointerId: 1, clientX: 340, clientY: 150 })
  await screen.findByText('Release to insert a new priority tier')
  fireEvent.pointerUp(scope, { pointerId: 1, clientX: 340, clientY: 150 })
  await screen.findByRole('button', { name: 'Undo' })
  expect(requests.filter((request) => !request.preview)).toEqual([
    { id: 3, target_id: 2, position: 'before', revision: 'initial' },
  ])
})

test('a quick card pointer drag saves even when released before an animation frame', async () => {
  await mount()
  pointerGeometry()
  const handle = screen.getByRole('button', { name: 'Reorder channel 3' })
  const scope = screen.getByRole('region', { name: 'Channels' })
  fireEvent.pointerDown(handle, {
    pointerId: 1,
    button: 0,
    clientX: 660,
    clientY: 130,
  })
  fireEvent.pointerMove(scope, { pointerId: 1, clientX: 340, clientY: 150 })
  fireEvent.pointerUp(scope, { pointerId: 1, clientX: 340, clientY: 150 })
  fireEvent.lostPointerCapture(scope, { pointerId: 1 })
  await screen.findByRole('button', { name: 'Undo' })
  expect(requests.filter((request) => !request.preview)).toEqual([
    { id: 3, target_id: 2, position: 'before', revision: 'initial' },
  ])
  await waitFor(() =>
    expect(document.querySelector('[data-origin-x]')).not.toBeInTheDocument()
  )
  vi.unstubAllGlobals()
})

test('Escape cancels a card drag without saving and removes its ghost', async () => {
  await mount()
  pointerGeometry()
  const scope = screen.getByRole('region', { name: 'Channels' })
  fireEvent.pointerDown(
    screen.getByRole('button', { name: 'Reorder channel 3' }),
    { pointerId: 1, button: 0, clientX: 660, clientY: 130 }
  )
  fireEvent.pointerMove(scope, { pointerId: 1, clientX: 340, clientY: 150 })
  await waitFor(() =>
    expect(document.querySelector('[data-origin-x]')).toBeInTheDocument()
  )
  fireEvent.keyDown(window, { key: 'Escape' })
  await waitFor(() =>
    expect(document.querySelector('[data-origin-x]')).not.toBeInTheDocument()
  )
  expect(requests.filter((request) => !request.preview)).toEqual([])
  expect(orderInView()).toEqual(['channel:1', 'channel:2', 'channel:3'])
  vi.unstubAllGlobals()
})

test('moving from a card edge to its center joins the tier despite the moving placeholder', async () => {
  await mount()
  pointerGeometry()
  const scope = screen.getByRole('region', { name: 'Channels' })
  fireEvent.pointerDown(
    screen.getByRole('button', { name: 'Reorder channel 3' }),
    { pointerId: 1, button: 0, clientX: 660, clientY: 130 }
  )
  fireEvent.pointerMove(scope, { pointerId: 1, clientX: 340, clientY: 150 })
  await waitFor(() =>
    expect(document.querySelector('[data-origin-x]')).toBeInTheDocument()
  )
  expect(orderInView()).toEqual(['channel:1', 'channel:2', 'channel:3'])
  expect(requests.every((request) => request.preview)).toBe(true)
  fireEvent.pointerMove(scope, { pointerId: 1, clientX: 470, clientY: 150 })
  fireEvent.pointerUp(scope, { pointerId: 1, clientX: 470, clientY: 150 })
  await screen.findByRole('button', { name: 'Undo' })
  expect(requests.filter((request) => !request.preview)).toEqual([
    { id: 3, target_id: 2, position: 'same', revision: 'initial' },
  ])
  await waitFor(() =>
    expect(document.querySelector('[data-origin-x]')).not.toBeInTheDocument()
  )
  vi.unstubAllGlobals()
})

test('dropping onto a card that moved into the original slot joins its priority tier', async () => {
  await mount()
  pointerGeometry()
  const scope = screen.getByRole('region', { name: 'Channels' })
  fireEvent.pointerDown(
    screen.getByRole('button', { name: 'Reorder channel 3' }),
    { pointerId: 1, button: 0, clientX: 660, clientY: 130 }
  )
  fireEvent.pointerMove(scope, { pointerId: 1, clientX: 20, clientY: 150 })
  await waitFor(() =>
    expect(document.querySelector('[data-origin-x]')).toBeInTheDocument()
  )
  // Channel 2 now occupies the last slot that channel 3 originally occupied.
  fireEvent.pointerMove(scope, { pointerId: 1, clientX: 790, clientY: 150 })
  await waitFor(() =>
    expect(screen.getByRole('status')).toHaveTextContent(
      'Join the same priority tier'
    )
  )
  expect(
    document.querySelector(
      '[data-origin-x] [data-column-id="priority"] [data-slot="numeric-spinner-value"]'
    )
  ).toHaveTextContent('80')
  expect(
    document.querySelector('[data-sortable-id="channel:2"]')
  ).toHaveAttribute('data-priority-drop', 'same')
  fireEvent.pointerUp(scope, { pointerId: 1, clientX: 790, clientY: 150 })
  await screen.findByRole('button', { name: 'Undo' })
  expect(requests.filter((request) => !request.preview)).toEqual([
    { id: 3, target_id: 2, position: 'same', revision: 'initial' },
  ])
})

test.each(['table', 'card'] as const)(
  '%s keeps a held tier preview until Escape cancels it',
  async (view) => {
    await mount(view)
    pointerGeometry()
    const scope = screen.getByRole('region', { name: 'Channels' })
    const source = document.querySelector(
      '[data-sortable-id="channel:3"]'
    ) as HTMLElement
    const start =
      view === 'table'
        ? { clientX: 20, clientY: 250 }
        : { clientX: 660, clientY: 130 }
    const target =
      view === 'table'
        ? { clientX: 20, clientY: 190 }
        : { clientX: 470, clientY: 150 }
    fireEvent.pointerDown(
      screen.getByRole('button', { name: 'Reorder channel 3' }),
      { pointerId: 1, button: 0, ...start }
    )
    fireEvent.pointerMove(scope, { pointerId: 1, ...target })
    await waitFor(() =>
      expect(screen.getByRole('status')).toHaveTextContent(
        'Join the same priority tier'
      )
    )
    expect(source.isConnected).toBe(true)
    expect(source).toHaveStyle({ opacity: '0.2' })
    expect(
      document.querySelector(
        '[data-origin-x] [data-column-id="priority"] [data-slot="numeric-spinner-value"]'
      )
    ).toHaveTextContent('80')
    expect(
      document.querySelector('[data-sortable-id="channel:2"]')
    ).toHaveAttribute('data-priority-drop', 'same')
    fireEvent.keyDown(window, { key: 'Escape' })
    await waitFor(() =>
      expect(document.querySelector('[data-origin-x]')).not.toBeInTheDocument()
    )
    expect(
      document.querySelector('[data-priority-drop]')
    ).not.toBeInTheDocument()
    expect(source.style.opacity).toBe('')
    expect(source.style.transform).toBe('')
    expect(requests.filter((request) => !request.preview)).toEqual([])
  }
)

test.each(['table', 'card'] as const)(
  '%s distinguishes inserting a new tier from joining the target tier before release',
  async (view) => {
    await mount(view)
    pointerGeometry()
    const scope = screen.getByRole('region', { name: 'Channels' })
    const start =
      view === 'table'
        ? { clientX: 20, clientY: 250 }
        : { clientX: 660, clientY: 130 }
    const edge =
      view === 'table'
        ? { clientX: 20, clientY: 165 }
        : { clientX: 340, clientY: 150 }
    const center =
      view === 'table'
        ? { clientX: 20, clientY: 190 }
        : { clientX: 470, clientY: 150 }
    fireEvent.pointerDown(
      screen.getByRole('button', { name: 'Reorder channel 3' }),
      { pointerId: 1, button: 0, ...start }
    )
    fireEvent.pointerMove(scope, { pointerId: 1, ...edge })
    await screen.findByText('Release to insert a new priority tier')
    expect(document.querySelector('[data-priority-insertion]')).toBeVisible()
    expect(
      document.querySelector('[data-priority-drop="same"]')
    ).not.toBeInTheDocument()
    await screen.findByText('New priority: 90')
    fireEvent.pointerMove(scope, { pointerId: 1, ...center })
    await screen.findByText('Release to join priority 80')
    expect(
      screen.queryByText('Release to insert a new priority tier')
    ).not.toBeInTheDocument()
    expect(
      document.querySelector('[data-priority-insertion]')
    ).not.toBeVisible()
    expect(
      document.querySelector('[data-sortable-id="channel:2"]')
    ).toHaveAttribute('data-priority-drop', 'same')
    fireEvent.keyDown(window, { key: 'Escape' })
    await waitFor(() =>
      expect(
        screen.queryByText('Release to join priority 80')
      ).not.toBeInTheDocument()
    )
  }
)
