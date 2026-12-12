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
import { render, screen } from '@testing-library/react'
import { describe, expect, it } from 'vitest'

import { WorkbenchLayout } from '../workbench-layout'

describe('WorkbenchLayout', () => {
  it('names both panes for assistive technology', () => {
    render(
      <WorkbenchLayout request={<p>builder</p>} response={<p>answer</p>} />
    )

    expect(
      screen.getByRole('region', { name: 'Request builder' })
    ).toHaveTextContent('builder')
    expect(screen.getByRole('region', { name: 'Response' })).toHaveTextContent(
      'answer'
    )
  })

  it('stacks the panes below lg and splits them into two columns from lg', () => {
    render(
      <WorkbenchLayout request={<p>builder</p>} response={<p>answer</p>} />
    )

    const grid = screen.getByRole('region', {
      name: 'Request builder',
    }).parentElement
    expect(grid?.className).toContain('grid')
    expect(grid?.className).toContain(
      'lg:grid-cols-[minmax(0,1fr)_minmax(0,1fr)]'
    )
  })

  it('gives each pane its own scroll inside the bounded container from lg', () => {
    render(
      <WorkbenchLayout request={<p>builder</p>} response={<p>answer</p>} />
    )

    // The height comes from the parent, so no pane may subtract a viewport
    // offset of its own: that breaks as soon as the toolbar renders. The
    // minimum stays scoped to `lg`, because below it the panes have to keep
    // their content height so the whole stack scrolls instead of the request
    // form painting under the response.
    for (const name of ['Request builder', 'Response']) {
      const pane = screen.getByRole('region', { name })
      expect(pane.className).toContain('lg:overflow-y-auto')
      expect(pane.className).toContain('lg:min-h-0')
      expect(pane.className).not.toMatch(/(?:^|\s)min-h-0(?:\s|$)/)
      expect(pane.className).not.toContain('max-h-')
      expect(pane.className).not.toMatch(/\d+rem|dvh/)
    }
  })

  it('sizes the workbench to its container instead of the viewport', () => {
    render(
      <WorkbenchLayout
        request={<p>builder</p>}
        response={<p>answer</p>}
        toolbar={<button type='button'>Run</button>}
      />
    )

    const layout = document.querySelector('[data-slot="workbench-layout"]')
    expect(layout?.className).toContain('size-full')
    expect(layout?.className).not.toMatch(/dvh|rem/)
    // The grid stretches the panes to the bounded row, or the panes could
    // never scroll on their own.
    expect(layout?.querySelector('.grid')?.className).not.toContain(
      'lg:items-start'
    )
  })

  it('renders the toolbar only when the caller supplies one', () => {
    const { rerender } = render(
      <WorkbenchLayout request={<p>builder</p>} response={<p>answer</p>} />
    )
    expect(document.querySelector('[data-slot="workbench-toolbar"]')).toBeNull()

    rerender(
      <WorkbenchLayout
        request={<p>builder</p>}
        response={<p>answer</p>}
        toolbar={<button type='button'>Run</button>}
      />
    )
    expect(
      document.querySelector('[data-slot="workbench-toolbar"]')
    ).toHaveTextContent('Run')
  })
})
