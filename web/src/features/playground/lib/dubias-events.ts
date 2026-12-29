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

const count = z.number().int().nonnegative()
const probability = z.number().min(0).max(1)
const ranking = z.object({
  group: z.string().min(1),
  built_at: z.string().datetime(),
  decision: z.enum(['scored', 'partial', 'not_model', 'unscorable']),
  used_outputs: count.max(3),
  results: z
    .array(
      z.object({
        model: z.string(),
        display_name: z.string(),
        family_name: z.string(),
        probability: probability.nullable(),
      })
    )
    .max(3)
    .nullish()
    .transform((results) => results ?? []),
})

const sample = z.object({
  index: count.min(1).max(3),
  status: z.enum(['running', 'success', 'failed', 'unsent', 'timeout']),
  numbers: count,
  duration_ms: count,
  state: z.enum([
    '',
    'settled',
    'canceled',
    'refunded',
    'pending',
    'partial',
    'unknown',
    'not_needed',
  ]),
  quota: count.nullable(),
  extra: count,
  attempts: z
    .array(
      z.object({
        protocol: z.string(),
        status: count,
        reasoning: z.string().optional(),
        tier: z.string().optional(),
        confirmed_tier: z.string().optional(),
      })
    )
    .optional(),
})

const probe = z.object({
  status: z.enum([
    'match',
    'mismatch',
    'shared',
    'unknown',
    'drift',
    'insufficient',
    'inconsistent',
  ]),
  models: z.array(z.string()).optional(),
  confidence: probability,
})
const terminal = z.object({
  event: z.enum(['done', 'error']),
  quota: count,
  extra: count,
  incomplete: z.boolean(),
  reason: z.string().optional(),
  samples: z.array(sample).max(3),
})

const eventSchema = z.discriminatedUnion('event', [
  z.object({
    event: z.literal('started'),
    model: z.string(),
    group: z.string(),
  }),
  z.object({ event: z.literal('sample'), sample }),
  z.object({ event: z.literal('ranking'), ranking }),
  z.object({
    event: z.literal('tokenizer'),
    sent: count.max(22),
    result: probe.optional(),
  }),
  terminal,
])
export type FingerprintEvent = z.infer<typeof eventSchema>
export type FingerprintSample = z.infer<typeof sample>
export type FingerprintResult = z.infer<typeof ranking>
export type FingerprintEnd = z.infer<typeof terminal>
export type ProbeProgress = Extract<FingerprintEvent, { event: 'tokenizer' }>

function parseEvent(frame: string, expected: number): FingerprintEvent | null {
  const lines = frame.split(/\r?\n/)
  const event = lines
    .find((line) => line.startsWith('event:'))
    ?.slice(6)
    .trim()
  const data = lines
    .filter((line) => line.startsWith('data:'))
    .map((line) => line.slice(5))
    .join('\n')
  if (!event && !data) return null
  const payload = z
    .looseObject({ seq: z.literal(expected) })
    .parse(JSON.parse(data))
  if ((expected === 1) !== (event === 'started')) throw new Error()
  return eventSchema.parse({ ...payload, event })
}

export async function readEvents(
  body: ReadableStream<Uint8Array>,
  notify: (event: FingerprintEvent) => void,
  signal: AbortSignal
): Promise<void> {
  const reader = body.getReader()
  const decoder = new TextDecoder('utf-8', { fatal: true })
  let pending = ''
  let next = 1
  let cancellation: Promise<void> | undefined
  const cancel = () => {
    cancellation = reader.cancel()
  }
  signal.addEventListener('abort', cancel, { once: true })
  try {
    while (true) {
      signal.throwIfAborted()
      const chunk = await reader.read()
      signal.throwIfAborted()
      if (chunk.done) throw new Error()
      const frames = (
        pending + decoder.decode(chunk.value, { stream: true })
      ).split(/\r?\n\r?\n/)
      pending = frames.pop() ?? ''
      if (pending.length > 65536) throw new Error()
      for (const frame of frames) {
        if (frame.length > 65536) throw new Error()
        const event = parseEvent(frame, next)
        if (!event) continue
        notify(event)
        next++
        if (event.event === 'done' || event.event === 'error') return
      }
    }
  } finally {
    signal.removeEventListener('abort', cancel)
    try {
      await (cancellation ?? reader.cancel())
    } finally {
      reader.releaseLock()
    }
  }
}
