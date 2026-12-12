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

  it('gives each pane its own scroll and a bounded height from lg', () => {
    render(
      <WorkbenchLayout request={<p>builder</p>} response={<p>answer</p>} />
    )

    for (const name of ['Request builder', 'Response']) {
      const pane = screen.getByRole('region', { name })
      expect(pane.className).toContain('lg:overflow-y-auto')
      expect(pane.className).toContain('lg:max-h-')
    }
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
