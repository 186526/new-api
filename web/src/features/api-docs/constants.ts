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

/** Identifier of one documented protocol group. */
export type ApiProtocolId =
  | 'openai-chat'
  | 'openai-responses'
  | 'anthropic'
  | 'gemini'
  | 'systemone'
  | 'moonshot-service'
  | 'deepseek-tools'
  | 'files-batches'
  | 'mcp'

/** The three groups the protocols are read in, in page order. */
export type ApiProtocolGroupId = 'model' | 'tools' | 'service'

/** `all` shows every group; every other value shows that group alone. */
export type ApiProtocolFilter = 'all' | ApiProtocolGroupId

/** Languages a section renders one runnable example in. */
export type ApiSampleLanguage = 'curl' | 'python'

/**
 * How an endpoint answers a client that wants tokens as they are produced.
 * `sse` is an event stream the request asks for; `none` answers one body.
 */
export type ApiEndpointStream = 'sse' | 'none' | 'ws'

/**
 * An endpoint whose credentials differ from its protocol's. Only endpoints the
 * relay reads differently carry one; the rest answer the protocol default.
 */
export type ApiEndpointAuth = 'model-family'

export type ApiEndpointDoc = {
  id: string
  method: 'GET' | 'POST' | 'DELETE'
  /** Path as this gateway serves it; `{model}` is replaced with a model name. */
  path: string
  /**
   * Endpoint type whose path from `/api/pricing.supported_endpoint` overrides
   * `path` when the backend reports one.
   */
  endpointType?: string
  /**
   * Whether this exact path answers an event stream. A path that streams only
   * through another action of the same model, such as Gemini's
   * `:streamGenerateContent`, is `none`; its protocol note names the action.
   */
  stream: ApiEndpointStream
  /**
   * Field names a minimal request carries, in the order a reader types them.
   * Empty when the endpoint takes no body. Identifiers, never translated.
   */
  requestShape: readonly string[]
  authOverride?: ApiEndpointAuth
}

export type ApiProtocolDoc = {
  id: ApiProtocolId
  /** The group the page and its navigation read this protocol under. */
  group: ApiProtocolGroupId
  /** Model shown in the samples when `/api/pricing` lists none for this group. */
  fallbackModel: string
  /** Endpoint type used to pick a real model name from `/api/pricing`. */
  modelEndpointType: string
  endpoints: ApiEndpointDoc[]
}

export const ALPHA_SEARCH_ENDPOINT_TYPE = 'openai-alpha-search'

/**
 * The protocols in page order. Only structure lives here: paths, endpoint
 * types and fallback model names. Every user-visible string is a literal
 * `t('apiDocs.…')` call in `lib/copy.ts`.
 */
