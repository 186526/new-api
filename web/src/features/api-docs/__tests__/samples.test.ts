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

import { API_PROTOCOLS } from '../constants'
import {
  pickModelsByProtocol,
  resolveBaseUrl,
  resolveEndpointPath,
  withModelInPath,
} from '../lib/models'
import { buildEndpointSample } from '../lib/samples'

const sampleContext = {
  baseUrl: 'https://gateway.example.com',
  apiKeyEnv: 'NEW_API_KEY',
  model: 'test-model',
  path: '/v1/chat/completions',
}

it.each([
  ['POST', '/v1/tokenize', '"input"'],
  ['POST', '/v1/messages/count_tokens', 'anthropic-version'],
  ['GET', '/v1/responses', 'response.create'],
  ['GET', '/v1/realtime', '?model='],
  ['GET', '/v1/realtime/translations', '?model='],
  ['POST', '/v1/tools/safeguard', 'tool_uses'],
  ['POST', '/v1/files', 'batch.jsonl'],
  ['GET', '/v1/files/{file_id}/content', 'FILE_ID'],
  ['POST', '/v1/batches', 'completion_window'],
  ['POST', '/v1/batches/{batch_id}/cancel', 'BATCH_ID'],
  ['GET', '/v1/batches/{batch_id}/output', 'BATCH_ID'],
  ['GET', '/v1/responses/{response_id}', 'RESPONSE_ID'],
  ['DELETE', '/v1/responses/{response_id}', 'RESPONSE_ID'],
])('documents %s %s in both example languages', (method, path, expected) => {
  const endpoint = API_PROTOCOLS.flatMap((protocol) => protocol.endpoints).find(
    (entry) => entry.method === method && entry.path === path
  )
  if (!endpoint) throw new Error(path)
  for (const language of ['curl', 'python'] as const) {
    const sample = buildEndpointSample(endpoint.id, language, {
      ...sampleContext,
      path,
    })
    expect(sample).toContain(expected)
    expect(sample).toContain(sampleContext.apiKeyEnv)
    expect(sample).not.toContain('{response_id}')
  }
})

describe('resolveBaseUrl', () => {
  it('reads server_address and drops the trailing slash', () => {
    expect(
      resolveBaseUrl({ server_address: 'https://gateway.example.com/' })
    ).toBe('https://gateway.example.com')
  })

  it('falls back to the origin when status has no address', () => {
    const fallback = resolveBaseUrl(null)
    expect(fallback.startsWith('http')).toBe(true)
  })
})

describe('pickModelsByProtocol', () => {
  it('uses the real model name when the catalog lists one for the protocol', () => {
    const picked = pickModelsByProtocol(API_PROTOCOLS, [
      {
        id: 1,
        model_name: 'real-chat-model',
        quota_type: 0,
        model_ratio: 1,
        completion_ratio: 1,
        enable_groups: [],
        supported_endpoint_types: ['openai'],
      },
    ])

    expect(picked['openai-chat']).toBe('real-chat-model')
  })

  it('keeps the documented fallback for a protocol the catalog does not serve', () => {
    const picked = pickModelsByProtocol(API_PROTOCOLS, [])
    const systemOne = API_PROTOCOLS.find((p) => p.id === 'systemone')

    expect(picked['systemone']).toBe(systemOne?.fallbackModel)
  })
})

describe('resolveEndpointPath', () => {
  it('prefers the path the backend reports for the endpoint type', () => {
    expect(
      resolveEndpointPath('/v1/chat/completions', 'openai', {
        openai: { path: '/v1/moved' },
      })
    ).toBe('/v1/moved')
  })

  it('keeps the documented path when the backend reports none', () => {
    expect(resolveEndpointPath('/v1/messages', 'anthropic', {})).toBe(
      '/v1/messages'
    )
  })
})

describe('withModelInPath', () => {
  it('replaces the model placeholder in a Gemini path', () => {
    expect(
      withModelInPath('/v1beta/models/{model}:generateContent', 'gemini-x')
    ).toBe('/v1beta/models/gemini-x:generateContent')
  })
})

