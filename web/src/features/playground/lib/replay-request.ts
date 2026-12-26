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
import { z } from 'zod'

import { getFreshAuthHeaders } from '@/lib/api'

import type { ReplaySnapshot, RunRequest } from './replay-api'

const endpoints = new Map([
  ['/v1/chat/completions', '/pg/chat/completions'],
  ['/v1/messages', '/pg/messages'],
  ['/v1/responses', '/pg/responses'],
  ['/responses', '/pg/responses'],
])
const gemini =
  /^\/v1(?:beta)?\/models\/([a-zA-Z0-9_][a-zA-Z0-9_.:@+-]*(?:\/[a-zA-Z0-9_][a-zA-Z0-9_.:@+-]*)*):(generateContent|streamGenerateContent)$/

export function replayPath(path: string): string | undefined {
  const source = path
    .replace(/^\/pg\/(?!v1(?:beta)?\/)/, '/v1/')
    .replace(/^\/pg\//, '/')
  const match = gemini.exec(source)
  if (!match) return endpoints.get(source)
  const query = match[2] === 'streamGenerateContent' ? '?alt=sse' : ''
  return `/pg/v1beta/models/${match[1]}:${match[2]}${query}`
}

export function importBody(snapshot: ReplaySnapshot): string | undefined {
  if (snapshot.metadata_only || !snapshot.input) return
  const input = { ...snapshot.input }
  delete input.group
  if (!snapshot.path.includes('/models/') && snapshot.model) {
    input.model = snapshot.model
  }
  return JSON.stringify(input, null, 2)
}

const channel = z
  .string()
  .trim()
  .regex(/^[1-9]\d*$/)
  .transform(Number)
  .pipe(z.int().positive())
const channels = z
  .string()
  .transform((value) => value.split(','))
  .pipe(
    z
      .array(channel)
      .min(1)
      .max(4)
      .refine((ids) => new Set(ids).size === ids.length)
  )

export function liveRequest(input: {
  ids: string[]
  channels: string
  quota: string
  warmup: boolean
}): RunRequest | undefined {
  const ids = channels.safeParse(input.channels)
  const quota = channel.safeParse(input.quota)
  if (!ids.success || !quota.success || quota.data > 2147483647) return
  if (
    input.ids.length < 1 ||
    input.ids.length > 8 ||
    input.ids.length * ids.data.length > 16
  ) {
    return
  }
  return {
    mode: 'live',
    snapshot_ids: input.ids,
    channel_ids: ids.data,
    max_quota: quota.data,
    warmup: input.warmup,
  }
}

export const manualSchema = z.object({
  body: z.string().refine((text) => {
    try {
      const input: unknown = JSON.parse(text)
      return (
        !!input &&
        typeof input === 'object' &&
        !Array.isArray(input) &&
        !Object.hasOwn(input, 'group')
      )
    } catch (error) {
      if (error instanceof SyntaxError) return false
      throw error
    }
  }),
  group: z.string().trim(),
  channel: z
    .string()
    .refine((value) => !value || channel.safeParse(value).success),
})
export type ManualRequest = z.infer<typeof manualSchema>
export type ManualResponse = {
  ok: boolean
  status: number
  durationMs: number
  body: string
}

export async function sendManual(
  snapshot: ReplaySnapshot,
  draft: ManualRequest,
  signal: AbortSignal
): Promise<ManualResponse> {
  const path = replayPath(snapshot.path)
  if (!path || snapshot.metadata_only) throw new Error('Invalid request')
  const auth = await getFreshAuthHeaders()
  signal.throwIfAborted()
  const headers: Record<string, string> = { 'Content-Type': 'application/json' }
  if (auth.Authorization) headers.Authorization = auth.Authorization
  if (draft.group) headers['X-Playground-Group'] = draft.group
  if (draft.channel) headers['X-Playground-Channel'] = draft.channel.trim()
  const start = performance.now()
  const response = await fetch(path, {
    method: 'POST',
    body: draft.body,
    headers,
    signal,
    redirect: 'error',
    cache: 'no-store',
    credentials: 'same-origin',
  })
  const body = await response.text()
  return {
    status: response.status,
    ok: response.ok,
    body,
    durationMs: performance.now() - start,
  }
}
