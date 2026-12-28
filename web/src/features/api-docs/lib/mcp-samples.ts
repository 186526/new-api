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
import type { ApiSampleLanguage } from '../constants'

export type SampleContext = {
  baseUrl: string
  apiKeyEnv: string
  model: string
  /** Endpoint path with `{model}` already replaced. */
  path: string
}

export function jsonBlock(value: unknown): string {
  return JSON.stringify(value, null, 2)
}

/** Indents a JSON literal so it reads as a continuation of a shell line. */
export function indentedJson(value: unknown, prefix: string): string {
  return jsonBlock(value).replaceAll('\n', `\n${prefix}`)
}

export function curlRequest(
  url: string,
  headers: string[],
  body?: unknown
): string {
  const args = [`curl ${url}`]
  for (const header of headers) {
    args.push(`  -H "${header}"`)
  }
  if (body !== undefined) {
    const json = indentedJson(body, '     ').replaceAll("'", "'\\''")
    args.push(`  -d '${json}'`)
  }
  return args.join(' \\\n')
}

export function bearerHeaders(ctx: SampleContext): string[] {
  return [
    `Authorization: Bearer $${ctx.apiKeyEnv}`,
    'Content-Type: application/json',
  ]
}

export const SEARCH_QUERY = 'BIRD routing daemon configuration'

const MCP_PROTOCOL_VERSION = '2025-06-18'
const MCP_ACCEPT = 'application/json, text/event-stream'
const MCP_NOTIFICATION_NOTE =
  '# The notification returns HTTP 202 with no body.'

function mcpMessages(clientName: ApiSampleLanguage) {
  return {
    initialize: {
      jsonrpc: '2.0',
      id: 1,
      method: 'initialize',
      params: {
        protocolVersion: MCP_PROTOCOL_VERSION,
        capabilities: {},
        clientInfo: { name: clientName, version: '1.0' },
      },
    },
    initialized: { jsonrpc: '2.0', method: 'notifications/initialized' },
    list: { jsonrpc: '2.0', id: 2, method: 'tools/list' },
    call: {
      jsonrpc: '2.0',
      id: 3,
      method: 'tools/call',
      params: {
        name: 'web_search',
        arguments: { query: SEARCH_QUERY, count: 5 },
      },
    },
  }
}

function mcpCurlSamples(url: string, ctx: SampleContext): string {
  const messages = mcpMessages('curl')
  const headers = [...bearerHeaders(ctx), `Accept: ${MCP_ACCEPT}`]
  const initializedHeaders = [
    ...headers,
    `MCP-Protocol-Version: ${MCP_PROTOCOL_VERSION}`,
  ]

  return [
    [
      curlRequest(url, headers, messages.initialize),
      MCP_NOTIFICATION_NOTE,
      curlRequest(url, initializedHeaders, messages.initialized),
    ].join('\n'),
    curlRequest(url, initializedHeaders, messages.list),
    curlRequest(url, initializedHeaders, messages.call),
  ].join('\n\n')
}

export function mcpSamples(
  lang: ApiSampleLanguage,
  ctx: SampleContext
): string {
  const url = `${ctx.baseUrl}${ctx.path}`
  if (lang === 'curl') return mcpCurlSamples(url, ctx)

  const messages = mcpMessages('python')
  return [
    '# python -m pip install requests',
    'import os',
    'import requests',
    '',
    `url = ${JSON.stringify(url)}`,
    'headers = {',
    `    "Authorization": f"Bearer {os.environ['${ctx.apiKeyEnv}']}",`,
    `    "Accept": "${MCP_ACCEPT}",`,
    '}',
    '',
    'def rpc_result(response):',
    '    response.raise_for_status()',
    '    message = response.json()',
    '    if "error" in message:',
    '        raise RuntimeError(message["error"]["message"])',
    '    return message["result"]',
    '',
    'result = rpc_result(requests.post(',
    '    url, headers=headers, timeout=60,',
    `    json=${JSON.stringify(messages.initialize)},`,
    '))',
    'headers["MCP-Protocol-Version"] = result["protocolVersion"]',
    MCP_NOTIFICATION_NOTE,
    'requests.post(',
    '    url, headers=headers, timeout=60,',
    `    json=${JSON.stringify(messages.initialized)},`,
    ').raise_for_status()',
    '',
    'tools = rpc_result(requests.post(',
    '    url, headers=headers, timeout=60,',
    `    json=${JSON.stringify(messages.list)},`,
    '))',
    'print([tool["name"] for tool in tools["tools"]])',
    '',
    'result = rpc_result(requests.post(',
    '    url, headers=headers, timeout=60,',
    `    json=${JSON.stringify(messages.call)},`,
    '))',
    'print(result["content"])',
  ].join('\n')
}
