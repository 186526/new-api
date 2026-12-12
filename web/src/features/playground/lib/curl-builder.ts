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

function shellQuote(value: string): string {
  return `'${value.replaceAll("'", "'\\''")}'`
}

function indentedJson(value: unknown, prefix: string): string {
  return JSON.stringify(value, null, 2).replaceAll('\n', `\n${prefix}`)
}

function redactKey(value: string, apiKey?: string): string {
  return apiKey ? value.replaceAll(apiKey, CURL_API_KEY_PLACEHOLDER) : value
}

function headersFor(input: CurlPreviewInput): string[] {
  const headers = [`Authorization: Bearer ${CURL_API_KEY_PLACEHOLDER}`]
  // A multipart body declares its own Content-Type from its parts, so naming
  // application/json here would contradict the --form-string and -F flags.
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
    // curl reads `;` in a `-F` value as a start of part parameters, so a
    // semicolon inside the JSON would truncate the document. `--form-string`
    // sends the value verbatim and needs no Content-Type: the handler decodes
    // the `request` part as JSON without reading its declared type, and
    // identifies image parts by their magic bytes. `--form-string` also never
    // reads `@` as a filename, and the value could not start with one anyway:
    // JSON.stringify renders any document as a quoted string, `{...}`,
    // `[...]`, `null` or `undefined`.
    return [
      `--form-string ${shellQuote(`request=${indentedJson(input.payload, '     ')}`)}`,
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
 *
 * The line assembly here resembles `curlRequest` in
 * `features/api-docs/lib/samples.ts` and the curl branch of
 * `features/pricing/lib/code-samples.ts`, but it cannot delegate to either:
 * both are page-specific demonstrators that render a fixed sample payload
 * against a hard-coded endpoint list, so reusing one would make the playground
 * import a docs or pricing feature and would still leave the payload, the
 * danger-zone headers and the multipart `-F` parts unexpressed. Collapsing the
 * shared assembly into `src/lib` is a separate change that has to move those
 * two callers as well.
 */
export function buildCurlCommand(input: CurlPreviewInput): string {
  const url = `${input.baseUrl ?? ''}${input.path}`
  const lines = [`curl ${url}`]
  for (const header of headersFor(input)) {
    lines.push(`  -H ${JSON.stringify(header)}`)
  }
  lines.push(...bodyArgs(input).map((arg) => `  ${arg}`))
  // Only the caller's own key is replaced in the body; payload text that merely
  // looks like a key stays byte for byte, so the command reproduces the call.
  return redactKey(lines.join(' \\\n'), input.apiKey)
}