describe('buildEndpointSample', () => {
  it('builds a chat completion curl that posts to the documented path', () => {
    const sample = buildEndpointSample(
      'chat-completions',
      'curl',
      sampleContext
    )

    expect(sample).toContain('https://gateway.example.com/v1/chat/completions')
    expect(sample).toContain('Authorization: Bearer $NEW_API_KEY')
    expect(sample).toContain('"model": "test-model"')
  })

  it('builds a chat completion python sample that imports os before reading the key', () => {
    const sample = buildEndpointSample(
      'chat-completions',
      'python',
      sampleContext
    )
    const lines = sample?.split('\n') ?? []

    expect(lines[0]).toBe('import os')
    expect(lines.indexOf('from openai import OpenAI')).toBeGreaterThan(0)
  })

  it('documents the System One request body with model, state and questions', () => {
    const sample = buildEndpointSample(
      'systemone-decide',
      'curl',
      sampleContext
    )

    expect(sample).toContain('"model":')
    expect(sample).toContain('"state":')
    expect(sample).toContain('"questions":')
    expect(sample).toContain('"type": "choice"')
  })

  it('describes the Moonshot fetch answer as text rather than JSON', () => {
    const sample = buildEndpointSample('moonshot-fetch', 'curl', sampleContext)

    expect(sample).toContain('text/markdown')
    expect(sample).not.toContain('json.loads')
  })

  it.each([
    [
      'tools-search',
      '/v1/tools/search',
      { query: expect.any(String), count: 10 },
    ],
    ['tools-fetch', '/v1/tools/fetch', { url: 'https://example.com/' }],
    [
      'alpha-search',
      '/v1/alpha/search',
      {
        model: 'test-model',
        commands: { search_query: [{ q: expect.any(String) }] },
      },
    ],
    [
      'moonshot-search',
      '/moonshot.service/v1/search',
      { text_query: expect.any(String), num_results: 5 },
    ],
    [
      'moonshot-fetch',
      '/moonshot.service/v1/fetch',
      { url: 'https://example.com/' },
    ],
  ] as const)(
    'builds matching curl and Python requests for %s',
    (id, path, body) => {
      const context = { ...sampleContext, path }
      const curl = buildEndpointSample(id, 'curl', context)
      const python = buildEndpointSample(id, 'python', context)
      const url = `${sampleContext.baseUrl}${path}`
      expect(curl).toContain(url)
      expect(python).toContain(url)
      expect(python).toContain('response.raise_for_status()')
      expect(JSON.parse(curl?.match(/-d '([\s\S]*)'$/)?.[1] ?? '')).toEqual(
        body
      )
      expect(JSON.parse(python?.match(/json=(.*),/)?.[1] ?? '')).toEqual(body)
    }
  )

  it('builds three MCP request stages without a model', () => {
    const sample = buildEndpointSample('mcp', 'curl', {
      ...sampleContext,
      path: '/mcp',
    })
    const stages = sample?.split('\n\n') ?? []
    const requests = stages.map((stage) => stage.split(/\n(?=curl )/))
    const messages = requests.map((commands) =>
      commands.map((command) =>
        JSON.parse(command.match(/-d '([^']+)'/)?.[1] ?? '')
      )
    )
    const [initialize, ...subsequentRequests] = requests.flat()

    expect(initialize).not.toContain('MCP-Protocol-Version')
    for (const request of subsequentRequests) {
      expect(request).toContain('MCP-Protocol-Version: 2025-06-18')
    }

    expect(messages).toEqual([
      [
        {
          jsonrpc: '2.0',
          id: 1,
          method: 'initialize',
          params: {
            protocolVersion: '2025-06-18',
            capabilities: {},
            clientInfo: { name: 'curl', version: '1.0' },
          },
        },
        { jsonrpc: '2.0', method: 'notifications/initialized' },
      ],
      [{ jsonrpc: '2.0', id: 2, method: 'tools/list' }],
      [
        {
          jsonrpc: '2.0',
          id: 3,
          method: 'tools/call',
          params: {
            name: 'web_search',
            arguments: { query: expect.any(String), count: 5 },
          },
        },
      ],
    ])
    expect(sample).not.toContain('model')
    for (const stage of stages) {
      expect(stage).toContain('https://gateway.example.com/mcp')
      expect(stage).toContain('Authorization: Bearer $NEW_API_KEY')
      expect(stage).toContain('Accept: application/json, text/event-stream')
    }
  })

  it('builds Python requests for the MCP 2025-06-18 handshake and tool call', () => {
    const sample = buildEndpointSample('mcp', 'python', {
      ...sampleContext,
      path: '/mcp',
    })
    const messages = Array.from(
      sample?.matchAll(/^ {4}json=(.*),$/gm) ?? [],
      (body) => JSON.parse(body[1])
    )

    expect(messages).toEqual([
      {
        jsonrpc: '2.0',
        id: 1,
        method: 'initialize',
        params: {
          protocolVersion: '2025-06-18',
          capabilities: {},
          clientInfo: { name: 'python', version: '1.0' },
        },
      },
      { jsonrpc: '2.0', method: 'notifications/initialized' },
      { jsonrpc: '2.0', id: 2, method: 'tools/list' },
      {
        jsonrpc: '2.0',
        id: 3,
        method: 'tools/call',
        params: {
          name: 'web_search',
          arguments: { query: expect.any(String), count: 5 },
        },
      },
    ])
    expect(sample).toContain('https://gateway.example.com/mcp')
    expect(sample).toContain(
      'headers["MCP-Protocol-Version"] = result["protocolVersion"]'
    )
    expect(sample).toContain('HTTP 202 with no body')
    expect(sample).toContain("os.environ['NEW_API_KEY']")
    expect(sample).not.toContain('model')
  })

  it('returns null for an endpoint without a written sample', () => {
    expect(
      buildEndpointSample('unknown-endpoint', 'curl', sampleContext)
    ).toBeNull()
  })
})
