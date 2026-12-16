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
import {
  API_PROTOCOLS,
  type ApiProtocolId,
  type ApiQuickStartEntry,
  type ApiSampleLanguage,
} from '../constants'

export type SampleContext = {
  baseUrl: string
  apiKeyEnv: string
  model: string
  /** Endpoint path with `{model}` already replaced. */
  path: string
}

/** What the quick start asks every client, short enough to retype. */
export const QUICK_START_PROMPT = 'Say hi in five words.'

/** What a client answers the quick start prompt, shown as the expected reply. */
const QUICK_START_REPLY = 'Hi, glad to meet you.'

const CHAT_PROMPT = 'Summarize the CAP theorem in two sentences.'

const SYSTEM_ONE_BODY = {
  model: 'jev-latest',
  state:
    'A queue drops messages when the consumer is slower than the producer.',
  questions: {
    verdict: {
      type: 'choice',
      instructions: 'Is the queue lossy?',
      criteria: {
        lossy: 'Messages can be lost.',
        reliable: 'No message is lost.',
      },
    },
    confidence: {
      type: 'score',
      instructions: 'How sure are you about the verdict?',
      criteria: ['unsure', 'fairly sure', 'certain'],
    },
  },
}

function jsonBlock(value: unknown): string {
  return JSON.stringify(value, null, 2)
}

/** Indents a JSON literal so it reads as a continuation of a shell line. */
function indentedJson(value: unknown, prefix: string): string {
  return jsonBlock(value).replaceAll('\n', `\n${prefix}`)
}

