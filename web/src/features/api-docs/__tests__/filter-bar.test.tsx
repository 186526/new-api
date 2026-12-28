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
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useState } from 'react'
import { describe, expect, it } from 'vitest'

import { ProtocolFilterBar } from '../components/protocol-filter-bar'
import type { ApiProtocolFilter } from '../constants'

function ControlledBar(props: {
  onChange?: (filter: ApiProtocolFilter) => void
}) {
  const [value, setValue] = useState<ApiProtocolFilter>('all')
  return (
    <ProtocolFilterBar
      value={value}
      onChange={(filter) => {
        setValue(filter)
        props.onChange?.(filter)
      }}
    />
  )
}

describe('ProtocolFilterBar', () => {
  it('renders the four chips with the number of protocols each shows', () => {
    render(<ControlledBar />)

    const all = screen.getByRole('button', { name: /All protocols/ })
    expect(all).toHaveTextContent('9')
    expect(
      screen.getByRole('button', { name: /^Model protocols/ })
    ).toHaveTextContent('4')
    expect(
      screen.getByRole('button', { name: /^Tool endpoints/ })
    ).toHaveTextContent('3')
    expect(
      screen.getByRole('button', { name: /^Protocol services/ })
    ).toHaveTextContent('2')
  })

  it('marks only the active chip as pressed', async () => {
    const user = userEvent.setup()
    render(<ControlledBar />)

    const tools = screen.getByRole('button', { name: /Tool endpoints/ })
    expect(
      screen.getByRole('button', { name: /All protocols/ })
    ).toHaveAttribute('aria-pressed', 'true')
    expect(tools).toHaveAttribute('aria-pressed', 'false')

    await user.click(tools)

    expect(tools).toHaveAttribute('aria-pressed', 'true')
    expect(
      screen.getByRole('button', { name: /All protocols/ })
    ).toHaveAttribute('aria-pressed', 'false')
  })

  it('reports the chip the reader picked', async () => {
    const user = userEvent.setup()
    const picked: ApiProtocolFilter[] = []
    render(<ControlledBar onChange={(filter) => picked.push(filter)} />)

    await user.click(screen.getByRole('button', { name: /^Protocol services/ }))

    expect(picked).toEqual(['service'])
  })
})
