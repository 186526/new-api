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
import type { ToolResponse, ToolsFormValues } from '../../lib/tools-request'

/** One search hit, as the three search contracts write it. */
export type ToolSearchResult = {
  title: string
  url: string
  snippet: string
}

/** One fetched page, as a fetch contract writes it. */
export type ToolFetchResult = {
  title: string
  /** The page body; markdown for `moonshot/fetch`, plain text for `tools/fetch`. */
  content: string
  markdown: boolean
}

export type ToolAnswer =
  | { kind: 'search'; results: ToolSearchResult[] }
  | { kind: 'fetch'; page: ToolFetchResult }
  | { kind: 'unstructured' }

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}

function readString(source: Record<string, unknown>, key: string): string {
  const value = source[key]
  return typeof value === 'string' ? value : ''
}

/**
 * The array a search contract puts its hits in: `results` for the two OpenAI
 * shaped contracts, `search_results` for the Moonshot one.
 */
function hitsOf(
  json: unknown,
  endpoint: ToolsFormValues['endpoint']
): unknown[] | undefined {
  if (!isRecord(json)) return undefined
  const hits =
    endpoint === 'moonshot/search' ? json.search_results : json.results
  return Array.isArray(hits) ? hits : undefined
}

function toSearchResults(hits: unknown[]): ToolSearchResult[] {
  const results: ToolSearchResult[] = []
  for (const hit of hits) {
    if (!isRecord(hit)) continue
    const url = readString(hit, 'url')
    const title = readString(hit, 'title')
    if (!url && !title) continue
    // A hit without a URL is still shown: the alpha contract renders search
    // text lines the client may quote without linking anywhere.
    results.push({ title, url, snippet: readString(hit, 'snippet') })
  }
  return results
}

/**
 * Reads the structured half of an answered Tools request.
 *
 * Every contract is parsed rather than trusted by shape: a native upstream
 * answer is forwarded byte for byte when the channel already speaks the
 * contract, so the members are the provider's own and may be absent.
 */
export function readToolAnswer(
  response: ToolResponse,
  endpoint: ToolsFormValues['endpoint']
): ToolAnswer {
  if (!response.ok) return { kind: 'unstructured' }
  if (endpoint === 'moonshot/fetch') {
    return {
      kind: 'fetch',
      page: {
        title: readMarkdownTitle(response.body),
        content: response.body,
        markdown: true,
      },
    }
  }
  if (endpoint.endsWith('/search')) {
    const hits = hitsOf(response.json, endpoint)
    return hits
      ? { kind: 'search', results: toSearchResults(hits) }
      : { kind: 'unstructured' }
  }
  if (isRecord(response.json)) {
    return {
      kind: 'fetch',
      page: {
        title: readString(response.json, 'title'),
        content: readString(response.json, 'content'),
        markdown: false,
      },
    }
  }
  return { kind: 'unstructured' }
}

/** The title a markdown page already opens with, or the empty string. */
function readMarkdownTitle(markdown: string): string {
  for (const line of markdown.split('\n')) {
    const trimmed = line.trim()
    if (!trimmed) continue
    return trimmed.startsWith('# ') ? trimmed.slice(2).trim() : ''
  }
  return ''
}
