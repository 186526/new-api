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

/**
 * One entry of the outline a paged answer carries: a declaration of a source
 * file or a heading of a page. `offset` and `len` are counted in the same
 * characters the fetch's own `offset` and `max_chars` take, so reading one entry
 * means asking for `offset..offset+len`.
 */
export type ToolOutlineEntry = {
  /** `func`, `type`, `heading`, … — the word the answer wrote. */
  kind: string
  name: string
  /** The line the entry starts on, when the answer names one. */
  line?: number
  offset: number
  len: number
}

/** One fetched page, as a fetch contract writes it. */
export type ToolFetchResult = {
  title: string
  /** The page body; markdown for `moonshot/fetch`, plain text for `tools/fetch`. */
  content: string
  markdown: boolean
  /**
   * The character the next range starts at, when the answer names one. Set only
   * by a truncated answer; a whole page continues nowhere.
   */
  nextOffset?: number
  /** Characters in the whole page, as the truncation footer states it. */
  totalChars?: number
  truncated: boolean
  /** Declarations a source file, or headings a page, offers to jump to. */
  outline: ToolOutlineEntry[]
}

export type ToolAnswer =
  | { kind: 'search'; results: ToolSearchResult[] }
  | { kind: 'fetch'; page: ToolFetchResult }
  | { kind: 'unstructured' }

/** `[TRUNCATED: showing chars 0..24000 of 128450 (18%). Remaining: …]` */
const TRUNCATION_FOOTER =
  /\[TRUNCATED: showing chars (\d+)\.\.(\d+) of (\d+)\b[^\]]*\]/

/**
 * `- func Config.Run | line=18 offset=412 len=196`, and the heading form
 * `- offset=2640 | Installation`. Both are indented by the declaration's depth,
 * and either may sit in a code or a heading outline. The code form puts the
 * declaration name before the bar; the heading form puts the offset there.
 */
const CODE_OUTLINE_ENTRY =
  /^\s*-\s+(\w+)\s+([^|\n]+?)\s*\|\s*(?:line=(\d+)\s+)?offset=(\d+)\s+len=(\d+)\s*$/
const HEADING_OUTLINE_ENTRY = /^\s*-\s+offset=(\d+)\s*\|\s*(.+?)\s*$/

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
      page: readFetchedPage(response.body, readMarkdownTitle(response.body), {
        markdown: true,
      }),
    }
  }
  if (endpoint.endsWith('/search')) {
    const hits = hitsOf(response.json, endpoint)
    return hits
      ? { kind: 'search', results: toSearchResults(hits) }
      : { kind: 'unstructured' }
  }
  if (isRecord(response.json)) {
    const content = readString(response.json, 'content')
    return {
      kind: 'fetch',
      page: readFetchedPage(content, readString(response.json, 'title'), {
        markdown: false,
      }),
    }
  }
  return { kind: 'unstructured' }
}

/**
 * A page body plus what its own footer says about the rest of it.
 *
 * The footer is written by the server for the model that reads the page as
 * text; the outline is a block of that same footer. Parsing it here is how the
 * console offers the range the footer names, and why a page with no footer
 * (a whole, short page) offers no continuation.
 */
function readFetchedPage(
  content: string,
  title: string,
  shape: { markdown: boolean }
): ToolFetchResult {
  const page: ToolFetchResult = {
    title,
    content,
    markdown: shape.markdown,
    truncated: false,
    outline: [],
  }
  const truncated = TRUNCATION_FOOTER.exec(content)
  if (truncated) {
    page.truncated = true
    page.totalChars = Number(truncated[3])
    // The footer's second number is where the range ends, so it is where the
    // next range starts: following it reads on without a gap.
    page.nextOffset = Number(truncated[2])
  }
  page.outline = readOutline(content)
  return page
}

/**
 * Reads the outline block a footer carries. The block is introduced by
 * `Code outline (…)` or `Heading outline (…)` and continues until a line that is
 * not an entry, so an ordinary bullet list elsewhere on the page cannot be
 * mistaken for one.
 */
function readOutline(content: string): ToolOutlineEntry[] {
  const entries: ToolOutlineEntry[] = []
  let inOutline = false
  for (const line of content.split('\n')) {
    if (
      line.startsWith('Code outline (') ||
      line.startsWith('Heading outline (')
    ) {
      inOutline = true
      continue
    }
    if (!inOutline) continue
    const entry = readOutlineEntry(line)
    if (entry) {
      entries.push(entry)
      continue
    }
    if (!line.trim()) continue
    // Any other line ends the block; the page text follows it.
    inOutline = false
  }
  return entries
}

/** One outline line, or `undefined` when the line is not an entry. */
function readOutlineEntry(line: string): ToolOutlineEntry | undefined {
  const code = CODE_OUTLINE_ENTRY.exec(line)
  if (code) {
    return {
      kind: code[1],
      name: code[2].trim(),
      line: code[3] === undefined ? undefined : Number(code[3]),
      offset: Number(code[4]),
      len: Number(code[5]),
    }
  }
  const heading = HEADING_OUTLINE_ENTRY.exec(line)
  if (heading) {
    return {
      kind: 'heading',
      name: heading[2].trim(),
      offset: Number(heading[1]),
      // A heading names only where it starts; the caller reads on from there.
      len: 0,
    }
  }
  return undefined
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
