import { z } from 'zod'

import { TOOL_ENDPOINTS } from '@/features/tools-api/lib/group-policies'
import {
  buildToolPayload,
  FETCH_RANGE,
  formatToolResponse,
  isHttpUrl,
  withFetchRange,
  type ToolResponseBody,
} from '@/features/tools-api/lib/tool-call'
import { getFreshAuthHeaders } from '@/lib/api'

export { buildToolPayload, withFetchRange }

const toolContract = z.custom<keyof typeof TOOL_ENDPOINTS>(
  (value) => typeof value === 'string' && Object.hasOwn(TOOL_ENDPOINTS, value)
)

/**
 * A whole number a form input left blank. The form collects text, so an empty
 * string means the request names no value and the server keeps its default.
 */
const optionalWholeNumber = (min: number, max = Number.MAX_SAFE_INTEGER) =>
  z
    .string()
    .optional()
    .transform((text) => (text?.trim() ? Number(text) : undefined))
    .pipe(z.number().int().min(min).max(max).optional())

export const toolsFormSchema = z
  .object({
    endpoint: toolContract,
    input: z.string().trim().min(1),
    model: z.string().trim(),
    offset: optionalWholeNumber(FETCH_RANGE.offsetMin),
    maxChars: optionalWholeNumber(
      FETCH_RANGE.maxCharsMin,
      FETCH_RANGE.maxCharsMax
    ),
    includeLinks: z.boolean().optional(),
    summary: z.boolean().optional(),
  })
  .superRefine((values, context) => {
    if (
      values.endpoint === 'tools/fetch' &&
      values.summary &&
      (values.offset !== undefined || values.maxChars !== undefined)
    ) {
      context.addIssue({ code: 'custom', path: ['summary'] })
    }
    if (values.endpoint === 'alpha/search' && !values.model) {
      context.addIssue({ code: 'custom', path: ['model'] })
    }
    if (values.endpoint.endsWith('/fetch') && !isHttpUrl(values.input)) {
      context.addIssue({ code: 'custom', path: ['input'] })
    }
  })

/**
 * What the form holds: numbers are still the text a reader typed, so a blank
 * field stays blank rather than becoming zero. `ToolsFormValues` is what a
 * submit hands to `runToolRequest`, after the schema turned those texts into
 * numbers.
 */
export type ToolsFormInput = z.input<typeof toolsFormSchema>
export type ToolsFormValues = z.output<typeof toolsFormSchema>

/**
 * The console playground path of a contract.
 *
 * The server strips `/pg` and restores the default `/v1` namespace itself
 * (`constant.PlaygroundAPIPath`), so only the namespace the contract already
 * names is removed here: `/v1/tools/search` becomes `/pg/tools/search`, while
 * `/moonshot.service/v1/search` keeps its namespace.
 */
export function playgroundToolPath(
  endpoint: ToolsFormValues['endpoint']
): string {
  const contract = TOOL_ENDPOINTS[endpoint]
  const suffix = contract.startsWith('/v1/')
    ? contract.slice('/v1'.length)
    : contract
  return `/pg${suffix}`
}

export type ToolResponse = ToolResponseBody

/**
 * Sends one Tools request through the console playground.
 *
 * The dashboard session authenticates it: `getFreshAuthHeaders` yields the
 * `Authorization` the `/pg` routes read, and only that member is copied so the
 * request keeps its own `Content-Type`. The billing group travels in the
 * `X-Playground-Group` header because the server reads the body unmodified for
 * these contracts.
 */
export async function runToolRequest(
  values: ToolsFormValues,
  group: string,
  signal: AbortSignal
): Promise<ToolResponse> {
  const auth = await getFreshAuthHeaders()
  signal.throwIfAborted()
  const headers: Record<string, string> = {
    'Content-Type': 'application/json',
  }
  if (auth.Authorization) headers.Authorization = auth.Authorization
  if (group) headers['X-Playground-Group'] = group
  const startedAt = performance.now()
  const response = await fetch(playgroundToolPath(values.endpoint), {
    method: 'POST',
    headers,
    body: JSON.stringify(buildToolPayload(values)),
    credentials: 'same-origin',
    redirect: 'error',
    cache: 'no-store',
    signal,
  })
  const body = await response.text()
  const durationMs = performance.now() - startedAt
  return formatToolResponse(response, body, values.endpoint, durationMs)
}
