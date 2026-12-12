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

import { buildCurlCommand, CURL_API_KEY_PLACEHOLDER } from '../curl-builder'

describe('curl builder', () => {
  it('renders a Tools search against its public endpoint', () => {
    const command = buildCurlCommand({
      path: '/v1/tools/search',
      payload: { query: 'example query' },
    })

    expect(command).toContain('curl /v1/tools/search')
    expect(command).toContain('-H "Authorization: Bearer $NEW_API_KEY"')
    expect(command).toContain('-H "Content-Type: application/json"')
    expect(command).toContain('"query": "example query"')
  })

  it('renders the System One endpoint under an absolute base URL', () => {
    const command = buildCurlCommand({
      baseUrl: 'https://api.example.com',
      path: '/systemone/v1/systemone',
      payload: { model: 'jev-latest', state: 'x', questions: {} },
    })

    expect(
      command.startsWith('curl https://api.example.com/systemone/v1/systemone')
    ).toBe(true)
  })

  it('adds each danger-zone header only when the feature is on', () => {
    const plain = buildCurlCommand({
      path: '/systemone/v1/systemone',
      payload: { model: 'jev-latest' },
    })
    expect(plain).not.toContain('TypeSafe-Danger-Zone')

    const on = buildCurlCommand({
      path: '/systemone/v1/systemone',
      payload: { model: 'jev-latest' },
      longContext: true,
      images: true,
    })
    expect(on).toContain('-H "TypeSafe-Danger-Zone-Long-Context: true"')
    expect(on).toContain('-H "TypeSafe-Danger-Zone-Images: true"')
  })

  it('sends images as multipart parts and keeps the document in the request part', () => {
    const command = buildCurlCommand({
      path: '/systemone/v1/systemone',
      payload: { model: 'jev-latest', assets: { photo: { part: 'photo' } } },
      images: true,
      files: [{ part: 'photo', path: './photo.png' }],
    })

    expect(command).toContain('-F ')
    expect(command).toContain('request=')
    expect(command).toContain('photo=@./photo.png')
    // curl derives the multipart Content-Type from the parts themselves.
    expect(command).not.toContain('Content-Type: application/json')
  })

  it('never prints a key the caller passes in', () => {
    const secret = 'sk-live-0123456789abcdef'
    const command = buildCurlCommand({
      path: '/v1/tools/search',
      apiKey: secret,
      payload: { query: 'example', echoed_key: secret },
    })

    expect(command).not.toContain(secret)
    expect(command).toContain(CURL_API_KEY_PLACEHOLDER)
  })

  it('redacts a key-shaped token even when the caller does not name it', () => {
    const command = buildCurlCommand({
      path: '/v1/tools/search',
      payload: { query: 'example', notes: 'leaked sk-abcdefgh1jkl' },
    })

    expect(command).not.toContain('sk-abcdefgh1jkl')
    expect(command).toContain(CURL_API_KEY_PLACEHOLDER)
  })

  it('escapes a single quote so the shell reads the body as one argument', () => {
    const command = buildCurlCommand({
      path: '/v1/tools/search',
      payload: { query: "it's fine" },
    })

    expect(command).toContain(`it'\\''s fine`)
  })
})
