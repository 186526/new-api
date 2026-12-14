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
import { describe, expect, test } from 'vitest'

import type { LogOtherData } from '../../../types'
import { RequestShapeDetails } from '../request-shape-details'

// `request_shape` is JSON written by the backend. These fixtures are what a
// build older than this one may leave in a log entry, so they are cast rather
// than typed as RequestShapeInfo.
function otherWith(shape: unknown): LogOtherData {
  return { admin_info: { request_shape: shape } } as unknown as LogOtherData
}

function renderShape(shape: unknown) {
  render(<RequestShapeDetails other={otherWith(shape)} isAdmin />)
}

describe('request shape payload guards', () => {
  test('omits the section when the plan is a JSON object', () => {
    renderShape({ plan: { mode: 'local' }, reasons: [] })

    expect(screen.queryByText('Request shape')).toBeNull()
    expect(screen.queryByText('Build plan')).toBeNull()
  })

  test('omits the section when the payload is an empty object', () => {
    renderShape({})

    expect(screen.queryByText('Request shape')).toBeNull()
  })

  test('omits the section when the payload is an array', () => {
    renderShape(['full-conversion'])

    expect(screen.queryByText('Request shape')).toBeNull()
  })

  test('omits the section when the plan and the reasons are both blank', () => {
    renderShape({ plan: '   ', reasons: ['', '  '] })

    expect(screen.queryByText('Request shape')).toBeNull()
  })

  test('keeps a plan string this build does not name, as written', () => {
    renderShape({ plan: 'future-plan', reasons: [] })

    expect(screen.getByText('Request shape')).toBeInTheDocument()
    expect(screen.getByText('future-plan')).toBeInTheDocument()
  })

  test('matches a known plan written with surrounding whitespace', () => {
    renderShape({ plan: ' local-rewrite ', reasons: [] })

    expect(screen.getByText('Local rewrite')).toBeInTheDocument()
    expect(
      screen.getByText('Sent as written, with small field edits.')
    ).toBeInTheDocument()
  })

  test('drops blank and non-string reasons instead of joining them', () => {
    renderShape({ plan: 'full-conversion', reasons: ['serialized', '', 42] })

    expect(screen.getByText('Request serialized')).toBeInTheDocument()
    expect(screen.queryByText(/,\s*$/)).toBeNull()
  })

  test('renders only the reasons row when the plan is not a string', () => {
    renderShape({ plan: null, reasons: ['protocol-bridge'] })

    expect(
      screen.getByText('Converted to the channel protocol')
    ).toBeInTheDocument()
    expect(screen.queryByText('Build plan')).toBeNull()
  })

  test('keeps the plan row when the reasons field is not a list', () => {
    renderShape({ plan: 'full-conversion', reasons: 'serialized' })

    expect(screen.getByText('Full conversion')).toBeInTheDocument()
    expect(screen.queryByText('Reasons')).toBeNull()
  })

  test('names the pass-through plan on its row when the plan itself is blank', () => {
    renderShape({ plan: '', reasons: ['passthrough'] })

    expect(screen.getByText('Pass-through')).toBeInTheDocument()
    expect(
      screen.getByText(
        'The client body was forwarded to the channel unchanged.'
      )
    ).toBeInTheDocument()
  })
})
