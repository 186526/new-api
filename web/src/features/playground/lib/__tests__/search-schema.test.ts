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

import { playgroundSearchSchema } from '../search-schema'

const parse = (search: Record<string, string>) =>
  playgroundSearchSchema.parse(search)

describe('playground search schema', () => {
  it('accepts every playground mode', () => {
    for (const mode of ['chat', 'tools', 'systemone']) {
      expect(parse({ mode }).mode).toBe(mode)
    }
  })

  it('drops an unknown mode instead of failing the navigation', () => {
    expect(parse({ mode: 'workbench' }).mode).toBeUndefined()
  })

  it('resolves a contract name and its public path to the same endpoint', () => {
    expect(parse({ endpoint: 'tools/search' }).endpoint).toBe('tools/search')
    expect(parse({ endpoint: '/v1/tools/search' }).endpoint).toBe(
      'tools/search'
    )
    expect(parse({ endpoint: '/moonshot.service/v1/fetch' }).endpoint).toBe(
      'moonshot/fetch'
    )
  })

  it('drops an endpoint outside the contract table', () => {
    expect(parse({ endpoint: '/v1/unknown' }).endpoint).toBeUndefined()
  })

  it('keeps the model only for Alpha Search, which is the only contract using it', () => {
    expect(
      parse({ endpoint: 'alpha/search', model: 'example-model' }).model
    ).toBe('example-model')
    expect(
      parse({ endpoint: 'tools/search', model: 'example-model' }).model
    ).toBe(undefined)
  })

  it('trims the group and rejects an empty or overlong model', () => {
    expect(parse({ group: '  trial  ' }).group).toBe('trial')
    expect(parse({ group: 'x'.repeat(256) }).group).toBeUndefined()
    expect(
      parse({ endpoint: 'alpha/search', model: '   ' }).model
    ).toBeUndefined()
  })

  it('falls back to an empty search when a parameter has the wrong shape', () => {
    const parsed = playgroundSearchSchema.parse({
      mode: 'tools',
      group: 42,
      model: null,
    })

    expect(parsed.mode).toBe('tools')
    expect(parsed.group).toBeUndefined()
    expect(parsed.model).toBeUndefined()
    expect(parsed.endpoint).toBeUndefined()
  })
})