export const API_PROTOCOLS: ApiProtocolDoc[] = [
  {
    id: 'openai-chat',
    group: 'model',
    fallbackModel: 'gpt-6-luna',
    modelEndpointType: 'openai',
    endpoints: [
      {
        id: 'chat-completions',
        method: 'POST',
        path: '/v1/chat/completions',
        endpointType: 'openai',
        stream: 'sse',
        requestShape: ['model', 'messages[]', 'stream'],
      },
      {
        id: 'models',
        method: 'GET',
        path: '/v1/models',
        stream: 'none',
        requestShape: [],
        // One path lists three families, and the request headers pick which.
        authOverride: 'model-family',
      },
      {
        id: 'tokenize',
        method: 'POST',
        path: '/v1/tokenize',
        stream: 'none',
        requestShape: ['model', 'input'],
      },
      {
        id: 'realtime',
        method: 'GET',
        path: '/v1/realtime',
        stream: 'ws',
        requestShape: ['?model'],
      },
      {
        id: 'realtime-translations',
        method: 'GET',
        path: '/v1/realtime/translations',
        stream: 'ws',
        requestShape: ['?model'],
      },
    ],
  },
  {
    id: 'openai-responses',
    group: 'model',
    fallbackModel: 'gpt-6-luna',
    modelEndpointType: 'openai-response',
    endpoints: [
      {
        id: 'responses',
        method: 'POST',
        path: '/v1/responses',
        endpointType: 'openai-response',
        stream: 'sse',
        requestShape: ['model', 'input', 'previous_response_id', 'stream'],
      },
      {
        id: 'responses-compact',
        method: 'POST',
        path: '/v1/responses/compact',
        endpointType: 'openai-response-compact',
        stream: 'none',
        requestShape: ['model', 'input', 'previous_response_id'],
      },
      {
        id: 'responses-ws',
        method: 'GET',
        path: '/v1/responses',
        stream: 'ws',
        requestShape: ['response.create', 'model', 'input'],
      },
      {
        id: 'retrieve-response',
        method: 'GET',
        path: '/v1/responses/{response_id}',
        stream: 'none',
        requestShape: [],
      },
      {
        id: 'delete-response',
        method: 'DELETE',
        path: '/v1/responses/{response_id}',
        stream: 'none',
        requestShape: [],
      },
    ],
  },
  {
    id: 'anthropic',
    group: 'model',
    fallbackModel: 'claude-sonnet-5-5',
    modelEndpointType: 'anthropic',
    endpoints: [
      {
        id: 'messages',
        method: 'POST',
        path: '/v1/messages',
        endpointType: 'anthropic',
        stream: 'sse',
        requestShape: ['model', 'max_tokens', 'messages[]', 'stream'],
      },
      {
        id: 'count-tokens',
        method: 'POST',
        path: '/v1/messages/count_tokens',
        stream: 'none',
        requestShape: ['model', 'messages[]'],
      },
    ],
  },
  {
    id: 'gemini',
    group: 'model',
    fallbackModel: 'gemini-3.8-flash',
    modelEndpointType: 'gemini',
    endpoints: [
      {
        id: 'generate-content',
        method: 'POST',
        path: '/v1beta/models/{model}:generateContent',
        endpointType: 'gemini',
        stream: 'none',
        requestShape: ['contents[]', 'parts[]'],
      },
    ],
  },
  {
    id: 'systemone',
    group: 'tools',
    fallbackModel: 'jev-latest',
    modelEndpointType: 'systemone',
    endpoints: [
      {
        id: 'systemone-models',
        method: 'GET',
        path: '/systemone/v1/models',
        stream: 'none',
        requestShape: [],
      },
      {
        id: 'systemone-decide',
        method: 'POST',
        path: '/systemone/v1/systemone',
        endpointType: 'systemone',
        stream: 'none',
        requestShape: ['model', 'state', 'questions'],
      },
    ],
  },
  {
    id: 'moonshot-service',
    group: 'tools',
    fallbackModel: 'tools-search',
    modelEndpointType: 'moonshot-service-search',
    endpoints: [
      {
        id: 'moonshot-search',
        method: 'POST',
        path: '/moonshot.service/v1/search',
        endpointType: 'moonshot-service-search',
        stream: 'none',
        requestShape: ['text_query', 'num_results'],
      },
      {
        id: 'moonshot-fetch',
        method: 'POST',
        path: '/moonshot.service/v1/fetch',
        endpointType: 'moonshot-service-fetch',
        stream: 'none',
        requestShape: ['url'],
      },
    ],
  },
  {
    id: 'deepseek-tools',
    group: 'tools',
    fallbackModel: 'tools-search',
    modelEndpointType: 'deepseek-tools-search',
    endpoints: [
      {
        id: 'tools-search',
        method: 'POST',
        path: '/v1/tools/search',
        endpointType: 'deepseek-tools-search',
        stream: 'none',
        requestShape: ['query', 'count'],
      },
      {
        id: 'tools-fetch',
        method: 'POST',
        path: '/v1/tools/fetch',
        endpointType: 'deepseek-tools-fetch',
        stream: 'none',
        requestShape: ['url', 'offset', 'max_chars', 'include_links'],
      },
      {
        id: 'alpha-search',
        method: 'POST',
        path: '/v1/alpha/search',
        endpointType: ALPHA_SEARCH_ENDPOINT_TYPE,
        stream: 'none',
        requestShape: ['model', 'commands.search_query[]'],
      },
      {
        id: 'safeguard',
        method: 'POST',
        path: '/v1/tools/safeguard',
        stream: 'none',
        requestShape: ['tool_uses[]', 'transcript[]'],
      },
    ],
  },
  {
    id: 'files-batches',
    group: 'service',
    fallbackModel: '',
    modelEndpointType: '',
    endpoints: [
      {
        id: 'list-files',
        method: 'GET',
        path: '/v1/files',
        stream: 'none',
        requestShape: [],
      },
      {
        id: 'upload-file',
        method: 'POST',
        path: '/v1/files',
        stream: 'none',
        requestShape: ['purpose', 'file'],
      },
      {
        id: 'retrieve-file',
        method: 'GET',
        path: '/v1/files/{file_id}',
        stream: 'none',
        requestShape: [],
      },
      {
        id: 'delete-file',
        method: 'DELETE',
        path: '/v1/files/{file_id}',
        stream: 'none',
        requestShape: [],
      },
      {
        id: 'download-file',
        method: 'GET',
        path: '/v1/files/{file_id}/content',
        stream: 'none',
        requestShape: [],
      },
      {
        id: 'list-batches',
        method: 'GET',
        path: '/v1/batches',
        stream: 'none',
        requestShape: [],
      },
      {
        id: 'create-batch',
        method: 'POST',
        path: '/v1/batches',
        stream: 'none',
        requestShape: ['input_file_id', 'endpoint', 'completion_window'],
      },
      {
        id: 'retrieve-batch',
        method: 'GET',
        path: '/v1/batches/{batch_id}',
        stream: 'none',
        requestShape: [],
      },
      {
        id: 'cancel-batch',
        method: 'POST',
        path: '/v1/batches/{batch_id}/cancel',
        stream: 'none',
        requestShape: [],
      },
      {
        id: 'batch-output',
        method: 'GET',
        path: '/v1/batches/{batch_id}/output',
        stream: 'none',
        requestShape: [],
      },
    ],
  },
  {
    id: 'mcp',
    group: 'service',
    fallbackModel: 'tools-search',
    modelEndpointType: 'deepseek-tools-search',
    endpoints: [
      {
        id: 'mcp',
        method: 'POST',
        path: '/mcp',
        stream: 'none',
        requestShape: ['jsonrpc', 'id', 'method', 'params'],
      },
    ],
  },
]

