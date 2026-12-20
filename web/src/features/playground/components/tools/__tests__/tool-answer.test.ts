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

import { readToolAnswer, type ToolFetchResult } from '../tool-answer'

function fetched(body: unknown): ToolFetchResult {
  const answer = readToolAnswer(
    {
      status: 200,
      ok: true,
      format: 'json',
      body: JSON.stringify(body),
      json: body,
      durationMs: 1,
      empty: false,
      invalidFormat: false,
    },
    'tools/fetch'
  )
  if (answer.kind !== 'fetch') throw new Error(`answered ${answer.kind}`)
  return answer.page
}

function markdown(body: string): ToolFetchResult {
  const answer = readToolAnswer(
    {
      status: 200,
      ok: true,
      format: 'markdown',
      body,
      durationMs: 1,
      empty: false,
      invalidFormat: false,
    },
    'moonshot/fetch'
  )
  if (answer.kind !== 'fetch') throw new Error(`answered ${answer.kind}`)
  return answer.page
}

describe('readToolAnswer fetch paging', () => {
  it('reads the range and the next offset a truncation footer names', () => {
    const page = fetched({
      title: 'Long page',
      content: [
        'The first range of the page.',
        '',
        '[TRUNCATED: showing chars 0..24000 of 128450 (18%). Remaining: 104450 chars.]',
        '',
        'Next: call web_fetch again with the same url and offset=24000 to read the rest of the page.',
      ].join('\n'),
    })

    expect(page.truncated).toBe(true)
    expect(page.nextOffset).toBe(24000)
    expect(page.totalChars).toBe(128450)
    expect(page.outline).toEqual([])
  })

  it('leaves a page that fits in one answer whole', () => {
    const page = fetched({ title: 'Short page', content: 'The whole page.' })

    expect(page.truncated).toBe(false)
    expect(page.nextOffset).toBeUndefined()
    expect(page.totalChars).toBeUndefined()
  })

  it('reads the code outline a source answer carries', () => {
    const page = fetched({
      title: 'main.go',
      content: [
        'func Config.Run(config Config) {',
        '\treturn run(config)',
        '}',
        '',
        'Code outline (go, 42 lines, 1200 chars). line marks where a declaration starts; read one with offset and max_chars.',
        '- type Config | line=3 offset=0 len=180',
        '  - func Config.Run | line=18 offset=412 len=196',
        '- func main | line=40 offset=1180 len=20',
      ].join('\n'),
    })

    expect(page.outline).toEqual([
      { kind: 'type', name: 'Config', line: 3, offset: 0, len: 180 },
      { kind: 'func', name: 'Config.Run', line: 18, offset: 412, len: 196 },
      { kind: 'func', name: 'main', line: 40, offset: 1180, len: 20 },
    ])
  })

  it('reads a heading outline whose entries name only an offset', () => {
    const page = fetched({
      title: 'Guide',
      content: [
        'Body',
        '',
        'Heading outline (offset | heading):',
        '- offset=2640 | Installation',
        '- offset=9210 | 4. Authentication & Tokens',
      ].join('\n'),
    })

    expect(page.outline).toEqual([
      { kind: 'heading', name: 'Installation', offset: 2640, len: 0 },
      {
        kind: 'heading',
        name: '4. Authentication & Tokens',
        offset: 9210,
        len: 0,
      },
    ])
  })

  it('reads a footer and an outline out of a moonshot markdown answer', () => {
    const page = markdown(
      [
        '# Guide',
        '',
        'The first range.',
        '',
        '[TRUNCATED: showing chars 0..24000 of 48000 (50%). Remaining: 24000 chars.]',
        '',
        'Next: call web_fetch again with the same url and offset=24000 to read the rest of the page.',
        '',
        'Heading outline (offset | heading):',
        '- offset=24000 | Troubleshooting',
      ].join('\n')
    )

    expect(page.markdown).toBe(true)
    expect(page.title).toBe('Guide')
    expect(page.truncated).toBe(true)
    expect(page.nextOffset).toBe(24000)
    expect(page.totalChars).toBe(48000)
    expect(page.outline).toEqual([
      { kind: 'heading', name: 'Troubleshooting', offset: 24000, len: 0 },
    ])
  })

  it('does not mistake a bullet list in the page body for an outline', () => {
    const page = fetched({
      title: 'Page',
      content: '- offset=10 | not an outline entry in the body',
    })

    expect(page.outline).toEqual([])
  })
})
