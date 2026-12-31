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
import type { TFunction } from 'i18next'
import { useSyncExternalStore } from 'react'

import {
  lifecycleNames,
  type Lifecycle,
} from '@/features/system-settings/hooks/lifecycle-examples'

import {
  API_GUIDE_ANCHORS,
  API_PROTOCOLS,
  CLIENT_ROUTES,
  clientRouteAnchor,
  type ApiClientRoute,
  type ApiClientRouteId,
  type ApiGuideAnchor,
  type ApiProtocolDoc,
  type ApiProtocolId,
} from '../constants'
import {
  clientRouteLabel,
  endpointDescription,
  guideTitle,
  protocolTitle,
} from './copy'
import { resolveEndpointPath } from './models'

export type OpenGuide = (anchor: ApiGuideAnchor, example?: Lifecycle) => void

type DocsCommandKind = 'protocol' | 'endpoint' | 'client' | 'guide'

export type DocsCommand = {
  /** Unique across the index; also what the palette searches on. */
  id: string
  kind: DocsCommandKind
  label: string
  /** What the result opens, shown beside the label. */
  detail: string
  /** Protocol section the result scrolls to. */
  anchor: ApiProtocolId
  /** A section the page opens instead of the protocol one, scrolls included. */
  to?: ApiGuideAnchor
  /**
   * Names a reader types that the label does not contain: the identifiers of
   * the wire contract, and the clients that speak it. Kept out of the label so
   * a translated label still finds its English name.
   */
  keywords: string[]
}

export type DocsCommandGroup = {
  kind: DocsCommandKind
  label: string
  commands: DocsCommand[]
}

/** The endpoint paths `/api/pricing` reports, keyed by endpoint type. */
export type SupportedEndpointMap = Record<string, { path?: string }>

/**
 * What each protocol is called outside this page. These are the words a reader
 * arrives with, so they stay untranslated and are searched as written.
 */
const PROTOCOL_ALIASES: Record<ApiProtocolId, string[]> = {
  'files-batches': ['openai', 'azure', 'batch', 'jsonl', 'files'],
  'openai-chat': [
    'openai',
    'chat completions',
    'gpt',
    'sdk',
    'cursor',
    'chatbox',
  ],
  'openai-responses': ['openai', 'responses', 'codex', 'codex cli', 'compact'],
  anthropic: ['anthropic', 'claude', 'claude code', 'x-api-key'],
  gemini: ['gemini', 'google', 'genai', 'google genai', 'generatecontent'],
  systemone: ['system one', 'systemone', 'typesafe', 'jev', 'decision'],
  'moonshot-service': ['moonshot', 'kimi', 'kimi code'],
  'deepseek-tools': ['deepseek', 'tools', 'search', 'fetch', 'alpha'],
  mcp: [
    'mcp',
    'web_search',
    'web_fetch',
    'safeguard_classifier',
    'json-rpc',
    'jsonrpc',
    'ide',
    'agent',
  ],
}

const CLIENT_ALIASES: Record<ApiClientRouteId, string[]> = {
  'openai-sdk': ['openai sdk', 'cursor', 'chatbox', 'compatible', 'sdk'],
  'openai-responses': ['codex', 'codex cli', 'responses'],
  anthropic: ['claude code', 'claude', 'anthropic sdk'],
  gemini: ['google genai', 'genai', 'gemini sdk'],
  tools: ['search', 'fetch', 'web search', 'moonshot', 'deepseek'],
  mcp: ['mcp', 'ide', 'agent', 'mcp servers', 'cursor'],
}

function protocolCommand(
  t: TFunction,
  protocol: ApiProtocolDoc,
  supportedEndpoint: SupportedEndpointMap | undefined
): DocsCommand {
  return {
    id: `protocol:${protocol.id}`,
    kind: 'protocol',
    label: protocolTitle(t, protocol.id),
    detail: protocol.endpoints
      .map((endpoint) =>
        resolveEndpointPath(
          endpoint.path,
          endpoint.endpointType,
          supportedEndpoint
        )
      )
      .join(' · '),
    anchor: protocol.id,
    keywords: [
      protocol.id,
      protocolTitle(t, protocol.id),
      ...PROTOCOL_ALIASES[protocol.id],
    ],
  }
}

function endpointCommands(
  t: TFunction,
  protocol: ApiProtocolDoc,
  supportedEndpoint: SupportedEndpointMap | undefined
): DocsCommand[] {
  return protocol.endpoints.map((endpoint) => {
    const path = resolveEndpointPath(
      endpoint.path,
      endpoint.endpointType,
      supportedEndpoint
    )
    return {
      id: `endpoint:${protocol.id}:${endpoint.id}`,
      kind: 'endpoint',
      label: endpointDescription(t, endpoint.id),
      detail: `${endpoint.method} ${path}`,
      anchor: protocol.id,
      keywords: [
        endpoint.id,
        ...(endpoint.stream === 'ws' ? ['websocket', 'ws'] : []),
        endpoint.method,
        path,
        endpoint.path,
        protocolTitle(t, protocol.id),
        endpointDescription(t, endpoint.id),
        ...PROTOCOL_ALIASES[protocol.id],
      ],
    }
  })
}

