import { z } from 'zod'

import { TOOL_ENDPOINTS } from '@/features/tools-api/lib/group-policies'
import {
  buildToolPayload,
  formatToolResponse,
  type ToolResponseBody,
} from '@/features/tools-api/lib/tool-call'

export { buildToolPayload }

const toolContract = z.custom<keyof typeof TOOL_ENDPOINTS>(
  (value) => typeof value === 'string' && Object.hasOwn(TOOL_ENDPOINTS, value)
)

export const toolsFormSchema = z
  .object({
    endpoint: toolContract,
    input: z.string().trim().min(1),
    model: z.string().trim(),
  })
  .superRefine((values, context) => {
    if (values.endpoint === 'alpha/search' && !values.model) {
      context.addIssue({ code: 'custom', path: ['model'] })
    }
    if (values.endpoint.endsWith('/fetch') && !isHttpUrl(values.input)) {
      context.addIssue({ code: 'custom', path: ['input'] })
    }
  })

export type ToolsFormValues = z.infer<typeof toolsFormSchema>

/**
 * Whether the input is an absolute http or https URL without credentials.
 *
 * Exporting it lets a form field validate itself before the schema runs, so a
 * fetch request never leaves the browser with a URL the server would only reject
 * after the charge.
 */
export function isHttpUrl(input: string): boolean {
  try {
    const url = new URL(input)
    return (
      (url.protocol === 'http:' || url.protocol === 'https:') &&
      !url.username &&
      !url.password
    )
  } catch {
    return false
  }
}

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
 * The dashboard session authenticates it, so there is no key to fetch and no
 * Authorization header. The billing group travels in the `X-Playground-Group`
 * header because the server reads the body unmodified for these contracts.
 */
export async function runToolRequest(
  values: ToolsFormValues,
  group: string,
  signal: AbortSignal
): Promise<ToolResponse> {
  signal.throwIfAborted()
  const headers: Record<string, string> = {
    'Content-Type': 'application/json',
  }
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
