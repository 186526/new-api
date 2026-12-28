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
import { createServerError } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

const reference = z.object({
  group: z.string().min(1),
  built_at: z.string().datetime(),
})
const roundSchema = reference.extend({
  challenges: z
    .array(
      z.object({
        expected_count: z.number().int().min(292).max(332),
        prompt: z.string().min(1).max(8192),
      })
    )
    .length(3),
})
const replySchema = z.object({
  choices: z
    .array(
      z.object({
        message: z.object({
          content: z
            .string()
            .refine(
              (text) => new TextEncoder().encode(text).byteLength <= 16 * 1024
            )
            .nullable(),
        }),
      })
    )
    .min(1),
})
const resultSchema = reference.extend({
  decision: z.enum(['scored', 'partial', 'not_model', 'unscorable']),
  used_outputs: z.number().int().min(0).max(3),
  results: z
    .array(
      z.object({
        model: z.string(),
        display_name: z.string(),
        family_name: z.string(),
        probability: z.number().min(0).max(1).nullable(),
      })
    )
    .max(3),
})

export type FingerprintResult = z.infer<typeof resultSchema>
export type FingerprintTarget = { userId: number; group: string; model: string }
type Step =
  | '/pg/dubias/challenges'
  | '/pg/chat/completions'
  | '/pg/dubias/analyze'
type Round = {
  target: FingerprintTarget
  controller: AbortController
  onProgress: (completed: number) => void
}

async function send(round: Round, path: Step, body: unknown): Promise<unknown> {
  const { controller, target } = round
  const signal = controller.signal
  signal.throwIfAborted()
  const timeout = setTimeout(() => {
    controller.abort(new DOMException('Timeout', 'TimeoutError'))
  }, 120_000)
  try {
    const { Authorization } = await getFreshAuthHeaders()
    signal.throwIfAborted()
    if (
      !Authorization ||
      useAuthStore.getState().auth.user?.id !== target.userId
    ) {
      throw new Error()
    }
    const headers: Record<string, string> = {
      Authorization,
      'Content-Type': 'application/json',
    }
    if (target.group) {
      // Fetch takes a ByteString. Gin reads the original UTF-8 header bytes.
      const bytes = new TextEncoder().encode(target.group)
      headers['X-Playground-Group'] = Array.from(bytes, (value) =>
        String.fromCharCode(value)
      ).join('')
    }
    const response = await fetch(path, {
      method: 'POST',
      headers,
      body: JSON.stringify(body),
      signal,
      mode: 'same-origin',
      credentials: 'same-origin',
      redirect: 'error',
      cache: 'no-store',
    })
    const data: unknown = await response.json()
    signal.throwIfAborted()
    if (!response.ok) throw createServerError(data)
    return data
  } finally {
    clearTimeout(timeout)
  }
}

export async function runFingerprint(round: Round): Promise<FingerprintResult> {
  const challenge = roundSchema.parse(
    await send(round, '/pg/dubias/challenges', {})
  )
  if (round.target.group && round.target.group !== challenge.group) {
    throw new Error()
  }
  const target = { ...round.target, group: challenge.group }
  const resolved = { ...round, target }
  const outputs = []
  for (const probe of challenge.challenges) {
    const response = await send(resolved, '/pg/chat/completions', {
      model: target.model,
      messages: [{ role: 'user', content: probe.prompt }],
      stream: false,
    })
    const answer = replySchema.parse(response).choices[0].message.content
    outputs.push({ text: answer ?? '', expected_count: probe.expected_count })
    round.onProgress(outputs.length)
  }
  const result = resultSchema.parse(
    await send(resolved, '/pg/dubias/analyze', { outputs })
  )
  if (result.group !== target.group || result.built_at !== challenge.built_at) {
    throw new Error()
  }
  return result
}