function curlRequest(url: string, headers: string[], body?: unknown): string {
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

function bearerHeaders(ctx: SampleContext): string[] {
  return [
    `Authorization: Bearer $${ctx.apiKeyEnv}`,
    'Content-Type: application/json',
  ]
}

// ---------------------------------------------------------------------------
// OpenAI Chat Completions
// ---------------------------------------------------------------------------

function chatSamples(lang: ApiSampleLanguage, ctx: SampleContext): string {
  const body = {
    model: ctx.model,
    messages: [{ role: 'user', content: CHAT_PROMPT }],
  }

  if (lang === 'curl') {
    return curlRequest(`${ctx.baseUrl}${ctx.path}`, bearerHeaders(ctx), body)
  }

  return [
    'import os',
    'from openai import OpenAI',
    '',
    'client = OpenAI(',
    `    base_url="${ctx.baseUrl}/v1",`,
    `    api_key=os.environ["${ctx.apiKeyEnv}"],`,
    ')',
    '',
    'completion = client.chat.completions.create(',
    `    model="${ctx.model}",`,
    `    messages=[{"role": "user", "content": "${CHAT_PROMPT}"}],`,
    ')',
    '',
    'print(completion.choices[0].message.content)',
  ].join('\n')
}

function chatModelsSamples(
  lang: ApiSampleLanguage,
  ctx: SampleContext
): string {
  if (lang === 'curl') {
    return curlRequest(`${ctx.baseUrl}${ctx.path}`, [
      `Authorization: Bearer $${ctx.apiKeyEnv}`,
    ])
  }
  return [
    'import os',
    'import requests',
    '',
    'response = requests.get(',
    `    "${ctx.baseUrl}${ctx.path}",`,
    `    headers={"Authorization": f"Bearer {os.environ['${ctx.apiKeyEnv}']}"},`,
    '    timeout=30,',
    ')',
    'print(response.json()["data"][0]["id"])',
  ].join('\n')
}

// ---------------------------------------------------------------------------
// OpenAI Responses
// ---------------------------------------------------------------------------

function responsesSamples(lang: ApiSampleLanguage, ctx: SampleContext): string {
  const body = { model: ctx.model, input: CHAT_PROMPT }

  if (lang === 'curl') {
    return curlRequest(`${ctx.baseUrl}${ctx.path}`, bearerHeaders(ctx), body)
  }
  return [
    'import os',
    'from openai import OpenAI',
    '',
    'client = OpenAI(',
    `    base_url="${ctx.baseUrl}/v1",`,
    `    api_key=os.environ["${ctx.apiKeyEnv}"],`,
    ')',
    '',
    'response = client.responses.create(',
    `    model="${ctx.model}",`,
    `    input="${CHAT_PROMPT}",`,
    ')',
    '',
    'print(response.output_text)',
  ].join('\n')
}

function responsesCompactSamples(
  lang: ApiSampleLanguage,
  ctx: SampleContext
): string {
  const body = {
    model: ctx.model,
    input: [{ role: 'user', content: CHAT_PROMPT }],
  }

  if (lang === 'curl') {
    return [
      '# Sends the conversation so far and stores the compacted form the next',
      '# request reuses. Keep the returned encrypted_content verbatim.',
      curlRequest(`${ctx.baseUrl}${ctx.path}`, bearerHeaders(ctx), body),
    ].join('\n')
  }
  return [
    'import os',
    'import requests',
    '',
    `response = requests.post(`,
    `    "${ctx.baseUrl}${ctx.path}",`,
    `    headers={"Authorization": f"Bearer {os.environ['${ctx.apiKeyEnv}']}"},`,
    '    json={',
    `        "model": "${ctx.model}",`,
    '        "input": [{"role": "user", "content": ' + `"${CHAT_PROMPT}"}],`,
    '    },',
    '    timeout=120,',
    ')',
    'print(response.json()["output"])',
  ].join('\n')
}

// ---------------------------------------------------------------------------
// Anthropic Messages
// ---------------------------------------------------------------------------

function anthropicSamples(lang: ApiSampleLanguage, ctx: SampleContext): string {
  const body = {
    model: ctx.model,
    max_tokens: 1024,
    messages: [{ role: 'user', content: CHAT_PROMPT }],
  }

  if (lang === 'curl') {
    return curlRequest(
      `${ctx.baseUrl}${ctx.path}`,
      [
        `x-api-key: $${ctx.apiKeyEnv}`,
        'anthropic-version: 2023-06-01',
        'Content-Type: application/json',
      ],
      body
    )
  }
  return [
    'import os',
    'import anthropic',
    '',
    'client = anthropic.Anthropic(',
    `    base_url="${ctx.baseUrl}",`,
    `    api_key=os.environ["${ctx.apiKeyEnv}"],`,
    ')',
    '',
    'message = client.messages.create(',
    `    model="${ctx.model}",`,
    '    max_tokens=1024,',
    `    messages=[{"role": "user", "content": "${CHAT_PROMPT}"}],`,
    ')',
    '',
    'print(message.content[0].text)',
  ].join('\n')
}

// ---------------------------------------------------------------------------
// Gemini generateContent
// ---------------------------------------------------------------------------

function geminiSamples(lang: ApiSampleLanguage, ctx: SampleContext): string {
  const body = { contents: [{ parts: [{ text: CHAT_PROMPT }] }] }

  if (lang === 'curl') {
    return [
      `curl "${ctx.baseUrl}${ctx.path}?key=$${ctx.apiKeyEnv}" \\`,
      '  -H "Content-Type: application/json" \\',
      `  -d '${indentedJson(body, '     ')}'`,
    ].join('\n')
  }
  return [
    'import os',
    'import requests',
    '',
    'response = requests.post(',
    `    "${ctx.baseUrl}${ctx.path}",`,
    `    params={"key": os.environ["${ctx.apiKeyEnv}"]},`,
    '    json={"contents": [{"parts": [{"text": ' + `"${CHAT_PROMPT}"}]}]},`,
    '    timeout=120,',
    ')',
    'print(response.json()["candidates"][0]["content"]["parts"][0]["text"])',
  ].join('\n')
}

// ---------------------------------------------------------------------------
// System One
// ---------------------------------------------------------------------------

function systemOneModelsSamples(
  lang: ApiSampleLanguage,
  ctx: SampleContext
): string {
  if (lang === 'curl') {
    return curlRequest(`${ctx.baseUrl}${ctx.path}`, [
      `Authorization: Bearer $${ctx.apiKeyEnv}`,
    ])
  }
  return [
    'import os',
    'import requests',
    '',
    'response = requests.get(',
    `    "${ctx.baseUrl}${ctx.path}",`,
    `    headers={"Authorization": f"Bearer {os.environ['${ctx.apiKeyEnv}']}"},`,
    '    timeout=30,',
    ')',
    'print([model["name"] for model in response.json()["models"]])',
  ].join('\n')
}

function systemOneDecideSamples(
  lang: ApiSampleLanguage,
  ctx: SampleContext
): string {
  const body = { ...SYSTEM_ONE_BODY, model: ctx.model }

  if (lang === 'curl') {
    return curlRequest(`${ctx.baseUrl}${ctx.path}`, bearerHeaders(ctx), body)
  }
  return [
    'import os',
    'import requests',
    '',
    'body = {',
    `    "model": "${ctx.model}",`,
    `    "state": "${SYSTEM_ONE_BODY.state}",`,
    '    "questions": {',
    '        "verdict": {',
    '            "type": "choice",',
    '            "instructions": "Is the queue lossy?",',
    '            "criteria": {"lossy": "Messages can be lost.", "reliable": "No message is lost."},',
    '        },',
    '        "confidence": {',
    '            "type": "score",',
    '            "instructions": "How sure are you about the verdict?",',
    '            "criteria": ["unsure", "fairly sure", "certain"],',
    '        },',
    '    },',
    '}',
    '',
    'response = requests.post(',
    `    "${ctx.baseUrl}${ctx.path}",`,
    `    headers={"Authorization": f"Bearer {os.environ['${ctx.apiKeyEnv}']}"},`,
    '    json=body,',
    '    timeout=120,',
    ')',
    'print(response.json()["answers"]["verdict"]["choice"])',
  ].join('\n')
}

// ---------------------------------------------------------------------------
// Moonshot Service
// ---------------------------------------------------------------------------

type ToolSample = {
  body: Record<string, unknown>
  pythonOutput: string[]
  curlNote?: string
}

function toolSample(
  lang: ApiSampleLanguage,
  ctx: SampleContext,
  sample: ToolSample
): string {
  const url = `${ctx.baseUrl}${ctx.path}`
  if (lang === 'curl') {
    const command = curlRequest(url, bearerHeaders(ctx), sample.body)
    return sample.curlNote ? `${sample.curlNote}\n${command}` : command
  }
  return [
    'import os',
    'import requests',
    '',
    'response = requests.post(',
    `    ${JSON.stringify(url)},`,
    `    headers={"Authorization": f"Bearer {os.environ['${ctx.apiKeyEnv}']}"},`,
    `    json=${JSON.stringify(sample.body)},`,
    '    timeout=60,',
    ')',
    'response.raise_for_status()',
    ...sample.pythonOutput,
  ].join('\n')
}

const SEARCH_QUERY = 'BIRD routing daemon configuration'
const FETCH_URL = 'https://example.com/'

function moonshotSearchSamples(lang: ApiSampleLanguage, ctx: SampleContext) {
  return toolSample(lang, ctx, {
    body: { text_query: SEARCH_QUERY, num_results: 5 },
    pythonOutput: [
      'for result in response.json()["search_results"]:',
      '    print(result["title"], result["url"])',
    ],
  })
}

function moonshotFetchSamples(lang: ApiSampleLanguage, ctx: SampleContext) {
  return toolSample(lang, ctx, {
    body: { url: FETCH_URL },
    curlNote: '# The response is text/markdown, not JSON.',
    pythonOutput: ['print(response.text[:500])'],
  })
}

function deepSeekSearchSamples(lang: ApiSampleLanguage, ctx: SampleContext) {
  return toolSample(lang, ctx, {
    body: { query: SEARCH_QUERY, count: 10 },
    pythonOutput: [
      'for result in response.json()["results"]:',
      '    print(result["title"], result["url"])',
    ],
  })
}

function deepSeekFetchSamples(lang: ApiSampleLanguage, ctx: SampleContext) {
  return toolSample(lang, ctx, {
    body: { url: FETCH_URL },
    pythonOutput: ['print(response.json()["content"][:500])'],
  })
}

function alphaSearchSamples(lang: ApiSampleLanguage, ctx: SampleContext) {
  return toolSample(lang, ctx, {
    body: {
      model: ctx.model,
      commands: { search_query: [{ q: SEARCH_QUERY }] },
    },
    pythonOutput: ['print(response.json())'],
  })
}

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

function mcpSamples(lang: ApiSampleLanguage, ctx: SampleContext): string {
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

const SAMPLE_BUILDERS: Record<
  string,
  (lang: ApiSampleLanguage, ctx: SampleContext) => string
> = {
  'chat-completions': chatSamples,
  models: chatModelsSamples,
  responses: responsesSamples,
  'responses-compact': responsesCompactSamples,
  messages: anthropicSamples,
  'generate-content': geminiSamples,
  'systemone-models': systemOneModelsSamples,
  'systemone-decide': systemOneDecideSamples,
  'moonshot-search': moonshotSearchSamples,
  'moonshot-fetch': moonshotFetchSamples,
  'tools-search': deepSeekSearchSamples,
  'tools-fetch': deepSeekFetchSamples,
  'alpha-search': alphaSearchSamples,
  mcp: mcpSamples,
}

/** The runnable example for one endpoint, or null when none is written yet. */
export function buildEndpointSample(
  endpointId: string,
  lang: ApiSampleLanguage,
  ctx: SampleContext
): string | null {
  const builder = SAMPLE_BUILDERS[endpointId]
  return builder ? builder(lang, ctx) : null
}

// ---------------------------------------------------------------------------
// Quick start: one real conversation per entry point
// ---------------------------------------------------------------------------

/** Documented first path of a protocol; the quick start does not resolve it. */
function firstPathOf(protocolId: ApiProtocolId): string {
  const protocol = API_PROTOCOLS.find((entry) => entry.id === protocolId)
  return protocol?.endpoints[0]?.path ?? ''
}

function quickStartCurl(ctx: SampleContext): string {
  const body = {
    model: ctx.model,
    messages: [{ role: 'user', content: QUICK_START_PROMPT }],
  }
  const path = firstPathOf('openai-chat')
  return curlRequest(`${ctx.baseUrl}${path}`, bearerHeaders(ctx), body)
}

function quickStartOpenAiSdk(ctx: SampleContext): string {
  return [
    '# pip install openai',
    'import os',
    'from openai import OpenAI',
    '',
    'client = OpenAI(',
    `    base_url="${ctx.baseUrl}/v1",`,
    `    api_key=os.environ["${ctx.apiKeyEnv}"],`,
    ')',
    '',
    'completion = client.chat.completions.create(',
    `    model="${ctx.model}",`,
    `    messages=[{"role": "user", "content": "${QUICK_START_PROMPT}"}],`,
    ')',
    '',
    'print(completion.choices[0].message.content)',
  ].join('\n')
}

function quickStartClaudeCode(ctx: SampleContext): string {
  return [
    '# pip install anthropic  (the client behind `claude`)',
    `export ANTHROPIC_BASE_URL="${ctx.baseUrl}"`,
    `export ANTHROPIC_AUTH_TOKEN="$${ctx.apiKeyEnv}"`,
    `export ANTHROPIC_MODEL="${ctx.model}"`,
    '',
    `claude -p "${QUICK_START_PROMPT}"`,
  ].join('\n')
}

function quickStartGeminiSdk(ctx: SampleContext): string {
  return [
    '# pip install google-genai',
    'import os',
    'from google import genai',
    'from google.genai import types',
    '',
    'client = genai.Client(',
    `    api_key=os.environ["${ctx.apiKeyEnv}"],`,
    '    http_options=types.HttpOptions(',
    `        base_url="${ctx.baseUrl}",`,
    '    ),',
    ')',
    '',
    'response = client.models.generate_content(',
    `    model="${ctx.model}",`,
    `    contents="${QUICK_START_PROMPT}",`,
    ')',
    '',
    'print(response.text)',
  ].join('\n')
}

const QUICK_START_BUILDERS: Record<
  ApiQuickStartEntry,
  (ctx: SampleContext) => string
> = {
  curl: quickStartCurl,
  'openai-sdk': quickStartOpenAiSdk,
  'claude-code': quickStartClaudeCode,
  'gemini-sdk': quickStartGeminiSdk,
}

/** The conversation request one entry point sends first. */
export function buildQuickStartSample(
  entry: ApiQuickStartEntry,
  ctx: SampleContext
): string {
  return QUICK_START_BUILDERS[entry](ctx)
}

/** The answer that request prints, so a reader can tell it worked. */
export function buildQuickStartReply(
  entry: ApiQuickStartEntry,
  ctx: SampleContext
): string {
  if (entry !== 'curl') return QUICK_START_REPLY
  return jsonBlock({
    id: 'chatcmpl-8f2c1d',
    object: 'chat.completion',
    model: ctx.model,
    choices: [
      {
        index: 0,
        message: { role: 'assistant', content: QUICK_START_REPLY },
        finish_reason: 'stop',
      },
    ],
    usage: { prompt_tokens: 9, completion_tokens: 7, total_tokens: 16 },
  })
}
