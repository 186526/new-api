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
import { api } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

export type PlaygroundHookMode = 'request' | 'response' | 'redact'

export type PlaygroundHookRedactMatch = {
  id: number
  start: number
  end: number
  label: string
  restorable?: boolean
  text?: string
}

type PlaygroundHookRequestResult = {
  action?: string
  body?: unknown
  model?: string
  message?: string
  status?: number
  prefer_model?: string
  prefer_group?: string
  channel_tags?: string[]
  exclude_channels?: number[]
  policy?: Record<string, unknown>
}

export type PlaygroundHookResponseResult = {
  action?: string
  message?: string
  status?: number
  note?: string
}

export type PlaygroundHookResult =
  | PlaygroundHookRequestResult
  | PlaygroundHookResponseResult
  | PlaygroundHookRedactMatch[]

export type PlaygroundHookTestResponse = {
  result: PlaygroundHookResult
  duration_ms: number
}

type PlaygroundHookTestEnvelope = {
  success: boolean
  message?: string
  line?: number
  data?: PlaygroundHookTestResponse
}

const PLAYGROUND_HOOK_TEST_PATH = '/pg/hookjs/test'

/** Runs one draft script for this browser only; nothing is stored or billed. */
export async function testPlaygroundHook(input: {
  mode: PlaygroundHookMode
  script: string
  body: string
  model: string
  group: string
}): Promise<PlaygroundHookTestResponse> {
  const payload =
    input.mode === 'redact'
      ? { texts: [input.body] }
      : parseJsonField(input.body)
  const response = await api.post<PlaygroundHookTestEnvelope>(
    PLAYGROUND_HOOK_TEST_PATH,
    {
      mode: input.mode,
      script: input.script,
      body: payload,
      model: input.model,
      group: input.group,
    }
  )
  const envelope = requireServerSuccess(response.data)
  if (!envelope.data) {
    throw new Error(envelope.message ?? 'The script returned nothing')
  }
  return envelope.data
}

/** The stretch of `text` a UTF-16 span covers, for the result panel. */
export function redactSpanText(
  text: string,
  start: number,
  end: number
): string {
  return text.slice(start, end)
}

function parseJsonField(value: string): unknown {
  const trimmed = value.trim()
  if (trimmed === '') return {}
  try {
    return JSON.parse(trimmed)
  } catch {
    throw new Error('The request body is not valid JSON')
  }
}
