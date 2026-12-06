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
import { describe, expect, test } from 'vitest'

import { parseStreamFrame } from '../stream-utils'

const trace = [
  {
    tool: 'web_search',
    query: 'weather tomorrow',
    status: 'ok',
    results_count: 1,
    results: [{ title: 'Forecast', url: 'https://weather.example/' }],
  },
]

describe('parseStreamFrame server tool trace', () => {
  test('returns the trace with no updates when the frame carries only tools', () => {
    const frame = parseStreamFrame(
      JSON.stringify({ newapi_server_tools: trace })
    )

    expect(frame.updates).toEqual([])
    expect(frame.serverTools).toEqual(trace)
  })

  test('keeps content updates and the trace from one frame', () => {
    const frame = parseStreamFrame(
      JSON.stringify({
        newapi_server_tools: trace,
        choices: [{ delta: { content: 'Answer' } }],
      })
    )

    expect(frame.updates).toEqual([{ type: 'content', chunk: 'Answer' }])
    expect(frame.serverTools).toEqual(trace)
  })

  test('reports no trace when the frame is a regular content chunk', () => {
    const frame = parseStreamFrame(
      JSON.stringify({ choices: [{ delta: { content: 'Answer' } }] })
    )

    expect(frame.updates).toEqual([{ type: 'content', chunk: 'Answer' }])
    expect(frame.serverTools).toBeNull()
  })

  test('returns empty results for invalid JSON instead of throwing', () => {
    expect(parseStreamFrame('not json')).toEqual({
      updates: [],
      serverTools: null,
    })
  })

  test('ignores a trace field that is not an array', () => {
    const frame = parseStreamFrame(
      JSON.stringify({ newapi_server_tools: 'unexpected' })
    )

    expect(frame.serverTools).toBeNull()
  })
})
