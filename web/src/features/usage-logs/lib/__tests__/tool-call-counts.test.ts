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

import { getToolCallCounts } from '../format'

describe('tool call counts', () => {
  test('counts the searches and fetches a request ran', () => {
    expect(
      getToolCallCounts({
        server_tool_calls: [
          {
            tool: 'web_search',
            contract: 'tools/search',
            outcome: 'success',
            cache_hit: false,
            channel_id: 0,
            quota: 10,
            model: 'tools-search',
          },
          {
            tool: 'web_search',
            contract: 'tools/search',
            outcome: 'empty',
            cache_hit: false,
            channel_id: 0,
            quota: 0,
            model: 'tools-search',
          },
          {
            tool: 'web_fetch',
            contract: 'tools/fetch',
            outcome: 'success',
            cache_hit: true,
            channel_id: 0,
            quota: 5,
            model: 'tools-fetch',
          },
        ],
      })
    ).toEqual({ search: 2, fetch: 1 })
  })

  test('answers nothing for a log without tool calls', () => {
    expect(getToolCallCounts(null)).toEqual({ search: 0, fetch: 0 })
    expect(getToolCallCounts({})).toEqual({ search: 0, fetch: 0 })
  })
})
