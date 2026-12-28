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
import assert from 'node:assert/strict'

import { describe, test } from 'vitest'

import { parseMarketplaceIndex } from '../lib/marketplace'

describe('marketplace index parsing', () => {
  test('keeps task, provider and request versions but ignores unknown kinds', () => {
    const versions = ['task', 'provider', 'request', 'unknown'].map((kind) => ({
      version: kind,
      path: `${kind}.js`,
      kind,
    }))
    const index = parseMarketplaceIndex({
      indexVersion: 1,
      plugins: [{ key: 'demo', name: 'Demo', versions }],
    })
    assert.deepEqual(
      index.plugins[0].versions.map((entry) => entry.kind),
      ['task', 'provider', 'request']
    )
  })

  test('keeps plugins whose kind is absent or task', () => {
    const index = parseMarketplaceIndex({
      indexVersion: 1,
      name: 'Official',
      plugins: [
        {
          key: 'no-kind',
          latest: '1.0.0',
          versions: [{ version: '1.0.0', path: 'a/plugin.js' }],
        },
        {
          key: 'task-kind',
          latest: '1.0.0',
          versions: [{ version: '1.0.0', path: 'b/plugin.js', kind: 'task' }],
        },
      ],
    })
    assert.deepEqual(
      index.plugins.map((plugin) => plugin.key),
      ['no-kind', 'task-kind']
    )
  })

  test('drops a plugin whose only version declares an unsupported kind', () => {
    const index = parseMarketplaceIndex({
      indexVersion: 1,
      plugins: [
        {
          key: 'relay-only',
          latest: '1.0.0',
          versions: [{ version: '1.0.0', path: 'a/plugin.js', kind: 'relay' }],
        },
      ],
    })
    assert.deepEqual(index.plugins, [])
  })

  test('carries the optional allowedHosts and auth declarations through', () => {
    const index = parseMarketplaceIndex({
      indexVersion: 1,
      plugins: [
        {
          key: 'doubao',
          latest: '1.0.0',
          versions: [
            {
              version: '1.0.0',
              path: 'a/plugin.js',
              sha256: 'abc',
              allowedHosts: ['ark.cn-beijing.volces.com'],
              auth: 'api_key',
            },
          ],
        },
      ],
    })
    assert.deepEqual(index.plugins[0].versions[0].allowedHosts, [
      'ark.cn-beijing.volces.com',
    ])
    assert.equal(index.plugins[0].versions[0].auth, 'api_key')
  })

  test('falls back to the first listed version when latest names an absent version', () => {
    const index = parseMarketplaceIndex({
      indexVersion: 1,
      plugins: [
        {
          key: 'doubao',
          latest: '9.9.9',
          versions: [{ version: '1.0.0', path: 'a/plugin.js' }],
        },
      ],
    })
    assert.equal(index.plugins[0].latest, '1.0.0')
  })

  test('skips malformed plugin entries instead of failing the whole source', () => {
    const index = parseMarketplaceIndex({
      indexVersion: 1,
      plugins: [
        null,
        { name: 'no key' },
        { key: 'no-versions', versions: [] },
        {
          key: 'ok',
          latest: '1.0.0',
          versions: [{ version: '1.0.0', path: 'a.js' }],
        },
      ],
    })
    assert.deepEqual(
      index.plugins.map((plugin) => plugin.key),
      ['ok']
    )
  })

  test('rejects an index version newer than this gateway understands', () => {
    assert.throws(
      () => parseMarketplaceIndex({ indexVersion: 2, plugins: [] }),
      /unsupported indexVersion 2/
    )
  })

  test('rejects a payload with no indexVersion', () => {
    assert.throws(
      () => parseMarketplaceIndex({ plugins: [] }),
      /missing indexVersion/
    )
  })

  test('rejects a non-object payload', () => {
    assert.throws(() => parseMarketplaceIndex('<html>'), /not an object/)
  })

  test('keeps a present icon string after trim', () => {
    const index = parseMarketplaceIndex({
      indexVersion: 1,
      plugins: [
        {
          key: 'sora',
          latest: '1.0.0',
          icon: '  Sora.Color  ',
          versions: [{ version: '1.0.0', path: 'a/plugin.js' }],
        },
      ],
    })
    assert.equal(index.plugins[0].icon, 'Sora.Color')
  })

  test('omits icon when the field is absent', () => {
    const index = parseMarketplaceIndex({
      indexVersion: 1,
      plugins: [
        {
          key: 'sora',
          latest: '1.0.0',
          versions: [{ version: '1.0.0', path: 'a/plugin.js' }],
        },
      ],
    })
    assert.equal(index.plugins[0].icon, undefined)
  })

  test('drops a non-string icon', () => {
    const index = parseMarketplaceIndex({
      indexVersion: 1,
      plugins: [
        {
          key: 'sora',
          latest: '1.0.0',
          icon: 12,
          versions: [{ version: '1.0.0', path: 'a/plugin.js' }],
        },
      ],
    })
    assert.equal(index.plugins[0].icon, undefined)
  })

  test('keeps a bare string description from a legacy index', () => {
    const index = parseMarketplaceIndex({
      indexVersion: 1,
      plugins: [
        {
          key: 'kling',
          latest: '1.0.0',
          description: 'Video generation via Kling API',
          versions: [{ version: '1.0.0', path: 'a/plugin.js' }],
        },
      ],
    })
    assert.equal(index.plugins[0].description, 'Video generation via Kling API')
  })

  test('keeps a LocalizedText object description from a current index', () => {
    const index = parseMarketplaceIndex({
      indexVersion: 1,
      plugins: [
        {
          key: 'kling',
          latest: '1.0.0',
          description: {
            en: 'Video generation via Kling API',
            zh: '可灵视频生成',
          },
          versions: [{ version: '1.0.0', path: 'a/plugin.js' }],
        },
      ],
    })
    assert.deepEqual(index.plugins[0].description, {
      en: 'Video generation via Kling API',
      zh: '可灵视频生成',
    })
  })

  test('omits a non-string, non-object description', () => {
    const index = parseMarketplaceIndex({
      indexVersion: 1,
      plugins: [
        {
          key: 'kling',
          latest: '1.0.0',
          description: 12,
          versions: [{ version: '1.0.0', path: 'a/plugin.js' }],
        },
      ],
    })
    assert.equal(index.plugins[0].description, undefined)
  })

  test('drops an icon longer than 128 characters', () => {
    const index = parseMarketplaceIndex({
      indexVersion: 1,
      plugins: [
        {
          key: 'sora',
          latest: '1.0.0',
          icon: 'A'.repeat(129),
          versions: [{ version: '1.0.0', path: 'a/plugin.js' }],
        },
      ],
    })
    assert.equal(index.plugins[0].icon, undefined)
  })

  test('drops an inline data URI icon so logos only come from sidecar files', () => {
    const index = parseMarketplaceIndex({
      indexVersion: 1,
      plugins: [
        {
          key: 'sunoapi',
          latest: '1.0.0',
          icon: 'data:image/png;base64,iVBORw0KGgo=',
          versions: [{ version: '1.0.0', path: 'a/plugin.js' }],
        },
      ],
    })
    assert.equal(index.plugins[0].icon, undefined)
  })

  test('drops a remote http icon so the marketplace page cannot beacon the author', () => {
    const index = parseMarketplaceIndex({
      indexVersion: 1,
      plugins: [
        {
          key: 'sunoapi',
          latest: '1.0.0',
          icon: 'https://evil.example/icon.png',
          versions: [{ version: '1.0.0', path: 'a/plugin.js' }],
        },
      ],
    })
    assert.equal(index.plugins[0].icon, undefined)
  })

  test('keeps an iconFile entry pointing at an svg or png and drops other extensions', () => {
    const index = parseMarketplaceIndex({
      indexVersion: 1,
      plugins: [
        {
          key: 'incho',
          latest: '1.0.1',
          iconFile: { path: ' plugins/tasks/incho/icon.svg ', sha256: 'abc' },
          versions: [{ version: '1.0.1', path: 'a/plugin.js' }],
        },
        {
          key: 'other',
          latest: '1.0.0',
          iconFile: { path: 'plugins/tasks/other/icon.js' },
          versions: [{ version: '1.0.0', path: 'b/plugin.js' }],
        },
      ],
    })
    assert.deepEqual(index.plugins[0].iconFile, {
      path: 'plugins/tasks/incho/icon.svg',
      sha256: 'abc',
    })
    assert.equal(index.plugins[1].iconFile, undefined)
  })

  test('keeps a version baseUrl after trim and omits a blank one', () => {
    const index = parseMarketplaceIndex({
      indexVersion: 1,
      plugins: [
        {
          key: 'sunoapi',
          latest: '1.1.0',
          versions: [
            {
              version: '1.1.0',
              path: 'a/plugin.js',
              baseUrl: ' http://127.0.0.1:8000 ',
            },
            { version: '1.0.0', path: 'b/plugin.js', baseUrl: '   ' },
          ],
        },
      ],
    })
    assert.equal(index.plugins[0].versions[0].baseUrl, 'http://127.0.0.1:8000')
    assert.equal(index.plugins[0].versions[1].baseUrl, undefined)
  })
})
