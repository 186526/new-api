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
import { getFreshAuthHeaders } from '@/lib/api'
import type { DecisionProtocol } from '@/lib/decision-protocols'

import { inlineAssets } from './decision-document'
import {
  SYSTEM_ONE_IMAGES_HEADER,
  SYSTEM_ONE_LONG_CONTEXT_HEADER,
  type SystemOneJsonObject,
  type SystemOneProblem,
  isJsonObject,
} from './systemone-schema'

/** Console endpoints: the dashboard session authenticates, not an API key. */
const SYSTEM_ONE_MODELS_PATH = '/pg/systemone/v1/models'
const SYSTEM_ONE_DECISION_PATH = '/pg/systemone/v1/systemone'

/**
 * The endpoint a copied cURL calls: the public contract, which an API key
 * authenticates, so the command still works outside this site.
 */
export const SYSTEM_ONE_PUBLIC_DECISION_PATH = '/systemone/v1/systemone'

/** Resolves the group a request relays under; the body is never modified. */
const PLAYGROUND_GROUP_HEADER = 'X-Playground-Group'

const REQUEST_PART_NAME = 'request'

export type SystemOneRunResult = {
  ok: boolean
  status: number
  body: unknown
  rawText: string
  durationMs: number
  quota?: number
}

export type SystemOneModel = {
  name: string
  description: string
  releaseDate: string
}

function authorizationHeaders(
  authHeaders: Record<string, string>
): Record<string, string> {
  const headers: Record<string, string> = {}
  if (authHeaders.Authorization) {
    headers.Authorization = authHeaders.Authorization
  }
  return headers
}

/**
 * Lists the decision models the caller's groups serve. The group is resolved by
 * the server from the header, which is why it travels outside the URL.
 */
export async function listSystemOneModels(
  group: string,
  signal: AbortSignal
): Promise<SystemOneModel[]> {
  const authHeaders = await getFreshAuthHeaders()
  signal.throwIfAborted()
  const headers = authorizationHeaders(authHeaders)
  if (group) headers[PLAYGROUND_GROUP_HEADER] = group

  const response = await fetch(SYSTEM_ONE_MODELS_PATH, {
    headers,
    credentials: 'include',
    cache: 'no-store',
    signal,
  })
  if (!response.ok) {
    throw new Error(
      `System One model discovery failed: HTTP ${response.status}`
    )
  }

  const payload: unknown = await response.json()
  if (!isJsonObject(payload) || !Array.isArray(payload.models)) {
    throw new Error('Invalid System One model list')
  }

  const seen = new Set<string>()
  const models: SystemOneModel[] = []
  for (const entry of payload.models) {
    if (!isJsonObject(entry)) continue
    if (typeof entry.name !== 'string' || !entry.name.trim()) continue
    if (seen.has(entry.name)) continue
    seen.add(entry.name)
    models.push({
      name: entry.name,
      description:
        typeof entry.description === 'string' ? entry.description : '',
      releaseDate:
        typeof entry.release_date === 'string' ? entry.release_date : '',
    })
  }
  return models
}

function parseBody(rawText: string): unknown {
  try {
    return JSON.parse(rawText)
  } catch {
    return rawText
  }
}

/**
 * Reads the 422 body the relay answers with: `{"detail":[{loc,msg,type}]}`.
 * Any other failure is a message, not a list of fields.
 */
export function parseProblems(body: unknown): {
  problems: SystemOneProblem[]
  message: string
} {
  if (!isJsonObject(body)) {
    return { problems: [], message: '' }
  }
  if (Array.isArray(body.detail)) {
    const problems: SystemOneProblem[] = []
    for (const entry of body.detail) {
      if (!isJsonObject(entry)) continue
      const loc = Array.isArray(entry.loc)
        ? entry.loc.filter(
            (segment): segment is string | number =>
              typeof segment === 'string' || typeof segment === 'number'
          )
        : []
      const message = typeof entry.msg === 'string' ? entry.msg : ''
      if (!message) continue
      problems.push({
        loc: loc[0] === 'body' ? loc.slice(1) : loc,
        message,
        type: typeof entry.type === 'string' ? entry.type : '',
      })
    }
    return { problems, message: '' }
  }
  const detail = body.detail ?? body.error
  if (isJsonObject(detail) && typeof detail.message === 'string') {
    return { problems: [], message: detail.message }
  }
  return { problems: [], message: '' }
}

function requestHeaders(
  authHeaders: Record<string, string>,
  options: {
    json: boolean
    group: string
    longContext: boolean
    images: boolean
  }
): Record<string, string> {
  const headers = authorizationHeaders(authHeaders)
  // A multipart body names its own boundary, so the header is left to the
  // browser; sending application/json would contradict the parts.
  if (options.json) headers['Content-Type'] = 'application/json'
  if (options.group) headers[PLAYGROUND_GROUP_HEADER] = options.group
  if (options.longContext) headers[SYSTEM_ONE_LONG_CONTEXT_HEADER] = 'true'
  if (options.images) headers[SYSTEM_ONE_IMAGES_HEADER] = 'true'
  return headers
}

/**
 * Builds the multipart body: the document travels in the `request` part and
 * every attached image in its own part, named by the asset that refers to it.
 */
function multipartBody(
  document: SystemOneJsonObject,
  parts: { part: string; file: File }[]
): FormData {
  const form = new FormData()
  form.append(
    REQUEST_PART_NAME,
    new Blob([JSON.stringify(document)], { type: 'application/json' })
  )
  for (const entry of parts) {
    form.append(entry.part, entry.file, entry.file.name)
  }
  return form
}

export type SystemOneRequestInput = {
  protocol?: DecisionProtocol
  previewTarget?: DecisionProtocol
  document: SystemOneJsonObject
  /** Attached images; an empty list sends the document as JSON. */
  parts: { part: string; file: File }[]
  group: string
  longContext: boolean
  images: boolean
}

/** Multipart uploads are inlined only for JSON conversion previews. */
export async function runSystemOneRequest(
  input: SystemOneRequestInput,
  signal: AbortSignal
): Promise<SystemOneRunResult> {
  const authHeaders = await getFreshAuthHeaders()
  signal.throwIfAborted()
  const multipart = input.parts.length > 0 && !input.previewTarget
  const protocol = input.protocol ?? 'systemone'
  const paths = {
    systemone: SYSTEM_ONE_DECISION_PATH,
    openai_decisions: '/pg/decisions',
    gemini_decisions: '/pg/v1beta/decisions',
  }
  const path = input.previewTarget ? '/pg/decisions/preview' : paths[protocol]
  const payload = input.previewTarget
    ? {
        protocol,
        target: input.previewTarget,
        request: await inlineAssets(input.document, input.parts, signal),
      }
    : input.document
  signal.throwIfAborted()
  const headers = requestHeaders(authHeaders, {
    json: !multipart,
    group: input.group,
    longContext: input.longContext,
    images: input.images,
  })

  const startedAt = performance.now()
  const response = await fetch(path, {
    method: 'POST',
    headers,
    credentials: 'include',
    body: multipart
      ? multipartBody(input.document, input.parts)
      : JSON.stringify(payload),
    signal,
  })
  const rawText = await response.text()
  const quota = response.headers?.get('X-Decision-Quota')
  return {
    ok: response.ok,
    quota: quota && Number.isFinite(Number(quota)) ? Number(quota) : undefined,
    status: response.status,
    body: parseBody(rawText),
    rawText,
    durationMs: performance.now() - startedAt,
  }
}
