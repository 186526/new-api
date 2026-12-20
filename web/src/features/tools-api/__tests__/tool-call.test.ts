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
import { describe, expect, it } from 'vitest'

import { buildToolPayload, withFetchRange } from '../lib/tool-call'

describe('buildToolPayload', () => {
  it('writes the range members a tools/fetch request carries', () => {
    expect(
      buildToolPayload({
        endpoint: 'tools/fetch',
        input: 'https://example.test/page',
        model: '',
        offset: 24000,
        maxChars: 8000,
        includeLinks: false,
      })
    ).toEqual({
      url: 'https://example.test/page',
      offset: 24000,
      max_chars: 8000,
      include_links: false,
    })
  })

  it('names only the range members the caller set, keeping a false include_links', () => {
    expect(
      buildToolPayload({
        endpoint: 'tools/fetch',
        input: 'https://example.test/page',
        model: '',
        includeLinks: false,
      })
    ).toEqual({ url: 'https://example.test/page', include_links: false })
  })

  it('sends the bare url when no range was set', () => {
    expect(
      buildToolPayload({
        endpoint: 'tools/fetch',
        input: 'https://example.test/page',
        model: '',
      })
    ).toEqual({ url: 'https://example.test/page' })
  })

  it('never writes range members into a moonshot/fetch body', () => {
    expect(
      buildToolPayload({
        endpoint: 'moonshot/fetch',
        input: 'https://example.test/page',
        model: '',
        offset: 24000,
        maxChars: 8000,
        includeLinks: true,
      })
    ).toEqual({ url: 'https://example.test/page' })
  })

  it('ignores the range members for a search contract', () => {
    expect(
      buildToolPayload({
        endpoint: 'tools/search',
        input: 'example query',
        model: '',
        offset: 24000,
        maxChars: 8000,
        includeLinks: true,
      })
    ).toEqual({ query: 'example query' })
  })
})

describe('withFetchRange', () => {
  it('puts the range in the fragment of the url', () => {
    expect(withFetchRange('https://example.test/page', 24000, 8000)).toBe(
      'https://example.test/page#offset=24000&max_chars=8000'
    )
  })

  it('replaces an anchor the caller already wrote', () => {
    expect(withFetchRange('https://example.test/page#install', 0, 24000)).toBe(
      'https://example.test/page#offset=0&max_chars=24000'
    )
  })
})
