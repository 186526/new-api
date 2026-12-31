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
import { screen, waitFor } from '@testing-library/react'
import { it, expect } from 'vitest'

import {
  fetchRequest,
  ready,
  runButton,
  show,
} from './playground-systemone-fixture'

it.each([
  ['openai_decisions', '/pg/decisions'],
  ['gemini_decisions', '/pg/v1beta/decisions'],
  ['systemone', '/pg/systemone/v1/systemone'],
])(
  'previews and submits %s with session group headers',
  async (protocol, path) => {
    const user = show()
    await ready()
    await user.selectOptions(
      screen.getByRole('combobox', { name: 'Protocol' }),
      protocol
    )
    fetchRequest.mockResolvedValueOnce(
      Response.json({ success: true, data: { body: { model: 'jev-stable' } } })
    )
    await user.click(screen.getByRole('button', { name: 'Conversion preview' }))
    expect(fetchRequest.mock.calls.map(([url]) => url)).not.toContain(path)
    const preview = fetchRequest.mock.calls.at(-1)
    expect(preview?.[0]).toBe('/pg/decisions/preview')
    const payload = JSON.parse(String(preview?.[1]?.body))
    expect(payload.protocol).toBe(protocol)
    expect(payload.request.model).toBe('jev-stable')
    expect(payload.request).not.toHaveProperty('group')
    expect(Array.isArray(payload.request.questions)).toBe(
      protocol === 'openai_decisions'
    )
    await waitFor(() => expect(runButton()).toBeEnabled())
    fetchRequest.mockResolvedValueOnce(
      Response.json({ model: 'jev-stable', answers: {} })
    )
    await user.click(runButton())
    const actual = fetchRequest.mock.calls.at(-1)
    expect(actual?.[0]).toBe(path)
    expect(actual?.[1]?.headers).toMatchObject({
      'X-Playground-Group': 'trial',
    })
    expect(JSON.parse(String(actual?.[1]?.body))).toEqual(payload.request)
  }
)