export type ApiProtocolGroup = {
  id: ApiProtocolGroupId
  protocols: ApiProtocolDoc[]
}

/** The three groups in page order, each holding its protocols in page order. */
export const API_PROTOCOL_GROUPS: ApiProtocolGroup[] = (
  ['model', 'tools', 'service'] as const
).map((id) => ({
  id,
  protocols: API_PROTOCOLS.filter((protocol) => protocol.group === id),
}))

export const API_PROTOCOL_FILTERS: ApiProtocolFilter[] = [
  'all',
  'model',
  'tools',
  'service',
]

/** The groups a filter shows, in page order. */
export function groupsForFilter(filter: ApiProtocolFilter): ApiProtocolGroup[] {
  if (filter === 'all') return API_PROTOCOL_GROUPS
  return API_PROTOCOL_GROUPS.filter((group) => group.id === filter)
}

/** How many protocols a filter shows. */
export function protocolCountForFilter(filter: ApiProtocolFilter): number {
  return groupsForFilter(filter).reduce(
    (total, group) => total + group.protocols.length,
    0
  )
}

/** Whether a filter shows the named protocol. */
export function isProtocolVisible(
  filter: ApiProtocolFilter,
  id: ApiProtocolId
): boolean {
  return groupsForFilter(filter).some((group) =>
    group.protocols.some((protocol) => protocol.id === id)
  )
}

