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
export const CURL_API_KEY_PLACEHOLDER = '$NEW_API_KEY'

/** An image the multipart body attaches, named by the asset that refers to it. */
export type CurlAssetFile = {
  part: string
  path: string
}

export type CurlPreviewInput = {
  /** Path of the public endpoint, e.g. `/v1/tools/search`. */
  path: string
  /** The JSON document; a multipart body carries it in the `request` part. */
  payload: unknown
  /** Prefix of `path`, so a copied command works outside this site. */
  baseUrl?: string
  longContext?: boolean
  images?: boolean
  files?: CurlAssetFile[]
  /**
   * The key the caller holds. It is never rendered: the command always uses
   * the placeholder, and the value is redacted if the payload quotes it.
   */
  apiKey?: string
}

const KEY_SHAPED_TOKEN = /\bsk-[A-Za-z0-9_-]{4,}/g
const BEARER_LITERAL = /Bearer\s+(?!\$)[A-Za-z0-9._~+/=-]{8,}/g

function shellQuote(value: string): string {
  return `'${value.replaceAll("'", "'\\''")}'`
}

function indentedJson(value: unknown, prefix: string): string {
  return JSON.stringify(value, null, 2).replaceAll('\n', `\n${prefix}`)
}

function redactKeyMaterial(text: string, apiKey?: string): string {
  const withoutKey = apiKey
    ? text.replaceAll(apiKey, CURL_API_KEY_PLACEHOLDER)
    : text
  return withoutKey
    .replaceAll(KEY_SHAPED_TOKEN, CURL_API_KEY_PLACEHOLDER)
    .replaceAll(BEARER_LITERAL, `Bearer ${CURL_API_KEY_PLACEHOLDER}`)
}

function headersFor(input: CurlPreviewInput): string[] {
  const headers = [`Authorization: Bearer ${CURL_API_KEY_PLACEHOLDER}`]
  // A multipart body declares its own Content-Type from the parts, so naming
  // application/json here would contradict the -F flags.
  if (!input.files?.length) headers.push('Content-Type: application/json')
  if (input.longContext) {
    headers.push('TypeSafe-Danger-Zone-Long-Context: true')
  }
  if (input.images) {
    headers.push('TypeSafe-Danger-Zone-Images: true')
  }
  return headers
}

function bodyArgs(input: CurlPreviewInput): string[] {
  if (input.files?.length) {
    return [
      `-F ${shellQuote(`request=${indentedJson(input.payload, '     ')};type=application/json`)}`,
      ...input.files.map(
        (file) => `-F ${shellQuote(`${file.part}=@${file.path}`)}`
      ),
    ]
  }
  return [`-d ${shellQuote(indentedJson(input.payload, '     '))}`]
}

/**
 * Renders a copyable curl command for one Tools or System One call.
 *
 * The Authorization header is always the `$NEW_API_KEY` placeholder: the shell
 * expands it from the environment, so the preview never shows a real key even
 * when the caller passes one.
 */
export function buildCurlCommand(input: CurlPreviewInput): string {
  const url = `${input.baseUrl ?? ''}${input.path}`
  const lines = [`curl ${url}`]
  for (const header of headersFor(input)) {
    lines.push(`  -H ${JSON.stringify(header)}`)
  }
  lines.push(...bodyArgs(input).map((arg) => `  ${arg}`))
  return redactKeyMaterial(lines.join(' \\\n'), input.apiKey)
}
