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
import { queryOptions } from '@tanstack/react-query'
import { z } from 'zod'

import { api } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

export const replayId = z.string().regex(/^[a-zA-Z0-9_-]{1,96}$/)
const summary = z.object({
  id: replayId,
  created_at: z.number(),
  session: z.string().optional(),
  path: z.string(),
  model: z.string(),
  metadata_only: z.boolean(),
})
const attempt = z.object({
  channel_id: z.int(),
  model: z.string(),
  protocol: z.string(),
  status: z.int(),
  logical: z.boolean().optional(),
  converted: z.unknown().optional(),
  outbound: z.unknown().optional(),
})
// A single snapshot can retry the same channel more than once.
function identifyAttempts<
  T extends { channel_id: number; snapshot_id?: string },
>(items: T[]) {
  const counts = new Map<string, number>()
  return items.map((item) => {
    const key = `${item.snapshot_id ?? ''}:${item.channel_id}`
    const attemptNumber = (counts.get(key) ?? 0) + 1
    counts.set(key, attemptNumber)
    return { ...item, key: `${key}:${attemptNumber}` }
  })
}

const snapshot = summary.extend({
  input: z.record(z.string(), z.unknown()).optional(),
  attempts: z.array(attempt).transform(identifyAttempts).optional(),
})

export type ReplaySummary = z.infer<typeof summary>
export type ReplaySnapshot = z.infer<typeof snapshot>
export function snapshotSummary(snapshot: ReplaySnapshot): ReplaySummary {
  return summary.parse(snapshot)
}

const metric = z.number().nullish()
const channelReport = z.object({
  channel_id: z.int(),
  samples: z.int().nonnegative(),
  ttft_count: z.int().nonnegative(),
  ttft_min_ms: metric,
  ttft_p50_ms: metric,
  ttft_p95_ms: metric,
  ttft_max_ms: metric,
  ttft_p50_delta_ms: metric,
  ttft_p95_delta_ms: metric,
  changed_fields: z.array(z.string()).optional(),
})
const streamReport = z.object({
  events: z.array(z.string()).nullable(),
  terminal: z.string(),
  tool_call: z.boolean(),
  diagnostics: z.array(z.string()).optional(),
  usage: z
    .object({
      input_tokens: z.int(),
      output_tokens: z.int(),
      cache_read_tokens: z.int(),
      reasoning_tokens: z.int(),
    })
    .optional(),
})
const comparison = z.object({
  changed: z.boolean().optional(),
  changed_fields: z.array(z.string()).optional(),
  diagnostics: z.array(z.string()).optional(),
  stream: streamReport.optional(),
  error: z.string().optional(),
})
const version = comparison.extend({
  differences: z.array(z.string()).optional(),
  status: z.int(),
  tool_schema: z.string(),
  tool_count: z.int(),
  projected_quota: metric,
  quota_delta: metric,
})
const result = comparison.extend({
  snapshot_id: replayId,
  channel_id: z.int(),
  model: z.string(),
  protocol: z.string(),
  warmup: z.boolean(),
  status: z.int(),
  terminal: z.string(),
  ttft_ms: metric,
  ttft_delta_ms: metric,
  tool_schema: z.string(),
  tool_count: z.int(),
  usage_present: z.boolean(),
  cache_present: z.boolean(),
  input_tokens: metric,
  output_tokens: metric,
  reasoning_tokens: metric,
  total_tokens: metric,
  cache_read_tokens: metric,
  cache_write_tokens: metric,
  projected_quota: metric,
  reserved_quota: metric,
  captured_status: metric,
  captured_tool_schema: z.string().optional(),
  captured_projected_quota: metric,
  version: version.optional(),
})
const run = z.object({
  id: replayId,
  mode: z.enum(['offline', 'live']),
  status: z.string(),
  created_at: z.number(),
  finished_at: z.number().optional(),
  snapshot_ids: z.array(replayId),
  channel_ids: z.array(z.int()).optional(),
  max_quota: z.int().optional(),
  warmup: z.boolean().optional(),
  reserved_quota: z.number(),
  projected_quota: z.number(),
  results: z.array(result).transform(identifyAttempts),
  baseline_channel_id: z.int().optional(),
  channels: z.array(channelReport).optional(),
  error: z.string().optional(),
})
export type ReplayRun = z.infer<typeof run>
export type ReplayResult = z.infer<typeof result>
export type RunRequest = { snapshot_ids: string[] } & (
  | { mode: 'offline' }
  | { mode: 'live'; channel_ids: number[]; max_quota: number; warmup: boolean }
)

type Reply = { success: boolean; data: unknown; message?: string }
const root = '/api/replays'

async function readReplay(path: string, signal: AbortSignal): Promise<unknown> {
  const response = await api.get<Reply>(path, {
    signal,
    timeout: 15000,
    disableDuplicate: true,
  })
  return requireServerSuccess(response.data).data
}

export async function listSnapshots(
  signal: AbortSignal
): Promise<ReplaySummary[]> {
  const data = await readReplay(root, signal)
  return z.object({ items: z.array(summary) }).parse(data).items
}

export function snapshotQuery(id: string) {
  return queryOptions({
    queryKey: ['gateway-replay', id],
    queryFn: async ({ signal }) =>
      snapshot.parse(await readReplay(`${root}/${replayId.parse(id)}`, signal)),
    gcTime: 0,
    staleTime: Infinity,
    retry: false,
    meta: { errorToast: false },
  })
}

export async function startRun(request: RunRequest): Promise<ReplayRun> {
  const reply = await api.post<Reply>(`${root}/runs`, request, {
    timeout: 15000,
    singleUseAuthorization: true,
  })
  return run.parse(requireServerSuccess(reply.data).data)
}

export async function readRun(
  id: string,
  signal: AbortSignal
): Promise<ReplayRun> {
  return run.parse(
    await readReplay(`${root}/runs/${replayId.parse(id)}`, signal)
  )
}

export async function stopRun(id: string): Promise<ReplayRun> {
  const reply = await api.delete<Reply>(`${root}/runs/${replayId.parse(id)}`, {
    timeout: 15000,
  })
  return run.parse(requireServerSuccess(reply.data).data)
}
