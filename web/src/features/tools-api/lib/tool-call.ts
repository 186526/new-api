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
import type { TOOL_ENDPOINTS } from './group-policies'

export type ToolEndpoint = keyof typeof TOOL_ENDPOINTS

/**
 * The range members a `tools/fetch` request accepts, and the range the
 * playground reads on with. A `moonshot/fetch` caller asks for the same range
 * in the URL fragment instead, so these bounds describe the contract, not the
 * transport.
 */
export const FETCH_RANGE = {
  offsetMin: 0,
  maxCharsMin: 1,
  maxCharsMax: 400000,
  defaultMaxChars: 24000,
} as const

/** The members every workbench form collects, one per contract. */
export type ToolCallValues = {
  endpoint: ToolEndpoint
  input: string
  model: string
  /** The character the answer starts at; `tools/fetch` only. */
  offset?: number
  /** How many characters the answer holds; `tools/fetch` only. */
  maxChars?: number
  /** Whether the answer keeps the page's link appendix; `tools/fetch` only. */
  includeLinks?: boolean
  summary?: boolean
}

/** An answered tool call, read the same way by both callers. */
export type ToolResponseBody = {
  status: number
  ok: boolean
  format: 'json' | 'markdown' | 'text'
  body: string
  /** Parsed JSON body when the server answered with JSON. */
  json?: unknown
  durationMs: number
  /** The server answered successfully with no hits and no page content. */
  empty: boolean
  invalidFormat: boolean
}

/**
 * Reads a `moonshot/fetch` URL with the range the fetch should read.
 *
 * That contract's body carries only the URL, so a range travels inside the
 * address as `#offset=…&max_chars=…`; the server strips the fragment before it
 * asks the page for anything. Any other fragment is replaced, because it names
 * a place in the page rather than a range.
 */
export function withFetchRange(
  rawUrl: string,
  offset: number,
  maxChars: number
): string {
  const url = new URL(rawUrl)
  url.hash = `offset=${offset}&max_chars=${maxChars}`
  return url.toString()
}

/** The request body a contract expects, built from the workbench fields. */
export function buildToolPayload(values: ToolCallValues): unknown {
  switch (values.endpoint) {
    case 'tools/search':
      return { query: values.input }
    case 'moonshot/search':
      return { text_query: values.input }
    case 'tools/fetch':
      return fetchPayload(values)
    case 'moonshot/fetch':
      return { url: values.input }
    case 'alpha/search':
      return {
        model: values.model,
        commands: { search_query: [{ q: values.input }] },
      }
  }
}

/**
 * A `tools/fetch` body: the URL, then only the range members that were
 * defined. `moonshot/fetch` reads no range from its body — a range there
 * travels in the URL fragment — so this is not shared with it.
 */
function fetchPayload(values: ToolCallValues): Record<string, unknown> {
  const range: Record<string, unknown> = {}
  if (values.summary) {
    range.summary = true
  } else {
    if (values.offset !== undefined) range.offset = values.offset
    if (values.maxChars !== undefined) range.max_chars = values.maxChars
  }
  if (values.includeLinks !== undefined) {
    range.include_links = values.includeLinks
  }
  return { url: values.input, ...range }
}

/**
 * Whether a fetch input is a plain HTTP or HTTPS URL.
 *
 * Stricter than `isHttpUrl` in `@/lib/content-format`: a URL carrying a
 * username or password is refused, because the fetched page would be retrieved
 * with credentials this site cannot see and the URL would be logged with them.
 */
export function isHttpUrl(value: string): boolean {
  try {
    const url = new URL(value)
    return (
      (url.protocol === 'http:' || url.protocol === 'https:') &&
      !url.username &&
      !url.password
    )
  } catch {
    return false
  }
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}

function mediaTypeOf(response: Response): string | undefined {
  return response.headers
    .get('content-type')
    ?.split(';')[0]
    .trim()
    .toLowerCase()
}

/**
 * Reads an answered tool call into the members the workbenches render.
 *
 * `moonshot/fetch` answers with markdown, so a JSON body there is the format
 * error rather than the payload; every other contract answers with JSON, where
 * a markdown body is the error. An empty body counts as empty only when the
 * call succeeded, so a failure still reads as a failure.
 */
export function formatToolResponse(
  response: Response,
  text: string,
  endpoint: ToolEndpoint,
  durationMs: number
): ToolResponseBody {
  const result: ToolResponseBody = {
    status: response.status,
    ok: response.ok,
    format: 'text',
    body: text,
    durationMs,
    empty: !text.trim(),
    invalidFormat: false,
  }
  const mediaType = mediaTypeOf(response)
  const markdown = endpoint === 'moonshot/fetch' && response.ok
  if (markdown && (mediaType === 'text/markdown' || !text.trim())) {
    return { ...result, format: 'markdown' }
  }
  if (mediaType === 'application/json' || mediaType?.endsWith('+json')) {
    try {
      const json: unknown = JSON.parse(text)
      const object = isRecord(json) ? json : {}
      const results =
        endpoint === 'moonshot/search' ? object.search_results : object.results
      const noHits = Array.isArray(results) && results.length === 0
      const noContent =
        endpoint === 'tools/fetch' &&
        typeof object.content === 'string' &&
        !object.content.trim()
      return {
        ...result,
        format: 'json',
        json,
        body: JSON.stringify(json, null, 2),
        empty: response.ok && (noHits || noContent),
        invalidFormat: markdown,
      }
    } catch {
      return { ...result, invalidFormat: response.ok }
    }
  }
  return { ...result, invalidFormat: response.ok }
}
