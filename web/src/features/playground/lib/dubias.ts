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

import { readEvents, type FingerprintEvent } from './dubias-events'

export const protocols = {
  chat: 'Chat Completions',
  responses: 'Responses',
  messages: 'Anthropic Messages',
  gemini: 'Gemini generateContent',
}
const amount = z.number().int().nonnegative()
const price = z
  .object({
    min: amount,
    max: amount,
    input: amount,
    output: amount,
  })
  .refine((value) => value.min <= value.max)
  .nullable()

const estimateSchema = z.object({
  group: z.string().min(1),
  model: z.string().min(1),
  built_at: z.string().datetime(),
  protocol: z.enum(['chat', 'responses', 'messages', 'gemini']),
  reasoning: z.string().optional(),
  tier: z.string().optional(),
  budget: z.number().int().optional(),
  parallel: z.boolean(),
  image: z.boolean(),
  tokenizer: z.boolean(),
  ticket: z.string().min(1),
  expires_at: amount,
  detection: price,
  typical: price,
  full: price,
})

export type Estimate = z.infer<typeof estimateSchema>
export type FingerprintOptions = Pick<
  Estimate,
  | 'protocol'
  | 'reasoning'
  | 'tier'
  | 'budget'
  | 'image'
  | 'parallel'
  | 'tokenizer'
>
export type FingerprintTarget = { userId: number; group: string; model: string }
type Request = { target: FingerprintTarget; controller: AbortController }
type Run = Request & {
  estimate: Estimate
  notify: (event: FingerprintEvent) => void
}

async function send(
  request: Request,
  step: 'estimate' | 'run',
  body: unknown
): Promise<Response> {
  const signal = request.controller.signal
  signal.throwIfAborted()
  const { Authorization } = await getFreshAuthHeaders()
  signal.throwIfAborted()
  const target = request.target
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
  const response = await fetch(`/pg/dubias/${step}`, {
    method: 'POST',
    headers,
    body: JSON.stringify(body),
    signal,
    mode: 'same-origin',
    credentials: 'same-origin',
    redirect: 'error',
    cache: 'no-store',
  })
  signal.throwIfAborted()
  if (!response.ok) throw createServerError(await response.json())
  return response
}

export async function previewFingerprint(
  request: Request,
  options: FingerprintOptions
): Promise<Estimate> {
  const target = request.target
  const response = await send(request, 'estimate', {
    model: target.model,
    ...options,
  })
  const estimate = estimateSchema.parse(await response.json())
  request.controller.signal.throwIfAborted()
  if (
    (target.group && estimate.group !== target.group) ||
    estimate.model !== target.model ||
    estimate.protocol !== options.protocol ||
    estimate.parallel !== options.parallel ||
    estimate.image !== options.image ||
    estimate.tokenizer !== options.tokenizer ||
    (estimate.reasoning ?? '') !== (options.reasoning ?? '') ||
    (estimate.tier ?? '') !== (options.tier ?? '') ||
    estimate.budget !== options.budget ||
    estimate.expires_at * 1000 <= Date.now()
  ) {
    throw new Error()
  }
  return estimate
}

export async function runFingerprint(run: Run): Promise<void> {
  const quote = run.estimate
  const target = { ...run.target, group: quote.group }
  const response = await send({ ...run, target }, 'run', {
    ticket: quote.ticket,
  })
  if (
    !response.body ||
    !response.headers.get('content-type')?.startsWith('text/event-stream')
  ) {
    throw new Error()
  }
  await readEvents(
    response.body,
    (event) => {
      if (useAuthStore.getState().auth.user?.id !== target.userId) {
        throw new Error()
      }
      if (
        event.event === 'started' &&
        (event.group !== quote.group || event.model !== quote.model)
      ) {
        throw new Error()
      }
      if (
        event.event === 'ranking' &&
        (event.ranking.group !== quote.group ||
          event.ranking.built_at !== quote.built_at)
      ) {
        throw new Error()
      }
      run.notify(event)
    },
    run.controller.signal
  )
}