// The guides are sections outside the protocol groups, so the page opens
// them through its own handler, which clears a hiding filter first.
const GUIDE_COMMANDS: Record<
  ApiGuideAnchor,
  { detail: string; keywords: string[] }
> = {
  decisions: {
    detail: 'docs/decisions',
    keywords: [
      'decisions',
      '/v1/decisions',
      '/v1beta/decisions',
      '/v1/systemone',
      'ctx.tools.decide',
      'predicate',
      'noul',
      'jev',
      'clef',
      'gpt-6-luna',
    ],
  },
  replay: {
    detail: 'docs#replay',
    keywords: [
      'replay',
      'snapshot',
      'snapshots',
      'shadow',
      'shadow_quota',
      'sample_percent',
      'warmup',
      'ttft',
      'baseline',
    ],
  },
  hooks: {
    detail: 'docs#hooks',
    keywords: [
      'hook',
      'hooks',
      'hookjs',
      'hookts',
      'typescript',
      'requestHook',
      'responseHook',
      'redactHook',
      'user-hooks',
      'lifecycle',
      'hook_script_key',
      'hook_mode',
      'hook_on_error',
      'quickjs',
      ...lifecycleNames,
    ],
  },
}

function guideCommands(t: TFunction): DocsCommand[] {
  return API_GUIDE_ANCHORS.map((anchor) => {
    const label = guideTitle(t, anchor)
    return {
      id: `guide:${anchor}`,
      kind: 'guide',
      label,
      detail: GUIDE_COMMANDS[anchor].detail,
      anchor: 'openai-chat',
      to: anchor,
      keywords: [label, ...GUIDE_COMMANDS[anchor].keywords],
    }
  })
}

function clientCommand(t: TFunction, route: ApiClientRoute): DocsCommand {
  return {
    id: `client:${route.id}`,
    kind: 'client',
    label: clientRouteLabel(t, route.id),
    detail: route.protocols.map((id) => protocolTitle(t, id)).join(' · '),
    anchor: clientRouteAnchor(route),
    keywords: [
      route.id,
      route.authHeader,
      clientRouteLabel(t, route.id),
      ...CLIENT_ALIASES[route.id],
      ...route.protocols.flatMap((id) => PROTOCOL_ALIASES[id]),
    ],
  }
}

/**
 * Everything the docs palette can open, grouped so the panel lists protocols
 * first, then their endpoints, then the clients that speak them. The index is
 * built from the same `API_PROTOCOLS` the page renders, so a protocol the
 * filter currently hides is still findable, and it resolves each path the way
 * the tables do, so a deployment that moves a path is searched by the path it
 * serves.
 */
export function buildCommandIndex(
  t: TFunction,
  supportedEndpoint?: SupportedEndpointMap
): DocsCommandGroup[] {
  // Every group is indexed whatever the filter shows: a reader filtered to one
  // group still searches for a protocol or client in another one, and the page
  // clears the filter when that result is chosen.
  return [
    {
      kind: 'protocol',
      label: t('apiDocs.palette.protocols', { defaultValue: 'Protocols' }),
      commands: API_PROTOCOLS.map((protocol) =>
        protocolCommand(t, protocol, supportedEndpoint)
      ),
    },
    {
      kind: 'endpoint',
      label: t('apiDocs.palette.endpoints', { defaultValue: 'Endpoints' }),
      commands: API_PROTOCOLS.flatMap((protocol) =>
        endpointCommands(t, protocol, supportedEndpoint)
      ),
    },
    {
      kind: 'client',
      label: t('apiDocs.palette.clients', { defaultValue: 'Clients' }),
      commands: CLIENT_ROUTES.map((route) => clientCommand(t, route)),
    },
    {
      kind: 'guide',
      label: t('apiDocs.palette.guides', { defaultValue: 'Guides' }),
      commands: guideCommands(t),
    },
  ]
}

// ---------------------------------------------------------------------------
// Section highlight
// ---------------------------------------------------------------------------

/** How long the section a palette result opened keeps its ring. */
const SECTION_HIGHLIGHT_MS = 1500

let highlighted: ApiProtocolId | null = null
let clearTimer: ReturnType<typeof setTimeout> | undefined
const highlightListeners = new Set<() => void>()

function notifyHighlightListeners() {
  for (const listener of highlightListeners) listener()
}

function subscribeToHighlight(listener: () => void) {
  highlightListeners.add(listener)
  return () => {
    highlightListeners.delete(listener)
  }
}

/**
 * Rings one protocol section for a moment. The palette opens a section that
 * may already be on screen, where scrolling alone gives no feedback about
 * which result was chosen.
 */
export function highlightSection(anchor: ApiProtocolId): void {
  highlighted = anchor
  clearTimeout(clearTimer)
  clearTimer = setTimeout(() => {
    highlighted = null
    notifyHighlightListeners()
  }, SECTION_HIGHLIGHT_MS)
  notifyHighlightListeners()
}

/** Whether this section is the one the palette just opened. */
export function useSectionHighlight(anchor: ApiProtocolId): boolean {
  return useSyncExternalStore(
    subscribeToHighlight,
    () => highlighted === anchor,
    () => false
  )
}
