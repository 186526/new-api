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
import { expect, it } from 'vitest'

import { parseHookSetting } from '../hookjs-setting'

it('reports a broken document before a save', () => {
  const parsed = parseHookSetting('{"fields": [')

  expect(parsed.valid).toBe(false)
  expect(parsed.scriptErrors).toHaveLength(1)
})

it('accepts an empty setting and one script per rule', () => {
  expect(parseHookSetting('')).toEqual({
    scriptErrors: [],
    fields: [],
    valid: true,
  })
  expect(
    parseHookSetting(
      JSON.stringify({
        fields: [
          { key: 'chat', path: '', mode: 'exact', script: 'function hook(){}' },
        ],
        size: 1,
      })
    ).valid
  ).toBe(true)
})

it('names the rule whose script is missing', () => {
  const parsed = parseHookSetting(
    JSON.stringify({
      fields: [{ key: 'chat', path: '', mode: 'exact', script: 1 }],
    })
  )

  expect(parsed.valid).toBe(false)
  expect(parsed.scriptErrors).toEqual(['Field 1 has no script.'])
})
