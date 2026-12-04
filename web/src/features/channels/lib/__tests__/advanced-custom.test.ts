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

import {
  getAdvancedCustomConverterDefaults,
  getAdvancedCustomConverterOptions,
  isAdvancedCustomIncomingPathAllowed,
} from '../advanced-custom'

describe('advanced custom Responses to Anthropic Messages converter', () => {
  const converter = 'openai_responses_to_claude_messages'

  test('is offered on the Responses path only', () => {
    expect(
      getAdvancedCustomConverterOptions('/v1/responses').map(
        (option) => option.value
      )
    ).toContain(converter)
    expect(isAdvancedCustomIncomingPathAllowed('/v1/responses', converter)).toBe(
      true
    )
    for (const path of ['/v1/messages', '/v1/chat/completions']) {
      expect(isAdvancedCustomIncomingPathAllowed(path, converter)).toBe(false)
    }
  })

  test('defaults to the Anthropic Messages upstream with the x-api-key header', () => {
    expect(
      getAdvancedCustomConverterDefaults(converter, '/v1/responses')
    ).toEqual({
      upstream_path: '/v1/messages',
      auth: { type: 'header', name: 'x-api-key', value: '{api_key}' },
    })
  })
})