/** The protocol the page anchors to, or `null` when the hash names none. */
export function protocolIdFromHash(hash: string): ApiProtocolId | null {
  const id = hash.replace(/^#/, '')
  return API_PROTOCOLS.find((protocol) => protocol.id === id)?.id ?? null
}

/** The standalone guides below the protocol sections, in page order. */
export type ApiGuideAnchor = 'replay' | 'hooks' | 'decisions'

export const API_GUIDE_ANCHORS: ApiGuideAnchor[] = [
  'replay',
  'hooks',
  'decisions',
]

/** Whether a page anchor names one of the standalone guides. */
export function isGuideAnchor(anchor: string): anchor is ApiGuideAnchor {
  return (API_GUIDE_ANCHORS as string[]).includes(anchor)
}

export const SAMPLE_LANGUAGES: ApiSampleLanguage[] = ['curl', 'python']

export const SAMPLE_LANGUAGE_LABELS: Record<ApiSampleLanguage, string> = {
  curl: 'cURL',
  python: 'Python',
}

/** Environment-variable name the samples read the API key from. */
export const API_KEY_ENV = 'NEW_API_KEY'

/** The clients the quick start offers as entry points, in tab order. */
export type ApiQuickStartEntry =
  | 'curl'
  | 'openai-sdk'
  | 'claude-code'
  | 'gemini-sdk'

export const QUICK_START_ENTRIES: ApiQuickStartEntry[] = [
  'curl',
  'openai-sdk',
  'claude-code',
  'gemini-sdk',
]

/** The protocol whose model answers the request each entry sends. */
export const QUICK_START_ENTRY_PROTOCOL: Record<
  ApiQuickStartEntry,
  ApiProtocolId
> = {
  curl: 'openai-chat',
  'openai-sdk': 'openai-chat',
  'claude-code': 'anthropic',
  'gemini-sdk': 'gemini',
}

/**
 * How a client reaches the protocol it speaks. `base-url` keeps the client's own
 * wire format and moves its address; `http` calls a path that has no official
 * client; `mcp-servers` lists the gateway inside the client's own config.
 */
export type ApiClientRouteApproach = 'base-url' | 'http' | 'mcp-servers'

export type ApiClientRouteId =
  | 'openai-sdk'
  | 'openai-responses'
  | 'anthropic'
  | 'gemini'
  | 'tools'
  | 'mcp'

export type ApiClientRoute = {
  id: ApiClientRouteId
  /**
   * Protocols this client's traffic lands on. The first one is the anchor the
   * row opens; a client that talks to two protocols names both.
   */
  protocols: ApiProtocolId[]
  approach: ApiClientRouteApproach
  /** Header that carries the key, exactly as the client sends it. */
  authHeader: string
}

/** The client-to-protocol rows, one per client a reader arrives with. */
export const CLIENT_ROUTES: ApiClientRoute[] = [
  {
    id: 'openai-sdk',
    protocols: ['openai-chat', 'files-batches'],
    approach: 'base-url',
    authHeader: 'Authorization: Bearer',
  },
  {
    id: 'openai-responses',
    protocols: ['openai-responses'],
    approach: 'base-url',
    authHeader: 'Authorization: Bearer',
  },
  {
    id: 'anthropic',
    protocols: ['anthropic'],
    approach: 'base-url',
    authHeader: 'x-api-key',
  },
  {
    id: 'gemini',
    protocols: ['gemini'],
    approach: 'base-url',
    authHeader: 'x-goog-api-key',
  },
  {
    id: 'tools',
    protocols: ['moonshot-service', 'deepseek-tools'],
    approach: 'http',
    authHeader: 'Authorization: Bearer',
  },
  {
    id: 'mcp',
    protocols: ['mcp'],
    approach: 'mcp-servers',
    authHeader: 'Authorization: Bearer',
  },
]

/** The anchor one client route opens: its first protocol's section. */
export function clientRouteAnchor(route: ApiClientRoute): ApiProtocolId {
  return route.protocols[0]
}

/** The documented model name of a protocol, used until the price list answers. */
export function fallbackModelOf(id: ApiProtocolId): string {
  return (
    API_PROTOCOLS.find((protocol) => protocol.id === id)?.fallbackModel ?? ''
  )
}
